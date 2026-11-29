package e2e

import (
	"strings"
	"testing"
	"time"
)

// Second review round on publications and freezes (docs/transforms.md
// section 11).

// freezeOf is a freeze request for a folder that isn't sealed.
func freezeOf(folder string) map[string]any {
	return map[string]any{"folder_id": folder, "require_sealed": false}
}

// untilPhase runs freeze work until the freeze reaches phase.
func untilPhase(f *readFixture, id, phase string) {
	f.t.Helper()
	f.svc.FreezeEvery = 10 * time.Millisecond
	for until := time.Now().Add(10 * time.Second); ; {
		var got string
		if err := f.pool.QueryRow(f.ctx, "SELECT phase FROM transform_freezes WHERE id=$1", id).Scan(&got); err != nil {
			f.t.Fatal(err)
		}
		if got == phase {
			return
		}
		if time.Now().After(until) {
			f.t.Fatalf("freeze stayed in phase %s", got)
		}
		runFreezes(f)
	}
}

func (f *readFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A: a folder reached by two shortcuts of one publication is served through
// either, whichever the reader can read and whichever is still in place.
func TestTransformPublicationTwoShortcuts(t *testing.T) {
	f := transformReadFixture(t)
	// Release/Hidden/Item is the first path capture meets; the reader can't
	// read Hidden.
	pub := f.h.mkdir(f.h.root(), "Release")
	hidden := f.h.mkdir(pub, "Hidden")
	f.h.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
	f.h.do("POST", "/api/v1/nodes/"+hidden+"/grants", map[string]any{"principal_type": "user", "principal_id": f.h.user["id"], "role": "manager"})
	f.h.expect(201, "POST", "/api/v1/nodes/"+hidden+"/shortcuts", map[string]any{"target_id": f.item, "name": "Item"})
	item := f.h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": f.item, "name": "Item"})["id"].(string)
	f.h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": f.item, "name": "Alias"})
	fakeInlineWorker(f.env, nil)
	if v := settle(f, f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)); v["state"] != "ready" {
		t.Fatal(v)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	d := f.dav(f.reader.tokenFor("alias", nil))
	check := func(name string) {
		t.Helper()
		if got := string(f.reader.fetch("/api/v1/files/n/" + pub + "/" + name + "/preview/a.txt")); got != "FIRST" {
			t.Fatalf("%s over HTTP: %q", name, got)
		}
		if b, _ := d.expect(200, "GET", "/dav/Release/"+name+"/preview/a.txt", nil, nil); string(b) != "FIRST" {
			t.Fatalf("%s over WebDAV: %q", name, b)
		}
		ref := f.reader.ok("GET", "/api/v1/resolve?path=/Release/"+name+"/preview/a.txt", nil)["id"].(string)
		if c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+ref+"/download", nil, nil); c != 200 || string(b) != "FIRST" {
			t.Fatalf("%s by id: %d %s", name, c, b)
		}
	}
	check("Item")
	check("Alias")
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+item, nil)
	check("Alias")
}

// B (1): a source restricted and then purged with its folder stays out of
// readers' reach: the outputs that used it are locked.
func TestTransformFrozenSourceRestrictedThenPurged(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	settle(f, f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string))
	path := "/api/v1/files/n/" + pub + "/Item/preview/a.txt"
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", path, nil)
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.src, nil)
	f.h.expect(204, "DELETE", "/api/v1/trash/"+f.src, nil)
	f.reader.expect(404, "GET", path, nil)
	f.reader.expect(404, "GET", "/api/v1/resolve?path=/Release/Item/preview", nil)
	if kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children?publication="+pub, nil)); kids["preview"] != nil {
		t.Fatal(kids)
	}
	// A locked output stays readable by the frozen folder's managers.
	if got := string(f.h.fetch(path)); got != "FIRST" {
		t.Fatal(got)
	}
	f.h.ok("POST", "/api/v1/nodes/"+pub+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": "manager"})
	if got := string(f.reader.fetch(path)); got != "FIRST" {
		t.Fatal(got)
	}
}

// B (2): a source moved into a restricted folder and then trashed is judged
// where it is now, before and after it is purged.
func TestTransformFrozenSourceMovedThenTrashed(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	vault := f.h.mkdir(f.h.root(), "Vault")
	f.h.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	fakeInlineWorker(f.env, nil)
	settle(f, f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string))
	path := "/api/v1/files/n/" + pub + "/Item/preview/a.txt"
	if got := string(f.reader.fetch(path)); got != "FIRST" {
		t.Fatal(got)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.file, map[string]any{"parent_id": vault})
	f.reader.expect(404, "GET", path, nil)
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.file, nil)
	f.reader.expect(404, "GET", path, nil)
	f.h.expect(204, "DELETE", "/api/v1/trash/"+f.file, nil)
	f.reader.expect(404, "GET", path, nil)
}

// C: a freeze that fails after capture releases everything it holds; the
// folder shows live results and can be frozen again.
func TestTransformFailedFreezeReleases(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	f.h.upload(f.src, "b.txt", "text/plain", []byte("b"))
	// Nothing builds until the capture is complete and the ceiling lowered.
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.exec("DELETE FROM transform_workers")
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	untilPhase(f, id, "advance")
	f.svc.FreezeMaxOutputs = 1
	got := settle(f, id)
	fakeInlineWorker(f.env, nil)
	if got["state"] != "failed" || !strings.Contains(got["error"].(string), "outputs") {
		t.Fatal(got)
	}
	for _, table := range []string{"transform_freeze_rules", "transform_frozen", "transform_freeze_keys", "transform_freeze_reach", "transform_freeze_sources", "transform_publication_entries"} {
		if n := f.count("SELECT count(*) FROM "+table+" WHERE freeze_id=$1", id); n != 0 {
			t.Fatalf("%s holds %d rows", table, n)
		}
	}
	// Live results on every surface.
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview", nil)
	if n["frozen"] == true {
		t.Fatal(n)
	}
	if got := string(f.reader.fetch("/api/v1/files/n/" + pub + "/Item/preview/a.txt")); got != "SECOND" {
		t.Fatal(got)
	}
	d := f.dav(f.reader.tokenFor("failed", nil))
	if b, _ := d.expect(200, "GET", "/dav/Release/Item/preview/a.txt", nil, nil); string(b) != "SECOND" {
		t.Fatal(string(b))
	}
	// The record stays, and a retry or a new freeze is allowed.
	f.svc.FreezeMaxOutputs = 0
	if v := f.h.ok("POST", freezes+"/"+id+"/retry", nil); v["state"] != "building" || v["error"] != nil {
		t.Fatal(v)
	}
	if v := settle(f, id); v["state"] != "ready" {
		t.Fatal(v)
	}
	if got := string(f.reader.fetch("/api/v1/files/n/" + pub + "/Item/preview/a.txt")); got != "SECOND" {
		t.Fatal(got)
	}
	f.h.expect(409, "POST", freezes, freezeOf(pub))
	f.h.expect(204, "DELETE", freezes+"/"+id, nil)
	f.svc.FreezeMaxOutputs = 1
	again := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	if v := settle(f, again); v["state"] != "failed" {
		t.Fatal(v)
	}
	// The failed record doesn't block a new freeze; its folder's managers
	// may delete it.
	f.svc.FreezeMaxOutputs = 0
	if v := settle(f, f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)); v["state"] != "ready" {
		t.Fatal(v)
	}
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.reader.user["id"].(string), map[string]any{"capabilities": map[string]bool{"manage_transforms": true}})
	f.reader.expect(403, "DELETE", freezes+"/"+again, nil)
	f.h.ok("POST", "/api/v1/nodes/"+pub+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": "manager"})
	f.reader.expect(204, "DELETE", freezes+"/"+again, nil)
}

// D: ?publication= never turns a readable folder into a 404.
func TestTransformPublicationParamFallsBack(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	q := "?publication=" + pub
	state := func(want string) {
		t.Helper()
		n := f.reader.ok("GET", "/api/v1/nodes/"+f.item+q, nil)["node"].(map[string]any)
		if n["publication_state"] != want || n["publication"] != nil {
			t.Fatalf("want %s: %v", want, n)
		}
		kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children"+q, nil))
		if kids["preview"] == nil || kids["preview"]["frozen"] == true {
			t.Fatal(kids)
		}
	}
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	state("building")
	f.h.expect(204, "DELETE", freezes+"/"+id, nil)
	state("gone")
	id = f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	f.exec("UPDATE transform_freezes SET created_by=NULL WHERE id=$1", id)
	runFreezes(f)
	state("gone")
	// A folder that isn't frozen, or isn't in the publication, is live too.
	state2 := f.reader.ok("GET", "/api/v1/nodes/"+f.item+"?publication="+f.h.mkdir(f.h.root(), "Elsewhere"), nil)["node"].(map[string]any)
	if state2["publication_state"] != "gone" {
		t.Fatal(state2)
	}
}

// E: a real subfolder of a frozen folder opened by id shows the frozen
// results, as the same path does on the mount and WebDAV.
func TestTransformFrozenSubfolderByID(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	settle(f, f.h.expect(201, "POST", freezes, freezeOf(f.rule["anchor_id"].(string)))["id"].(string))
	frozen := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil))
	if kids["preview"] == nil || kids["preview"]["id"] != frozen || kids["preview"]["frozen"] != true {
		t.Fatal(kids)
	}
	files := byName(f.reader.ok("GET", "/api/v1/nodes/"+frozen+"/children", nil))
	if c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+files["a.txt"]["id"].(string)+"/download", nil, nil); c != 200 || string(b) != "FIRST" {
		t.Fatal(c, string(b))
	}
}

// F: a rule that errors is retried later with back-off; the others go on.
func TestTransformFreezeRuleIsolation(t *testing.T) {
	f := transformReadFixture(t)
	lib := f.rule["anchor_id"].(string)
	other := f.h.mkdir(lib, "Other")
	f.h.upload(f.h.mkdir(other, "source"), "a.txt", "text/plain", []byte("other"))
	bad, good := f.item, other
	if other < bad {
		bad, good = other, f.item
	}
	// The bad item's captured rule can't be read back.
	f.exec(`CREATE FUNCTION test_break_rule() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN IF NEW.item_id='` + bad + `' THEN NEW.snapshot='{"Plan":5}'; END IF; RETURN NEW; END $$`)
	f.exec("CREATE TRIGGER test_break_rule BEFORE INSERT ON transform_freeze_rules FOR EACH ROW EXECUTE FUNCTION test_break_rule()")
	fakeInlineWorker(f.env, nil)
	id := f.h.expect(201, "POST", freezes, freezeOf(lib))["id"].(string)
	untilPhase(f, id, "advance")
	for range 5 {
		runFreezes(f)
		time.Sleep(20 * time.Millisecond)
	}
	if n := f.count("SELECT count(*) FROM transform_freeze_rules WHERE freeze_id=$1 AND item_id=$2 AND complete", id, good); n != 1 {
		t.Fatal("the good rule never completed")
	}
	if n := f.count("SELECT count(*) FROM transform_freeze_rules WHERE freeze_id=$1 AND item_id=$2 AND NOT complete AND last_error IS NOT NULL AND retry_at>now()", id, bad); n != 1 {
		t.Fatal("the failing rule has no back-off")
	}
	if v := f.h.ok("GET", freezes+"/"+id, nil); v["state"] != "building" {
		t.Fatal(v)
	}
}

// H: the manifest writes nothing; a publication listing records only what
// it returns, never revisits a folder on its path, and is capped per freeze.
func TestTransformMountPublicationEntriesBounded(t *testing.T) {
	f := transformReadFixture(t)
	// Release/S -> X; X/inner/U -> P, and P holds X.
	p := f.h.mkdir(f.h.root(), "P")
	x := f.h.mkdir(p, "X")
	inner := f.h.mkdir(x, "inner")
	f.h.expect(201, "POST", "/api/v1/nodes/"+inner+"/shortcuts", map[string]any{"target_id": p, "name": "U"})
	pub := f.h.mkdir(f.h.root(), "Release")
	f.h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": x, "name": "S"})
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	fakeInlineWorker(f.env, nil)
	settle(f, id)
	// Capture's paths don't revisit X through P either.
	if n := f.count("SELECT count(*) FROM transform_freeze_reach WHERE freeze_id=$1 AND node_id=$2", id, x); n != 1 {
		t.Fatal("paths to X:", n)
	}
	m := f.linkMount(f.reader, "ENTRIES", true)
	manifest := entries(m.ok("GET", "/api/mount/v1/manifest", nil))
	if n := f.count("SELECT count(*) FROM transform_publication_entries"); n != 0 {
		t.Fatalf("the manifest wrote %d entries", n)
	}
	s := manifest["/Release/S"]
	if s == nil || s["publication"] != pub {
		t.Fatal(s)
	}
	inX := mountList(t, m, "/api/mount/v1/publication/"+s["id"].(string))
	inInner := mountList(t, m, "/api/mount/v1/publication/"+inX["inner"]["id"].(string))
	inP := mountList(t, m, "/api/mount/v1/publication/"+inInner["U"]["id"].(string))
	if inP["X"] != nil {
		t.Fatal("a path revisited a folder already on it:", inP)
	}
	if n := f.count("SELECT count(*) FROM transform_publication_entries WHERE freeze_id=$1", id); n != 2 {
		t.Fatal(n)
	}
	f.svc.PublicationEntriesMax = 2
	if code, body, _ := m.mountRequest("GET", "/api/mount/v1/publication/"+inX["inner"]["id"].(string), nil); code != 200 {
		t.Fatal("listing what is already recorded:", code, body)
	}
	f.exec("DELETE FROM transform_publication_entries WHERE freeze_id=$1 AND cardinality(path)=3", id)
	f.svc.PublicationEntriesMax = 1
	if code, body, _ := m.mountRequest("GET", "/api/mount/v1/publication/"+inX["inner"]["id"].(string), nil); code != 507 || !strings.Contains(body, "publication") {
		t.Fatal(code, body)
	}
	if v := f.h.ok("GET", freezes+"/"+id, nil); !strings.Contains(v["problem"].(string), "more than 1 ") {
		t.Fatal(v)
	}
}

// A: capture records at most so many paths; past that the freeze fails.
func TestTransformFreezeReachCap(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	f.svc.PublicationEntriesMax = 2
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	if v := settle(f, id); v["state"] != "failed" || !strings.Contains(v["error"].(string), "more than 2 paths") {
		t.Fatal(v)
	}
	if n := f.count("SELECT count(*) FROM transform_freeze_reach WHERE freeze_id=$1", id); n != 0 {
		t.Fatal(n)
	}
}

// Notes: freezing requires a sealed folder unless asked otherwise; "Frozen"
// is dated when the capture completed.
func TestTransformFreezeRequiresSeal(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	f.h.expect(422, "POST", freezes, map[string]any{"folder_id": pub})
	f.h.ok("POST", "/api/v1/nodes/"+pub+"/seal", nil)
	fakeInlineWorker(f.env, nil)
	id := f.h.expect(201, "POST", freezes, map[string]any{"folder_id": pub})["id"].(string)
	if n := f.h.ok("GET", "/api/v1/nodes/"+pub, nil)["node"].(map[string]any); n["frozen_at"] != nil {
		t.Fatal("frozen before the capture completed:", n)
	}
	v := settle(f, id)
	by, _ := v["created_by"].(map[string]any)
	if v["folder_path"] != "/Release" || by == nil || by["id"] != f.h.user["id"] || by["name"] == "" || v["captured_at"] == nil {
		t.Fatal(v)
	}
	var captured time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT captured_at FROM transform_freezes WHERE id=$1", id).Scan(&captured); err != nil {
		t.Fatal(err)
	}
	n := f.h.ok("GET", "/api/v1/nodes/"+pub, nil)["node"].(map[string]any)
	at, err := time.Parse(time.RFC3339Nano, n["frozen_at"].(string))
	if err != nil || !at.Equal(captured) {
		t.Fatal(n, captured, err)
	}
}
