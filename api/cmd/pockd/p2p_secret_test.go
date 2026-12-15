package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestParseEnvEntriesAndShellExports(t *testing.T) {
	raw := `# Production secrets
OPENAI_API_KEY="sk-proj-abc123"
DB_PASS='pa$s'\''word'
export STRIPE_KEY=rk_live_999
INVALID-KEY=skip
`
	entries := parseEnvEntries(raw)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].Key != "OPENAI_API_KEY" || entries[0].Value != "sk-proj-abc123" {
		t.Fatalf("unexpected entry[0]: %+v", entries[0])
	}
	exports, cnt := formatShellExports(raw)
	if cnt != 3 || !strings.Contains(exports, "export OPENAI_API_KEY='sk-proj-abc123'") {
		t.Fatalf("unexpected exports (%d): %s", cnt, exports)
	}
}

// TestP2PSecretOneShotBurnAnd0600 verifies X-Wing PQ-E2EE one-shot secret delivery,
// strict 0600 file permissions, and automatic room burn on delivery.
func TestP2PSecretOneShotBurnAnd0600(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	relay := newSimFaultyRelay(771, nil, false)
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tmp := t.TempDir()
	secretText := "OPENAI_API_KEY=sk-test-secret-001\nDATABASE_URL=postgres://u:p@host/db\n"
	outFile := filepath.Join(tmp, "received.env")
	code := "771-secret-burn"

	sendErrCh := make(chan error, 1)
	go func() {
		sendErrCh <- runSecretSend(ctx, p2pSecretSendOpts{
			InlineText: secretText,
			Name:       ".env.prod",
			Code:       code,
			Relay:      relay.srv.URL,
			ShowQR:     false,
			TTL:        30 * time.Second,
			RetryBase:  25 * time.Millisecond,
		})
	}()

	var got p2pSecretPayload
	err := runSecretRecv(ctx, p2pSecretRecvOpts{
		Code:      code,
		Relay:     relay.srv.URL,
		OutPath:   outFile,
		RetryBase: 25 * time.Millisecond,
		OnPayload: func(p p2pSecretPayload) { got = p },
	})
	if err != nil {
		t.Fatalf("runSecretRecv failed: %v", err)
	}
	if sErr := <-sendErrCh; sErr != nil {
		t.Fatalf("runSecretSend failed: %v", sErr)
	}
	if got.Text != secretText || got.Name != ".env.prod" || !got.Burn {
		t.Fatalf("unexpected payload: %+v", got)
	}
	st, err := os.Stat(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", st.Mode().Perm())
	}
	diskBytes, _ := os.ReadFile(outFile)
	if string(diskBytes) != secretText {
		t.Fatalf("disk content mismatch: %q", string(diskBytes))
	}
}

// TestP2PSecretLiveFileWatch verifies --live file watching over X-Wing PQ-E2EE:
// edits to the sender's .env file propagate in real time as rev #1 -> #2 -> #3
// and update the receiver's 0600 file atomically.
func TestP2PSecretLiveFileWatch(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	relay := newSimFaultyRelay(772, nil, false)
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	tmp := t.TempDir()
	srcEnv := filepath.Join(tmp, "sender.env")
	dstEnv := filepath.Join(tmp, "receiver.env")
	if err := os.WriteFile(srcEnv, []byte("TOKEN=v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := "772-live-env"

	go func() {
		_ = runSecretSend(ctx, p2pSecretSendOpts{
			FilePath:  srcEnv,
			Name:      "sender.env",
			Code:      code,
			Relay:     relay.srv.URL,
			Live:      true,
			ShowQR:    false,
			TTL:       30 * time.Second,
			RetryBase: 25 * time.Millisecond,
		})
	}()

	var mu sync.Mutex
	var seen []p2pSecretPayload
	revCh := make(chan uint64, 8)
	go func() {
		_ = runSecretRecv(ctx, p2pSecretRecvOpts{
			Code:      code,
			Relay:     relay.srv.URL,
			OutPath:   dstEnv,
			RetryBase: 25 * time.Millisecond,
			OnPayload: func(p p2pSecretPayload) {
				mu.Lock()
				seen = append(seen, p)
				mu.Unlock()
				revCh <- p.Rev
			},
		})
	}()

	waitRev := func(want uint64) {
		t.Helper()
		select {
		case r := <-revCh:
			if r != want {
				t.Fatalf("expected rev %d, got %d", want, r)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for rev %d", want)
		}
	}

	waitRev(1)
	if err := os.WriteFile(srcEnv, []byte("TOKEN=v2\nNEW_KEY=abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitRev(2)
	if err := os.WriteFile(srcEnv, []byte("TOKEN=v3\nNEW_KEY=xyz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitRev(3)

	raw, err := os.ReadFile(dstEnv)
	if err != nil || string(raw) != "TOKEN=v3\nNEW_KEY=xyz\n" {
		t.Fatalf("receiver file mismatch after live sync: err=%v body=%q", err, string(raw))
	}
	cancel()
}

// TestP2PSecretBrowserBidirectionalLive verifies P-256 AES-256-GCM browser compatibility
// for both receiving live secrets AND pushing an encrypted edit back from the browser!
func TestP2PSecretBrowserBidirectionalLive(t *testing.T) {
	prevQuiet := globalQuiet
	globalQuiet = true
	defer func() { globalQuiet = prevQuiet }()

	relay := newSimFaultyRelay(773, nil, false)
	defer relay.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	code := "773-browser-live"
	peerUpdateCh := make(chan p2pSecretPayload, 2)
	go func() {
		_ = runSecretSend(ctx, p2pSecretSendOpts{
			InlineText:   "API_KEY=initial-from-cli\n",
			Name:         ".env",
			Code:         code,
			Relay:        relay.srv.URL,
			Live:         true,
			ShowQR:       false,
			TTL:          30 * time.Second,
			RetryBase:    25 * time.Millisecond,
			OnPeerUpdate: func(p p2pSecretPayload) { peerUpdateCh <- p },
		})
	}()

	roomID := deriveDropRoomID(code)
	authKey := deriveDropAuthKey(code)
	wsURL := relayWSURL(relay.srv.URL, roomID, "receiver")
	var ws *websocket.Conn
	for i := 0; i < 40; i++ {
		c, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
		if err == nil {
			ws = c
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if ws == nil {
		t.Fatal("failed to dial simulated browser")
	}
	defer ws.Close()
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`))

	var hello p2pHelloMsg
	for {
		mt, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if mt == websocket.TextMessage && strings.Contains(string(raw), `"hello"`) {
			if err := json.Unmarshal(raw, &hello); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if !hello.Secret || !hello.LiveSecret {
		t.Fatalf("expected Secret=true LiveSecret=true, got %+v", hello)
	}

	sk, _ := ecdh.P256().GenerateKey(crand.Reader)
	peerBytes, _ := base64.StdEncoding.DecodeString(hello.P256Pub)
	peerPub, _ := ecdh.P256().NewPublicKey(peerBytes)
	ss, _ := sk.ECDH(peerPub)
	key, _ := deriveP256SessionKey(ss, code)
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)

	pubB64 := base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes())
	acc, _ := json.Marshal(p2pAcceptMsg{
		Type:    "accept",
		Cipher:  "p256-aesgcm",
		P256Pub: pubB64,
		AuthMAC: computeAuthMAC(authKey, "receiver", pubB64),
	})
	_ = ws.WriteMessage(websocket.TextMessage, acc)

	// 1. Browser receives rev #1 from CLI (skip any extra control text frames)
	var frame []byte
	for {
		mt, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read secret frame failed: %v", err)
		}
		if mt == websocket.BinaryMessage {
			frame = raw
			break
		}
	}
	p1, err := openSecretFrame(aead, frame)
	if err != nil || p1.Text != "API_KEY=initial-from-cli\n" || p1.Rev != 1 {
		t.Fatalf("unexpected rev #1: %+v err=%v", p1, err)
	}

	// 2. Browser pushes encrypted rev #2 back to CLI!
	replyFrame, err := makeSecretFrame(aead, p2pSecretPayload{
		Rev:    2,
		Name:   ".env",
		Text:   "API_KEY=rotated-from-browser\n",
		Sender: "browser",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, replyFrame); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-peerUpdateCh:
		if got.Text != "API_KEY=rotated-from-browser\n" || got.Rev != 2 {
			t.Fatalf("unexpected peer update on CLI: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for browser->CLI live secret update")
	}
	cancel()
}
