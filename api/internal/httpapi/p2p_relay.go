package httpapi

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// Blind zero-auth WebSocket relay for Pock Drive CLI/Web X-Wing E2EE Direct Drops.
// Stores ZERO bytes on disk and only ever forwards opaque encrypted frames between two peers in a room.

type p2pRelayPeer struct {
	ws   *websocket.Conn
	role string
	mu   sync.Mutex
}

func (p *p2pRelayPeer) send(mt int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return p.ws.WriteMessage(mt, data)
}

type p2pRelayRoom struct {
	mu    sync.Mutex
	peers []*p2pRelayPeer
}

var (
	p2pRelayMu    sync.Mutex
	p2pRelayRooms = map[string]*p2pRelayRoom{}
	p2pWSUpgrader = websocket.Upgrader{
		ReadBufferSize:  512 * 1024,
		WriteBufferSize: 512 * 1024,
		CheckOrigin:     func(r *http.Request) bool { return true },
	}
)

func (h *Server) publicP2PRelayWS(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(chi.URLParam(r, "room"))
	if len(roomID) < 8 || len(roomID) > 128 {
		http.Error(w, "invalid room", http.StatusBadRequest)
		return
	}
	ws, err := p2pWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(4 << 20)
	peer := &p2pRelayPeer{ws: ws, role: r.URL.Query().Get("role")}

	p2pRelayMu.Lock()
	room := p2pRelayRooms[roomID]
	if room == nil {
		room = &p2pRelayRoom{}
		p2pRelayRooms[roomID] = room
	}
	p2pRelayMu.Unlock()

	room.mu.Lock()
	if len(room.peers) >= 2 {
		room.mu.Unlock()
		_ = ws.Close()
		return
	}
	existing := append([]*p2pRelayPeer(nil), room.peers...)
	room.peers = append(room.peers, peer)
	room.mu.Unlock()

	// Notify existing peer that counterparty arrived
	for _, other := range existing {
		_ = other.send(websocket.TextMessage, []byte(`{"type":"peer_joined"}`))
	}

	defer func() {
		_ = ws.Close()
		room.mu.Lock()
		next := room.peers[:0]
		for _, p := range room.peers {
			if p != peer {
				next = append(next, p)
			}
		}
		room.peers = next
		empty := len(room.peers) == 0
		room.mu.Unlock()
		if empty {
			p2pRelayMu.Lock()
			if cur, ok := p2pRelayRooms[roomID]; ok && cur == room {
				delete(p2pRelayRooms, roomID)
			}
			p2pRelayMu.Unlock()
		}
	}()

	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		room.mu.Lock()
		targets := append([]*p2pRelayPeer(nil), room.peers...)
		room.mu.Unlock()
		for _, other := range targets {
			if other != peer {
				_ = other.send(mt, data)
			}
		}
	}
}
