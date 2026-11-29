package e2e

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
	"github.com/pock-sh/pock-drive/api/migrations"
)

// The passkey, vault and admin user routes on a SQLite drive: the same
// ceremonies and checks as on PostgreSQL (TestPasskeyCeremoniesAreVerified
// and its neighbours), through the same migrations.
func TestSQLitePasskeysVaultsAndAdminUsers(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	pool, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(tmp, "drive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	secret := []byte("0123456789abcdef0123456789abcdef")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts := httptest.NewUnstartedServer(nil)
	ts.Start()
	defer ts.Close()
	store, err := blob.NewDisk(blob.DiskOptions{Dir: filepath.Join(tmp, "blobs"), PublicURL: ts.URL, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	svc := &core.Service{DB: pool, Blob: store, Embed: embed.New("", "", ""), Log: log, PublicURL: ts.URL, Secret: secret, URLTTL: 5 * time.Minute}
	if _, err := svc.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{"harrison", "admin"}, {"alex", "member"}, {"fresh", "member"}} {
		hash, _ := auth.HashPassword(p[0] + "-password")
		if _, err := svc.UpsertLocalUser(ctx, p[0], p[0]+"@pock.local", p[0], p[1], hash); err != nil {
			t.Fatal(err)
		}
	}
	loc := auth.NewLocal(pool)
	srv := &httpapi.Server{S: svc, Log: log, Metrics: metrics.New(), Decider: loc, Granter: loc, Hub: httpapi.NewHub(svc, log),
		Cfg: config.Config{Env: "local", PublicURL: ts.URL, AuthMode: "local", SessionLifetime: 24 * time.Hour,
			SignedURLTTL: 5 * time.Minute, PublicRatePerMin: 1000}}
	ts.Config.Handler = srv.Router()
	e := &env{t: t, ctx: ctx, ts: ts}
	signIn := func(name string) *client {
		c := e.anon()
		c.user = c.ok("POST", "/auth/login", map[string]any{"identifier": name, "password": name + "-password"})["user"].(map[string]any)
		return c
	}
	h, alex := signIn("harrison"), signIn("alex")

	// Passkeys: register, sign in, and the same refusals.
	key := newSoftKey(t)
	if code, b := registerPasskey(alex, key, "https://evil.example", nil); code != 403 {
		t.Fatalf("register from another origin: %d %s", code, b)
	}
	if code, b := registerPasskey(alex, key, ts.URL, nil); code != 201 {
		t.Fatalf("register: %d %s", code, b)
	}
	code, out := loginPasskey(e.anon(), key, ts.URL, 1, nil)
	if code != 200 {
		t.Fatalf("passkey sign-in: %d %v", code, out["body"])
	}
	alex.withToken(out["token"].(string)).ok("GET", "/api/v1/me", nil)
	if code, out := loginPasskey(e.anon(), key, ts.URL, 1, nil); code != 401 {
		t.Fatalf("counter replay: %d %v", code, out["body"])
	}
	if code, out := loginPasskey(e.anon(), key, ts.URL, 2, func(a *assertion) { a.rpID = "evil.example" }); code != 403 {
		t.Fatalf("another rp id: %d %v", code, out["body"])
	}

	// Vaults: the folder's access decides.
	root := alex.root()
	dir := alex.mkdir(root, "Vault")
	alex.ok("PATCH", "/api/v1/nodes/"+dir, map[string]any{"restricted": true})
	alex.expect(201, "POST", "/api/v1/nodes/"+dir+"/vault", map[string]any{"salt_b64": "c2FsdA", "verify_token_b64": "dG9rZW4"})
	if got := alex.ok("GET", "/api/v1/nodes/"+dir+"/vault", nil); got["enabled"] != true {
		t.Fatalf("vault: %v", got)
	}
	if got := list(alex.ok("GET", "/api/v1/vaults", nil)["items"]); len(got) != 1 {
		t.Fatalf("vaults: %v", got)
	}

	// Admin: disable blocks the session and the passkey; unknown ids are 404.
	h.expect(404, "POST", "/api/v1/admin/users/"+uuid.NewString()+"/disabled", map[string]any{"disabled": true})
	h.ok("POST", "/api/v1/admin/users/"+alex.user["id"].(string)+"/disabled", map[string]any{"disabled": true})
	alex.expect(401, "GET", "/api/v1/me", nil)
	if code, out := loginPasskey(e.anon(), key, ts.URL, 3, nil); code != 403 {
		t.Fatalf("disabled account's passkey: %d %v", code, out["body"])
	}
	e.anon().expect(403, "POST", "/auth/login", map[string]any{"identifier": "alex", "password": "alex-password"})
	h.ok("POST", "/api/v1/admin/users/"+alex.user["id"].(string)+"/disabled", map[string]any{"disabled": false})
	if code, out := loginPasskey(e.anon(), key, ts.URL, 4, nil); code != 200 {
		t.Fatalf("enabled again: %d %v", code, out["body"])
	}
	var freshID string
	if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'fresh'`).Scan(&freshID); err != nil {
		t.Fatal(err)
	}
	h.expect(204, "DELETE", "/api/v1/admin/users/"+freshID, nil)
	h.expect(404, "DELETE", "/api/v1/admin/users/"+freshID, nil)
}
