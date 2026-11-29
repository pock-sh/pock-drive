package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// linkMount links a drive-app device for approver, read-only if asked.
func (e *env) linkMount(approver *client, machine string, readOnly bool) *client {
	e.t.Helper()
	app := e.anon()
	app.csrf = false
	l := app.expect(201, "POST", "/api/mount/v1/link", map[string]any{"client": "pock-drive-test", "machine": machine})
	approver.ok("POST", "/api/v1/device-links/"+l["user_code"].(string)+"/approve", map[string]any{"read_only": readOnly})
	tok := app.ok("POST", "/api/mount/v1/link/token", map[string]any{"device_code": l["device_code"]})
	return approver.withToken(tok["token"].(string))
}

// mountRequest sends a mount request with headers and returns status, body, headers.
func (c *client) mountRequest(method, path string, hdr map[string]string) (int, string, http.Header) {
	c.e.t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, method, c.e.ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+c.bear)
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func generatedListing(t *testing.T, m *client, id string) (map[string]map[string]any, string) {
	t.Helper()
	code, body, hd := m.mountRequest("GET", "/api/mount/v1/generated/"+id, nil)
	if code != 200 {
		t.Fatalf("generated listing %s: %d %s", id, code, body)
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
	return byName, hd.Get("ETag")
}

// TestTransformMountManifest: the manifest lists each item's generated
// folders (never their files), with stable ids, and its ETag follows the
// bindings.
func TestTransformMountManifest(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	mount := f.linkMount(f.reader, "READER-PC", false)

	boot := mount.ok("GET", "/api/mount/v1/bootstrap", nil)
	if caps := boot["capabilities"].(map[string]any); caps["generated"] != true {
		t.Fatalf("bootstrap capabilities: %v", caps)
	}
	if eps := boot["endpoints"].(map[string]any); !strings.HasSuffix(fmt.Sprint(eps["generated"]), "/api/mount/v1/generated/{id}") {
		t.Fatalf("bootstrap endpoints: %v", eps)
	}

	code, _, hdr := mount.get("/api/mount/v1/manifest", nil)
	if code != 200 {
		t.Fatal(code)
	}
	got := entries(mount.ok("GET", "/api/mount/v1/manifest", nil))
	preview := got["/Library/Item/preview"]
	folderID := f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	if preview == nil || preview["generated"] != true || preview["kind"] != "folder" || preview["writable"] != false ||
		preview["can_upload"] != false || preview["parent_id"] != f.item || preview["id"] != folderID || preview["size"] != float64(0) ||
		preview["version_id"] != nil {
		t.Fatalf("generated folder entry: %v (paths %v)", preview, keysOf(got))
	}
	for p, e := range got {
		if strings.HasPrefix(p, "/Library/Item/preview/") {
			t.Fatalf("generated file in manifest: %s", p)
		}
		if p != "/Library/Item/preview" && e["generated"] != nil {
			t.Fatalf("real entry marked generated: %s %v", p, e)
		}
	}
	f.runs(0) // the manifest never builds

	// Stable across fetches; unchanged manifest is 304.
	etag := hdr.Get("ETag")
	if again := entries(mount.ok("GET", "/api/mount/v1/manifest", nil)); again["/Library/Item/preview"]["id"] != folderID {
		t.Fatalf("generated folder id changed: %v", again["/Library/Item/preview"])
	}
	if c, _, _ := mount.get("/api/mount/v1/manifest", map[string]string{"If-None-Match": etag}); c != 304 {
		t.Fatalf("unchanged manifest: %d", c)
	}

	// A new binding: a new folder and a new ETag. A generated folder inside a
	// generated folder is not listed.
	nested := map[string]any{}
	for k, v := range f.rule {
		nested[k] = v
	}
	g := copyGraph()
	g["outputs"] = []any{map[string]any{"path": "sub/{src.name}", "from": map[string]any{"node": "copy", "port": "out"}}}
	tr := f.h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Nested", "graph": g})
	nested["transform_id"], nested["folder_name"] = tr["id"], "nested"
	nb := f.h.expect(201, "POST", "/api/v1/transforms/bindings", nested)
	code, _, hdr2 := mount.get("/api/mount/v1/manifest", map[string]string{"If-None-Match": etag})
	if code != 200 || hdr2.Get("ETag") == etag {
		t.Fatalf("manifest after a new binding: %d %s", code, hdr2.Get("ETag"))
	}
	got = entries(mount.ok("GET", "/api/mount/v1/manifest", nil))
	if got["/Library/Item/nested"]["generated"] != true || got["/Library/Item/nested/sub"] != nil || got["/Library/Item/preview"]["id"] != folderID {
		t.Fatalf("nested binding: %v", keysOf(got))
	}

	// Turning a binding off removes its folder and changes the ETag.
	etag = hdr2.Get("ETag")
	nested["state"] = "off"
	f.h.ok("PUT", "/api/v1/transforms/bindings/"+nb["id"].(string), nested)
	code, _, hdr3 := mount.get("/api/mount/v1/manifest", map[string]string{"If-None-Match": etag})
	if code != 200 || hdr3.Get("ETag") == etag {
		t.Fatalf("manifest after turning a binding off: %d", code)
	}
	if got = entries(mount.ok("GET", "/api/mount/v1/manifest", nil)); got["/Library/Item/nested"] != nil || got["/Library/Item/preview"] == nil {
		t.Fatalf("binding off: %v", keysOf(got))
	}

	// A real child of the same name wins.
	clash := f.h.mkdir(f.item, "preview")
	if got = entries(mount.ok("GET", "/api/mount/v1/manifest", nil)); got["/Library/Item/preview"]["id"] != clash || got["/Library/Item/preview"]["generated"] != nil {
		t.Fatalf("clash: %v", got["/Library/Item/preview"])
	}
	f.h.ok("DELETE", "/api/v1/nodes/"+clash, nil)

	// Access: a reader who can't read the inputs doesn't get the folder.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	if got = entries(mount.ok("GET", "/api/mount/v1/manifest", nil)); got["/Library/Item/preview"] != nil || got["/Library/Item"] == nil {
		t.Fatalf("manifest without input access: %v", keysOf(got))
	}
	// outputs_public shows it again.
	f.rule["outputs_public"] = true
	f.setRule()
	if got = entries(mount.ok("GET", "/api/mount/v1/manifest", nil)); got["/Library/Item/preview"]["id"] != folderID {
		t.Fatalf("outputs_public: %v", keysOf(got))
	}
}

// TestTransformMountListing: a generated folder's entries are listed through
// the mount without building, with offline flags and a strong ETag.
func TestTransformMountListing(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	mount := f.linkMount(f.reader, "READER-PC", false)
	folder := entries(mount.ok("GET", "/api/mount/v1/manifest", nil))["/Library/Item/preview"]["id"].(string)

	list, etag := generatedListing(t, mount, folder)
	a := list["a.txt"]
	if len(list) != 1 || a == nil || a["id"] != f.ref || a["kind"] != "file" || a["size"] != float64(5) || a["size_exact"] != false ||
		a["state"] != "not_built" || a["offline"] != true || a["result_key"] == "" || a["result_key"] == nil || a["modified"] == nil {
		t.Fatalf("listing: %v", list)
	}
	if !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") {
		t.Fatalf("listing etag: %q", etag)
	}
	if c, _, _ := mount.mountRequest("GET", "/api/mount/v1/generated/"+folder, map[string]string{"If-None-Match": etag}); c != 304 {
		t.Fatalf("unchanged listing: %d", c)
	}
	f.runs(0) // listing never builds

	// Reading builds; the listing then has the exact size and a new ETag.
	if c, body, _ := mount.mountRequest("GET", "/api/mount/v1/nodes/"+f.ref+"/content", nil); c != 200 || body != "FIRST" {
		t.Fatalf("content: %d %s", c, body)
	}
	list, etag2 := generatedListing(t, mount, folder)
	if a := list["a.txt"]; a["state"] != "built" || a["offline"] != false || a["size_exact"] != true || a["size"] != float64(5) || etag2 == etag {
		t.Fatalf("built listing: %v %s", a, etag2)
	}

	// Sub-folders are listed and listable the same way.
	g := copyGraph()
	g["outputs"] = []any{map[string]any{"path": "sub/{src.name}", "from": map[string]any{"node": "copy", "port": "out"}}}
	tr := f.h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Nested", "graph": g})
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": f.rule["anchor_id"], "pattern": "*",
		"transform_id": tr["id"], "folder_name": "nested"})
	nested := entries(mount.ok("GET", "/api/mount/v1/manifest", nil))["/Library/Item/nested"]["id"].(string)
	top, _ := generatedListing(t, mount, nested)
	sub := top["sub"]
	if len(top) != 1 || sub == nil || sub["kind"] != "folder" || sub["offline"] != false {
		t.Fatalf("nested listing: %v", top)
	}
	inner, _ := generatedListing(t, mount, sub["id"].(string))
	// Its one step is the copy already built for "preview": shared, so built.
	if inner["a.txt"] == nil || inner["a.txt"]["offline"] != false || inner["a.txt"]["state"] != "built" || len(inner) != 1 {
		t.Fatalf("sub-folder listing: %v", inner)
	}

	// Only generated folders: real folders, generated files and unknown ids are 404.
	for _, id := range []string{f.item, f.ref, uuid.NewString()} {
		if c, body, _ := mount.mountRequest("GET", "/api/mount/v1/generated/"+id, nil); c != 404 {
			t.Fatalf("listing %s: %d %s", id, c, body)
		}
	}
	// A mount token only.
	f.reader.expect(401, "GET", "/api/mount/v1/generated/"+folder, nil)
	f.reader.withToken(f.reader.tokenFor("script", nil)).expect(403, "GET", "/api/mount/v1/generated/"+folder, nil)

	// Access is checked on every request: without the inputs it is 404.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	for _, id := range []string{folder, nested, sub["id"].(string)} {
		if c, _, _ := mount.mountRequest("GET", "/api/mount/v1/generated/"+id, nil); c != 404 {
			t.Fatalf("listing without access %s: %d", id, c)
		}
	}
}

// TestTransformMountContent: generated files are read through the mount
// content endpoint, building on read like the HTTP API.
func TestTransformMountContent(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	mount := f.linkMount(f.reader, "READER-PC", false)
	content := "/api/mount/v1/nodes/" + f.ref + "/content"

	// HEAD never builds.
	code, _, hd := mount.mountRequest("HEAD", content, nil)
	if code != 200 || hd.Get("ETag") != "" || hd.Get("Content-Length") != "" {
		t.Fatalf("HEAD not built: %d %v", code, hd)
	}
	f.runs(0)

	// ?version= is refused for generated ids.
	if c, body, _ := mount.mountRequest("GET", content+"?version="+uuid.NewString(), nil); c != 422 {
		t.Fatalf("version on a generated id: %d %s", c, body)
	}
	f.runs(0)

	code, body, hd := mount.mountRequest("GET", content, nil)
	want := fmt.Sprintf(`"r-%x"`, sha256.Sum256([]byte("FIRST")))
	if code != 200 || body != "FIRST" || hd.Get("ETag") != want || hd.Get("Content-Length") != "5" {
		t.Fatalf("GET: %d %s %v", code, body, hd)
	}
	f.runs(1)
	if c, body, h := mount.mountRequest("GET", content, map[string]string{"Range": "bytes=1-3"}); c != 206 || body != "IRS" || h.Get("Content-Range") != "bytes 1-3/5" {
		t.Fatalf("range: %d %s %v", c, body, h)
	}
	if c, _, _ := mount.mountRequest("GET", content, map[string]string{"Range": "bytes=0-1,3-4"}); c != 416 {
		t.Fatalf("multi-range: %d", c)
	}
	if c, _, _ := mount.mountRequest("GET", content, map[string]string{"If-None-Match": want}); c != 304 {
		t.Fatalf("If-None-Match: %d", c)
	}
	if c, _, h := mount.mountRequest("HEAD", content, nil); c != 200 || h.Get("ETag") != want || h.Get("Content-Length") != "5" {
		t.Fatalf("HEAD built: %d %v", c, h)
	}
	f.runs(1)

	// Saves aimed at a generated folder are refused as read-only.
	folder := entries(mount.ok("GET", "/api/mount/v1/manifest", nil))["/Library/Item/preview"]["id"].(string)
	for _, conflict := range []string{"fail", "new_version"} {
		code, b, _ := mount.do("POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": "a.txt", "size": 1, "mime": "text/plain", "conflict": conflict})
		if code != 403 || !strings.Contains(string(b), "read-only") {
			t.Fatalf("upload into a generated folder (%s): %d %s", conflict, code, b)
		}
	}
	if code, b, _ := mount.do("POST", "/api/v1/uploads", map[string]any{"parent_id": f.ref, "name": "x.txt", "size": 1, "mime": "text/plain", "conflict": "fail"}); code != 403 || !strings.Contains(string(b), "read-only") {
		t.Fatalf("upload under a generated file: %d %s", code, b)
	}
	// Mount tokens may not build everything.
	if code, b, _ := mount.do("POST", f.build, nil); code != 403 {
		t.Fatalf("build-all from a mount token: %d %s", code, b)
	}

	// A read-only device reads, and so builds.
	ro := f.linkMount(f.reader, "READER-RO", true)
	if boot := ro.ok("GET", "/api/mount/v1/bootstrap", nil); boot["read_only"] != true || boot["capabilities"].(map[string]any)["generated"] != true {
		t.Fatalf("read-only bootstrap: %v", boot)
	}
	f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": "!"}}
	f.setRule()
	if c, body, _ := ro.mountRequest("GET", content, nil); c != 200 || body != "FIRST!" {
		t.Fatalf("read-only device read: %d %s", c, body)
	}
	f.runs(2)
	if code, b, _ := ro.do("POST", f.build, nil); code != 403 {
		t.Fatalf("build-all from a read-only mount token: %d %s", code, b)
	}
	f.runs(2)

	// Access on every read: 404 once the inputs are restricted.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	for _, m := range []string{"GET", "HEAD"} {
		if c, _, _ := mount.mountRequest(m, content, nil); c != 404 {
			t.Fatalf("%s without access: %d", m, c)
		}
	}
	if c, _, _ := mount.mountRequest("GET", content+"?version="+uuid.NewString(), nil); c != 404 {
		t.Fatalf("version without access: %d", c)
	}
}

// TestTransformMountMiss: a miss follows on_miss (503 with Retry-After), a
// failed build is 502 and the per-actor cap is 429, as in the HTTP API.
func TestTransformMountMiss(t *testing.T) {
	f := transformReadFixture(t)
	mount := f.linkMount(f.reader, "READER-PC", false)
	content := "/api/mount/v1/nodes/" + f.ref + "/content"

	f.rule["on_miss"] = "fail"
	f.setRule()
	f.h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"transform_live_run_limit": 1})
	f.h.upload(f.src, "b.txt", "text/plain", []byte("b"))
	folder := entries(mount.ok("GET", "/api/mount/v1/manifest", nil))["/Library/Item/preview"]["id"].(string)
	list, _ := generatedListing(t, mount, folder)
	if list["b.txt"] == nil {
		t.Fatalf("listing: %v", list)
	}
	code, _, hd := mount.mountRequest("GET", content, nil)
	if code != 503 || hd.Get("Retry-After") == "" {
		t.Fatalf("on_miss fail: %d %v", code, hd)
	}
	f.runs(1)
	if code, _, hd := mount.mountRequest("GET", "/api/mount/v1/nodes/"+list["b.txt"]["id"].(string)+"/content", nil); code != 429 || hd.Get("Retry-After") == "" {
		t.Fatalf("over the live-run cap: %d %v", code, hd)
	}
	f.runs(1)

	// A failed build is 502, HEAD included, and starts nothing in back-off.
	f.exec(`UPDATE transform_runs SET state='failed',error='bad input',finished_at=now()`)
	var key string
	if err := f.pool.QueryRow(f.ctx, `SELECT key FROM transform_step_runs LIMIT 1`).Scan(&key); err != nil {
		// The run never reached a worker: record the failure on its first step.
		var plan []byte
		if err := f.pool.QueryRow(f.ctx, `SELECT plan FROM transform_runs LIMIT 1`).Scan(&plan); err != nil {
			t.Fatal(err)
		}
		var p inlinePlan
		if err := json.Unmarshal(plan, &p); err != nil {
			t.Fatal(err)
		}
		key = p.Steps[0].Key
		f.exec(`INSERT INTO transform_failures(key,step_id,error,retry_after) VALUES ($1,$2,'bad input',now()+interval '1 hour')`, key, p.Steps[0].ID)
	}
	f.exec(`UPDATE jobs SET status='failed' WHERE kind='transform.inline'`)
	for _, m := range []string{"GET", "HEAD"} {
		if code, _, _ := mount.mountRequest(m, content, nil); code != 502 {
			t.Fatalf("%s failed build: %d", m, code)
		}
	}
	f.runs(1)
}

// TestTransformMountManifestBound: generated folders of 300 items under 3
// bindings add a fixed number of queries to the manifest, not one per item.
func TestTransformMountManifestBound(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	for _, q := range []string{
		`INSERT INTO nodes(id,parent_id,kind,name) SELECT gen_random_uuid(),$1,'folder','item-'||i FROM generate_series(1,300) i`,
		`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.parent_id=$1`,
		`INSERT INTO node_paths SELECT id,id,0 FROM nodes WHERE parent_id=$1`,
	} {
		if _, err := e.pool.Exec(e.ctx, q, lib); err != nil {
			t.Fatal(err)
		}
	}
	user, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.pool.PG().Config()
	counter := new(listingQueries)
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := *e.svc
	svc.DB = db.WrapPG(pool)
	a := core.Actor{User: user, Scope: &core.TokenScope{TokenID: uuid.New(), Kind: "mount"}, Channel: "mount"}
	manifest := func() (*core.Manifest, int64) {
		t.Helper()
		counter.reset()
		m, err := svc.BuildManifest(context.Background(), a)
		if err != nil {
			t.Fatal(err)
		}
		return m, counter.n.Load()
	}
	base, baseQueries := manifest()

	graph := copyGraph()
	graph["inputs"] = map[string]any{"src": map[string]any{"match": "source/*", "min": 0, "kind": "any"}}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": graph})
	for i := range 3 {
		h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": fmt.Sprintf("gen%d", i)})
	}
	m, queries := manifest()
	generated := 0
	for _, e := range m.Entries {
		if e.Generated {
			generated++
		}
	}
	if generated != 900 || len(m.Entries) != len(base.Entries)+900 {
		t.Fatalf("entries: %d generated, %d total (base %d)", generated, len(m.Entries), len(base.Entries))
	}
	if queries-baseQueries > 10 {
		t.Fatalf("generated folders cost %d queries (base %d)", queries-baseQueries, baseQueries)
	}
	t.Logf("manifest: %d queries without bindings, %d with 900 generated folders", baseQueries, queries)
	again, _ := manifest()
	if again.ETag != m.ETag {
		t.Fatal("manifest ETag unstable")
	}
}
