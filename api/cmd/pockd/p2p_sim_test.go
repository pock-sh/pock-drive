package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// simFaultyRelay is a deterministic TigerBeetle/VOPR-style fault-injecting P2P relay.
// It faithfully mirrors DropRelay / p2p_relay.go's durable grace-room semantics while
// injecting reproducible mid-transfer disconnects, blackouts, and receiver-before-sender rejoins.
type simFaultyRelay struct {
	mu           sync.Mutex
	rooms        map[string]*simRoom
	rng          *rand.Rand
	dropPlan     []int // binary frame indices at which to forcibly sever connections
	dropIdx      int
	binFrames    int
	bothDrop     bool // when true, sever BOTH sender & receiver simultaneously (IP change / blackout!)
	dropsApplied atomic.Int32
	srv          *httptest.Server
}

type simPeer struct {
	ws   *websocket.Conn
	role string
	mu   sync.Mutex
}

func (p *simPeer) send(mt int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ws.WriteMessage(mt, data)
}

type simRoom struct {
	peers      []*simPeer
	keepOpen   bool
	hadPaired  bool
	closed     bool
	lastOffset int64
}

func newSimFaultyRelay(seed int64, dropPlan []int, bothDrop bool) *simFaultyRelay {
	sr := &simFaultyRelay{
		rooms:    make(map[string]*simRoom),
		rng:      rand.New(rand.NewSource(seed)),
		dropPlan: dropPlan,
		bothDrop: bothDrop,
	}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	sr.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/public/p2p/ws/") {
			http.NotFound(w, r)
			return
		}
		roomID := strings.TrimPrefix(r.URL.Path, "/api/public/p2p/ws/")
		role := r.URL.Query().Get("role")
		keepOpen := r.URL.Query().Get("keep_open") == "1"

		sr.mu.Lock()
		rm := sr.rooms[roomID]
		if rm == nil && role != "sender" {
			sr.mu.Unlock()
			http.Error(w, "no sender", http.StatusNotFound)
			return
		}
		if rm != nil && rm.closed {
			sr.mu.Unlock()
			http.Error(w, "closed", http.StatusGone)
			return
		}
		if rm == nil {
			rm = &simRoom{keepOpen: keepOpen}
			sr.rooms[roomID] = rm
		} else if role == "sender" && keepOpen {
			rm.keepOpen = true
		}
		for _, p := range rm.peers {
			if p.role == role {
				sr.mu.Unlock()
				http.Error(w, "dup role", http.StatusConflict)
				return
			}
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			sr.mu.Unlock()
			return
		}
		peer := &simPeer{ws: ws, role: role}
		existing := append([]*simPeer(nil), rm.peers...)
		rm.peers = append(rm.peers, peer)
		if len(rm.peers) == 2 {
			rm.hadPaired = true
		}
		lastOff := rm.lastOffset
		ko := rm.keepOpen
		sr.mu.Unlock()

		for _, other := range existing {
			_ = other.send(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"peer_joined","role":%q,"last_offset":%d,"keep_open":%t}`, role, lastOff, ko)))
		}
		if len(existing) == 0 && role == "receiver" {
			_ = peer.send(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"room_waiting","last_offset":%d,"keep_open":%t}`, lastOff, ko)))
		}

		defer func() {
			_ = ws.Close()
			sr.mu.Lock()
			next := rm.peers[:0]
			for _, p := range rm.peers {
				if p != peer {
					next = append(next, p)
				}
			}
			rm.peers = next
			rem := append([]*simPeer(nil), rm.peers...)
			sr.mu.Unlock()
			for _, other := range rem {
				_ = other.send(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"peer_disconnected","role":%q}`, role)))
			}
		}()

		for {
			mt, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage && len(data) < 4096 {
				var ctrl struct {
					Type   string `json:"type"`
					Offset int64  `json:"offset"`
				}
				if json.Unmarshal(data, &ctrl) == nil {
					sr.mu.Lock()
					if ctrl.Type == "progress" && ctrl.Offset > rm.lastOffset {
						rm.lastOffset = ctrl.Offset
					} else if ctrl.Type == "close_room" && role == "sender" {
						rm.closed = true
						rm.keepOpen = false
					}
					sr.mu.Unlock()
				}
			}
			// Deterministic fault injection on binary data frames!
			if mt == websocket.BinaryMessage && len(data) > 0 && data[0] == 0x01 {
				sr.mu.Lock()
				sr.binFrames++
				shouldDrop := sr.dropIdx < len(sr.dropPlan) && sr.binFrames == sr.dropPlan[sr.dropIdx]
				if shouldDrop {
					sr.dropIdx++
				}
				peersSnap := append([]*simPeer(nil), rm.peers...)
				sr.mu.Unlock()
				if shouldDrop {
					sr.dropsApplied.Add(1)
					if sr.bothDrop {
						// Sever BOTH peers simultaneously (simulates simultaneous blackout / IP switch!)
						for _, p := range peersSnap {
							_ = p.ws.Close()
						}
					} else {
						// Sever just this peer
						_ = ws.Close()
					}
					return
				}
			}
			sr.mu.Lock()
			targets := append([]*simPeer(nil), rm.peers...)
			sr.mu.Unlock()
			for _, other := range targets {
				if other != peer {
					_ = other.send(mt, data)
				}
			}
		}
	}))
	return sr
}

func (sr *simFaultyRelay) Close() {
	sr.srv.Close()
}

func writeSeededRandomFile(t *testing.T, dir, name string, seed int64, size int) (string, string) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	data := make([]byte, size)
	rng.Read(data)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return p, hex.EncodeToString(sum[:])
}

// TestP2PSimFaultyConnectivityAndIPChanges runs deterministic multi-seed fault-injection
// scenarios: single disconnects, repeated mid-transfer drops, and simultaneous both-peers
// blackouts (where receiver may reconnect before sender on a different connection/IP).
func TestP2PSimFaultyConnectivityAndIPChanges(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	scenarios := []struct {
		name     string
		seed     int64
		dropPlan []int
		bothDrop bool
	}{
		{"single_mid_drop", 101, []int{4}, false},
		{"triple_flaky_drops", 202, []int{2, 6, 11}, false},
		{"simultaneous_blackout_ip_switch", 303, []int{3, 8, 13}, true},
		{"chaos_5x_blackouts", 404, []int{1, 3, 5, 9, 14}, true},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			tmp := t.TempDir()
			srcPath, wantSHA := writeSeededRandomFile(t, tmp, "payload.bin", sc.seed, 1024*1024) // 1 MiB (16 x 64KiB chunks)
			dstPath := filepath.Join(tmp, "out", "payload.bin")

			relay := newSimFaultyRelay(sc.seed, sc.dropPlan, sc.bothDrop)
			defer relay.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			code := fmt.Sprintf("700-sim-%d", sc.seed)
			sendErrCh := make(chan error, 1)
			go func() {
				sendErrCh <- runSend(ctx, p2pSendOpts{
					FilePath:   srcPath,
					Code:       code,
					Relay:      relay.srv.URL,
					NoLAN:      true, // force traffic through the fault-injecting relay
					ShowQR:     false,
					ChunkSize:  64 * 1024,
					RetryBase:  40 * time.Millisecond,
					MaxRetries: 25,
				})
			}()

			rxErr := runReceive(ctx, p2pReceiveOpts{
				Code:       code,
				Relay:      relay.srv.URL,
				OutPath:    dstPath,
				Resume:     true,
				NoLAN:      true,
				AutoYes:    true,
				RetryBase:  40 * time.Millisecond,
				MaxRetries: 25,
			})
			if rxErr != nil {
				t.Fatalf("receive failed under fault injection: %v", rxErr)
			}
			if sErr := <-sendErrCh; sErr != nil {
				t.Fatalf("send failed under fault injection: %v", sErr)
			}
			if gotDrops := int(relay.dropsApplied.Load()); gotDrops != len(sc.dropPlan) {
				t.Fatalf("expected %d injected drops, got %d", len(sc.dropPlan), gotDrops)
			}
			gotSHA, err := fileSHA256(dstPath)
			if err != nil {
				t.Fatal(err)
			}
			if gotSHA != wantSHA {
				t.Fatalf("SHA-256 mismatch after fault recovery: got %s want %s", gotSHA, wantSHA)
			}
		})
	}
}

// TestP2PSimPrefixDiffDetectionAndReset verifies that when an interrupted .pockpart file
// has a divergent prefix (file edited/corrupted on either side), the peers cryptographically
// detect the diff via resume_prefix_sha256, cleanly reset to offset 0, and deliver exact bytes.
func TestP2PSimPrefixDiffDetectionAndReset(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	tmp := t.TempDir()
	srcPath, wantSHA := writeSeededRandomFile(t, tmp, "movie.mkv", 777, 512*1024)
	dstPath := filepath.Join(tmp, "rx", "movie.mkv")
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Plant a stale/corrupted 128 KiB .pockpart with DIFFERENT bytes than srcPath!
	corrupt := bytes.Repeat([]byte{0xDE, 0xAD, 0xBE, 0xEF}, 32*1024)
	if err := os.WriteFile(dstPath+".pockpart", corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	relay := newSimFaultyRelay(777, nil, false)
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	code := "777-diff-reset"
	sendErrCh := make(chan error, 1)
	go func() {
		sendErrCh <- runSend(ctx, p2pSendOpts{
			FilePath:   srcPath,
			Code:       code,
			Relay:      relay.srv.URL,
			NoLAN:      true,
			ChunkSize:  64 * 1024,
			RetryBase:  30 * time.Millisecond,
			MaxRetries: 10,
		})
	}()

	if err := runReceive(ctx, p2pReceiveOpts{
		Code:       code,
		Relay:      relay.srv.URL,
		OutPath:    dstPath,
		Resume:     true,
		NoLAN:      true,
		AutoYes:    true,
		RetryBase:  30 * time.Millisecond,
		MaxRetries: 10,
	}); err != nil {
		t.Fatalf("receive failed on divergent prefix: %v", err)
	}
	if err := <-sendErrCh; err != nil {
		t.Fatalf("send failed on divergent prefix: %v", err)
	}
	gotSHA, err := fileSHA256(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	if gotSHA != wantSHA {
		t.Fatalf("SHA-256 mismatch after prefix diff reset: got %s want %s", gotSHA, wantSHA)
	}
}

// TestP2PSimKeepOpenMultiReceiver verifies --keep-open keeps the room alive after
// completion so multiple sequential receivers can pull the file from the same code.
func TestP2PSimKeepOpenMultiReceiver(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	tmp := t.TempDir()
	srcPath, wantSHA := writeSeededRandomFile(t, tmp, "release.tar", 888, 256*1024)
	relay := newSimFaultyRelay(888, nil, false)
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	code := "888-keep-open"
	deliveredCh := make(chan int, 4)
	go func() {
		_ = runSend(ctx, p2pSendOpts{
			FilePath:    srcPath,
			Code:        code,
			Relay:       relay.srv.URL,
			NoLAN:       true,
			KeepOpen:    true,
			ChunkSize:   64 * 1024,
			RetryBase:   30 * time.Millisecond,
			OnDelivered: func(c int) { deliveredCh <- c },
		})
	}()

	for i := 1; i <= 2; i++ {
		dst := filepath.Join(tmp, fmt.Sprintf("rx-%d", i), "release.tar")
		if err := runReceive(ctx, p2pReceiveOpts{
			Code:      code,
			Relay:     relay.srv.URL,
			OutPath:   dst,
			Resume:    true,
			NoLAN:     true,
			AutoYes:   true,
			RetryBase: 30 * time.Millisecond,
		}); err != nil {
			t.Fatalf("receiver #%d failed: %v", i, err)
		}
		gotSHA, _ := fileSHA256(dst)
		if gotSHA != wantSHA {
			t.Fatalf("receiver #%d SHA mismatch", i)
		}
		select {
		case n := <-deliveredCh:
			if n != i {
				t.Fatalf("expected delivery count %d, got %d", i, n)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for sender delivery #%d", i)
		}
	}
	cancel()
}

// TestP2PSimPreTransferDestinationPrompt verifies the pre-transfer destination prompt:
// both choosing a custom save path AND declining the transfer before any bytes are written.
func TestP2PSimPreTransferDestinationPrompt(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = false // exercise prompt path
	defer func() { globalQuiet = prevQuiet }()

	tmp := t.TempDir()
	srcPath, wantSHA := writeSeededRandomFile(t, tmp, "deck.pdf", 999, 64*1024)
	relay := newSimFaultyRelay(999, nil, false)
	defer relay.Close()

	// 1. Custom path chosen at prompt
	t.Run("custom_destination", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		code := "999-prompt-ok"
		customDest := filepath.Join(tmp, "picked", "renamed-deck.pdf")
		sendErrCh := make(chan error, 1)
		go func() {
			sendErrCh <- runSend(ctx, p2pSendOpts{
				FilePath:  srcPath,
				Code:      code,
				Relay:     relay.srv.URL,
				NoLAN:     true,
				ShowQR:    false,
				RetryBase: 30 * time.Millisecond,
			})
		}()
		var sawName string
		var sawSize int64
		err := runReceive(ctx, p2pReceiveOpts{
			Code:      code,
			Relay:     relay.srv.URL,
			Resume:    true,
			NoLAN:     true,
			RetryBase: 30 * time.Millisecond,
			PromptDest: func(hello p2pHelloMsg, defaultDest string, resumeOff int64) (string, bool, error) {
				sawName = hello.FileName
				sawSize = hello.FileSize
				return customDest, true, nil
			},
		})
		if err != nil {
			t.Fatalf("receive failed: %v", err)
		}
		if err := <-sendErrCh; err != nil {
			t.Fatalf("send failed: %v", err)
		}
		if sawName != "deck.pdf" || sawSize != 64*1024 {
			t.Fatalf("prompt received unexpected hello: name=%q size=%d", sawName, sawSize)
		}
		gotSHA, err := fileSHA256(customDest)
		if err != nil || gotSHA != wantSHA {
			t.Fatalf("file not saved to prompted destination: err=%v sha=%s", err, gotSHA)
		}
	})

	// 2. Receiver declines at prompt -> zero bytes written & sender notified cleanly
	t.Run("decline_before_start", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		code := "999-prompt-no"
		sendErrCh := make(chan error, 1)
		go func() {
			sendErrCh <- runSend(ctx, p2pSendOpts{
				FilePath:  srcPath,
				Code:      code,
				Relay:     relay.srv.URL,
				NoLAN:     true,
				ShowQR:    false,
				RetryBase: 30 * time.Millisecond,
			})
		}()
		err := runReceive(ctx, p2pReceiveOpts{
			Code:      code,
			Relay:     relay.srv.URL,
			Resume:    true,
			NoLAN:     true,
			RetryBase: 30 * time.Millisecond,
			PromptDest: func(hello p2pHelloMsg, defaultDest string, resumeOff int64) (string, bool, error) {
				return "", false, nil
			},
		})
		if !errors.Is(err, errTransferDeclined) {
			t.Fatalf("expected errTransferDeclined on receive, got %v", err)
		}
		if sErr := <-sendErrCh; !errors.Is(sErr, errTransferDeclined) {
			t.Fatalf("expected errTransferDeclined on send, got %v", sErr)
		}
	})
}
