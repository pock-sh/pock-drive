package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// Blind zero-auth WebSocket relay for Pock Drive CLI/Web X-Wing E2EE Direct
// Drops (pockd send / pockd receive --relay <this drive>). Stores zero file
// data and only forwards opaque encrypted frames between the two peers of a
// room.
//
// Rooms support durable reconnect grace windows: once a sender opens a room,
// the room metadata (opaque last_offset checkpoint + keep_open flag) survives
// brief disconnects, mobile Wi-Fi->5G IP changes, and simultaneous dropouts
// for up to p2pRelayGraceWindow (or until the sender closes the room or the
// 6h hard lifetime expires). Brand-new unknown rooms still reject receivers
// with 404 so anonymous callers cannot open rooms uninvited.

const (
	p2pRelayMaxMessage   = 1 << 20 // pockd sends 256 KiB chunks
	p2pRelayMaxRoomBytes = 16 << 30
	p2pRelayMaxLifetime  = 6 * time.Hour
	p2pRelayAloneTimeout = 30 * time.Minute // a peer waiting alone for its counterpart
	p2pRelayGraceWindow  = 30 * time.Minute // keep room open while both peers reconnect (e.g. IP change)
	p2pRelayIdleTimeout  = 2 * time.Minute  // nothing received, not even a pong
	p2pRelayPingEvery    = 30 * time.Second
	p2pRelayMaxRooms     = 512
	p2pRelayMaxConns     = 1024
	p2pRelayMaxConnsIP   = 8
)

type p2pRelayPeer struct {
	ws   *websocket.Conn
	role string
	mu   sync.Mutex
}

func (p *p2pRelayPeer) send(mt int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ws == nil {
		return nil // still upgrading
	}
	_ = p.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return p.ws.WriteMessage(mt, data)
}

type p2pRelayRoom struct {
	created    time.Time // set once, before the room is shared
	bytes      atomic.Int64
	lastOffset atomic.Int64
	// guarded by p2pRelayMu
	peers      []*p2pRelayPeer
	aloneSince time.Time // when the room last had <2 peers
	emptySince time.Time // when the room dropped to 0 peers (grace window)
	keepOpen   bool      // keep room alive across multiple transfers until TTL or close_room
	hadPaired  bool      // true once both sender and receiver met (enables empty-room grace)
	closed     bool      // explicit close_room from sender
}

var (
	p2pRelayMu      sync.Mutex
	p2pRelayRooms   = map[string]*p2pRelayRoom{}
	p2pRelayConns   int
	p2pRelayConnsIP = map[string]int{}
)

// sweepExpiredRelayRoomsLocked reclaims rooms whose lifetime or empty-grace window elapsed.
func sweepExpiredRelayRoomsLocked(now time.Time) {
	for id, rm := range p2pRelayRooms {
		if len(rm.peers) > 0 {
			continue
		}
		if rm.closed ||
			now.Sub(rm.created) > p2pRelayMaxLifetime ||
			(!rm.emptySince.IsZero() && now.Sub(rm.emptySince) > p2pRelayGraceWindow) {
			delete(p2pRelayRooms, id)
		}
	}
}

// hijacker lets the upgrade reach the connection through the middleware's
// response wrappers (they unwrap, but gorilla/websocket asserts
// http.Hijacker on the writer it is given).
type hijacker struct{ http.ResponseWriter }

func (h hijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(h.ResponseWriter).Hijack()
}

func validRelayRoom(s string) bool {
	if len(s) < 8 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// relayOriginOK lets in clients that send no Origin (the CLI) and browsers
// on this drive's own host or an origin it trusts with credentials.
func (h *Server) relayOriginOK(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if u, err := url.Parse(origin); err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return h.isTrustedCredentialOrigin(origin)
}

func (h *Server) publicP2PRelayWS(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(chi.URLParam(r, "room"))
	if !validRelayRoom(roomID) {
		http.Error(w, "invalid room", http.StatusBadRequest)
		return
	}
	role := r.URL.Query().Get("role")
	if role != "sender" && role != "receiver" {
		http.Error(w, "role must be sender or receiver", http.StatusBadRequest)
		return
	}
	keepOpenParam := r.URL.Query().Get("keep_open") == "1" || r.URL.Query().Get("keep_open") == "true"
	if !h.relayOriginOK(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	ip := clientIP(r)

	// Take the place in the room before upgrading, so concurrent joins can't
	// overfill it.
	peer := &p2pRelayPeer{role: role}
	now := time.Now()
	p2pRelayMu.Lock()
	sweepExpiredRelayRoomsLocked(now)
	room := p2pRelayRooms[roomID]
	status, msg := 0, ""
	switch {
	case p2pRelayConns >= p2pRelayMaxConns:
		status, msg = http.StatusServiceUnavailable, "relay is full"
	case p2pRelayConnsIP[ip] >= p2pRelayMaxConnsIP:
		status, msg = http.StatusTooManyRequests, "too many relay connections from this address"
	case room == nil && role != "sender":
		status, msg = http.StatusNotFound, "no sender is waiting in this room"
	case room == nil && len(p2pRelayRooms) >= p2pRelayMaxRooms:
		status, msg = http.StatusServiceUnavailable, "relay is full"
	case room != nil && room.closed:
		status, msg = http.StatusGone, "room has closed"
	case room != nil && len(room.peers) >= 2:
		status, msg = http.StatusConflict, "room is full"
	case room != nil && len(room.peers) == 1 && room.peers[0].role == role:
		status, msg = http.StatusConflict, "room already has a "+role
	case room != nil && now.Sub(room.created) > p2pRelayMaxLifetime:
		status, msg = http.StatusGone, "room has expired"
	}
	if status != 0 {
		p2pRelayMu.Unlock()
		w.Header().Set("Retry-After", "60")
		http.Error(w, msg, status)
		return
	}
	rejoined := false
	if room == nil {
		room = &p2pRelayRoom{created: now, aloneSince: now, keepOpen: keepOpenParam}
		p2pRelayRooms[roomID] = room
	} else {
		rejoined = room.hadPaired || !room.emptySince.IsZero()
		room.emptySince = time.Time{}
		if role == "sender" && keepOpenParam {
			room.keepOpen = true
		}
	}
	existing := append([]*p2pRelayPeer(nil), room.peers...)
	room.peers = append(room.peers, peer)
	if len(room.peers) == 2 {
		room.hadPaired = true
	} else {
		room.aloneSince = now
	}
	keepOpenSnapshot := room.keepOpen
	lastOffsetSnapshot := room.lastOffset.Load()
	p2pRelayConns++
	p2pRelayConnsIP[ip]++
	p2pRelayMu.Unlock()

	leave := func() {
		p2pRelayMu.Lock()
		next := room.peers[:0]
		for _, p := range room.peers {
			if p != peer {
				next = append(next, p)
			}
		}
		room.peers = next
		remaining := append([]*p2pRelayPeer(nil), room.peers...)
		tNow := time.Now()
		if len(room.peers) == 1 {
			room.aloneSince = tNow
		}
		keepOpenNow := room.keepOpen
		if len(room.peers) == 0 {
			// Preserve room for reconnect grace if peers had paired or sender requested keep_open;
			// otherwise clean up promptly unless already closed.
			if !room.closed && (room.hadPaired || room.keepOpen) && tNow.Sub(room.created) < p2pRelayMaxLifetime {
				room.emptySince = tNow
			} else if cur, ok := p2pRelayRooms[roomID]; ok && cur == room {
				delete(p2pRelayRooms, roomID)
			}
		}
		p2pRelayConns--
		if p2pRelayConnsIP[ip]--; p2pRelayConnsIP[ip] <= 0 {
			delete(p2pRelayConnsIP, ip)
		}
		p2pRelayMu.Unlock()

		// Notify surviving peer so it immediately transitions to reconnect-wait instead of stalling.
		if len(remaining) > 0 {
			discMsg := fmt.Sprintf(`{"type":"peer_disconnected","role":%q,"keep_open":%t,"last_offset":%d}`,
				role, keepOpenNow, room.lastOffset.Load())
			for _, other := range remaining {
				_ = other.send(websocket.TextMessage, []byte(discMsg))
			}
		}
	}

	up := websocket.Upgrader{
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 64 * 1024,
		CheckOrigin:     func(*http.Request) bool { return true }, // checked above
	}
	ws, err := up.Upgrade(hijacker{w}, r, nil)
	if err != nil {
		leave()
		return
	}
	peer.mu.Lock()
	peer.ws = ws
	peer.mu.Unlock()
	defer leave()
	defer ws.Close()

	ws.SetReadLimit(p2pRelayMaxMessage)
	_ = ws.SetReadDeadline(time.Now().Add(p2pRelayIdleTimeout))
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(p2pRelayIdleTimeout))
	})

	// Pings keep a live but quiet peer's deadline moving; the same tick ends
	// a room that has outlived its lifetime, or a peer left alone too long.
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(p2pRelayPingEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-t.C:
				p2pRelayMu.Lock()
				alone := len(room.peers) < 2 && !room.keepOpen && now.Sub(room.aloneSince) > p2pRelayAloneTimeout
				p2pRelayMu.Unlock()
				if alone || now.Sub(room.created) > p2pRelayMaxLifetime {
					_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "relay room expired"), now.Add(5*time.Second))
					_ = ws.Close()
					return
				}
				if ws.WriteControl(websocket.PingMessage, nil, now.Add(10*time.Second)) != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()

	// Notify existing peer that counterparty arrived (or rejoined after disconnect/IP change).
	joinMsg := fmt.Sprintf(`{"type":"peer_joined","role":%q,"rejoined":%t,"keep_open":%t,"last_offset":%d}`,
		role, rejoined, keepOpenSnapshot, lastOffsetSnapshot)
	for _, other := range existing {
		_ = other.send(websocket.TextMessage, []byte(joinMsg))
	}
	// If receiver reconnected before sender returned, inform it that the room is alive & waiting.
	if len(existing) == 0 && role == "receiver" {
		waitMsg := fmt.Sprintf(`{"type":"room_waiting","last_offset":%d,"keep_open":%t}`, lastOffsetSnapshot, keepOpenSnapshot)
		_ = peer.send(websocket.TextMessage, []byte(waitMsg))
	}

	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(p2pRelayIdleTimeout))
		if room.bytes.Add(int64(len(data))) > p2pRelayMaxRoomBytes {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseMessageTooBig, "relay room byte limit reached"), time.Now().Add(5*time.Second))
			return
		}
		// Inspect lightweight opaque control messages (progress checkpoint / close_room) without storing any file data.
		if mt == websocket.TextMessage && len(data) < 4096 {
			var ctrl struct {
				Type   string `json:"type"`
				Offset int64  `json:"offset"`
			}
			if json.Unmarshal(data, &ctrl) == nil {
				switch ctrl.Type {
				case "progress":
					if ctrl.Offset > room.lastOffset.Load() {
						room.lastOffset.Store(ctrl.Offset)
					}
				case "close_room":
					if role == "sender" {
						p2pRelayMu.Lock()
						room.closed = true
						room.keepOpen = false
						p2pRelayMu.Unlock()
					}
				}
			}
		}
		p2pRelayMu.Lock()
		targets := append([]*p2pRelayPeer(nil), room.peers...)
		p2pRelayMu.Unlock()
		for _, other := range targets {
			if other != peer {
				_ = other.send(mt, data)
			}
		}
	}
}
