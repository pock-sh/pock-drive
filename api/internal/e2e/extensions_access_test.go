package e2e

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// Extension results come from host-mount files (faces, recognised music,
// enrichment runs over a folder). Each person sees only what came from
// mounts they can read. Extensions run on SQLite only, so this drive is a
// SQLite one with two host mounts: Shared (staff can read it) and Private
// (admins only).

// setupSQLiteHostMounts is setup on SQLite and disk storage, with the
// fixture people and the Shared and Private host mounts. It returns the
// data directory too.
func setupSQLiteHostMounts(t *testing.T) (*env, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	tmp := t.TempDir()
	pool, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(tmp, "pock-drive.db"))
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
	svc := &core.Service{DB: pool, Blob: store, Embed: embed.New("", "", ""), Log: log, PublicURL: e.ts.URL, Secret: secret, URLTTL: 5 * time.Minute}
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
	var specs []core.HostMountSpec
	for _, m := range []struct {
		name      string
		adminOnly bool
	}{{"Shared", false}, {"Private", true}} {
		dir := filepath.Join(tmp, "mounts", m.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		specs = append(specs, core.HostMountSpec{Name: m.name, Path: dir, AdminOnly: m.adminOnly})
	}
	if err := svc.ConfigureHostMounts(ctx, specs); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Env: "local", PublicURL: e.ts.URL, AuthMode: "dev", StaffDomains: []string{"pock.example"},
		SessionLifetime: time.Hour, SignedURLTTL: 5 * time.Minute, PublicRatePerMin: 1000, DataDir: tmp}
	srv := &httpapi.Server{S: svc, Cfg: cfg, Log: log, Metrics: metrics.New(), Hub: httpapi.NewHub(svc, log),
		Dev: dev, Decider: dev, Granter: dev}
	srv.MCP = mcpserver.Handler(svc, srv.VerifyToken)
	e.ts.Config.Handler = srv.Router()
	e.srv, e.svc = srv, svc
	roots, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(e.ts.Certificate())
	e.tlsCfg = &tls.Config{RootCAs: roots}
	return e, tmp
}

func TestExtensionResultsFollowMountAccess(t *testing.T) {
	e, tmp := setupSQLiteHostMounts(t)
	ad, carl, guest := e.as(admin), e.as(member), e.as(contractor)
	ad.ok("GET", "/api/v1/extensions", nil) // makes the extension tables

	// Face crops: one per face, each a file of its own.
	crops := filepath.Join(tmp, "crops")
	_ = os.MkdirAll(crops, 0o755)
	crop := func(name string) string {
		p := filepath.Join(crops, name+".jpg")
		if err := os.WriteFile(p, []byte("crop:"+name), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	now := time.Now().Unix()
	// Alice is only in Shared, Bob only in Private; Carol in both, her
	// representative face from Private.
	exec(`INSERT INTO entity_clusters (id, mount, name, face_count, node_count, representative_crop, updated_at) VALUES
		(1, 'Shared', 'Alice', 1, 1, $1, $4), (2, 'Private', 'Bob', 1, 1, $2, $4), (3, 'Private', 'Carol', 2, 2, $3, $4)`,
		crop("alice"), crop("bob"), crop("carol-private"), now)
	exec(`INSERT INTO node_entities (mount, rel_path, cluster_id, crop_path) VALUES
		('Shared', 'party.jpg', 1, $1), ('Private', 'board/minutes.jpg', 2, $2),
		('Private', 'board/minutes.jpg', 3, $3), ('Shared', 'party.jpg', 3, $4)`,
		filepath.Join(crops, "alice.jpg"), filepath.Join(crops, "bob.jpg"), filepath.Join(crops, "carol-private.jpg"), crop("carol-shared"))
	exec(`INSERT INTO node_enrichments (mount, rel_path, extension_id, music_json, updated_at) VALUES
		('Shared', 'mix.mp3', 'pock.audio', '{"title":"Open Song","artist":"Band"}', $1),
		('Private', 'board/demo.mp3', 'pock.audio', '{"title":"Secret Song","artist":"Band"}', $1)`, now)
	exec(`INSERT INTO enrichment_runs (id, scope_label, scope_mount, scope_rel, status, started_at) VALUES
		('run-shared', 'Shared', 'Shared', '', 'done', $1),
		('run-private', 'plans-2027', 'Private', 'board/plans-2027', 'done', $1 + 1),
		('run-all', 'Entire Drive', '', '', 'done', $1 + 2)`, now)

	entities := func(c *client, q string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, it := range list(c.ok("GET", "/api/v1/entities"+q, nil)["items"]) {
			out[it["name"].(string)] = it
		}
		return out
	}
	tracks := func(c *client) []string {
		var out []string
		for _, it := range list(c.ok("GET", "/api/v1/music/tracks", nil)["items"]) {
			out = append(out, it["title"].(string))
		}
		return out
	}
	runIDs := func(v any) []string {
		var out []string
		for _, it := range list(v) {
			out = append(out, it["id"].(string))
		}
		return out
	}
	cropBody := func(c *client, id string) (int, string) {
		code, b, _ := c.do("GET", "/api/v1/entities/"+id+"/crop", nil)
		return code, string(b)
	}

	// Carl reads Shared only.
	got := entities(carl, "")
	if got["Alice"] == nil || got["Carol"] == nil || got["Bob"] != nil || len(got) != 2 {
		t.Fatalf("carl's people: %v", got)
	}
	if got["Carol"]["face_count"] != 1.0 || got["Carol"]["node_count"] != 1.0 {
		t.Fatalf("carl counts Carol's faces he can't see: %v", got["Carol"])
	}
	if len(entities(carl, "?q=bob")) != 0 {
		t.Fatal("carl finds Bob by name")
	}
	if code, _ := cropBody(carl, "2"); code != 404 {
		t.Fatalf("carl gets Bob's face: %d", code)
	}
	if code, body := cropBody(carl, "3"); code != 200 || body != "crop:carol-shared" {
		t.Fatalf("carl gets Carol's face %d %q, want the one from Shared", code, body)
	}
	if tr := tracks(carl); len(tr) != 1 || tr[0] != "Open Song" {
		t.Fatalf("carl's tracks: %v", tr)
	}
	if ids := runIDs(carl.ok("GET", "/api/v1/extensions/runs", nil)["runs"]); len(ids) != 1 || ids[0] != "run-shared" {
		t.Fatalf("carl's runs: %v", ids)
	}
	ov := carl.ok("GET", "/api/v1/extensions", nil)
	if ids := runIDs(ov["runs"]); len(ids) != 1 || ids[0] != "run-shared" {
		t.Fatalf("carl's overview runs: %v", ids)
	}
	if ov["entities_count"] != 2.0 || ov["music_tracks_count"] != 1.0 {
		t.Fatalf("carl's overview counts: %v %v", ov["entities_count"], ov["music_tracks_count"])
	}
	if ids := runIDs(carl.ok("GET", "/api/v1/extensions/queue", nil)["active_runs"]); len(ids) != 1 || ids[0] != "run-shared" {
		t.Fatalf("carl's queue runs: %v", ids)
	}

	// The contractor reads neither mount.
	if got := entities(guest, ""); len(got) != 0 {
		t.Fatalf("guest's people: %v", got)
	}
	if code, _ := cropBody(guest, "1"); code != 404 {
		t.Fatalf("guest gets Alice's face: %d", code)
	}
	if tr := tracks(guest); len(tr) != 0 {
		t.Fatalf("guest's tracks: %v", tr)
	}
	if ids := runIDs(guest.ok("GET", "/api/v1/extensions/runs", nil)["runs"]); len(ids) != 0 {
		t.Fatalf("guest's runs: %v", ids)
	}

	// The admin sees everything, with the stored counts.
	got = entities(ad, "")
	if len(got) != 3 || got["Carol"]["face_count"] != 2.0 {
		t.Fatalf("admin's people: %v", got)
	}
	if code, body := cropBody(ad, "3"); code != 200 || body != "crop:carol-private" {
		t.Fatalf("admin gets Carol's face %d %q, want her representative one", code, body)
	}
	if tr := tracks(ad); len(tr) != 2 {
		t.Fatalf("admin's tracks: %v", tr)
	}
	if ids := runIDs(ad.ok("GET", "/api/v1/extensions/runs", nil)["runs"]); len(ids) != 3 {
		t.Fatalf("admin's runs: %v", ids)
	}
}

// Snapshot backups work on SQLite: admins only, and the settings say so.
func TestSQLiteSnapshotBackup(t *testing.T) {
	e, tmp := setupSQLiteHostMounts(t)
	ad, carl := e.as(admin), e.as(member)
	carl.expect(403, "GET", "/api/v1/admin/backups", nil)
	carl.expect(403, "POST", "/api/v1/admin/backups/run", map[string]any{})
	carl.expect(403, "POST", "/api/v1/admin/backups/config", map[string]any{"enabled": true, "external_dir": tmp})
	if got := ad.ok("GET", "/api/v1/admin/backups", nil); got["supported"] != true || got["unsupported_reason"] != nil {
		t.Fatalf("sqlite backup settings: %v", got)
	}
	run := ad.ok("POST", "/api/v1/admin/backups/run", map[string]any{})
	snap, _ := run["snapshot"].(map[string]any)
	if snap == nil {
		t.Fatalf("no snapshot: %v", run)
	}
	if st, err := os.Stat(snap["path"].(string)); err != nil || st.Size() == 0 {
		t.Fatalf("snapshot file: %v %v", st, err)
	}
	ad.ok("POST", "/api/v1/admin/backups/config", map[string]any{"enabled": true})
}
