package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGeneratedListing(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h, reader := e.as(admin), e.as(member)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	src := h.mkdir(item, "source")
	h.upload(src, "a.txt", "text/plain", []byte("source bytes"))
	h.mkdir(item, "A")
	h.mkdir(item, "B")
	sibling := h.mkdir(lib, "Empty")
	other := h.mkdir(lib, "Other")
	h.upload(h.mkdir(other, "source"), "b.txt", "text/plain", []byte("b"))
	graph := copyGraph()
	graph["outputs"] = []any{map[string]any{"path": "nested/{src.name}", "from": map[string]any{"node": "copy", "port": "out"}}}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": graph})
	bind := map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview"}
	const bindings = "/api/v1/transforms/bindings"
	b := h.expect(201, "POST", bindings, bind)
	children := func(c *client, id, query string) map[string]any {
		return c.ok("GET", "/api/v1/nodes/"+id+"/children"+query, nil)
	}
	resolve := "/api/v1/resolve?path=/Library/Item/preview"
	// Resolve from a cold start, without a list or ref for any generated ancestor.
	file := h.ok("GET", resolve+"/nested/a.txt", nil)
	fid := file["id"].(string)
	if h.ok("GET", resolve+"/nested/a.txt", nil)["id"] != fid {
		t.Fatal("unstable id")
	}
	detail := h.ok("GET", "/api/v1/nodes/"+fid, nil)
	var crumbs []string
	for _, seg := range list(detail["path"]) {
		crumbs = append(crumbs, seg["name"].(string))
	}
	if !slices.Equal(crumbs, []string{"Drive", "Library", "Item", "preview", "nested"}) {
		t.Fatalf("breadcrumb: %v", crumbs)
	}
	page1 := children(h, item, "?limit=2")
	if !slices.Equal(names(page1), []string{"A", "B"}) {
		t.Fatal("wrong first page")
	}
	page2 := children(h, item, "?limit=2&cursor="+url.QueryEscape(page1["next_cursor"].(string)))
	if !slices.Equal(names(page2), []string{"preview", "source"}) || page2["next_cursor"] != nil {
		t.Fatalf("second page: %v", page2)
	}
	folder := list(page2["items"])[0]
	gid := folder["id"].(string)
	meta := folder["generated"].(map[string]any)
	if meta["item_id"] != item || meta["binding_id"] != b["id"] || meta["path"] != "preview" || folder["parent_id"] != item {
		t.Fatalf("folder: %v", folder)
	}
	for _, n := range []map[string]any{folder, file} {
		for key, v := range n["can"].(map[string]any) {
			if v != (key == "read") {
				t.Fatalf("generated permissions: %v", n)
			}
		}
	}
	files := list(children(h, file["parent_id"].(string), "")["items"])
	if len(files) != 1 || files[0]["id"] != fid {
		t.Fatalf("declared files: %v", files)
	}
	g := files[0]["generated"].(map[string]any)
	if g["state"] != "not_built" || g["size_exact"] != false || g["built"] != false || g["result_key"] == "" || files[0]["size"] != float64(len("source bytes")) {
		t.Fatalf("unbuilt: %v", files)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A statement trigger also catches an upsert whose WHERE clause
	// suppresses the row update after acquiring a lock.
	exec(`CREATE FUNCTION reject_ref_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'generated_refs write during identical listing'; END $$`)
	exec(`CREATE TRIGGER reject_ref_write BEFORE INSERT OR UPDATE ON generated_refs
		FOR EACH STATEMENT EXECUTE FUNCTION reject_ref_write()`)
	children(h, file["parent_id"].(string), "")
	exec("DROP TRIGGER reject_ref_write ON generated_refs")
	exec("INSERT INTO transform_objects (sha256,object_key,size,mime) VALUES ('abc','transforms/objects/abc',31,'text/plain')")
	exec(`INSERT INTO transform_results (key,provider_id,digest,outputs) VALUES ($1,'test','test-digest-1','[{"name":"out","sha256":"abc","size":31,"mime":"text/plain"}]')`, g["result_key"])
	built := h.ok("GET", resolve+"/nested/a.txt", nil)
	m := built["generated"].(map[string]any)
	if m["state"] != "built" || m["built"] != true || m["size_exact"] != true || built["size"] != float64(31) {
		t.Fatalf("built: %v", built)
	}
	exec(`CREATE TRIGGER reject_ref_write BEFORE INSERT OR UPDATE ON generated_refs
		FOR EACH STATEMENT EXECUTE FUNCTION reject_ref_write()`)
	children(h, file["parent_id"].(string), "")
	exec("DROP TRIGGER reject_ref_write ON generated_refs")
	h.uploadOver(src, "a.txt", "text/plain", []byte("new"))
	changed := h.ok("GET", resolve+"/nested/a.txt", nil)
	m = changed["generated"].(map[string]any)
	if changed["id"] != fid || m["result_key"] == g["result_key"] || m["size_exact"] != false || changed["size"] != float64(31) {
		t.Fatalf("after new version: %v", changed)
	}
	bind["settings"] = map[string]any{"copy": map[string]any{"quality": 4}}
	h.ok("PUT", bindings+"/"+b["id"].(string), bind)
	over := h.ok("GET", resolve+"/nested/a.txt", nil)["generated"].(map[string]any)
	if over["result_key"] == m["result_key"] || over["size_exact"] != false {
		t.Fatalf("binding settings: %v", over)
	}
	if contains(names(children(h, sibling, "")), "preview") {
		t.Fatal("failed contract got a folder")
	}
	for _, op := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/uploads", map[string]any{"parent_id": gid, "name": "x", "size": 1}},
		{"PATCH", "/api/v1/nodes/" + fid, map[string]any{"name": "x"}},
		{"DELETE", "/api/v1/nodes/" + gid, nil},
		{"PATCH", "/api/v1/nodes/" + gid, map[string]any{"parent_id": other}},
		{"PATCH", "/api/v1/nodes/" + sibling, map[string]any{"parent_id": gid}},
	} {
		if msg := h.errOf(403, "forbidden", op.method, op.path, op.body); !strings.Contains(msg, "read-only") {
			t.Fatalf("refusal: %s", msg)
		}
	}
	for path, body := range map[string]any{"links": map[string]any{"mode": "view"}, "tags": map[string]any{"add": []string{"x"}}} {
		code, _, _ := h.do("POST", "/api/v1/nodes/"+fid+"/"+path, body)
		if code != 403 && code != 404 {
			t.Fatalf("%s returned %d", path, code)
		}
	}
	dav := e.dav(reader.tokenFor("Reader", nil))
	const davItem = "/dav/Library/Item/"
	for _, method := range []string{"COPY", "MOVE"} {
		code, body, _ := dav.do(method, davItem+"preview/nested/a.txt", nil, map[string]string{"Destination": e.ts.URL + davItem + "export.txt"})
		if code != 403 || !strings.Contains(string(body), "download instead") {
			t.Errorf("%s from generated folder: %d %s", method, code, body)
		}
	}
	if msg := h.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+fid, map[string]any{"parent_id": other}); !strings.Contains(msg, "download instead") {
		t.Errorf("move generated file: %s", msg)
	}

	if entries := dav.propfind(davItem+"preview/nested/", "1"); entries["a.txt"].Length != "31" {
		t.Fatalf("DAV declared file: %v", entries)
	}
	// An unreadable file outside the input contract doesn't hide the folder.
	private := h.upload(item, "notes.txt", "text/plain", []byte("private"))["id"].(string)
	h.ok("PATCH", "/api/v1/nodes/"+private, map[string]any{"restricted": true})
	reader.ok("GET", resolve, nil)
	// A matched shortcut also requires access to its target.
	target := h.upload(item, "notes2.txt", "text/plain", []byte("target"))["id"].(string)
	h.expect(201, "POST", "/api/v1/nodes/"+src+"/shortcuts", map[string]any{"target_id": target, "name": "alias.txt"})
	h.ok("PATCH", "/api/v1/nodes/"+target, map[string]any{"restricted": true})
	reader.expect(404, "GET", resolve, nil)
	h.ok("POST", "/api/v1/nodes/"+target+"/grants", map[string]any{"principal_type": "user", "principal_id": reader.user["id"], "role": "viewer"})
	reader.ok("GET", resolve+"/nested/alias.txt", nil)

	h.ok("PATCH", "/api/v1/nodes/"+src, map[string]any{"restricted": true})
	if contains(names(children(reader, item, "")), "preview") {
		t.Fatal("restricted source leaked")
	}
	reader.expect(404, "GET", resolve, nil)
	if _, leaked := dav.propfind(davItem, "1")["preview"]; leaked {
		t.Fatal("restricted source leaked over DAV")
	}
	dav.expect(404, "PROPFIND", davItem+"preview/", nil, map[string]string{"Depth": "0"})
	reader.expect(404, "GET", "/api/v1/nodes/"+fid, nil)
	bind["outputs_public"] = true
	h.ok("PUT", bindings+"/"+b["id"].(string), bind)
	if !contains(names(children(reader, item, "")), "preview") || reader.ok("GET", resolve+"/nested/a.txt", nil)["id"] != fid {
		t.Fatal("public output missing")
	}
	reader.ok("GET", "/api/v1/nodes/"+fid, nil)
	dav.propfind(davItem+"preview/nested/a.txt", "0")
	bind["pattern"], bind["state"] = "Item", "off"
	h.expect(201, "POST", bindings, bind)
	if contains(names(children(h, item, "")), "preview") || !contains(names(children(h, other, "")), "preview") {
		t.Fatal("sub-pattern off")
	}
	h.expect(404, "GET", "/api/v1/nodes/"+gid, nil)
	otherPath := "/api/v1/resolve?path=/Library/Other/preview"
	// The deeper anchor wins even against a more literal path above it.
	h.expect(201, "POST", bindings, map[string]any{"anchor_id": h.root(), "pattern": "Library/Other", "transform_id": tr["id"], "folder_name": "preview", "state": "off"})
	old := h.ok("GET", otherPath, nil)["id"].(string)
	real := h.mkdir(other, "Preview")
	if h.ok("GET", otherPath, nil)["id"] != real || contains(names(children(h, other, "")), "preview") {
		t.Fatal("real child lost clash")
	}
	h.expect(404, "GET", "/api/v1/nodes/"+old, nil)
}

type sourceQueryKey struct{}

type listingQueries struct{ n, bindings, sources, candidates atomic.Int64 }

func (q *listingQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.n.Add(1)
	sql := strings.ToUpper(data.SQL)
	if strings.Contains(sql, "TRANSFORM_BINDINGS") {
		q.bindings.Add(1)
	}
	if strings.Contains(sql, "DRIVE_READABLE(") {
		q.sources.Add(1)
		return context.WithValue(ctx, sourceQueryKey{}, true)
	}
	return ctx
}
func (q *listingQueries) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(sourceQueryKey{}) != nil {
		q.candidates.Add(data.CommandTag.RowsAffected())
	}
}
func (q *listingQueries) reset() {
	q.n.Store(0)
	q.bindings.Store(0)
	q.sources.Store(0)
	q.candidates.Store(0)
}

func TestGeneratedListingQueryBound(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	graph := copyGraph()
	graph["inputs"] = map[string]any{"src": map[string]any{"match": "source/*", "min": 0, "kind": "any"}}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": graph})
	for i := range 4 {
		h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": fmt.Sprintf("preview%d", i)})
	}
	for _, q := range []string{
		`INSERT INTO nodes(id,parent_id,kind,name) SELECT gen_random_uuid(),$1,'folder','item-'||i FROM generate_series(1,500) i`,
		`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.parent_id=$1`,
		`INSERT INTO node_paths SELECT id,id,0 FROM nodes WHERE parent_id=$1`,
	} {
		if _, err := e.pool.Exec(e.ctx, q, lib); err != nil {
			t.Fatal(err)
		}
	}
	var user core.User
	user.ID = uuid.MustParse(h.user["id"].(string))
	user.BaseRole = "admin"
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
	library := uuid.MustParse(lib)
	for _, scope := range []*core.TokenScope{nil, {Root: &library, ReadOnly: true}} {
		counter.n.Store(0)
		page, err := svc.Children(e.ctx, core.Actor{User: &user, Scope: scope}, library, core.ListOpts{Limit: 500})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 500 || counter.n.Load() > 35 {
			t.Fatalf("%d children, %d queries", len(page.Items), counter.n.Load())
		}
	}
}

func TestGeneratedSizeMigration(t *testing.T) {
	e := setup(t, "")
	var separate bool
	if err := e.pool.QueryRow(e.ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name='0029_generated_sizes.sql')").Scan(&separate); err != nil || separate {
		t.Fatalf("generated sizes should ship in 0028: separate migration %v, err %v", separate, err)
	}
	if _, err := e.pool.Exec(e.ctx, "SELECT last_size FROM generated_refs LIMIT 0"); err != nil {
		t.Fatal(err)
	}
}

// An unbuilt file is estimated from its built siblings, not its source: the
// same item first, then any item of the binding. The rule is named by its transform.
func TestGeneratedSizeEstimate(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	one, two := h.mkdir(lib, "One"), h.mkdir(lib, "Two")
	source := []byte(strings.Repeat("x", 1000))
	oneSrc := h.mkdir(one, "source")
	h.upload(oneSrc, "a.txt", "text/plain", source)
	h.upload(oneSrc, "b.txt", "text/plain", source)
	h.upload(h.mkdir(two, "source"), "c.txt", "text/plain", source)
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Text copies", "graph": copyGraph()})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview"})
	folder := func(item string) map[string]any {
		t.Helper()
		for _, n := range list(h.ok("GET", "/api/v1/nodes/"+item+"/children", nil)["items"]) {
			if n["name"] == "preview" {
				return n
			}
		}
		t.Fatal("no generated folder")
		return nil
	}
	sizes := func(item string) map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		for _, n := range list(h.ok("GET", "/api/v1/nodes/"+folder(item)["id"].(string)+"/children", nil)["items"]) {
			out[n["name"].(string)] = n["size"].(float64)
		}
		return out
	}
	if g := folder(one)["generated"].(map[string]any); g["binding_name"] != "Text copies" {
		t.Fatalf("rule name: %v", g)
	}
	if got := sizes(one); got["a.txt"] != 1000 || got["b.txt"] != 1000 {
		t.Fatalf("nothing built: %v", got)
	}
	built := h.ok("GET", "/api/v1/resolve?path=/Library/One/preview/a.txt", nil)["generated"].(map[string]any)
	for _, q := range []string{
		"INSERT INTO transform_objects (sha256,object_key,size,mime) VALUES ('estimate','transforms/objects/estimate',40,'text/plain')",
		`INSERT INTO transform_results (key,provider_id,digest,outputs) VALUES ($1,'test','test-digest-1','[{"name":"out","sha256":"estimate","size":40,"mime":"text/plain"}]')`,
	} {
		args := []any{}
		if strings.Contains(q, "$1") {
			args = append(args, built["result_key"])
		}
		if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	if got := sizes(one); got["a.txt"] != 40 || got["b.txt"] != 40 {
		t.Fatalf("same item: %v", got)
	}
	if got := sizes(two); got["c.txt"] != 40 {
		t.Fatalf("other item of the binding: %v", got)
	}
}

func TestGeneratedOpenLookups(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	source := h.mkdir(item, "source")
	h.upload(source, "a.txt", "text/plain", []byte("source"))
	graph := copyGraph()
	// Capture the producing step key before switching to open-only outputs.
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Open", "graph": graph})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview"})
	const resolve = "/api/v1/resolve?path=/Library/Item/preview/"
	declared := h.ok("GET", resolve+"a.txt", nil)
	e.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,0,outputs,0,set}','true')`)
	graph["outputs"] = []any{map[string]any{"path": "{src.stem}/", "from": map[string]any{"node": "copy", "port": "out"}}}
	h.ok("PUT", "/api/v1/transforms/"+tr["id"].(string), map[string]any{"name": "Open", "graph": graph})
	children := "/api/v1/nodes/" + declared["parent_id"].(string) + "/children"
	if n := names(h.ok("GET", children, nil)); len(n) != 0 {
		t.Fatalf("before build: %v", n)
	}
	dav := e.dav(h.tokenFor("Reader", nil))
	for _, probe := range []string{"desktop.ini", "missing.txt"} {
		code, _, _ := h.do("GET", resolve+probe, nil)
		davCode, _, _ := dav.do("PROPFIND", "/dav/Library/Item/preview/"+probe, nil, map[string]string{"Depth": "0"})
		if code != 404 || davCode != 404 {
			t.Errorf("%s probe: HTTP %d, DAV %d", probe, code, davCode)
		}
	}
	var refs int
	if err := e.pool.QueryRow(e.ctx, "SELECT count(*) FROM generated_refs WHERE item_id=$1", item).Scan(&refs); err != nil || refs != 2 {
		t.Errorf("after probes: %d refs, err %v", refs, err)
	}
	if _, err := e.pool.Exec(e.ctx, "INSERT INTO transform_objects(sha256,object_key,size) VALUES ('abc','transforms/objects/abc',3)"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO transform_results(key,provider_id,digest,outputs) VALUES($1,'test','test-digest-1','[{"name":"out/extra.txt","sha256":"abc"}]')`, declared["generated"].(map[string]any)["result_key"]); err != nil {
		t.Fatal(err)
	}
	file := h.ok("GET", resolve+"a/EXTRA.txt", nil)
	if file["name"] != "extra.txt" || file["size"] != float64(3) {
		t.Fatalf("published open output: %v", file)
	}
	if n := names(h.ok("GET", children, nil)); !slices.Equal(n, []string{"a"}) {
		t.Fatalf("after build: %v", n)
	}
	h.expect(404, "GET", resolve+"desktop.ini", nil)
	h.uploadOver(source, "a.txt", "text/plain", []byte("next version"))
	h.expect(404, "GET", "/api/v1/nodes/"+file["id"].(string), nil)
}

func TestGeneratedLargeItem(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	source := h.mkdir(item, "Source")
	other := h.mkdir(item, "other")
	graph := copyGraph()
	graph["outputs"] = []any{map[string]any{"path": "one/two/{src.name}", "from": map[string]any{"node": "copy", "port": "out"}}}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Large", "graph": graph})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview"})
	// Exactly one matches both prefix and extension. Give all 5,000 real
	// versions and closure paths without spending the test uploading blobs.
	err := pgx.BeginFunc(e.ctx, e.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `INSERT INTO nodes(id,parent_id,kind,name,size,current_version_id)
			SELECT gen_random_uuid(),CASE WHEN i<=2500 THEN $1::uuid ELSE $2::uuid END,'file',
			i||CASE WHEN i=1 OR i>2500 THEN '.TXT' ELSE '.bin' END,1,gen_random_uuid() FROM generate_series(1,5000) i`, source, other)
		if err != nil {
			return err
		}
		for _, q := range []string{
			`INSERT INTO versions(id,node_id,number,object_key,size,status) SELECT current_version_id,id,1,id::text,1,'ready' FROM nodes WHERE kind='file'`,
			`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.kind='file'`,
			`INSERT INTO node_paths SELECT id,id,0 FROM nodes WHERE kind='file'`,
		} {
			if _, err := tx.Exec(e.ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	counter := new(listingQueries)
	cfg := e.pool.PG().Config()
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := *e.svc
	svc.DB = db.WrapPG(pool)
	server := httpapi.Server{S: &svc, Cfg: e.srv.Cfg, Log: e.srv.Log, Metrics: e.srv.Metrics, Hub: e.srv.Hub, Dev: e.srv.Dev, Decider: e.srv.Decider, Granter: e.srv.Granter}
	handler := server.Router()
	for _, contract := range []struct {
		pattern    string
		candidates int64
	}{{"source/*.{txt,csv}", 1}, {"**/*", 5000}} {
		pattern := contract.pattern
		graph["inputs"] = map[string]any{"src": map[string]any{"match": pattern, "min": 1, "kind": "any"}}
		h.ok("PUT", "/api/v1/transforms/"+tr["id"].(string), map[string]any{"name": "Large", "graph": graph})
		for _, role := range []struct{ name, email string }{{"staff admin", admin}, {"member", member}} {
			c := e.as(role.email)
			base, err := url.Parse(e.ts.URL)
			if err != nil {
				t.Fatal(err)
			}
			tok := c.tokenFor("DAV", nil)
			serve := func(label, p string) ([]byte, time.Duration) {
				t.Helper()
				r := httptest.NewRequest("GET", p, nil)
				for _, cookie := range c.http.Jar.Cookies(base) {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				counter.reset()
				start := time.Now()
				handler.ServeHTTP(w, r)
				elapsed := time.Since(start)
				if w.Code != 200 {
					t.Fatalf("%s %s: %d %s", role.name, label, w.Code, w.Body)
				}
				return w.Body.Bytes(), elapsed
			}
			// The contract is the query shape: one binding lookup, one source
			// scan, a bounded number of queries. Wall time only has a ceiling
			// far above today's (~100 ms for 5,000 candidates) to catch a
			// pathological plan without failing on a slow runner.
			const limit = 5 * time.Second
			get := func(label, p string) map[string]any {
				t.Helper()
				body, elapsed := serve(label, p)
				t.Logf("%s %s %s: %v, %d queries", pattern, role.name, label, elapsed, counter.n.Load())
				if elapsed >= limit || counter.n.Load() > 30 || counter.bindings.Load() != 1 || counter.sources.Load() != 1 || counter.candidates.Load() != contract.candidates {
					t.Errorf("%s %s %s: %v (limit %v), %d queries, %d binding lookups, %d source scans, %d candidates", pattern, role.name, label, elapsed, limit, counter.n.Load(), counter.bindings.Load(), counter.sources.Load(), counter.candidates.Load())
				}
				var result map[string]any
				if err := json.Unmarshal(body, &result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			kids := list(get("list item", "/api/v1/nodes/"+item+"/children")["items"])
			var folder string
			for _, n := range kids {
				if n["name"] == "preview" {
					folder = n["id"].(string)
				}
			}
			if folder == "" {
				t.Fatal("missing preview")
			}
			p := "/api/v1/nodes/" + folder + "/children"
			if got := names(get("list generated", p)); !slices.Equal(got, []string{"one"}) {
				t.Fatal(got)
			}
			f := get("resolve", "/api/v1/resolve?path=/Library/Item/preview/one/two/1.TXT")
			got := get("get by id", "/api/v1/nodes/"+f["id"].(string))
			if got["node"].(map[string]any)["id"] != f["id"] {
				t.Fatal("wrong node")
			}
			counter.reset()
			r := httptest.NewRequest("PROPFIND", "/dav/Library/Item/preview/one/two/1.TXT", nil)
			r.SetBasicAuth("finder", tok)
			r.Header.Set("Depth", "0")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 207 || counter.sources.Load() != 1 || counter.bindings.Load() != 1 {
				t.Errorf("DAV PROPFIND: %d, %d binding lookups, %d source scans", w.Code, counter.bindings.Load(), counter.sources.Load())
			}
		}
	}
}
