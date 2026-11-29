package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Review fixes to publications and freezes (docs/transforms.md section 11).

// runFreezes drives the background freeze work until the freeze settles.
func runFreezes(f *readFixture) {
	f.t.Helper()
	if err := f.svc.RunFreezes(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

// settle runs freeze work until it is no longer building.
func settle(f *readFixture, id string) map[string]any {
	f.t.Helper()
	f.svc.FreezeEvery = 10 * time.Millisecond
	for until := time.Now().Add(20 * time.Second); ; {
		runFreezes(f)
		v := f.h.ok("GET", freezes+"/"+id, nil)
		if v["state"] != "building" {
			return v
		}
		if time.Now().After(until) {
			f.t.Fatalf("freeze never settled: %v", v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type woodFixture struct {
	*readFixture
	wood, v2, v3, variant, source, link string
}

// wood-123/v2/variantA is an item; wood-123/v3/variantA is a shortcut to it.
func newWoodFixture(t *testing.T) *woodFixture {
	f := transformReadFixture(t)
	w := &woodFixture{readFixture: f}
	w.wood = f.h.mkdir(f.h.root(), "wood-123")
	w.v2 = f.h.mkdir(w.wood, "v2")
	w.variant = f.h.mkdir(w.v2, "variantA")
	w.source = f.h.mkdir(w.variant, "source")
	f.h.upload(w.source, "a.txt", "text/plain", []byte("first"))
	w.v3 = f.h.mkdir(w.wood, "v3")
	w.link = f.h.expect(201, "POST", "/api/v1/nodes/"+w.v3+"/shortcuts", map[string]any{"target_id": w.variant})["id"].(string)
	f.rule["anchor_id"] = w.wood
	f.rule["pattern"] = "*/*"
	f.setRule()
	return w
}

func (w *woodFixture) freeze(folder string) string {
	w.t.Helper()
	id := w.h.expect(201, "POST", freezes, freezeOf(folder))["id"].(string)
	if v := settle(w.readFixture, id); v["state"] != "ready" {
		w.t.Fatalf("freeze: %v", v)
	}
	return id
}

func mountList(t *testing.T, m *client, path string) map[string]map[string]any {
	t.Helper()
	code, body, _ := m.mountRequest("GET", path, nil)
	if code != 200 {
		t.Fatalf("%s: %d %s", path, code, body)
	}
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	for _, e := range out.Entries {
		byName[e["name"].(string)] = e
	}
	return byName
}

// Item 1: through a shortcut inside a frozen folder, the mount serves that
// publication's frozen bytes, as HTTP and WebDAV do.
func TestTransformMountPublicationShortcut(t *testing.T) {
	w := newWoodFixture(t)
	fakeInlineWorker(w.env, nil)
	w.freeze(w.v2)
	w.h.uploadOver(w.source, "a.txt", "text/plain", []byte("second"))
	w.freeze(w.v3)
	current := w.h.expect(201, "POST", "/api/v1/nodes/"+w.h.root()+"/shortcuts", map[string]any{"target_id": w.v3})
	w.h.ok("PATCH", "/api/v1/nodes/"+current["id"].(string), map[string]any{"name": "current"})

	d := w.dav(w.reader.tokenFor("wood", nil))
	m := w.linkMount(w.reader, "WOOD", true)
	manifest := entries(m.ok("GET", "/api/mount/v1/manifest", nil))
	for _, c := range []struct{ pub, want string }{{"v2", "FIRST"}, {"v3", "SECOND"}} {
		id := w.v2
		if c.pub == "v3" {
			id = w.v3
		}
		http := string(w.reader.fetch("/api/v1/files/n/" + id + "/variantA/preview/a.txt"))
		dav, _ := d.expect(200, "GET", "/dav/wood-123/"+c.pub+"/variantA/preview/a.txt", nil, nil)
		ref := w.reader.ok("GET", "/api/v1/resolve?path=/wood-123/"+c.pub+"/variantA/preview/a.txt", nil)["id"].(string)

		e := manifest["/wood-123/"+c.pub+"/variantA"]
		if e == nil || e["kind"] != "folder" || e["target"] != nil {
			t.Fatalf("%s manifest entry: %v", c.pub, e)
		}
		var preview map[string]any
		if c.pub == "v3" {
			// The first directory takes the shortcut's own id: the manifest
			// records nothing.
			if e["publication"] != w.v3 || e["via_shortcut"] != true || e["id"] != w.link {
				t.Fatalf("shortcut entry: %v", e)
			}
			inside := mountList(t, m, "/api/mount/v1/publication/"+e["id"].(string))
			preview = inside["preview"]
			if preview == nil || preview["generated"] != true || inside["source"] == nil || inside["source"]["publication"] != w.v3 {
				t.Fatalf("publication listing: %v", inside)
			}
			src := mountList(t, m, "/api/mount/v1/publication/"+inside["source"]["id"].(string))
			if code, data, _ := m.mountRequest("GET", "/api/mount/v1/nodes/"+src["a.txt"]["id"].(string)+"/content", nil); code != 200 || data != "second" {
				t.Fatal(code, data)
			}
		} else {
			if e["publication"] != nil || e["via_shortcut"] != nil {
				t.Fatalf("real entry: %v", e)
			}
			preview = manifest["/wood-123/v2/variantA/preview"]
		}
		files, _ := generatedListing(t, m, preview["id"].(string))
		mid := files["a.txt"]["id"].(string)
		code, mount, _ := m.mountRequest("GET", "/api/mount/v1/nodes/"+mid+"/content", nil)
		if code != 200 || http != c.want || string(dav) != c.want || mount != c.want || mid != ref {
			t.Fatalf("%s: http %q dav %q mount %d %q ids %s %s", c.pub, http, dav, code, mount, mid, ref)
		}
	}
	// A shortcut outside any frozen folder stays a link, here to a publication.
	if e := manifest["/current"]; e == nil || e["kind"] != "shortcut" || e["target"] != "/wood-123/v3" {
		t.Fatalf("current: %v", e)
	}
	// Losing access to the shortcut's target hides the entry's contents.
	w.h.ok("PATCH", "/api/v1/nodes/"+w.variant, map[string]any{"restricted": true})
	if code, _, _ := m.mountRequest("GET", "/api/mount/v1/publication/"+manifest["/wood-123/v3/variantA"]["id"].(string), nil); code != 404 {
		t.Fatal(code)
	}
}

// Item 2: a path ending at a folder shortcut names the shortcut.
func TestTransformResolveFinalShortcut(t *testing.T) {
	f := transformReadFixture(t)
	p := publication(f, "Release")
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item", nil)
	if n["kind"] != "shortcut" || n["parent_id"] != p {
		t.Fatal(n)
	}
	if n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/source", nil); n["id"] == nil || n["kind"] != "folder" || n["parent_id"] != f.item {
		t.Fatal(n)
	}
	if n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview/a.txt", nil); n["id"] != f.ref {
		t.Fatal(n)
	}
}

// Item 3: frozen reads survive their sources being trashed or purged; a
// trashed source is judged where it is, a purged one by the folder above it
// that survives.
func TestTransformFreezeSourceRemoved(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	settle(f, id)
	path := "/api/v1/files/n/" + pub + "/Item/preview/a.txt"
	check := func(want int) {
		t.Helper()
		if want == 200 {
			if got := string(f.reader.fetch(path)); got != "FIRST" {
				t.Fatal(got)
			}
			return
		}
		f.reader.expect(want, "GET", path, nil)
	}
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.file, nil)
	check(200)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	check(404)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": false})
	f.h.expect(204, "DELETE", "/api/v1/trash/"+f.file, nil)
	check(200)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	check(404)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": false})
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.src, nil)
	f.h.expect(204, "DELETE", "/api/v1/trash/"+f.src, nil)
	check(200)
	if v := f.h.ok("GET", freezes+"/"+id, nil); v["built"] != float64(1) || v["failed"] != float64(0) {
		t.Fatal(v)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.item, map[string]any{"restricted": true})
	check(404)
}

// Item 4: freezing needs Manager rank on the folder, as sealing does.
func TestTransformFreezeNeedsManager(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.reader.user["id"].(string), map[string]any{"capabilities": map[string]bool{"manage_transforms": true}})
	f.h.ok("PATCH", "/api/v1/nodes/"+pub, map[string]any{"restricted": true})
	grant := func(role string) {
		f.h.ok("POST", "/api/v1/nodes/"+pub+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": role})
	}
	grant("editor")
	f.reader.expect(403, "POST", freezes, freezeOf(pub))
	grant("manager")
	f.reader.expect(201, "POST", freezes, freezeOf(pub))
}

// A freeze without folder_id is a bad request, not a folder that isn't there.
func TestTransformFreezeNeedsFolder(t *testing.T) {
	f := transformReadFixture(t)
	f.h.expect(422, "POST", freezes, map[string]any{})
	f.h.expect(422, "POST", freezes, map[string]any{"require_sealed": false})
}

// Item 5: creation returns at once; capture and advancing are background
// work, isolated per freeze and bounded.
func TestTransformFreezeBackground(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	other := publication(f, "Other")
	fakeInlineWorker(f.env, nil)
	v := f.h.expect(201, "POST", freezes, freezeOf(pub))
	var rules int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_freeze_rules").Scan(&rules); err != nil || rules != 0 || v["state"] != "building" {
		t.Fatal(rules, err, v)
	}
	// GET has no side effects.
	f.h.ok("GET", freezes, nil)
	f.h.ok("GET", freezes+"/"+v["id"].(string), nil)
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_freeze_rules").Scan(&rules); err != nil || rules != 0 {
		t.Fatal(rules, err)
	}
	// A broken freeze is marked and doesn't stop the next one.
	w := f.h.expect(201, "POST", freezes, freezeOf(other))
	f.exec("UPDATE transform_freezes SET created_by=NULL WHERE id=$1", v["id"])
	if got := settle(f, w["id"].(string)); got["state"] != "ready" {
		t.Fatal(got)
	}
	var reached int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_freeze_reach WHERE freeze_id=$1", w["id"]).Scan(&reached); err != nil || reached < 2 {
		t.Fatal(reached, err)
	}
	if got := f.h.ok("GET", freezes+"/"+v["id"].(string), nil); got["state"] != "failed" || !strings.Contains(got["error"].(string), "creator") {
		t.Fatal(got)
	}
	// Reads never wait on the freeze row.
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(f.ctx, "SELECT FROM transform_freezes WHERE id=$1 FOR UPDATE", w["id"]); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- string(f.reader.fetch("/api/v1/files/n/" + other + "/Item/preview/a.txt")) }()
	select {
	case got := <-done:
		if got != "FIRST" {
			t.Fatal(got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("frozen read waited on the freeze row")
	}
}

// Item 5: no progress for 24 hours fails the freeze with its reasons; the
// output ceiling refuses a freeze that would hold too many outputs.
func TestTransformFreezeStallAndCeiling(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.exec("DELETE FROM transform_workers")
	v := f.h.expect(201, "POST", freezes, freezeOf(f.item))
	id := v["id"].(string)
	runFreezes(f)
	var next time.Duration
	if err := f.pool.QueryRow(f.ctx, "SELECT extract(epoch FROM next_at-now())*1e9 FROM transform_freezes WHERE id=$1", id).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next < 9*time.Second {
		t.Fatal("advanced again within 10 s:", next)
	}
	f.exec("UPDATE transform_freezes SET progress_at=now()-interval '25 hours',next_at=now() WHERE id=$1", id)
	runFreezes(f)
	got := f.h.ok("GET", freezes+"/"+id, nil)
	failures := list(got["failures"])
	if got["state"] != "failed" || len(failures) != 1 || !strings.Contains(failures[0]["error"].(string), "worker") {
		t.Fatal(got)
	}
	f.svc.FreezeMaxOutputs = 1
	f.h.upload(f.src, "b.txt", "text/plain", []byte("b"))
	f.h.expect(204, "DELETE", freezes+"/"+id, nil)
	w := f.h.expect(201, "POST", freezes, freezeOf(f.rule["anchor_id"].(string)))
	runFreezes(f)
	got = f.h.ok("GET", freezes+"/"+w["id"].(string), nil)
	if got["state"] != "failed" || !strings.Contains(got["error"].(string), "2 outputs") || got["total"] != float64(0) {
		t.Fatal(got)
	}
}

// Item 7: a real top-level item named _id wins over the id root.
func TestTransformDAVRealIDFolder(t *testing.T) {
	f := transformReadFixture(t)
	real := f.h.mkdir(f.h.root(), "_id")
	f.h.upload(real, "x.txt", "text/plain", []byte("real"))
	d := f.dav(f.reader.tokenFor("idroot", nil))
	if b, _ := d.expect(200, "GET", "/dav/_id/x.txt", nil, nil); string(b) != "real" {
		t.Fatal(string(b))
	}
	d.expect(404, "GET", "/dav/_id/"+f.item+"/source/a.txt", nil, nil)
}

// Item 8: outside frozen publications a folder reached through a shortcut
// hides its folder shortcuts; inside one they are followed.
func TestTransformDAVNestedShortcuts(t *testing.T) {
	f := transformReadFixture(t)
	x := f.h.mkdir(f.h.root(), "X")
	y := f.h.mkdir(f.h.root(), "Y")
	f.h.upload(y, "y.txt", "text/plain", []byte("y"))
	f.h.expect(201, "POST", "/api/v1/nodes/"+x+"/shortcuts", map[string]any{"target_id": y})
	plain := f.h.mkdir(f.h.root(), "Plain")
	f.h.expect(201, "POST", "/api/v1/nodes/"+plain+"/shortcuts", map[string]any{"target_id": x})
	pub := f.h.mkdir(f.h.root(), "Pub")
	f.h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": x})
	fakeInlineWorker(f.env, nil)
	settle(f, f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string))
	d := f.dav(f.reader.tokenFor("nested", nil))
	if names := davNames(d.propfind("/dav/Plain/X", "1")); len(names) != 0 {
		t.Fatal(names)
	}
	d.expect(404, "GET", "/dav/Plain/X/Y/y.txt", nil, nil)
	if names := davNames(d.propfind("/dav/Pub/X", "1")); len(names) != 1 || names[0] != "Y" {
		t.Fatal(names)
	}
	d.expect(200, "GET", "/dav/Pub/X/Y/y.txt", nil, nil)
}

// Item 9: an explicit publication context keeps frozen results while
// browsing by node id.
func TestTransformPublicationContext(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	settle(f, id)
	frozen := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview", nil)["id"].(string)
	q := "?publication=" + pub
	n := f.reader.ok("GET", "/api/v1/nodes/"+f.item+q, nil)["node"].(map[string]any)
	if p, _ := n["publication"].(map[string]any); p == nil || p["id"] != pub || p["name"] != "Release" || p["frozen_at"] == nil {
		t.Fatal(n)
	}
	kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children"+q, nil))
	if kids["preview"]["id"] != frozen || kids["preview"]["frozen"] != true || kids["source"]["publication"] == nil {
		t.Fatal(kids)
	}
	if live := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil)); live["preview"]["id"] == frozen || live["preview"]["publication"] != nil {
		t.Fatal(live)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	files := byName(f.reader.ok("GET", "/api/v1/nodes/"+frozen+"/children"+q, nil))
	if c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+files["a.txt"]["id"].(string)+"/download"+q, nil, nil); c != 200 || string(b) != "FIRST" {
		t.Fatal(c, string(b))
	}
	if b := string(f.reader.fetch("/api/v1/nodes/" + f.file + "/content" + q)); b != "second" {
		t.Fatal(b)
	}
	// A folder outside the publication, a folder that isn't frozen, or a
	// publication the reader can't read: live results, never a 404.
	stranger := f.h.mkdir(f.h.root(), "Elsewhere")
	if n := f.reader.ok("GET", "/api/v1/nodes/"+stranger+q, nil)["node"].(map[string]any); n["publication_state"] != "gone" {
		t.Fatal(n)
	}
	if live := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children?publication="+stranger, nil)); live["preview"]["frozen"] == true || live["preview"]["publication_state"] != "gone" {
		t.Fatal(live)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+pub, map[string]any{"restricted": true})
	if n := f.reader.ok("GET", "/api/v1/nodes/"+f.item+q, nil)["node"].(map[string]any); n["publication_state"] != "gone" || n["publication"] != nil {
		t.Fatal(n)
	}
}

// Item 10: purging a frozen folder records the freeze's deletion.
func TestTransformFreezePurgeAudited(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+pub, nil)
	f.h.expect(204, "DELETE", "/api/v1/trash/"+pub, nil)
	var audited bool
	if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT FROM events WHERE type='transform.freeze.deleted' AND actor_id=$1 AND node_id=$2 AND data->>'freeze_id'=$3)", f.h.user["id"], pub, id).Scan(&audited); err != nil || !audited {
		t.Fatal(audited, err)
	}
}
