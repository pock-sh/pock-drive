package e2e

import (
	"encoding/json"
	"fmt"
	"image/color"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/google/uuid"
)

// deep marks the file's current object deep-archived and confirmed (the
// guard must not wait for storage to catch up).
func (e *env) deep(fileID string) {
	e.t.Helper()
	e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at)
		VALUES ($1, 'deep', 'manual', 'DEEP_ARCHIVE', now()) ON CONFLICT (object_key) DO NOTHING`, e.objectKey(fileID))
}

func (e *env) readAt(fileID string) *time.Time {
	e.t.Helper()
	var t *time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT read_at FROM nodes WHERE id = $1`, fileID).Scan(&t); err != nil {
		e.t.Fatal(err)
	}
	return t
}

// wantArchived asserts the plain answer for a deep-archived original.
func wantArchived(t *testing.T, code int, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if code != http.StatusConflict || m["error"] != "archived" {
		t.Fatalf("got %d %s, want 409 archived", code, body)
	}
	if m["tier"] != "deep" {
		t.Fatalf("tier: %s", body)
	}
	if v, has := m["restore_status"]; !has || v != nil {
		t.Fatalf("restore_status: %s", body)
	}
	if msg, _ := m["message"].(string); !strings.Contains(msg, "is in deep archive. Restore it to open the original.") {
		t.Fatalf("message: %s", body)
	}
	return m
}

func (c *client) wantArchived(method, path string) map[string]any {
	c.e.t.Helper()
	code, b, _ := c.do(method, path, nil)
	return wantArchived(c.e.t, code, b)
}

func linkBase(l map[string]any) string {
	u := l["url"].(string)
	return "/api/public/links/" + u[strings.LastIndex(u, "/s/")+3:]
}

func TestArchiveReads(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "Reads")
	big := []byte(strings.Repeat("png?", 50<<10)) // 200 KB
	n := 0
	file := func(folder, mime string) string {
		n++
		return ch.upload(folder, fmt.Sprintf("read-%d.png", n), mime, big)["id"].(string)
	}
	thumbnail := func(id string) {
		e.t.Helper()
		var vid string
		if err := e.pool.QueryRow(e.ctx, `SELECT current_version_id FROM nodes WHERE id = $1`, id).Scan(&vid); err != nil {
			t.Fatal(err)
		}
		thumb := pngBytes(t, color.RGBA{0, 0, 200, 255})
		key := "derived/" + vid + "/t.webp"
		if err := e.svc.Blob.PutSmall(e.ctx, key, "image/webp", thumb); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1, 'thumbnail', $2, 'image/webp', $3)`, vid, key, len(thumb))
	}
	named := func(id string) string {
		return ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["name"].(string)
	}

	t.Run("content", func(t *testing.T) {
		id := file(proj, "image/png")
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		e.deep(id)
		m := ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		if !strings.Contains(m["message"].(string), "“"+named(id)+"”") {
			t.Fatalf("message names the file: %v", m)
		}
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content?disposition=attachment")
		ch.wantArchived("GET", "/api/v1/files/"+proj+"/"+named(id))
	})

	t.Run("download", func(t *testing.T) {
		id := file(proj, "image/png")
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+id+"/download", nil); code != 200 {
			t.Fatalf("standard download: %d", code)
		}
		e.deep(id)
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/download")
		if code, _, _ := ch.do("HEAD", "/api/v1/nodes/"+id+"/download", nil); code != http.StatusConflict {
			t.Fatalf("HEAD: %d", code)
		}
	})

	t.Run("version_param", func(t *testing.T) {
		id := file(proj, "image/png")
		e.deep(id) // version 1
		ch.uploadOver(proj, named(id), "image/png", []byte(strings.Repeat("v2v2", 50<<10)))
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content?version=1")
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/download?version=1")
		if code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/content?version=2&redirect=0", nil); code != 200 {
			t.Fatalf("current version: %d %s", code, b)
		}
		if code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil); code != 200 {
			t.Fatalf("current: %d %s", code, b)
		}
	})

	t.Run("dav_get", func(t *testing.T) {
		folder := ch.mkdir(root, "DavReads")
		id := file(folder, "image/png")
		d := e.dav(ch.tokenFor("Finder", nil))
		d.expect(200, "GET", "/dav/DavReads/"+named(id), nil, nil)
		e.deep(id)
		code, _, _ := d.do("GET", "/dav/DavReads/"+named(id), nil, nil)
		if code != http.StatusConflict {
			t.Fatalf("dav get: %d", code)
		}
	})

	t.Run("dav_copy", func(t *testing.T) {
		folder := ch.mkdir(root, "DavCopy")
		id := file(folder, "image/png")
		e.deep(id)
		d := e.dav(ch.tokenFor("Finder 2", nil))
		before := names(ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil))
		if code, _, _ := d.do("COPY", "/dav/DavCopy/"+named(id), nil, map[string]string{"Destination": "/dav/DavCopy/copy.png"}); code != http.StatusConflict {
			t.Fatalf("dav copy: %d", code)
		}
		if after := names(ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)); len(after) != len(before) {
			t.Fatalf("a copy appeared: %v -> %v", before, after)
		}
	})

	t.Run("mount_content", func(t *testing.T) {
		id := file(proj, "image/png")
		mount, _ := e.linkDevice(ch, "archive-reads")
		if c, _, _ := mount.get("/api/mount/v1/nodes/"+id+"/content", nil); c != 200 {
			t.Fatalf("standard mount read: %d", c)
		}
		e.deep(id)
		c, body, _ := mount.get("/api/mount/v1/nodes/"+id+"/content", nil)
		wantArchived(t, c, []byte(body))
		c, body, _ = mount.get("/api/mount/v1/nodes/"+id+"/content", map[string]string{"Range": "bytes=1-3"})
		wantArchived(t, c, []byte(body))
	})

	t.Run("link_content", func(t *testing.T) {
		folder := ch.mkdir(proj, "link-content")
		id := file(folder, "image/png")
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "view"}))
		anon := e.anon()
		anon.ok("GET", base+"/content?node_id="+id+"&redirect=0", nil)
		e.deep(id)
		anon.wantArchived("GET", base+"/content?node_id="+id)
	})

	t.Run("link_download", func(t *testing.T) {
		folder := ch.mkdir(proj, "link-download")
		id := file(folder, "image/png")
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "download"}))
		anon := e.anon()
		if code, _, _ := anon.do("GET", base+"/download?node_id="+id, nil); code != 200 {
			t.Fatalf("standard link download: %d", code)
		}
		e.deep(id)
		anon.wantArchived("GET", base+"/download?node_id="+id)
		if code, _, _ := anon.do("HEAD", base+"/download?node_id="+id, nil); code != http.StatusConflict {
			t.Fatalf("HEAD: %d", code)
		}
		anon.wantArchived("GET", base+"/content?node_id="+id)
	})

	wantZipRefused := func(c *client, path string, files int) {
		t.Helper()
		code, b, h := c.do("GET", path, nil)
		m := wantArchivedZip(t, code, b)
		if m["archived_files"] != float64(files) {
			t.Fatalf("archived_files: %s", b)
		}
		if strings.Contains(h.Get("Content-Type"), "zip") {
			t.Fatalf("zip bytes sent: %s", h.Get("Content-Type"))
		}
		want := fmt.Sprintf("%d files in this download are in deep archive. Restore them first.", files)
		if files == 1 {
			want = "1 file in this download is in deep archive. Restore it first."
		}
		if m["message"] != want {
			t.Fatalf("message: %v", m["message"])
		}
	}

	t.Run("zip_node", func(t *testing.T) {
		folder := ch.mkdir(proj, "zip-node")
		a, b, c := file(folder, "image/png"), file(folder, "image/png"), file(folder, "image/png")
		_ = c
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+folder+"/zip", nil); code != 200 {
			t.Fatalf("standard zip: %d", code)
		}
		e.deep(a)
		e.deep(b)
		wantZipRefused(ch, "/api/v1/nodes/"+folder+"/zip", 2)
	})

	t.Run("zip_many", func(t *testing.T) {
		a, b := file(proj, "image/png"), file(proj, "image/png")
		e.deep(a)
		wantZipRefused(ch, "/api/v1/zip?ids="+a+","+b, 1)
	})

	t.Run("link_zip", func(t *testing.T) {
		folder := ch.mkdir(proj, "link-zip")
		a, b := file(folder, "image/png"), file(folder, "image/png")
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "download"}))
		anon := e.anon()
		if code, _, _ := anon.do("GET", base+"/zip", nil); code != 200 {
			t.Fatalf("standard link zip: %d", code)
		}
		e.deep(a)
		e.deep(b)
		wantZipRefused(anon, base+"/zip", 2)
	})


	t.Run("still_works", func(t *testing.T) {
		folder := ch.mkdir(proj, "still-works")
		other := ch.mkdir(proj, "still-works-target")
		id := ch.upload(folder, "zanzibarkeep.png", "image/png", big)["id"].(string)
		thumbnail(id)
		e.deep(id)
		ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)
		ch.ok("GET", "/api/v1/nodes/"+id, nil)
		if code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/thumbnail", nil); code != http.StatusFound {
			t.Fatalf("thumbnail: %d %s", code, b)
		}
		ch.ok("GET", "/api/v1/nodes/"+id+"/text", nil)
		if code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/derivatives", nil); code != 200 && code != 404 {
			t.Fatalf("derivatives: %d %s", code, b)
		}
		hits := list(ch.ok("GET", "/api/v1/search?quick=1&q=zanzibarkeep", nil)["items"])
		if len(hits) == 0 {
			t.Fatal("search by name finds nothing")
		}
		ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "zanzibarkeep-renamed.png"})
		ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"parent_id": other})
		ch.expect(201, "POST", "/api/v1/nodes/"+id+"/links", map[string]any{"mode": "view"})
		ch.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)
		ch.ok("POST", "/api/v1/nodes/"+id+"/restore", nil)
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
	})

	t.Run("cover_from", func(t *testing.T) {
		folder := ch.mkdir(proj, "cover-from")
		id := file(folder, "image/png")
		thumbnail(id)
		e.deep(id)
		ch.ok("PUT", "/api/v1/nodes/"+folder+"/cover", map[string]any{"from_id": id})
	})

	t.Run("public_node", func(t *testing.T) {
		folder := ch.mkdir(proj, "public-node")
		deepID := ch.upload(folder, "deep.png", "image/png", big)["id"].(string)
		ch.upload(folder, "standard.png", "image/png", big)
		e.deep(deepID)
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "download"}))
		anon := e.anon()
		items := list(anon.ok("GET", base+"/children", nil)["items"])
		if len(items) != 2 {
			t.Fatalf("children: %v", items)
		}
		for _, it := range items {
			_, has := it["archived"]
			switch it["name"] {
			case "deep.png":
				if it["archived"] != true {
					t.Fatalf("deep: %v", it)
				}
			case "standard.png":
				if has {
					t.Fatalf("standard has archived: %v", it)
				}
			}
		}
		// A link straight to the file says so too.
		fl := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+deepID+"/links", map[string]any{"mode": "download"}))
		if node, _ := anon.ok("GET", fl, nil)["node"].(map[string]any); node["archived"] != true {
			t.Fatalf("file link node: %v", node)
		}
	})

	t.Run("archive_tier_reads", func(t *testing.T) {
		folder := ch.mkdir(proj, "archive-tier")
		id := file(folder, "image/png")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at) VALUES ($1, 'archive', 'manual', 'GLACIER_IR', now())`, e.objectKey(id))
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+id+"/download", nil); code != 200 {
			t.Fatalf("download: %d", code)
		}
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+folder+"/zip", nil); code != 200 {
			t.Fatalf("zip: %d", code)
		}
		e.dav(ch.tokenFor("Finder 3", nil)).expect(200, "GET", "/dav/Reads/archive-tier/"+named(id), nil, nil)
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "download"}))
		if code, _, _ := e.anon().do("GET", base+"/download?node_id="+id, nil); code != 200 {
			t.Fatalf("link download: %d", code)
		}
		items := list(e.anon().ok("GET", base+"/children", nil)["items"])
		if _, has := items[0]["archived"]; has {
			t.Fatalf("archive tier shows archived: %v", items[0])
		}
	})

	t.Run("restored_reads", func(t *testing.T) {
		id := file(proj, "image/png")
		e.deep(id)
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		e.exec(`UPDATE object_tiers SET restore_status = 'ready', restore_expires_at = now() + interval '2 days' WHERE object_key = $1`, e.objectKey(id))
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+id+"/download", nil); code != 200 {
			t.Fatalf("restored download: %d", code)
		}
	})

	t.Run("expired_restore_blocks", func(t *testing.T) {
		// The restored copy ran out and no chore has cleared the row yet (mode
		// off, or storage failing): blocked again, and shown as archived.
		id := file(proj, "image/png")
		e.deep(id)
		e.exec(`UPDATE object_tiers SET restore_status = 'ready', restore_expires_at = now() - interval '1 minute' WHERE object_key = $1`, e.objectKey(id))
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content") // restore_status null
		code, b, _ := ch.do("GET", "/api/v1/zip?ids="+id, nil)
		wantArchivedZip(t, code, b)
		if ar, _ := ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["archive"].(map[string]any); ar == nil || ar["state"] != "archived" || ar["restore_expires_at"] != nil {
			t.Fatalf("state after expiry: %v", ar)
		}
		e.exec(`UPDATE object_tiers SET restore_expires_at = NULL WHERE object_key = $1`, e.objectKey(id))
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		e.archiveOff(t)
		e.exec(`UPDATE object_tiers SET restore_expires_at = now() - interval '1 minute' WHERE object_key = $1`, e.objectKey(id))
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
	})

	t.Run("requested_restore_still_blocks", func(t *testing.T) {
		id := file(proj, "image/png")
		e.deep(id)
		e.exec(`UPDATE object_tiers SET restore_status = 'requested' WHERE object_key = $1`, e.objectKey(id))
		code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/content", nil)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if code != 409 || m["error"] != "archived" || m["restore_status"] != "requested" {
			t.Fatalf("requested: %d %s", code, b)
		}
	})

	t.Run("marked_not_moved", func(t *testing.T) {
		id := file(proj, "image/png")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'deep', 'policy')`, e.objectKey(id))
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
	})
}

// wantArchivedZip is wantArchived for a refused bulk read: same code and
// tier-less body, with archived_files.
func wantArchivedZip(t *testing.T, code int, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if code != http.StatusConflict || m["error"] != "archived" {
		t.Fatalf("got %d %s, want 409 archived", code, body)
	}
	if _, has := m["archived_files"]; !has {
		t.Fatalf("no archived_files: %s", body)
	}
	return m
}

func TestArchiveReadAt(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "ReadAt")
	n := 0
	file := func(folder string) string {
		n++
		return ch.upload(folder, fmt.Sprintf("seen-%d.txt", n), "text/plain", []byte("hello"))["id"].(string)
	}
	near := func(t *testing.T, id string) {
		t.Helper()
		got := e.readAt(id)
		if got == nil || e.dbNow().Sub(*got) > time.Minute || e.dbNow().Sub(*got) < -time.Minute {
			t.Fatalf("read_at %v, want now (%v)", got, e.dbNow())
		}
	}
	unset := func(t *testing.T, id string) {
		t.Helper()
		if got := e.readAt(id); got != nil {
			t.Fatalf("read_at %v, want NULL", got)
		}
	}

	t.Run("bumped_by_people", func(t *testing.T) {
		id := file(proj)
		unset(t, id)
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		near(t, id)
		two := e.dbNow().Add(-2 * time.Hour).Truncate(time.Microsecond)
		e.exec(`UPDATE nodes SET read_at = $2 WHERE id = $1`, id, two)
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		if got := e.readAt(id); got == nil || !got.Equal(two) {
			t.Fatalf("a read within a day moved read_at: %v want %v", got, two)
		}
		e.exec(`UPDATE nodes SET read_at = now() - interval '25 hours' WHERE id = $1`, id)
		ch.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		near(t, id)
	})

	t.Run("each_path", func(t *testing.T) {
		folder := ch.mkdir(proj, "each-path")
		a, b, c, d, z := file(folder), file(folder), file(folder), file(folder), file(folder)
		_ = z
		ch.do("GET", "/api/v1/nodes/"+a+"/download", nil)
		near(t, a)
		name := func(id string) string {
			return ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["name"].(string)
		}
		e.dav(ch.tokenFor("ReadAt", nil)).expect(200, "GET", "/dav/ReadAt/each-path/"+name(b), nil, nil)
		near(t, b)
		mount, _ := e.linkDevice(ch, "read-at")
		if code, _, _ := mount.get("/api/mount/v1/nodes/"+c+"/content", nil); code != 200 {
			t.Fatalf("mount: %d", code)
		}
		near(t, c)
		base := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "download"}))
		e.anon().ok("GET", base+"/content?node_id="+d+"&redirect=0", nil)
		near(t, d)
		// The zip bumps every file in it.
		unset(t, z)
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+folder+"/zip", nil); code != 200 {
			t.Fatalf("zip: %d", code)
		}
		near(t, z)
	})

	t.Run("system_does_not", func(t *testing.T) {
		id := file(proj)
		u, err := e.svc.UserByID(e.ctx, uuid.MustParse(ch.user["id"].(string)))
		if err != nil {
			t.Fatal(err)
		}
		// The guard is behind every read path; a system-channel read goes through one.
		if _, err := e.svc.ContentURL(e.ctx, core.Actor{User: u, Channel: "system"}, uuid.MustParse(id), "", "inline"); err != nil {
			t.Fatal(err)
		}
		unset(t, id)
	})

	t.Run("rename_move_do_not", func(t *testing.T) {
		id := file(proj)
		other := ch.mkdir(proj, "elsewhere")
		ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "renamed-unseen.txt"})
		ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"parent_id": other})
		ch.ok("GET", "/api/v1/nodes/"+id, nil)
		unset(t, id)
	})

	t.Run("blocked_read_does_not", func(t *testing.T) {
		id := file(proj)
		e.deep(id)
		old := e.dbNow().Add(-48 * time.Hour).Truncate(time.Microsecond)
		e.exec(`UPDATE nodes SET read_at = $2 WHERE id = $1`, id, old)
		ch.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		if got := e.readAt(id); got == nil || !got.Equal(old) {
			t.Fatalf("a refused read moved read_at: %v", got)
		}
	})

	t.Run("off", func(t *testing.T) {
		e.archiveOff(t)
		deepID, std := file(proj), file(proj)
		e.deep(deepID)
		ch.wantArchived("GET", "/api/v1/nodes/"+deepID+"/content")
		ch.wantArchived("GET", "/api/v1/nodes/"+deepID+"/download")
		code, b, _ := ch.do("GET", "/api/v1/zip?ids="+deepID+","+std, nil)
		wantArchivedZip(t, code, b)
		ch.ok("GET", "/api/v1/nodes/"+std+"/content?redirect=0", nil)
		if code, _, _ := ch.do("GET", "/api/v1/nodes/"+std+"/download", nil); code != 200 {
			t.Fatalf("download: %d", code)
		}
		unset(t, std)
		unset(t, deepID)
	})
}

func TestArchiveRewriteGuard(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	w := ch.mkdir(ch.root(), "Rewrites")
	h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"guard": map[string]any{"suspicious_threshold": 5}})

	text := []byte(strings.Repeat("Level 3 timber cladding schedule, revision B. ", 1600)) // > 64 KiB
	mk := func(name, mime string) string {
		return ch.upload(w, name, mime, text)["id"].(string)
	}
	// Five ordinary rewrites open the incident; the two files whose first
	// version is deep-archived must not be judged by comparing with it.
	for i := range 5 {
		name := fmt.Sprintf("plain%d.txt", i)
		mk(name, "text/plain")
		ch.uploadOver(w, name, "text/plain", randomBytes(70<<10+i))
	}
	same := mk("deep-same.txt", "text/plain")
	typed := mk("deep-typed.txt", "text/plain")
	e.deep(same)
	e.deep(typed)
	ch.uploadOver(w, "deep-same.txt", "text/plain", randomBytes(80<<10)) // succeeds
	ch.uploadOver(w, "deep-typed.txt", "application/octet-stream", randomBytes(80<<10))

	if n, err := e.svc.DetectIncidents(e.ctx); err != nil || n != 1 {
		t.Fatalf("detect: %d %v", n, err)
	}
	inc := list(h.ok("GET", "/api/v1/admin/incidents", nil)["items"])[0]
	var sameWhy, typedWhy, plainWhy string
	for _, s := range list(inc["samples"]) {
		switch name, _ := s["name"].(string); {
		case name == "deep-same.txt":
			sameWhy += s["why"].(string)
		case name == "deep-typed.txt":
			typedWhy += s["why"].(string)
		case strings.HasPrefix(name, "plain"):
			plainWhy += s["why"].(string)
		}
	}
	if !strings.Contains(plainWhy, "content became random-looking") {
		t.Fatalf("the ordinary rewrites are still judged: %q", plainWhy)
	}
	if strings.Contains(sameWhy, "content became random-looking") {
		t.Fatalf("compared with a deep-archived version: %q", sameWhy)
	}
	if !strings.Contains(typedWhy, "type changed") {
		t.Fatalf("type change still recorded: %q", typedWhy)
	}
}
