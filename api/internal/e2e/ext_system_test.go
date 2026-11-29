package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/updater"
)

// Only an admin makes the server check for a release; anyone else reads the
// state the last check left, and a forced check is refused them.
func TestSystemUpdateCheckIsAdminOnly(t *testing.T) {
	e := setup(t, "")
	carl, guest := e.as(member), e.as(contractor)
	e.srv.Updater = updater.NewManager(updater.RuntimeConfig{Repo: "pock-sh/no-such-repo"}, nil, nil, nil)
	for _, c := range []*client{carl, guest} {
		c.expect(403, "GET", "/api/v1/system/update?force=1", nil)
		c.expect(403, "POST", "/api/v1/system/update", map[string]any{})
		c.expect(403, "PUT", "/api/v1/system/update/config", map[string]any{"auto_update": true})
		st := c.ok("GET", "/api/v1/system/update", nil)
		// No check ran for them: the manager has never checked.
		if st["checked_at"] != "" || st["phase"] != "idle" || st["current_version"] == "" {
			t.Fatalf("a member's read checked for updates: %v", st)
		}
	}
	e.srv.Updater = nil
	if st := carl.ok("GET", "/api/v1/system/update", nil); st["phase"] != "idle" || st["checked_at"] != nil && st["checked_at"] != "" {
		t.Fatalf("a member's read without a manager checked for updates: %v", st)
	}
}

// Snapshot backups are a SQLite file copy: on PostgreSQL the settings say
// they are not supported, and running or scheduling one is refused with
// that reason instead of failing on a missing file.
func TestBackupsOnPostgresSayUnsupported(t *testing.T) {
	e := setup(t, "")
	e.srv.Cfg.DataDir = t.TempDir()
	ad, carl := e.as(admin), e.as(member)
	carl.expect(403, "GET", "/api/v1/admin/backups", nil)
	carl.expect(403, "POST", "/api/v1/admin/backups/run", map[string]any{})
	carl.expect(403, "POST", "/api/v1/admin/backups/config", map[string]any{"enabled": true})

	got := ad.ok("GET", "/api/v1/admin/backups", nil)
	why, _ := got["unsupported_reason"].(string)
	if got["supported"] != false || !strings.Contains(why, "PostgreSQL") {
		t.Fatalf("postgres backup settings: %v", got)
	}
	if r := ad.expect(501, "POST", "/api/v1/admin/backups/run", map[string]any{}); !strings.Contains(r["message"].(string), "PostgreSQL") {
		t.Fatalf("postgres backup run: %v", r)
	}
	ad.expect(501, "POST", "/api/v1/admin/backups/config", map[string]any{"enabled": true})
	if r := ad.ok("POST", "/api/v1/admin/backups/config", map[string]any{"enabled": false, "retention": 5}); r["config"].(map[string]any)["enabled"] != false {
		t.Fatalf("saving a disabled schedule: %v", r)
	}
}

// Search through a share link finds only what the link's holder can open:
// items inside the shared folder, not in a restricted folder within it, not
// outside it; behind the password, not after the link expires, and under
// the public routes' rate limit.
func TestPublicLinkSearchStaysInTheLink(t *testing.T) {
	e := setup(t, "")
	carl := e.as(member)
	root := carl.root()
	shared := carl.mkdir(root, "Handover")
	carl.upload(shared, "plan-open.txt", "text/plain", []byte("open"))
	sub := carl.mkdir(shared, "Drawings")
	carl.upload(sub, "plan-drawing.txt", "text/plain", []byte("drawing"))
	hidden := carl.mkdir(shared, "Internal")
	carl.upload(hidden, "plan-internal.txt", "text/plain", []byte("internal"))
	carl.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
	outside := carl.mkdir(root, "Elsewhere")
	carl.upload(outside, "plan-outside.txt", "text/plain", []byte("outside"))

	l := carl.expect(201, "POST", "/api/v1/nodes/"+shared+"/links", map[string]any{"mode": "view", "password": "hunter22", "slug": "handover-search"})
	base := "/api/public/links/handover-search"
	anon := e.anon()
	anon.expect(401, "GET", base+"/search?q=plan", nil)
	anon.expect(204, "POST", base+"/unlock", map[string]any{"password": "hunter22"})
	got := names(anon.ok("GET", base+"/search?q=plan", nil))
	if len(got) != 2 || !contains(got, "plan-open.txt") || !contains(got, "plan-drawing.txt") {
		t.Fatalf("link search found %v, want the two plans inside the link", got)
	}
	if got := names(anon.ok("GET", base+"/search?q=internal", nil)); len(got) != 0 {
		t.Fatalf("link search reaches a restricted folder: %v", got)
	}

	// An upload link lists nothing, so it searches nothing.
	up := carl.mkdir(root, "Drop")
	carl.upload(up, "plan-drop.txt", "text/plain", []byte("drop"))
	carl.expect(201, "POST", "/api/v1/nodes/"+up+"/links", map[string]any{"mode": "upload", "slug": "drop-search"})
	anon.expect(403, "GET", "/api/public/links/drop-search/search?q=plan", nil)

	// Expired, the link searches nothing.
	if _, err := e.pool.Exec(e.ctx, `UPDATE share_links SET expires_at = $1 WHERE id = $2`, time.Now().Add(-time.Hour), l["id"]); err != nil {
		t.Fatal(err)
	}
	anon.expect(410, "GET", base+"/search?q=plan", nil)

	// Rate limited like the link's other public routes.
	e.srv.Cfg.PublicRatePerMin = 3
	e.ts.Config.Handler = e.srv.Router()
	fresh := e.anon()
	for i := 0; i < 3; i++ {
		fresh.expect(410, "GET", base+"/search?q=plan", nil)
	}
	fresh.expect(429, "GET", base+"/search?q=plan", nil)
}
