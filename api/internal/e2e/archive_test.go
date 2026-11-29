package e2e

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// objectKey is the storage key of a file's current version.
func (e *env) objectKey(fileID string) string {
	e.t.Helper()
	var key string
	if err := e.pool.QueryRow(e.ctx, `SELECT v.object_key FROM versions v JOIN nodes n ON n.current_version_id = v.id WHERE n.id = $1`, fileID).Scan(&key); err != nil {
		e.t.Fatal(err)
	}
	return key
}

func TestArchiveState(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "Archive project")
	big := []byte(strings.Repeat("x", 200<<10))
	file := func(name string) string {
		e.t.Helper()
		return ch.upload(proj, name, "application/octet-stream", big)["id"].(string)
	}
	node := func(id string) map[string]any { return ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any) }
	archiveOf := func(n map[string]any) map[string]any {
		a, _ := n["archive"].(map[string]any)
		return a
	}

	t.Run("standard_has_no_field", func(t *testing.T) {
		id := file("standard.bin")
		n := node(id)
		if n["kind"] != "file" {
			t.Fatalf("not a file node: %v", n)
		}
		if _, has := n["archive"]; has {
			t.Fatalf("archive on a Standard file: %v", n["archive"])
		}
	})

	t.Run("states", func(t *testing.T) {
		id := file("states.bin")
		key := e.objectKey(id)
		setAt := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at) VALUES ($1, 'deep', 'policy', $2)`, key, setAt)
		a := archiveOf(node(id))
		if a["tier"] != "deep" || a["state"] != "archiving" {
			t.Fatalf("unconfirmed: %v", a)
		}
		if got, _ := time.Parse(time.RFC3339Nano, a["since"].(string)); !got.Equal(setAt) {
			t.Fatalf("since %v, want %v", a["since"], setAt)
		}
		e.exec(`UPDATE object_tiers SET confirmed_class = 'DEEP_ARCHIVE', confirmed_at = now() WHERE object_key = $1`, key)
		if a := archiveOf(node(id)); a["state"] != "archived" {
			t.Fatalf("confirmed: %v", a)
		}
		e.exec(`UPDATE object_tiers SET restore_status = 'requested' WHERE object_key = $1`, key)
		if a := archiveOf(node(id)); a["state"] != "restoring" {
			t.Fatalf("requested: %v", a)
		}
		exp := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Microsecond)
		e.exec(`UPDATE object_tiers SET restore_status = 'ready', restore_expires_at = $2 WHERE object_key = $1`, key, exp)
		a = archiveOf(node(id))
		if got, _ := time.Parse(time.RFC3339Nano, a["restore_expires_at"].(string)); a["state"] != "restored" || !got.Equal(exp) {
			t.Fatalf("ready: %v", a)
		}
		// Archive tier is archiving until GLACIER_IR is seen, not DEEP_ARCHIVE.
		id2 := file("tier-archive.bin")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at) VALUES ($1, 'archive', 'manual', 'DEEP_ARCHIVE', now())`, e.objectKey(id2))
		if a := archiveOf(node(id2)); a["tier"] != "archive" || a["state"] != "archiving" {
			t.Fatalf("archive tier with wrong class: %v", a)
		}
		e.exec(`UPDATE object_tiers SET confirmed_class = 'GLACIER_IR' WHERE object_key = $1`, e.objectKey(id2))
		if a := archiveOf(node(id2)); a["state"] != "archived" {
			t.Fatalf("archive tier: %v", a)
		}
	})

	t.Run("listings", func(t *testing.T) {
		folder := ch.mkdir(proj, "listing")
		id := ch.upload(folder, "zanzibarlisting.bin", "application/octet-stream", big)["id"].(string)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(id))
		items := list(ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"])
		if len(items) != 1 || archiveOf(items[0]) == nil {
			t.Fatalf("children: %v", items)
		}
		hits := list(ch.ok("GET", "/api/v1/search?quick=1&q=zanzibarlisting", nil)["items"])
		if len(hits) == 0 || archiveOf(hits[0]["node"].(map[string]any)) == nil {
			t.Fatalf("search: %v", hits)
		}
	})

	t.Run("versions", func(t *testing.T) {
		folder := ch.mkdir(proj, "versions")
		first := ch.upload(folder, "v.bin", "application/octet-stream", big)
		id := first["id"].(string)
		oldKey := e.objectKey(id)
		ch.uploadOver(folder, "v.bin", "application/octet-stream", append([]byte("2"), big...))
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'deep', 'policy')`, oldKey)
		vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if len(vs) != 2 {
			t.Fatalf("versions: %v", vs)
		}
		if archiveOf(vs[0]) != nil || archiveOf(vs[1]) == nil || archiveOf(vs[1])["tier"] != "deep" {
			t.Fatalf("archive on versions: %v", vs)
		}
		if n := node(id); archiveOf(n) != nil {
			t.Fatalf("node carries the old version's tier: %v", n["archive"])
		}
	})

	t.Run("off", func(t *testing.T) {
		folder := ch.mkdir(proj, "off")
		id := ch.upload(folder, "off.bin", "application/octet-stream", big)["id"].(string)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'deep', 'policy')`, e.objectKey(id))
		if cfg := e.anon().ok("GET", "/api/v1/config", nil); cfg["archive"] != true {
			t.Fatalf("config when on: %v", cfg)
		}
		e.archiveOff(t)
		if _, has := node(id)["archive"]; has {
			t.Fatal("node has archive when off")
		}
		items := list(ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"])
		if len(items) != 1 {
			t.Fatalf("children: %v", items)
		}
		if _, has := items[0]["archive"]; has {
			t.Fatal("child has archive when off")
		}
		vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if len(vs) != 1 {
			t.Fatalf("versions: %v", vs)
		}
		if _, has := vs[0]["archive"]; has {
			t.Fatal("version has archive when off")
		}
		if cfg := e.anon().ok("GET", "/api/v1/config", nil); cfg["auth_mode"] == nil {
			t.Fatalf("config: %v", cfg)
		} else if _, has := cfg["archive"]; has {
			t.Fatal("archive key in config when off")
		}
	})

	t.Run("public_link", func(t *testing.T) {
		folder := ch.mkdir(proj, "public")
		id := ch.upload(folder, "pub.bin", "application/octet-stream", big)["id"].(string)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(id))
		l := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "view"})
		u := l["url"].(string)
		base := "/api/public/links/" + u[strings.LastIndex(u, "/s/")+3:]
		code, b, _ := e.anon().do("GET", base, nil)
		if code != 200 || strings.Contains(string(b), `"archive"`) {
			t.Fatalf("public link: %d %s", code, b)
		}
		code, b, _ = e.anon().do("GET", base+"/children", nil)
		if code != 200 || !strings.Contains(string(b), "pub.bin") || strings.Contains(string(b), `"archive"`) {
			t.Fatalf("public link children: %s", b)
		}
	})
}

func TestArchivePolicy(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	// A new install archives nothing until a person picks a number.
	var installed string
	if err := e.pool.QueryRow(e.ctx, `SELECT string_agg(key || '=' || (value #>> '{}'), ',' ORDER BY key) FROM settings
		WHERE key IN ('archive_after_days', 'deep_archive_after_days')`).Scan(&installed); err != nil ||
		installed != "archive_after_days=0,deep_archive_after_days=0" {
		t.Fatalf("installed defaults: %q %v", installed, err)
	}
	// The rest of this test is about a site that chose 30 days (the rollout).
	e.siteArchiveDays(30, 0)
	proj := ch.mkdir(ch.root(), "Policy project")
	pol := func(c *client, id string) map[string]any {
		return c.ok("GET", "/api/v1/nodes/"+id+"/archive-policy", nil)
	}
	put := func(c *client, id string, a, d any) map[string]any {
		return c.ok("PUT", "/api/v1/nodes/"+id+"/archive-policy", map[string]any{"archive_after_days": a, "deep_archive_after_days": d})
	}
	num := func(m map[string]any, k string) float64 {
		t.Helper()
		v, ok := m[k].(float64)
		if !ok {
			t.Fatalf("%s is %v in %v", k, m[k], m)
		}
		return v
	}
	from := func(m map[string]any, k string) any {
		if m[k] == nil {
			return nil
		}
		return m[k].(map[string]any)["id"]
	}

	t.Run("defaults", func(t *testing.T) {
		f := ch.mkdir(proj, "defaults")
		p := pol(ch, f)
		if p["archive_after_days"] != nil || p["deep_archive_after_days"] != nil {
			t.Fatalf("own values: %v", p)
		}
		if num(p, "effective_archive_after_days") != 30 || num(p, "effective_deep_archive_after_days") != 0 {
			t.Fatalf("effective: %v", p)
		}
		if p["archive_from"] != nil || p["deep_archive_from"] != nil {
			t.Fatalf("from: %v", p)
		}
		if p["node"].(map[string]any)["id"] != f {
			t.Fatalf("node: %v", p["node"])
		}
	})

	t.Run("inherit", func(t *testing.T) {
		parent := ch.mkdir(proj, "inherit")
		child := ch.mkdir(parent, "child")
		grand := ch.mkdir(child, "grand")
		put(h, parent, 7, nil)
		p := pol(ch, child)
		if num(p, "effective_archive_after_days") != 7 || from(p, "archive_from") != parent || p["archive_after_days"] != nil {
			t.Fatalf("child: %v", p)
		}
		p = put(h, child, 0, nil)
		if num(p, "effective_archive_after_days") != 0 || from(p, "archive_from") != child || num(p, "archive_after_days") != 0 {
			t.Fatalf("child never: %v", p)
		}
		p = pol(ch, grand)
		if num(p, "effective_archive_after_days") != 0 || from(p, "archive_from") != child {
			t.Fatalf("grandchild: %v", p)
		}
		p = put(h, child, nil, nil)
		if num(p, "effective_archive_after_days") != 7 || from(p, "archive_from") != parent {
			t.Fatalf("child inherits again: %v", p)
		}
	})

	t.Run("ninety_days", func(t *testing.T) {
		f := ch.mkdir(proj, "ninety")
		put(h, f, 30, nil)
		msg := h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+f+"/archive-policy", map[string]any{"archive_after_days": 30, "deep_archive_after_days": 100})
		if !strings.Contains(msg, "120 days or more") || !strings.Contains(msg, "Deep archive must come at least 90 days after Archive") {
			t.Fatalf("message: %q", msg)
		}
		put(h, f, 30, 120)
		g := ch.mkdir(proj, "ninety-deep-only")
		p := put(h, g, 0, 1)
		if num(p, "effective_deep_archive_after_days") != 1 {
			t.Fatalf("deep alone: %v", p)
		}
		// An inherited value counts: deep 100 under an inherited archive 30 fails.
		sub := ch.mkdir(f, "sub")
		h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+sub+"/archive-policy", map[string]any{"deep_archive_after_days": 100})
	})

	t.Run("range", func(t *testing.T) {
		f := ch.mkdir(proj, "range")
		h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+f+"/archive-policy", map[string]any{"archive_after_days": -1})
		h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+f+"/archive-policy", map[string]any{"archive_after_days": 36501})
		h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+f+"/archive-policy", map[string]any{"deep_archive_after_days": 36501})
		put(h, f, 36500, nil)
	})

	t.Run("rights", func(t *testing.T) {
		mk := func(name, role string) string {
			f := h.mkdir(h.root(), "rights "+name)
			h.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"restricted": true})
			h.ok("POST", "/api/v1/nodes/"+f+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": role})
			return f
		}
		ed, mg, vw := mk("editor", "editor"), mk("manager", "manager"), mk("viewer", "viewer")
		br.errOf(403, "forbidden", "PUT", "/api/v1/nodes/"+ed+"/archive-policy", map[string]any{"archive_after_days": 5})
		p := put(br, mg, 5, nil)
		if num(p, "effective_archive_after_days") != 5 {
			t.Fatalf("manager: %v", p)
		}
		put(h, ed, 6, nil)
		if p := pol(br, vw); num(p, "effective_archive_after_days") != 30 {
			t.Fatalf("viewer get: %v", p)
		}
		br.errOf(403, "forbidden", "PUT", "/api/v1/nodes/"+vw+"/archive-policy", map[string]any{"archive_after_days": 5})
		// Not readable at all: 404.
		hidden := h.mkdir(h.root(), "rights hidden")
		h.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
		br.errOf(404, "not_found", "GET", "/api/v1/nodes/"+hidden+"/archive-policy", nil)
	})

	t.Run("not_a_folder", func(t *testing.T) {
		f := ch.upload(proj, "plain.txt", "text/plain", []byte("x"))["id"].(string)
		h.errOf(422, "invalid", "PUT", "/api/v1/nodes/"+f+"/archive-policy", map[string]any{"archive_after_days": 5})
		h.errOf(422, "invalid", "GET", "/api/v1/nodes/"+f+"/archive-policy", nil)
	})

	t.Run("survives_other_policies", func(t *testing.T) {
		f := ch.mkdir(proj, "survives")
		put(h, f, 7, 100)
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/retention", map[string]any{"days": 5})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/retention", map[string]any{"days": nil})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/quota", map[string]any{"bytes": 1000})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/quota", map[string]any{"bytes": nil})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/indexing", map[string]any{"mode": "light"})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/indexing", map[string]any{"mode": nil})
		p := pol(h, f)
		if num(p, "archive_after_days") != 7 || num(p, "deep_archive_after_days") != 100 {
			t.Fatalf("lost: %v", p)
		}
		// Clearing the archive setting with nothing else set drops the row (no empty rows).
		put(h, f, nil, nil)
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM folder_policies WHERE node_id = $1`, f).Scan(&n); err != nil || n != 0 {
			t.Fatalf("row after clearing via archive endpoint: %d %v", n, err)
		}
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/quota", map[string]any{"bytes": 1000})
		h.ok("PUT", "/api/v1/admin/folders/"+f+"/quota", map[string]any{"bytes": nil})
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM folder_policies WHERE node_id = $1`, f).Scan(&n); err != nil || n != 0 {
			t.Fatalf("empty row kept: %d %v", n, err)
		}
	})

	t.Run("admin_views", func(t *testing.T) {
		f := ch.mkdir(proj, "admin views")
		put(h, f, 9, nil)
		p := h.ok("GET", "/api/v1/admin/folders/"+f+"/policy", nil)
		a, _ := p["archive"].(map[string]any)
		if a == nil || num(a, "effective_archive_after_days") != 9 {
			t.Fatalf("policy archive: %v", p)
		}
		found := false
		for _, it := range list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]) {
			if it["node"].(map[string]any)["id"] == f {
				found = true
				if a, _ := it["archive"].(map[string]any); a == nil || num(a, "archive_after_days") != 9 {
					t.Fatalf("listed archive: %v", it)
				}
			}
		}
		if !found {
			t.Fatal("a folder holding only an archive setting is not listed")
		}
	})

	t.Run("event", func(t *testing.T) {
		f := ch.mkdir(proj, "event")
		put(h, f, 7, nil)
		put(h, f, 8, 200)
		var mine []map[string]any
		for _, ev := range adminEvents(h, "folder.archive_policy_set") {
			if ev["node_id"] == f {
				mine = append(mine, ev)
			}
		}
		if len(mine) != 2 {
			t.Fatalf("events: %v", mine)
		}
		// Newest first.
		d := mine[0]["data"].(map[string]any)
		prev, _ := d["previous"].(map[string]any)
		if d["name"] != "event" || d["archive_after_days"] != float64(8) || d["deep_archive_after_days"] != float64(200) ||
			prev == nil || prev["archive_after_days"] != float64(7) || prev["deep_archive_after_days"] != nil {
			t.Fatalf("data: %v", d)
		}
	})

	t.Run("unreadable_ancestor", func(t *testing.T) {
		parent := h.mkdir(h.root(), "unreadable parent")
		h.ok("PATCH", "/api/v1/nodes/"+parent, map[string]any{"restricted": true})
		child := h.mkdir(parent, "child")
		put(h, parent, 7, nil)
		h.ok("POST", "/api/v1/nodes/"+child+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
		p := pol(br, child)
		if num(p, "effective_archive_after_days") != 7 {
			t.Fatalf("effective: %v", p)
		}
		af, ok := p["archive_from"].(map[string]any)
		if !ok || af["id"] != nil || af["name"] != "" {
			t.Fatalf("archive_from should be empty: %v", p["archive_from"])
		}
		if p["deep_archive_from"] != nil {
			t.Fatalf("deep_archive_from: %v", p["deep_archive_from"])
		}
		code, raw, _ := br.do("GET", "/api/v1/nodes/"+child+"/archive-policy", nil)
		if code != 200 || strings.Contains(string(raw), "unreadable parent") {
			t.Fatalf("restricted parent's name in the response: %d %s", code, raw)
		}
		code, raw, _ = br.do("PUT", "/api/v1/nodes/"+child+"/archive-policy", map[string]any{})
		if strings.Contains(string(raw), "unreadable parent") {
			t.Fatalf("name in PUT response: %d %s", code, raw)
		}
	})

	t.Run("site_defaults", func(t *testing.T) {
		st := h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": 14}})
		a, _ := st["archive"].(map[string]any)
		if a == nil || num(a, "archive_after_days") != 14 || num(a, "deep_archive_after_days") != 0 {
			t.Fatalf("patch result: %v", st)
		}
		if a, _ := h.ok("GET", "/api/v1/admin/settings", nil)["archive"].(map[string]any); a == nil || num(a, "archive_after_days") != 14 {
			t.Fatalf("get: %v", a)
		}
		f := ch.mkdir(proj, "site defaults")
		if p := pol(ch, f); num(p, "effective_archive_after_days") != 14 || p["archive_from"] != nil {
			t.Fatalf("fresh folder: %v", p)
		}
		ch.expect(403, "PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": 3}})
		h.errOf(422, "invalid", "PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"deep_archive_after_days": 50}})
		h.errOf(422, "invalid", "PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": 36501}})
		h.errOf(422, "invalid", "PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": -1}})
		h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"deep_archive_after_days": 104}})
		// Other settings leave the archive values alone and the governance JSON never holds them.
		h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"trash_purge_days": 9})
		var raw string
		if err := e.pool.QueryRow(e.ctx, `SELECT value::text FROM settings WHERE key = 'governance'`).Scan(&raw); err != nil || strings.Contains(raw, "archive") {
			t.Fatalf("governance json: %s %v", raw, err)
		}
		var days string
		if err := e.pool.QueryRow(e.ctx, `SELECT value::text FROM settings WHERE key = 'deep_archive_after_days'`).Scan(&days); err != nil || days != "104" {
			t.Fatalf("settings row: %s %v", days, err)
		}
		found := false
		for _, ev := range adminEvents(h, "settings.updated") {
			if s, _ := ev["data"].(map[string]any)["settings"].(map[string]any); s != nil && s["archive"] != nil {
				found = true
			}
		}
		if !found {
			t.Fatal("settings.updated does not carry archive")
		}
		h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": 30, "deep_archive_after_days": 0}})
	})

	t.Run("off", func(t *testing.T) {
		f := ch.mkdir(proj, "off")
		e.archiveOff(t)
		h.errOf(501, "not_configured", "PATCH", "/api/v1/admin/settings", map[string]any{"archive": map[string]any{"archive_after_days": 5}})
		if _, has := h.ok("GET", "/api/v1/admin/settings", nil)["archive"]; has {
			t.Fatal("archive in settings when off")
		}
		put(h, f, 11, nil)
		if p := h.ok("GET", "/api/v1/admin/folders/"+f+"/policy", nil); p["archive"] != nil {
			t.Fatalf("archive in admin policy when off: %v", p["archive"])
		} else if _, has := p["archive"]; has {
			t.Fatal("archive key in admin policy when off")
		}
		for _, it := range list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]) {
			if _, has := it["archive"]; has {
				t.Fatalf("archive key in listed policy when off: %v", it)
			}
		}
		if p := pol(ch, f); num(p, "archive_after_days") != 11 {
			t.Fatalf("get when off: %v", p)
		}
	})
}

func TestArchiveClock(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	e.siteArchiveDays(30, 0) // the rollout's site default, whatever the install seeded
	proj := ch.mkdir(ch.root(), "Clock project")
	data := func() []byte { return randomBytes(200 << 10) }
	node := func(id string) map[string]any { return ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any) }
	archiveOf := func(id string) map[string]any {
		a, _ := node(id)["archive"].(map[string]any)
		return a
	}
	// fresh isolates a subtest: every file that exists now counts as read just
	// now, and no tier rows are left over.
	fresh := func(t *testing.T) {
		t.Helper()
		e.exec(`DELETE FROM object_tiers`)
		e.exec(`UPDATE nodes SET read_at = now() WHERE kind = 'file'`)
	}
	age := func(id string, days int) {
		t.Helper()
		e.exec(`UPDATE versions SET ready_at = now() - make_interval(days => $2) WHERE node_id = $1 AND status = 'ready'`, id, days)
		e.exec(`UPDATE nodes SET read_at = now() - make_interval(days => $2) WHERE id = $1`, id, days)
	}
	policy := func(folder string, a, d any) {
		t.Helper()
		h.ok("PUT", "/api/v1/nodes/"+folder+"/archive-policy", map[string]any{"archive_after_days": a, "deep_archive_after_days": d})
	}
	file := func(folder, name string) string {
		return ch.upload(folder, name, "application/octet-stream", data())["id"].(string)
	}
	due := func(want int) {
		t.Helper()
		if n, err := e.svc.ArchiveDue(e.ctx); err != nil || n != want {
			t.Fatalf("ArchiveDue = %d, %v; want %d", n, err, want)
		}
	}
	sync := func() {
		t.Helper()
		if _, err := e.svc.SyncTiers(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	marked := func(id string) bool { return archiveOf(id) != nil }
	state := func(id string) string {
		a := archiveOf(id)
		if a == nil {
			return ""
		}
		return a["tier"].(string) + "/" + a["state"].(string)
	}

	t.Run("site_default", func(t *testing.T) {
		fresh(t)
		f, g := ch.mkdir(proj, "sd-old"), ch.mkdir(proj, "sd-young")
		old, young := file(f, "old.bin"), file(g, "young.bin")
		age(old, 31)
		age(young, 29)
		due(1)
		if got := state(old); got != "archive/archiving" {
			t.Fatalf("after chore: %s", got)
		}
		sync()
		if got := state(old); got != "archive/archived" {
			t.Fatalf("after sync: %s", got)
		}
		if marked(young) {
			t.Fatal("29-day file marked")
		}
	})

	t.Run("folder_goes_together", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "together")
		a, b := file(f, "a.bin"), file(f, "b.bin")
		age(a, 40)
		age(b, 2)
		due(0)
		if marked(a) || marked(b) {
			t.Fatal("marked while one file is active")
		}
		age(b, 40)
		due(2)
		if !marked(a) || !marked(b) {
			t.Fatal("not both marked")
		}
	})

	t.Run("subfolders_judged_alone", func(t *testing.T) {
		fresh(t)
		p := ch.mkdir(proj, "parent")
		sub := ch.mkdir(p, "sub")
		old, young := file(p, "old.bin"), file(sub, "young.bin")
		age(old, 40)
		due(1)
		if !marked(old) || marked(young) {
			t.Fatalf("parent %v sub %v", marked(old), marked(young))
		}
	})

	t.Run("reads_count", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "reads")
		id := file(f, "r.bin")
		age(id, 40)
		e.exec(`UPDATE nodes SET read_at = now() - interval '1 day' WHERE id = $1`, id)
		due(0)
	})

	t.Run("never", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "never")
		policy(f, 0, nil)
		age(file(f, "n.bin"), 100)
		due(0)
	})

	t.Run("small_files", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "small")
		small := ch.upload(f, "small.bin", "application/octet-stream", randomBytes(100<<10))["id"].(string)
		edge := ch.upload(f, "edge.bin", "application/octet-stream", randomBytes(131072))["id"].(string)
		age(small, 40)
		age(edge, 40)
		due(1)
		if marked(small) || !marked(edge) {
			t.Fatalf("small %v edge %v", marked(small), marked(edge))
		}
	})

	t.Run("trashed", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "trashed")
		gone, live := file(f, "gone.bin"), file(f, "live.bin")
		age(gone, 40)
		age(live, 40)
		ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
		// A trashed file that was just read does not hold the clock back.
		e.exec(`UPDATE nodes SET read_at = now() WHERE id = $1`, gone)
		due(1)
		if marked(live) != true {
			t.Fatal("live file not marked")
		}
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM object_tiers t JOIN versions v ON v.object_key = t.object_key WHERE v.node_id = $1`, gone).Scan(&n); err != nil || n != 0 {
			t.Fatalf("trashed file got %d rows (%v)", n, err)
		}
	})

	t.Run("all_versions", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "versions")
		id := file(f, "v.bin")
		ch.uploadOver(f, "v.bin", "application/octet-stream", data())
		age(id, 40)
		due(2)
		vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if len(vs) != 2 || vs[0]["archive"] == nil || vs[1]["archive"] == nil {
			t.Fatalf("versions: %v", vs)
		}
	})

	t.Run("deep_needs_setting", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "deepdefault")
		id := file(f, "d.bin")
		age(id, 400)
		due(1)
		if got := state(id); got != "archive/archiving" {
			t.Fatalf("got %s", got)
		}
		due(0)
		if got := state(id); !strings.HasPrefix(got, "archive/") {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("deep_stage", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "deepstage")
		policy(f, 30, 120)
		id := file(f, "d.bin")
		age(id, 100)
		due(1)
		sync()
		if got := state(id); got != "archive/archived" {
			t.Fatalf("got %s", got)
		}
		age(id, 121)
		due(1)
		var unconfirmed bool
		if err := e.pool.QueryRow(e.ctx, `SELECT confirmed_at IS NULL FROM object_tiers WHERE object_key = $1`, e.objectKey(id)).Scan(&unconfirmed); err != nil || !unconfirmed {
			t.Fatalf("confirmed_at not cleared: %v %v", unconfirmed, err)
		}
		if got := state(id); got != "deep/archiving" {
			t.Fatalf("got %s", got)
		}
		var settled bool
		if err := e.pool.QueryRow(e.ctx, `SELECT settled FROM object_tiers WHERE object_key = $1`, e.objectKey(id)).Scan(&settled); err != nil || settled {
			t.Fatalf("upgrade left the row settled: %v %v", settled, err)
		}
		sync()
		if err := e.pool.QueryRow(e.ctx, `SELECT settled FROM object_tiers WHERE object_key = $1`, e.objectKey(id)).Scan(&settled); err != nil || !settled {
			t.Fatalf("row not settled after sync: %v %v", settled, err)
		}
		if got := state(id); got != "deep/archived" {
			t.Fatalf("got %s", got)
		}
		due(0)
	})

	t.Run("deep_alone", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "deepalone")
		policy(f, 0, 5)
		id := file(f, "d.bin")
		age(id, 6)
		due(1)
		if got := state(id); got != "deep/archiving" {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("clamp", func(t *testing.T) {
		fresh(t)
		parent := ch.mkdir(proj, "clamp")
		child := ch.mkdir(parent, "child")
		policy(parent, 0, nil)
		policy(child, nil, 100)
		policy(parent, 60, nil)
		id := file(child, "c.bin")
		age(id, 120)
		due(1)
		if got := state(id); got != "archive/archiving" {
			t.Fatalf("got %s", got)
		}
		age(id, 151)
		due(1)
		if got := state(id); got != "deep/archiving" {
			t.Fatalf("got %s", got)
		}
	})

	t.Run("no_events", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "noevents")
		id := file(f, "e.bin")
		age(id, 40)
		count := func() (n int) {
			if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := count()
		due(1)
		sync()
		if after := count(); after != before {
			t.Fatalf("%d events written by the chores", after-before)
		}
	})

	t.Run("setting_to_never_keeps_marked", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "keep")
		marked1 := file(f, "a.bin")
		age(marked1, 40)
		due(1)
		sync()
		policy(f, 0, nil)
		later := file(f, "b.bin")
		age(later, 100)
		age(marked1, 100)
		due(0)
		sync()
		if got := state(marked1); got != "archive/archived" {
			t.Fatalf("un-archived: %s", got)
		}
		if marked(later) {
			t.Fatal("new file marked under never")
		}
		if got := ch.fetch("/api/v1/nodes/" + marked1 + "/content"); len(got) != 200<<10 {
			t.Fatalf("download got %d bytes", len(got))
		}
	})

	t.Run("move_is_not_activity", func(t *testing.T) {
		fresh(t)
		a, b := ch.mkdir(proj, "move-due"), ch.mkdir(proj, "move-from")
		old := file(a, "old.bin")
		moved := file(b, "moved.bin")
		age(old, 40)
		age(moved, 40)
		ch.ok("PATCH", "/api/v1/nodes/"+moved, map[string]any{"parent_id": a})
		due(2)
		if !marked(old) || !marked(moved) {
			t.Fatalf("old %v moved %v", marked(old), marked(moved))
		}
	})

	t.Run("new_version_resets", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "newver")
		id := file(f, "n.bin")
		age(id, 40)
		due(1)
		sync()
		ch.uploadOver(f, "n.bin", "application/octet-stream", data())
		if marked(id) {
			t.Fatal("node still shows archive after a new version")
		}
		vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if len(vs) != 2 || vs[0]["archive"] != nil || vs[1]["archive"] == nil {
			t.Fatalf("versions: %v", vs)
		}
		due(0)
		if marked(id) {
			t.Fatal("folder re-marked after new activity")
		}
	})

	t.Run("off", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "offchore")
		id := file(f, "o.bin")
		age(id, 40)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ('objects/off-test', 'archive', 'policy')`)
		e.archiveOff(t)
		if n, err := e.svc.ArchiveDue(e.ctx); n != 0 || err != nil {
			t.Fatalf("ArchiveDue off: %d %v", n, err)
		}
		if n, err := e.svc.SyncTiers(e.ctx); n != 0 || err != nil {
			t.Fatalf("SyncTiers off: %d %v", n, err)
		}
		var rows, unconfirmed int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE confirmed_at IS NULL) FROM object_tiers`).Scan(&rows, &unconfirmed); err != nil || rows != 1 || unconfirmed != 1 {
			t.Fatalf("rows %d unconfirmed %d (%v)", rows, unconfirmed, err)
		}
	})

	t.Run("idempotent", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "idem")
		age(file(f, "i.bin"), 40)
		due(1)
		due(0)
	})

	t.Run("two_replicas", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "replicas")
		for i := 0; i < 6; i++ {
			age(file(f, "r"+strconv.Itoa(i)+".bin"), 40)
		}
		errs := make(chan error, 4)
		sums := make(chan int, 4)
		for i := 0; i < 4; i++ {
			go func() {
				n, err := e.svc.ArchiveDue(e.ctx)
				sums <- n
				errs <- err
			}()
		}
		total := 0
		for i := 0; i < 4; i++ {
			total += <-sums
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		if total != 6 {
			t.Fatalf("rows written across runs: %d, want 6", total)
		}
	})

	t.Run("cap", func(t *testing.T) {
		fresh(t)
		f := ch.mkdir(proj, "cap")
		id := file(f, "c.bin")
		age(id, 40)
		e.exec(`INSERT INTO versions (id, node_id, number, object_key, size, status, ready_at)
			SELECT gen_random_uuid(), $1, 1 + g, 'objects/cap-' || g, 200000, 'ready', now() - interval '60 days' FROM generate_series(1, 500) g`, id)
		t.Cleanup(func() { e.exec(`DELETE FROM versions WHERE object_key LIKE 'objects/cap-%'`) })
		due(500)
		due(1)
		due(0)
	})
}

// flakyTiering fails or loses chosen keys and passes the rest to Emulated.
type flakyTiering struct {
	blob.Tiering
	gone, broken string
	brokenCalls  *atomic.Int32
}

func (f flakyTiering) State(ctx context.Context, key string, m blob.Mark) (blob.ObjectState, error) {
	switch key {
	case f.gone:
		return blob.ObjectState{}, blob.ErrNotFound
	case f.broken:
		if f.brokenCalls != nil {
			f.brokenCalls.Add(1)
		}
		return blob.ObjectState{}, errors.New("storage unavailable")
	}
	return f.Tiering.State(ctx, key, m)
}

func TestArchiveSync(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	proj := ch.mkdir(ch.root(), "Sync project")
	big := func() []byte { return randomBytes(200 << 10) }
	fileKey := func(name string) string {
		id := ch.upload(proj, name, "application/octet-stream", big())["id"].(string)
		key := e.objectKey(id)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, key)
		return key
	}
	type row struct {
		class     *string
		confirmed *time.Time
	}
	get := func(key string) (r row, found bool) {
		err := e.pool.QueryRow(e.ctx, `SELECT confirmed_class, confirmed_at FROM object_tiers WHERE object_key = $1`, key).Scan(&r.class, &r.confirmed)
		return r, err == nil
	}
	reset := func() { e.exec(`DELETE FROM object_tiers`) }

	t.Run("lag", func(t *testing.T) {
		reset()
		e.tiering.TransitionAfter = time.Hour
		e.svc.ArchiveRecheckAfter = 6 * time.Hour
		t.Cleanup(func() { e.tiering.TransitionAfter = 0; e.svc.ArchiveRecheckAfter = 0 })
		key := fileKey("lag.bin")
		settled := func() (b bool) {
			if err := e.pool.QueryRow(e.ctx, `SELECT settled FROM object_tiers WHERE object_key = $1`, key).Scan(&b); err != nil {
				t.Fatal(err)
			}
			return b
		}
		if n, err := e.svc.SyncTiers(e.ctx); err != nil || n != 1 {
			t.Fatalf("first sync: %d %v", n, err)
		}
		if r, _ := get(key); r.class == nil || *r.class != "STANDARD" || r.confirmed == nil || settled() {
			t.Fatalf("after first sync: %+v", r)
		}
		// Pushed and waiting for storage: not looked at before the recheck delay.
		if n, err := e.svc.SyncTiers(e.ctx); err != nil || n != 0 {
			t.Fatalf("recheck too soon: %d %v", n, err)
		}
		e.exec(`UPDATE object_tiers SET set_at = now() - interval '2 hours', attempted_at = now() - interval '1 hour' WHERE object_key = $1`, key)
		if n, _ := e.svc.SyncTiers(e.ctx); n != 0 {
			t.Fatalf("attempted 1h ago was checked again: %d", n)
		}
		e.exec(`UPDATE object_tiers SET attempted_at = now() - interval '7 hours' WHERE object_key = $1`, key)
		if n, err := e.svc.SyncTiers(e.ctx); err != nil || n != 1 {
			t.Fatalf("recheck: %d %v", n, err)
		}
		if r, _ := get(key); r.class == nil || *r.class != "GLACIER_IR" || !settled() {
			t.Fatalf("after recheck: %+v", r)
		}
		if n, _ := e.svc.SyncTiers(e.ctx); n != 0 {
			t.Fatalf("settled row synced again: %d", n)
		}
	})

	flaky := func(t *testing.T, gone, broken string) {
		old := e.svc.Tiering
		e.svc.Tiering = flakyTiering{Tiering: old, gone: gone, broken: broken}
		t.Cleanup(func() { e.svc.Tiering = old })
	}

	t.Run("object_gone", func(t *testing.T) {
		reset()
		const missing = "objects/00000000-0000-0000-0000-000000000000"
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at) VALUES ($1, 'archive', 'policy', now() - interval '1 hour')`, missing)
		keep := fileKey("keep.bin")
		flaky(t, missing, "")
		if n, err := e.svc.SyncTiers(e.ctx); err != nil || n != 2 {
			t.Fatalf("sync: %d %v", n, err)
		}
		if _, found := get(missing); found {
			t.Fatal("row for a missing object kept")
		}
		if r, _ := get(keep); r.confirmed == nil {
			t.Fatal("the other row was not confirmed")
		}
	})

	t.Run("other_error_continues", func(t *testing.T) {
		reset()
		bad := fileKey("bad.bin")
		e.exec(`UPDATE object_tiers SET set_at = now() - interval '1 hour' WHERE object_key = $1`, bad) // first in line
		good := fileKey("good.bin")
		var calls atomic.Int32
		old := e.svc.Tiering
		e.svc.Tiering = flakyTiering{Tiering: old, broken: bad, brokenCalls: &calls}
		e.svc.ArchiveRetryAfter = 10 * time.Minute
		t.Cleanup(func() { e.svc.Tiering = old; e.svc.ArchiveRetryAfter = 0 })
		if n, err := e.svc.SyncTiers(e.ctx); err != nil || n != 1 {
			t.Fatalf("sync: %d %v", n, err)
		}
		var attempted *time.Time
		var settled bool
		if err := e.pool.QueryRow(e.ctx, `SELECT attempted_at, settled FROM object_tiers WHERE object_key = $1`, bad).Scan(&attempted, &settled); err != nil || attempted == nil || settled {
			t.Fatalf("failing row: attempted %v settled %v (%v)", attempted, settled, err)
		}
		if r, found := get(bad); !found || r.confirmed != nil {
			t.Fatalf("failing row touched: %+v %v", r, found)
		}
		if r, _ := get(good); r.confirmed == nil {
			t.Fatal("good row not confirmed")
		}
		// It went to the back: not tried again within the retry delay.
		if n, _ := e.svc.SyncTiers(e.ctx); n != 0 || calls.Load() != 1 {
			t.Fatalf("retried too soon: handled %d, calls %d", n, calls.Load())
		}
		e.exec(`UPDATE object_tiers SET attempted_at = now() - interval '11 minutes' WHERE object_key = $1`, bad)
		e.svc.SyncTiers(e.ctx)
		if calls.Load() != 2 {
			t.Fatalf("not retried after the delay: %d calls", calls.Load())
		}
	})
}
