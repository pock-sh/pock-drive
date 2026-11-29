package e2e

import (
	"context"
	"errors"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

func TestTransformBindingValue(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	e.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,0,settings}',
		'{"properties":{"max_px":{"type":"integer","maximum":8192}}}')`)
	h := e.as(admin)
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})
	b := map[string]any{"anchor_id": h.root(), "pattern": "*", "folder_name": "out", "transform_id": tr["id"],
		"settings": map[string]any{"copy": map[string]any{"max_px": 99999}}}
	for _, suffix := range []string{"/preview", ""} {
		got := h.expect(422, "POST", "/api/v1/transforms/bindings"+suffix, b)
		if !problemSays(got, "maximum") {
			t.Fatalf("override problems: %v", got)
		}
	}
}

func TestTransformUnknownOverride(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["settings"] = map[string]any{"copy": map[string]any{"typo": 4}}
	got := f.h.expect(422, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
	if !problemSays(got, "typo") {
		t.Fatalf("problems: %v", got)
	}
}

func TestGeneratedFailedPlan(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	graph := copyGraph()
	graph["outputs"].([]any)[0].(map[string]any)["path"] = "{src.stem}.out"
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": graph})
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	src := h.mkdir(item, "source")
	h.upload(src, "same.txt", "text/plain", []byte("text"))
	target := h.upload(item, "other.png", "image/png", []byte("image"))
	h.expect(201, "POST", "/api/v1/nodes/"+src+"/shortcuts", map[string]any{"target_id": target["id"], "name": "same.png"})
	b := map[string]any{"anchor_id": lib, "pattern": "*", "folder_name": "out", "transform_id": tr["id"]}
	pv := h.ok("POST", "/api/v1/transforms/bindings/preview", b)
	if fs := list(pv["failures"]); len(fs) != 1 || !problemSays(fs[0], "same.out") {
		t.Errorf("preview: %v", pv)
	}
	h.expect(201, "POST", "/api/v1/transforms/bindings", b)
	for _, c := range []*client{e.as(member), h} {
		id := e.childID(c, item, "out")
		g := c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["generated"].(map[string]any)
		msg, _ := g["error"].(string)
		if g["state"] != "failed" || c == h && !strings.Contains(msg, "same.out") || c != h && msg != "This folder's rule doesn't fit these files" {
			t.Errorf("folder: %v", g)
		}
		if files := list(c.ok("GET", "/api/v1/nodes/"+id+"/children", nil)["items"]); len(files) != 0 {
			t.Errorf("children: %v", files)
		}
	}
	for _, path := range []string{"", "?path=out"} {
		counts := h.expect(202, "POST", "/api/v1/transforms/items/"+item+"/build"+path, nil)
		if counts["failed"] != float64(1) || counts["remaining"] != float64(0) || counts["started"] != float64(0) {
			t.Error(counts)
		}
	}
	items := list(h.ok("GET", "/api/v1/transforms/items/"+item, nil)["items"])
	if len(items) != 1 || !strings.Contains(items[0]["error"].(string), "same.out") {
		t.Fatalf("items: %v", items)
	}
}

func TestTransformPartialBuild(t *testing.T) {
	f := transformReadFixture(t)
	key := f.state("not_built")["result_key"]
	f.exec(`INSERT INTO transform_failures(key,step_id,error,retry_after) VALUES($1,'upper','failed',now()+interval '1 hour')`, key)
	f.h.upload(f.src, "b.txt", "text/plain", []byte("b"))
	for _, started := range []float64{1, 0} {
		r := f.h.expect(202, "POST", f.build, nil)
		if r["started"] != started || r["remaining"] != float64(0) || r["failed"] != float64(1) {
			t.Fatal(r)
		}
	}
	f.runs(1)
}

func TestTransformRunAnchorAccess(t *testing.T) {
	f := transformReadFixture(t)
	ch := grantTransforms(f.env, f.h, member)
	f.h.expect(202, "POST", f.build, nil)
	const runs = "/api/v1/transforms/runs"
	id := list(ch.ok("GET", runs, nil)["items"])[0]["id"].(string)
	route := runs + "/" + id
	ch.ok("GET", route, nil)
	fakeInlineWorker(f.env, func(context.Context, inlineStep) error { return errors.New("bad source") })
	f.h.expect(502, "GET", f.download, nil)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.rule["anchor_id"].(string), map[string]any{"restricted": true})
	for i := 0; i < 2; i++ {
		if i == 1 {
			f.h.expect(204, "DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
		}
		if got := list(ch.ok("GET", runs, nil)["items"]); len(got) != 0 {
			t.Errorf("hidden run in list: %v", got)
		}
		ch.expect(404, "GET", route, nil)
		ch.expect(404, "POST", route+"/retry", nil)
		f.h.ok("GET", route, nil)
	}
	r := f.h.expect(409, "POST", route+"/retry", nil)
	if !strings.Contains(r["message"].(string), "binding") {
		t.Error(r)
	}
	var failures int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_failures WHERE retry_after>now()").Scan(&failures); err != nil || failures != 1 {
		t.Fatal("back-off after retry", failures, err)
	}
}

func TestTransformNeverArchive(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	e.siteArchiveDays(5, 0)
	lib := h.mkdir(h.root(), "ArchiveLibrary")
	item := h.mkdir(lib, "Item")
	// Go simple-folds the long s to s when matching transform inputs.
	src := h.mkdir(item, "ſource")
	deps := h.mkdir(src, "more")
	other := h.mkdir(lib, "other")
	file := func(parent, name string) string {
		return h.upload(parent, name, "application/octet-stream", randomBytes(200<<10))["id"].(string)
	}
	original := file(deps, "map.PNG")
	target := file(other, "external.bin")
	h.expect(201, "POST", "/api/v1/nodes/"+src+"/shortcuts", map[string]any{"target_id": target, "name": "alias.jpg"})
	unmatched := file(src, "notes.txt")
	g := copyGraph()
	g["inputs"].(map[string]any)["src"].(map[string]any)["match"] = "source/**/*.{png,jpg}"
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Protection", "graph": g})
	b := map[string]any{"anchor_id": lib, "pattern": "{Item,Other}", "folder_name": "out", "transform_id": tr["id"], "never_archive": true}
	bid := h.expect(201, "POST", "/api/v1/transforms/bindings", b)["id"].(string)
	e.exec(`UPDATE versions SET ready_at=now()-interval '10 days'`)
	e.exec(`UPDATE nodes SET read_at=now()-interval '10 days' WHERE kind='file'`)
	due := func(want int) {
		t.Helper()
		if n, err := e.svc.ArchiveDue(e.ctx); err != nil || n != want {
			t.Fatalf("ArchiveDue = %d,%v; want %d", n, err, want)
		}
	}
	due(1)
	for id, want := range map[string]bool{original: false, target: false, unmatched: true} {
		var tiered bool
		if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS(SELECT FROM object_tiers t JOIN versions v USING(object_key) WHERE v.node_id=$1)`, id).Scan(&tiered); err != nil || tiered != want {
			t.Fatal(id, tiered, err)
		}
	}
	b["state"] = "off"
	h.ok("PUT", "/api/v1/transforms/bindings/"+bid, b)
	due(2)
}

func TestTransformRetention(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["keep_days"] = 2
	f.setRule()
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	key := f.state("built")["result_key"]
	f.rule["folder_name"] = "also"
	f.rule["keep_days"] = 7
	second := f.h.expect(201, "POST", "/api/v1/transforms/bindings", f.rule)["id"].(string)
	alias := f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/also/a.txt", nil)["id"].(string)
	f.reader.expect(200, "GET", "/api/v1/nodes/"+alias+"/download", nil)
	f.exec(`CREATE FUNCTION reject_binding_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'cache hit rewrote recorded bindings'; END $$`)
	f.exec(`CREATE TRIGGER reject_binding_write BEFORE INSERT OR UPDATE ON transform_result_bindings
		FOR EACH STATEMENT EXECUTE FUNCTION reject_binding_write()`)
	f.reader.expect(200, "GET", "/api/v1/nodes/"+alias+"/download", nil)
	f.runs(1)
	reap := func(want int) {
		t.Helper()
		if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_results").Scan(&n); err != nil || n != want {
			t.Fatalf("results = %d, %v; want %d", n, err, want)
		}
	}
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '5 days'`)
	reap(2) // the cached binding protects the entire chain
	f.exec(`UPDATE transform_bindings SET keep_days=NULL WHERE id=$1`, second)
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '15 days'`)
	reap(2)
	f.exec(`UPDATE transform_bindings SET state='off' WHERE id=$1`, second)
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '1 day' WHERE key=$1`, key)
	reap(1)
	f.exec(`UPDATE transform_results SET created_at=now()-interval '5 days',last_read_at=NULL`)
	f.exec(`UPDATE transform_runs SET state='running'`)
	reap(1) // the worker may still need a step in its plan
	f.exec(`UPDATE transform_runs SET state='done'`)
	reap(0)
}

func TestTransformSharedObjectEviction(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["keep_days"] = 2
	f.setRule()
	// Both steps publish identical bytes under different step keys.
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("IDENTICAL"))
	fakeInlineWorker(f.env, nil)
	f.read("IDENTICAL")
	key := f.state("built")["result_key"]
	var object string
	if err := f.pool.QueryRow(f.ctx, "SELECT object_key FROM transform_objects").Scan(&object); err != nil {
		t.Fatal(err)
	}
	reap := func(results, objects int) {
		t.Helper()
		if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
			t.Fatal(err)
		}
		var r, o int
		if err := f.pool.QueryRow(f.ctx, "SELECT (SELECT count(*) FROM transform_results),(SELECT count(*) FROM transform_objects)").Scan(&r, &o); err != nil || r != results || o != objects {
			t.Fatalf("results/objects = %d/%d, %v; want %d/%d", r, o, err, results, objects)
		}
		_, err := f.svc.Blob.Size(f.ctx, object)
		if objects == 1 && err != nil || objects == 0 && !errors.Is(err, blob.ErrNotFound) {
			t.Fatalf("object lookup: %v", err)
		}
	}
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '3 days' WHERE key<>$1`, key)
	f.exec(`UPDATE transform_objects SET created_at=now()-interval '2 hours'`)
	reap(1, 1)
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '3 days'`)
	f.svc.URLTTL = 3 * time.Hour
	reap(0, 1)
	f.exec(`UPDATE transform_objects SET unreferenced_since=now()-interval '2 hours'`)
	reap(0, 1)
	f.exec(`UPDATE transform_objects SET unreferenced_since=now()-interval '4 hours'`)
	reap(0, 0)
	// A previous attempt might already have removed the blob.
	f.exec(`INSERT INTO transform_object_deletes(sha256,object_key) VALUES('already-gone',$1)`, object)
	reap(0, 0)
	// An interrupted delete must not remove a subsequently republished hash.
	f.exec(`INSERT INTO transform_object_deletes(sha256,object_key) VALUES($1,$2)`, path.Base(object), object)
	f.read("IDENTICAL")
	reap(2, 1)
}

func TestTransformRetentionJoinedBuild(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["keep_days"] = 1
	f.setRule()
	f.h.expect(202, "POST", f.build, nil)
	f.rule["folder_name"] = "second"
	f.rule["keep_days"] = 7
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", f.rule)
	f.h.expect(202, "POST", f.build+"?path=second", nil)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	f.runs(1)
	f.exec(`UPDATE transform_results SET last_read_at=now()-interval '2 days'`)
	if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.state("built")
}

func TestTransformPreviewChangedManifest(t *testing.T) {
	f := transformReadFixture(t)
	// This graph's second operation has become incompatible with the saved
	// node. The binding is valid and the preview should identify the item.
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,settings}',
		'{"properties":{"new_setting":{"type":"string"}},"required":["new_setting"]}')`)
	for _, overrides := range []map[string]any{{}, {"copy": map[string]any{"quality": 1}}} {
		f.rule["settings"] = overrides
		got := f.h.ok("POST", "/api/v1/transforms/bindings/preview", f.rule)
		fs := list(got["failures"])
		if len(fs) != 1 || fs[0]["item_id"] != f.item || !problemSays(fs[0], "new_setting") {
			t.Fatal(got)
		}
	}
}
