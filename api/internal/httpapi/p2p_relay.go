package httpapi

import (
	"bufio"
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
// Drops (pockd send / pockd receive --relay <this drive>). Stores nothing
// and only forwards opaque encrypted frames between the two peers of a room.
//
// The CLI needs no account: both ends derive the room from the drop code
// they share out of band, so the server can't issue the room. What it can do
// is bound it: a room is opened by its sender and joined by one receiver;
// the frames, bytes, lifetime and idle time of a room are capped; one client
// address holds a few connections at a time; and a browser may connect only
// from an origin this drive trusts.

const (
	p2pRelayMaxMessage   = 1 << 20 // pockd sends 256 KiB chunks
	p2pRelayMaxRoomBytes = 16 << 30
	p2pRelayMaxLifetime  = 6 * time.Hour
	p2pRelayAloneTimeout = 30 * time.Minute // a sender waiting for its receiver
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
	created time.Time // set once, before the room is shared
	bytes   atomic.Int64
	// guarded by p2pRelayMu
	peers      []*p2pRelayPeer
	aloneSince time.Time // when the room last had a single peer
}

var (
	p2pRelayMu      sync.Mutex
	p2pRelayRooms   = map[string]*p2pRelayRoom{}
	p2pRelayConns   int
	p2pRelayConnsIP = map[string]int{}
)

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
	if !h.relayOriginOK(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	ip := clientIP(r)

	// Take the place in the room before upgrading, so concurrent joins can't
	// overfill it.
	peer := &p2pRelayPeer{role: role}
	p2pRelayMu.Lock()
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
	case room != nil && len(room.peers) >= 2:
		status, msg = http.StatusConflict, "room is full"
	case room != nil && len(room.peers) == 1 && room.peers[0].role == role:
		status, msg = http.StatusConflict, "room already has a "+role
	case room != nil && time.Since(room.created) > p2pRelayMaxLifetime:
		status, msg = http.StatusGone, "room has expired"
	}
	if status != 0 {
		p2pRelayMu.Unlock()
		w.Header().Set("Retry-After", "60")
		http.Error(w, msg, status)
		return
	}
	if room == nil {
		room = &p2pRelayRoom{created: time.Now(), aloneSince: time.Now()}
		p2pRelayRooms[roomID] = room
	}
	existing := append([]*p2pRelayPeer(nil), room.peers...)
	room.peers = append(room.peers, peer)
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
		if len(room.peers) == 1 {
			room.aloneSince = time.Now()
		}
		if len(room.peers) == 0 {
			if cur, ok := p2pRelayRooms[roomID]; ok && cur == room {
				delete(p2pRelayRooms, roomID)
			}
		}
		p2pRelayConns--
		if p2pRelayConnsIP[ip]--; p2pRelayConnsIP[ip] <= 0 {
			delete(p2pRelayConnsIP, ip)
		}
		p2pRelayMu.Unlock()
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
				alone := len(room.peers) < 2 && now.Sub(room.aloneSince) > p2pRelayAloneTimeout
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

	// Notify existing peer that counterparty arrived
	for _, other := range existing {
		_ = other.send(websocket.TextMessage, []byte(`{"type":"peer_joined"}`))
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
