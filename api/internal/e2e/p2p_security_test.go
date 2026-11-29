package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/pock-sh/pock-drive/api/internal/mcpserver"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
	"github.com/pock-sh/pock-drive/api/migrations"
)

// setupSQLite is setup on a SQLite database and disk blobs: federation and
// P2P sessions keep their tables only on SQLite. It needs no local services.
func setupSQLite(t *testing.T) *env {
	t.Helper()
	t.Setenv("DRIVE_DATA_DIR", t.TempDir()) // the server's federation key
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tmp := t.TempDir()
	pool, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(tmp, "drive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, pool: pool, logs: &logTap{out: io.Discard}}
	log := slog.New(slog.NewTextHandler(e.logs, nil))
	e.ts = httptest.NewUnstartedServer(nil)
	e.ts.StartTLS()
	t.Cleanup(e.ts.Close)
	secret := []byte(randHex(32))
	store, err := blob.NewDisk(blob.DiskOptions{Dir: filepath.Join(tmp, "blobs"), PublicURL: e.ts.URL, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	svc := &core.Service{DB: pool, Blob: store, Embed: embed.New("", "", ""), Log: log, Secret: secret,
		URLTTL: 5 * time.Minute, PublicURL: e.ts.URL}
	if _, err := svc.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	dev, err := auth.LoadDev(pool, "testdata/access-fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.Seed(ctx, svc); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Env: "local", PublicURL: e.ts.URL, AuthMode: "dev", StaffDomains: []string{"pock.example"},
		SessionLifetime: time.Hour, SignedURLTTL: 5 * time.Minute, PublicRatePerMin: 1000}
	srv := &httpapi.Server{S: svc, Cfg: cfg, Log: log, Metrics: metrics.New(), Hub: httpapi.NewHub(svc, log),
		Dev: dev, Decider: dev, Granter: dev}
	srv.MCP = mcpserver.Handler(svc, srv.VerifyToken)
	e.ts.Config.Handler = srv.Router()
	e.srv, e.svc = srv, svc
	roots := x509.NewCertPool()
	roots.AddCert(e.ts.Certificate())
	e.tlsCfg = &tls.Config{RootCAs: roots}
	return e
}

func decodeJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return out
}

// An overview for someone who is not an admin carries no invite codes, no
// peer administration and nobody else's P2P sessions.
func TestFederationOverviewAdminPartsAreAdminOnly(t *testing.T) {
	e := setupSQLite(t)
	admin, carl, guest := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("contractor@example.com")
	inv := admin.expect(201, "POST", "/api/v1/auth/invites", map[string]any{"role": "admin", "ttl_hours": 24})
	code, _ := inv["code"].(string)
	if code == "" {
		t.Fatalf("no invite code: %v", inv)
	}
	now := time.Now().Unix()
	for _, p := range []struct{ id, trust string }{{"peer-trusted-0001", "trusted"}, {"peer-revoked-0002", "revoked"}} {
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO peer_servers (server_id, sign_pubkey, display_name, endpoint_url, trust_level, quota_bytes, used_bytes, created_at) VALUES ($1,'pk',$1,'https://peer.example',$2,777,555,$3)`, p.id, p.trust, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO peer_folder_grants (id, peer_server_id, mount, rel_path, role, created_at) VALUES ('g1','peer-trusted-0001','media','secret-folder','contributor',$1)`, now); err != nil {
		t.Fatal(err)
	}
	// A session of the admin's, which nobody else should see.
	sess := admin.expect(201, "POST", "/api/v1/p2p/sessions", map[string]any{"file_name": "a.bin", "file_size": 1, "offer_sdp": "v=0"})

	for _, c := range []*client{carl, guest} {
		st, b, _ := c.do("GET", "/api/v1/federation", nil)
		if st != 200 {
			t.Fatalf("overview: %d %s", st, b)
		}
		if bytes.Contains(b, []byte(code)) || bytes.Contains(b, []byte("secret-folder")) || bytes.Contains(b, []byte(sess["code"].(string))) {
			t.Fatalf("%s sees an invite code, a grant or another person's session: %s", c.user["email"], b)
		}
		ov := decodeJSON(t, b)
		if len(list(ov["invites"])) != 0 || len(list(ov["grants"])) != 0 || len(list(ov["backups"])) != 0 || len(list(ov["p2p_sessions"])) != 0 {
			t.Fatalf("%s overview has admin parts: %s", c.user["email"], b)
		}
		peers := list(ov["peers"])
		if len(peers) != 1 || peers[0]["server_id"] != "peer-trusted-0001" || peers[0]["quota_bytes"].(float64) != 0 || peers[0]["used_bytes"].(float64) != 0 {
			t.Fatalf("%s peers: %v", c.user["email"], peers)
		}
	}

	ov := admin.ok("GET", "/api/v1/federation", nil)
	if len(list(ov["invites"])) != 1 || len(list(ov["grants"])) != 1 || len(list(ov["peers"])) != 2 || len(list(ov["p2p_sessions"])) != 1 {
		t.Fatalf("admin overview: %v", ov)
	}
}

// A P2P session is read and steered only by its sender and the one receiver
// who claimed it; its code is long and dies with the session.
func TestP2PSessionBoundToSenderAndClaimant(t *testing.T) {
	e := setupSQLite(t)
	carl, ben := e.as("carl@pock.example"), e.as("ben@pock.example")
	sess := carl.expect(201, "POST", "/api/v1/p2p/sessions", map[string]any{"file_name": "cut.mov", "file_size": 10, "offer_sdp": "v=0 offer"})
	id, code := sess["id"].(string), sess["code"].(string)
	if len(code) < 10 {
		t.Fatalf("code %q is short enough to guess", code)
	}

	// Someone else signed in can't read it, or signal it, by id or by code.
	for _, k := range []string{id, code} {
		if st, b, _ := ben.do("GET", "/api/v1/p2p/sessions/"+k, nil); st != 404 {
			t.Fatalf("ben reads carl's session by %s: %d %s", k, st, b)
		}
		if st, b, _ := ben.do("POST", "/api/v1/p2p/sessions/"+k+"/signal", map[string]any{"status": "completed"}); st < 400 {
			t.Fatalf("ben signals carl's session: %d %s", st, b)
		}
	}

	// Whoever holds the code may join, once.
	anon, other := e.anon(), e.anon()
	joined := anon.expect(200, "GET", "/api/v1/p2p/join/"+code, nil)
	if joined["offer_sdp"] != "v=0 offer" {
		t.Fatalf("join: %v", joined)
	}
	claim := anon.expect(200, "POST", "/api/v1/p2p/join/"+code+"/signal", map[string]any{"answer_sdp": "v=0 answer", "kem_ciphertext": "kem", "status": "connected"})
	token, _ := claim["claim_token"].(string)
	if token == "" {
		t.Fatalf("no claim token: %v", claim)
	}
	if st, b, _ := other.do("POST", "/api/v1/p2p/join/"+code+"/signal", map[string]any{"answer_sdp": "v=0 hijack", "kem_ciphertext": "evil"}); st != 409 {
		t.Fatalf("second answer: %d %s", st, b)
	}
	if st, b, _ := other.do("POST", "/api/v1/p2p/join/"+code+"/signal", map[string]any{"ice_candidate": "candidate:evil", "status": "failed"}); st != 409 {
		t.Fatalf("signal without the claim token: %d %s", st, b)
	}
	if st, b, _ := anon.do("POST", "/api/v1/p2p/join/"+code+"/signal", map[string]any{"ice_candidate": "candidate:1", "claim_token": token, "status": "bogus"}); st != 422 {
		t.Fatalf("unknown status: %d %s", st, b)
	}
	anon.expect(200, "POST", "/api/v1/p2p/join/"+code+"/signal", map[string]any{"ice_candidate": "candidate:1", "claim_token": token})

	got := carl.expect(200, "GET", "/api/v1/p2p/sessions/"+id, nil)
	if got["answer_sdp"] != "v=0 answer" || got["kem_ciphertext"] != "kem" || got["status"] != "connected" {
		t.Fatalf("sender sees: %v", got)
	}
	if ice := got["ice_candidates"].([]any); len(ice) != 1 || ice[0] != "candidate:1" {
		t.Fatalf("ice: %v", ice)
	}
	carl.expect(200, "POST", "/api/v1/p2p/sessions/"+id+"/signal", map[string]any{"status": "completed"})

	// An expired session is gone.
	if _, err := e.pool.Exec(e.ctx, `UPDATE p2p_sessions SET expires_at = 1 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := e.anon().do("GET", "/api/v1/p2p/join/"+code, nil); st != 404 {
		t.Fatalf("expired session joined: %d", st)
	}
	if st, _, _ := carl.do("GET", "/api/v1/p2p/sessions/"+id, nil); st != 404 {
		t.Fatalf("expired session read: %d", st)
	}

	// notify-peer sends only one's own session's code.
	sess2 := carl.expect(201, "POST", "/api/v1/p2p/sessions", map[string]any{"file_name": "b", "file_size": 1, "offer_sdp": "v=0"})
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO peer_servers (server_id, sign_pubkey, display_name, endpoint_url, trust_level, created_at) VALUES ('peer-x','pk','X','https://127.0.0.1:1','trusted',1)`); err != nil {
		t.Fatal(err)
	}
	if st, b, _ := ben.do("POST", "/api/v1/p2p/notify-peer", map[string]any{"peer_server_id": "peer-x", "code": sess2["code"], "file_name": "b"}); st != 404 {
		t.Fatalf("ben notifies a peer with carl's code: %d %s", st, b)
	}
}

type testPeer struct {
	id   string
	priv ed25519.PrivateKey
}

func newTestPeer(t *testing.T, e *env) testPeer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := testPeer{id: core.ServerIDFromPubKey(pub), priv: priv}
	e.as("harrison@pock.example").ok("GET", "/api/v1/federation", nil) // creates the federation tables
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO peer_servers (server_id, sign_pubkey, display_name, endpoint_url, trust_level, created_at) VALUES ($1,$2,'Partner','https://partner.example','trusted',1)`,
		p.id, base64.RawURLEncoding.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	return p
}

// signed is the four signature headers for a server-to-server request.
func (p testPeer) signed(method, path string, body []byte) map[string]string {
	sum := sha256.Sum256(body)
	ts := time.Now().Unix()
	nonce := randHex(12)
	msg := fmt.Sprintf("pock-s2s-v1\n%s\n%s\n%s\n%d\n%s", method, path, hex.EncodeToString(sum[:]), ts, nonce)
	sig := ed25519.Sign(p.priv, []byte(msg))
	return map[string]string{"Content-Type": "application/json", "X-Pock-Peer-ID": p.id, "X-Pock-Peer-TS": strconv.FormatInt(ts, 10),
		"X-Pock-Peer-Nonce": nonce, "X-Pock-Peer-Sig": base64.RawURLEncoding.EncodeToString(sig)}
}

// A captured server-to-server notice can't be replayed; one peer's notices
// are rate limited; an inbox item is seen (and marked read) only by the
// person it is addressed to.
func TestPeerNotifyReplayRateAndInboxScope(t *testing.T) {
	e := setupSQLite(t)
	peer := newTestPeer(t, e)
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET username = 'carl' WHERE email = 'carl@pock.example'`); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/federation/p2p-notify"
	body := []byte(`{"from_handle":"ada","target_handle":"carl","code":"ABCDEFGHJK","file_name":"cut.mov","file_size":5}`)
	h := peer.signed("POST", path, body)
	if st, b, _ := e.anon().raw("POST", path, body, h); st != 201 {
		t.Fatalf("notice: %d %s", st, b)
	}
	if st, b, _ := e.anon().raw("POST", path, body, h); st != 403 || !strings.Contains(string(b), "replayed") {
		t.Fatalf("replayed notice: %d %s", st, b)
	}

	carl, ben := e.as("carl@pock.example"), e.as("ben@pock.example")
	items := list(carl.ok("GET", "/api/v1/federation/inbox", nil)["items"])
	if len(items) != 1 {
		t.Fatalf("carl's inbox: %v", items)
	}
	if got := list(ben.ok("GET", "/api/v1/federation/inbox", nil)["items"]); len(got) != 0 {
		t.Fatalf("ben sees carl's notice: %v", got)
	}
	itemID := items[0]["id"].(string)
	if st, b, _ := ben.do("POST", "/api/v1/federation/inbox/"+itemID+"/read", map[string]any{}); st != 404 {
		t.Fatalf("ben marks carl's notice read: %d %s", st, b)
	}
	carl.expect(200, "POST", "/api/v1/federation/inbox/"+itemID+"/read", map[string]any{})

	limited := false
	for i := 0; i < 40 && !limited; i++ {
		b := []byte(fmt.Sprintf(`{"from_handle":"ada","target_handle":"carl","code":"CODE%06d","file_name":"f","file_size":1}`, i))
		st, rb, _ := e.anon().raw("POST", path, b, peer.signed("POST", path, b))
		switch st {
		case 201:
		case 429:
			limited = true
		default:
			t.Fatalf("notice %d: %d %s", i, st, rb)
		}
	}
	if !limited {
		t.Fatal("a peer's notices are not rate limited")
	}
}

func heartbeat(c *client, dev string) (int, map[string]any) {
	st, b, _ := c.do("POST", "/api/v1/p2p/nearby/heartbeat", map[string]any{"device_id": dev, "name": "dev"})
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return st, out
}

// A nearby device id belongs to whoever registered it; only an offer's two
// ends see or dismiss it; a relay blob is its uploader's, readable only by
// those they offered it to, and capped per person.
func TestNearbyAndRelayBoundToTheirOwners(t *testing.T) {
	e := setupSQLite(t)
	carl, ben, admin := e.as("carl@pock.example"), e.as("ben@pock.example"), e.as("harrison@pock.example")
	carlDev, benDev := "web-carl-"+randHex(6), "web-ben-"+randHex(6)
	if st, _ := heartbeat(carl, carlDev); st != 200 {
		t.Fatal(st)
	}
	if st, out := heartbeat(ben, carlDev); st != 409 {
		t.Fatalf("ben takes over carl's device id: %d %v", st, out)
	}
	if st, _ := heartbeat(ben, benDev); st != 200 {
		t.Fatal(st)
	}
	if st, b, _ := ben.do("POST", "/api/v1/p2p/nearby/offer", map[string]any{"to_device_id": carlDev, "from_device_id": carlDev, "code": "X"}); st != 403 {
		t.Fatalf("ben offers as carl's device: %d %s", st, b)
	}

	offer := carl.ok("POST", "/api/v1/p2p/nearby/offer", map[string]any{"to_device_id": benDev, "from_device_id": carlDev, "code": "ABC", "file_name": "f"})
	oid := offer["offer_id"].(string)
	admin.ok("POST", "/api/v1/p2p/nearby/dismiss", map[string]any{"offer_id": oid}) // not admin's to dismiss
	if _, out := heartbeat(ben, benDev); len(list(out["offers"])) != 1 {
		t.Fatalf("a third person dismissed ben's offer: %v", out)
	}
	ben.ok("POST", "/api/v1/p2p/nearby/dismiss", map[string]any{"offer_id": oid, "device_id": benDev})
	if _, out := heartbeat(ben, benDev); len(list(out["offers"])) != 0 {
		t.Fatalf("ben's dismiss: %v", out)
	}

	rid := "rly-" + randHex(8)
	if st, b, _ := carl.raw("PUT", "/api/v1/p2p/relay/"+rid, []byte("sealed-bytes"), nil); st != 200 {
		t.Fatalf("upload: %d %s", st, b)
	}
	if st, b, _ := ben.raw("PUT", "/api/v1/p2p/relay/"+rid, []byte("evil"), nil); st != 409 {
		t.Fatalf("ben overwrites carl's relay: %d %s", st, b)
	}
	if st, b, _ := ben.do("GET", "/api/v1/p2p/relay/"+rid, nil); st != 403 {
		t.Fatalf("ben takes a relay nobody offered him: %d %s", st, b)
	}
	carl.ok("POST", "/api/v1/p2p/nearby/offer", map[string]any{"mode": "relay", "to_device_id": benDev, "from_device_id": carlDev, "code": rid, "session_id": rid, "file_name": "f"})
	if st, b, _ := ben.do("GET", "/api/v1/p2p/relay/"+rid, nil); st != 200 || string(b) != "sealed-bytes" {
		t.Fatalf("ben's offered relay: %d %s", st, b)
	}

	// A person holds at most a handful of relay blobs at once.
	refused := false
	for i := 0; i < 12 && !refused; i++ {
		st, b, _ := admin.raw("PUT", "/api/v1/p2p/relay/rly-"+randHex(8), []byte("x"), nil)
		switch st {
		case 200:
		case 413:
			refused = true
		default:
			t.Fatalf("relay %d: %d %s", i, st, b)
		}
	}
	if !refused {
		t.Fatal("relay blobs per person are not capped")
	}
}

func relayDial(e *env, room, role string, h http.Header) (*websocket.Conn, int, error) {
	u := "wss://" + strings.TrimPrefix(e.ts.URL, "https://") + "/api/public/p2p/ws/" + room + "?role=" + role
	d := websocket.Dialer{TLSClientConfig: e.tlsCfg, HandshakeTimeout: 5 * time.Second}
	ws, resp, err := d.Dial(u, h)
	st := 0
	if resp != nil {
		st = resp.StatusCode
	}
	return ws, st, err
}

// The anonymous relay is opened by a sender and joined by one receiver,
// refuses foreign browser origins, caps message size and connections per
// client address.
func TestPublicRelayIsBounded(t *testing.T) {
	e := setupSQLite(t)
	ip := fmt.Sprintf("198.18.%d.%d", time.Now().UnixNano()%250, time.Now().UnixNano()/7%250)
	hdr := func() http.Header { return http.Header{"X-Forwarded-For": []string{ip}} }

	if ws, st, err := relayDial(e, "room"+randHex(8), "receiver", hdr()); err == nil {
		ws.Close()
		t.Fatal("a receiver opened a room no sender made")
	} else if st != 404 {
		t.Fatalf("receiver into an empty room: %d %v", st, err)
	}
	evil := hdr()
	evil.Set("Origin", "https://evil.example")
	if ws, st, err := relayDial(e, "room"+randHex(8), "sender", evil); err == nil {
		ws.Close()
		t.Fatal("a foreign origin was let in")
	} else if st != 403 {
		t.Fatalf("foreign origin: %d %v", st, err)
	}

	room := "room" + randHex(8)
	snd, st, err := relayDial(e, room, "sender", hdr())
	if err != nil {
		t.Fatal(st, err)
	}
	defer snd.Close()
	if ws, st, err := relayDial(e, room, "sender", hdr()); err == nil {
		ws.Close()
		t.Fatal("a second sender joined")
	} else if st != 409 {
		t.Fatalf("second sender: %d %v", st, err)
	}
	rcv, st, err := relayDial(e, room, "receiver", hdr())
	if err != nil {
		t.Fatal(st, err)
	}
	defer rcv.Close()
	_ = snd.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, m, err := snd.ReadMessage(); err != nil || !strings.Contains(string(m), "peer_joined") {
		t.Fatalf("peer_joined: %s %v", m, err)
	}
	if err := rcv.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello_req"}`)); err != nil {
		t.Fatal(err)
	}
	if _, m, err := snd.ReadMessage(); err != nil || string(m) != `{"type":"hello_req"}` {
		t.Fatalf("relayed: %s %v", m, err)
	}
	big := make([]byte, 3<<20/2)
	_ = rcv.WriteMessage(websocket.BinaryMessage, big)
	_ = snd.SetReadDeadline(time.Now().Add(2 * time.Second))
	if mt, m, err := snd.ReadMessage(); err == nil && mt == websocket.BinaryMessage && len(m) == len(big) {
		t.Fatal("a 1.5 MiB frame was relayed")
	}

	// One address holds at most a few relay connections.
	var open []*websocket.Conn
	defer func() {
		for _, c := range open {
			c.Close()
		}
	}()
	capped := false
	for i := 0; i < 12 && !capped; i++ {
		ws, st, err := relayDial(e, "room"+randHex(8), "sender", hdr())
		if err != nil {
			if st != 429 {
				t.Fatalf("connection %d: %d %v", i, st, err)
			}
			capped = true
			break
		}
		open = append(open, ws)
	}
	if !capped {
		t.Fatal("relay connections per address are not capped")
	}
}
