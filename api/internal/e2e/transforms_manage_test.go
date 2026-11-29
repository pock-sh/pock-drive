package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// seedTestProvider registers the fake provider the transform tests run
// against: test.copy and test.upper, each one "in" port to one "out" port.
func seedTestProvider(e *env) {
	e.t.Helper()
	op := func(id string) map[string]any {
		props := map[string]any{"quality": map[string]string{"type": "integer"}}
		if id == "test.upper" {
			props = map[string]any{"suffix": map[string]string{"type": "string"}}
		}
		return map[string]any{"id": id, "class": "inline", "deterministic": true, "timeout_seconds": 30,
			"settings": map[string]any{"properties": props},
			"inputs":   []map[string]any{{"name": "in", "kind": "any"}},
			"outputs":  []map[string]any{{"name": "out", "kind": "any"}}}
	}
	// Tests can pause consumption while exercising the API's queue.
	e.exec(`INSERT INTO transform_workers(id,kinds,providers) VALUES('fake',ARRAY['transform.inline','transform.job'],'{"test":"test-digest-1"}')`)
	manifest := map[string]any{"operations": []any{op("test.copy"), op("test.upper")}}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO transform_providers (id, digest, manifest) VALUES ('test', 'test-digest-1', $1)`, manifest); err != nil {
		e.t.Fatal(err)
	}
}

// copyGraph copies every file in source/ of an item to a folder of its own.
func copyGraph() map[string]any {
	return map[string]any{
		"inputs": map[string]any{"src": map[string]any{"match": "source/*", "min": 1, "kind": "any"}},
		"nodes": []any{map[string]any{"id": "copy", "op": "test.copy", "each": "src",
			"in": map[string]any{"in": map[string]any{"input": "src"}}}},
		"outputs": []any{map[string]any{"path": "{src.name}", "from": map[string]any{"node": "copy", "port": "out"}}},
	}
}

func TestTransformManageAccess(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h, ch := e.as(admin), e.as(member)
	anchor := h.mkdir(h.root(), "Library")
	zero := "00000000-0000-7000-8000-000000000000"
	binding := map[string]any{"anchor_id": anchor, "pattern": "*", "transform_id": zero, "folder_name": "copies"}

	// A member without the capability gets 403 from every route.
	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/transforms/providers", nil},
		{"GET", "/api/v1/transforms", nil},
		{"POST", "/api/v1/transforms", map[string]any{"name": "x", "graph": copyGraph()}},
		{"GET", "/api/v1/transforms/" + zero, nil},
		{"PUT", "/api/v1/transforms/" + zero, map[string]any{"name": "x", "graph": copyGraph()}},
		{"DELETE", "/api/v1/transforms/" + zero, nil},
		{"POST", "/api/v1/transforms/validate", map[string]any{"graph": copyGraph()}},
		{"GET", "/api/v1/transforms/bindings", nil},
		{"POST", "/api/v1/transforms/bindings", binding},
		{"PUT", "/api/v1/transforms/bindings/" + zero, binding},
		{"DELETE", "/api/v1/transforms/bindings/" + zero, nil},
		{"POST", "/api/v1/transforms/bindings/preview", binding},
	}
	for _, r := range routes {
		ch.expect(403, r.method, r.path, r.body)
	}

	// An admin may; so may a member an admin gives manage_transforms.
	providers := list(h.ok("GET", "/api/v1/transforms/providers", nil)["items"])
	if len(providers) != 1 || providers[0]["id"] != "test" || providers[0]["digest"] != "test-digest-1" || len(list(providers[0]["operations"])) != 2 {
		t.Fatalf("providers: %v", providers)
	}
	caps := ch.user["capabilities"].(map[string]any)
	if caps["manage_transforms"] != false {
		t.Fatalf("members don't manage transforms by default: %v", caps)
	}
	caps["manage_transforms"] = true
	u := h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": caps})
	if u["capabilities"].(map[string]any)["manage_transforms"] != true {
		t.Fatalf("capability not saved: %v", u)
	}
	tr := ch.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy sources", "graph": copyGraph()})
	if tr["class"] != "inline" || tr["name"] != "Copy sources" {
		t.Fatalf("transform: %v", tr)
	}
	h.ok("GET", "/api/v1/transforms/"+tr["id"].(string), nil)
	ch.expect(409, "POST", "/api/v1/transforms", map[string]any{"name": "Copy sources", "graph": copyGraph()})

	// A read-only token refuses even an admin's changes.
	ro := h.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "reader", "read_only": true})["token"].(string)
	e.anon().withToken(ro).expect(403, "POST", "/api/v1/transforms", map[string]any{"name": "Other", "graph": copyGraph()})

	// A service account (forced to member) can be given the capability.
	sa := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Catalog"})
	sid := sa["id"].(string)
	stok := h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "catalog"})["token"].(string)
	svc := e.anon().withToken(stok)
	svc.expect(403, "GET", "/api/v1/transforms", nil)
	h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"api_access": true, "webhooks": true, "manage_transforms": true}})
	if len(list(svc.ok("GET", "/api/v1/transforms", nil)["items"])) != 1 {
		t.Fatal("service with manage_transforms can't list transforms")
	}
}

func TestTransformManageRules(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)

	// Validation names the problem: a loop is refused.
	loop := map[string]any{
		"inputs": map[string]any{"src": map[string]any{"match": "source/*", "min": 1, "max": 1, "kind": "any"}},
		"nodes": []any{
			map[string]any{"id": "a", "op": "test.copy", "in": map[string]any{"in": map[string]any{"node": "b", "port": "out"}}},
			map[string]any{"id": "b", "op": "test.upper", "in": map[string]any{"in": map[string]any{"node": "a", "port": "out"}}},
		},
		"outputs": []any{map[string]any{"path": "out.txt", "from": map[string]any{"node": "b", "port": "out"}}},
	}
	bad := h.expect(422, "POST", "/api/v1/transforms", map[string]any{"name": "Loop", "graph": loop})
	if !problemSays(bad, "cycle") {
		t.Fatalf("cycle not named: %v", bad)
	}
	if v := h.ok("POST", "/api/v1/transforms/validate", map[string]any{"graph": loop}); !problemSays(v, "cycle") {
		t.Fatalf("validate: %v", v)
	}
	if v := h.ok("POST", "/api/v1/transforms/validate", map[string]any{"graph": copyGraph()}); len(list(v["problems"])) != 0 {
		t.Fatalf("valid graph has problems: %v", v)
	}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})
	tid := tr["id"].(string)
	h.ok("PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy sources", "graph": copyGraph()})
	if got := h.ok("GET", "/api/v1/transforms/"+tid, nil); got["name"] != "Copy sources" {
		t.Fatalf("update: %v", got)
	}
	h.expect(422, "PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy sources", "graph": loop})

	// A tree of three item folders, one without source/.
	lib := h.mkdir(h.root(), "Library")
	mats := h.mkdir(lib, "materials")
	for _, name := range []string{"oak", "steel"} {
		item := h.mkdir(mats, name)
		h.upload(h.mkdir(item, "source"), name+".txt", "text/plain", []byte(name))
	}
	h.upload(h.mkdir(mats, "brick"), "notes.txt", "text/plain", []byte("no sources"))

	bind := func(pattern, folder string) map[string]any {
		return map[string]any{"anchor_id": lib, "pattern": pattern, "transform_id": tid, "folder_name": folder}
	}
	h.expect(422, "POST", "/api/v1/transforms/bindings", bind("../x", "copies"))
	h.expect(422, "POST", "/api/v1/transforms/bindings", bind("/materials/*", "copies"))
	h.expect(422, "POST", "/api/v1/transforms/bindings", bind("materials/*", "a/b"))

	// Preview: two items match, one fails the input contract.
	pv := h.ok("POST", "/api/v1/transforms/bindings/preview", bind("materials/*", "copies"))
	var matched []string
	for _, m := range list(pv["matches"]) {
		matched = append(matched, m["path"].(string))
	}
	if strings.Join(matched, ",") != "materials/oak,materials/steel" {
		t.Fatalf("matches: %v", pv)
	}
	fails := list(pv["failures"])
	if len(fails) != 1 || fails[0]["path"] != "materials/brick" || !problemSays(fails[0], "minimum") {
		t.Fatalf("failures: %v", pv)
	}

	b := h.expect(201, "POST", "/api/v1/transforms/bindings", bind("materials/*", "copies"))
	if b["state"] != "on" || b["on_miss"] != "wait" || b["outputs_public"] != false {
		t.Fatalf("binding defaults: %v", b)
	}
	bid := b["id"].(string)
	// The same pattern again, or another of equal specificity that can match
	// the same items, is an exact tie.
	h.expect(409, "POST", "/api/v1/transforms/bindings", bind("materials/*", "copies"))
	h.expect(409, "POST", "/api/v1/transforms/bindings", bind("*/oak", "copies"))
	// More specific, a different name, or disjoint: fine.
	off := bind("materials/brick", "copies")
	off["state"] = "off"
	h.expect(201, "POST", "/api/v1/transforms/bindings", off)
	h.expect(201, "POST", "/api/v1/transforms/bindings", bind("materials/*", "copies-2"))
	h.expect(201, "POST", "/api/v1/transforms/bindings", bind("furniture/*", "copies"))
	upd := bind("materials/*", "copies")
	upd["on_miss"], upd["wait_seconds"], upd["labels"] = "fail", 5, map[string]any{"consumer": "revit"}
	upd["settings"] = map[string]any{"copy": map[string]any{}}
	if got := h.ok("PUT", "/api/v1/transforms/bindings/"+bid, upd); got["on_miss"] != "fail" || got["labels"].(map[string]any)["consumer"] != "revit" {
		t.Fatalf("binding update: %v", got)
	}
	upd["settings"] = map[string]any{"nope": map[string]any{}}
	h.expect(422, "PUT", "/api/v1/transforms/bindings/"+bid, upd)
	if n := len(list(h.ok("GET", "/api/v1/transforms/bindings?anchor_id="+lib, nil)["items"])); n != 4 {
		t.Fatalf("bindings on anchor: %d", n)
	}

	// A bound transform can't be deleted.
	h.expect(409, "DELETE", "/api/v1/transforms/"+tid, nil)

	// Deleting the anchor for good removes its bindings.
	h.ok("DELETE", "/api/v1/nodes/"+lib, nil)
	if n := len(list(h.ok("GET", "/api/v1/transforms/bindings", nil)["items"])); n != 4 {
		t.Fatalf("trash alone removed bindings: %d left", n)
	}
	h.expect(204, "DELETE", "/api/v1/trash/"+lib, nil)
	if n := len(list(h.ok("GET", "/api/v1/transforms/bindings", nil)["items"])); n != 0 {
		t.Fatalf("bindings outlived their anchor: %d", n)
	}
	h.expect(204, "DELETE", "/api/v1/transforms/"+tid, nil)
	h.expect(404, "GET", "/api/v1/transforms/"+tid, nil)
}

func problemSays(body map[string]any, word string) bool {
	for _, p := range list(body["problems"]) {
		if m, _ := p["message"].(string); strings.Contains(m, word) {
			return true
		}
	}
	return false
}

// A rule with public outputs shows built files to people who can't read the
// sources, so only an admin may change a transform such a rule uses: a
// manager could otherwise make it copy restricted files out whole.
func TestTransformPublicRuleNeedsAdmin(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	ch := grantTransforms(e, h, member)
	tid := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})["id"].(string)
	lib := h.mkdir(h.root(), "Library")

	// Unbound, or bound by a private rule: a manager may change it.
	ch.ok("PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy", "graph": copyGraph()})
	rule := map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tid, "folder_name": "copies"}
	bid := h.expect(201, "POST", "/api/v1/transforms/bindings", rule)["id"].(string)
	ch.ok("PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy", "graph": copyGraph()})

	// Once an admin makes the rule public, only an admin may.
	rule["outputs_public"] = true
	h.ok("PUT", "/api/v1/transforms/bindings/"+bid, rule)
	ch.expect(403, "PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy everything", "graph": copyGraph()})
	if got := h.ok("GET", "/api/v1/transforms/"+tid, nil); got["name"] != "Copy" {
		t.Fatalf("a manager changed a transform a public rule uses: %v", got)
	}
	h.ok("PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy all", "graph": copyGraph()})
	// Nor may a manager keep the rule public while changing it.
	ch.expect(403, "PUT", "/api/v1/transforms/bindings/"+bid, rule)

	// Made private again, the manager may change the transform once more.
	rule["outputs_public"] = false
	h.ok("PUT", "/api/v1/transforms/bindings/"+bid, rule)
	ch.ok("PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy", "graph": copyGraph()})
}

// grantTransforms gives a fixture person manage_transforms and signs them in again.
func grantTransforms(e *env, h *client, email string) *client {
	e.t.Helper()
	c := e.as(email)
	caps := c.user["capabilities"].(map[string]any)
	caps["manage_transforms"] = true
	h.ok("PATCH", "/api/v1/admin/users/"+c.user["id"].(string), map[string]any{"capabilities": caps})
	return c
}

func TestTransformManageScope(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	ch := grantTransforms(e, h, member)
	tid := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})["id"].(string)

	// Lib/open/{oak,pine}: pine's source/ is restricted. Lib/vault (restricted)
	// holds gold, which the member may read though not the vault around it.
	lib := h.mkdir(h.root(), "Lib")
	open := h.mkdir(lib, "open")
	oak := h.mkdir(open, "oak")
	h.upload(h.mkdir(oak, "source"), "oak.txt", "text/plain", []byte("oak"))
	pine := h.mkdir(open, "pine")
	pineSrc := h.mkdir(pine, "source")
	h.upload(pineSrc, "pine.txt", "text/plain", []byte("pine"))
	h.ok("PATCH", "/api/v1/nodes/"+pineSrc, map[string]any{"restricted": true})
	vault := h.mkdir(lib, "vault")
	gold := h.mkdir(vault, "gold")
	h.upload(h.mkdir(gold, "source"), "gold.txt", "text/plain", []byte("gold"))
	h.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	h.ok("POST", "/api/v1/nodes/"+gold+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "viewer"})
	ch.ok("GET", "/api/v1/nodes/"+gold, nil)
	ch.expect(404, "GET", "/api/v1/nodes/"+vault, nil)

	bind := func(anchor, pattern, folder string) map[string]any {
		return map[string]any{"anchor_id": anchor, "pattern": pattern, "transform_id": tid, "folder_name": folder}
	}
	paths := func(xs []map[string]any) string {
		var out []string
		for _, x := range xs {
			out = append(out, x["path"].(string))
		}
		return strings.Join(out, ",")
	}

	// Preview never reaches through a folder the caller can't read, and
	// checks the contract against the files the caller can read.
	pv := h.ok("POST", "/api/v1/transforms/bindings/preview", bind(lib, "*/*", "copies"))
	if paths(list(pv["matches"])) != "open/oak,open/pine,vault/gold" || len(list(pv["failures"])) != 0 {
		t.Fatalf("admin preview: %v", pv)
	}
	pv = ch.ok("POST", "/api/v1/transforms/bindings/preview", bind(lib, "*/*", "copies"))
	if paths(list(pv["matches"])) != "open/oak" || paths(list(pv["failures"])) != "open/pine" || !problemSays(list(pv["failures"])[0], "matched 0 files") {
		t.Fatalf("member preview: %v", pv)
	}

	// Preview is bounded: rows scanned, and files per item.
	core.PreviewScanLimit = 2
	pv = h.ok("POST", "/api/v1/transforms/bindings/preview", bind(lib, "*/*", "copies"))
	core.PreviewScanLimit = 20000
	if pv["truncated"] != true {
		t.Fatalf("scan cap not reported: %v", pv)
	}
	h.upload(h.mkdir(h.mkdir(open, "elm"), "source"), "a.txt", "text/plain", []byte("a"))
	core.PreviewFileLimit = 1
	h.upload(e.childID(h, open, "elm", "source"), "b.txt", "text/plain", []byte("b"))
	pv = h.ok("POST", "/api/v1/transforms/bindings/preview", bind(open, "elm", "copies"))
	core.PreviewFileLimit = 5000
	if f := list(pv["failures"]); len(f) != 1 || !problemSays(f[0], "too many files") {
		t.Fatalf("file cap not reported: %v", pv)
	}

	// outputs_public is for admins: it can expose sources the maker can't read.
	pub := bind(lib, "open/*", "public")
	pub["outputs_public"] = true
	if msg := ch.errOf(403, "forbidden", "POST", "/api/v1/transforms/bindings", pub); !strings.Contains(msg, "admin") {
		t.Fatalf("outputs_public refusal unclear: %q", msg)
	}
	pubID := h.expect(201, "POST", "/api/v1/transforms/bindings", pub)["id"].(string)
	ch.expect(403, "PUT", "/api/v1/transforms/bindings/"+pubID, pub)
	pub["outputs_public"] = false
	ch.ok("PUT", "/api/v1/transforms/bindings/"+pubID, pub)

	// Bindings on an anchor the caller can't read: not listed, not changed.
	hidden := h.expect(201, "POST", "/api/v1/transforms/bindings", bind(vault, "*", "copies"))["id"].(string)
	if n := len(list(h.ok("GET", "/api/v1/transforms/bindings", nil)["items"])); n != 2 {
		t.Fatalf("admin bindings: %d", n)
	}
	for _, b := range list(ch.ok("GET", "/api/v1/transforms/bindings", nil)["items"]) {
		if b["id"] == hidden {
			t.Fatal("member sees a binding on a folder they can't read")
		}
	}
	ch.expect(404, "PUT", "/api/v1/transforms/bindings/"+hidden, bind(lib, "zzz/*", "copies"))
	ch.expect(404, "DELETE", "/api/v1/transforms/bindings/"+hidden, nil)
	ch.expect(404, "PUT", "/api/v1/transforms/bindings/"+pubID, bind(vault, "open/*", "public"))

	// Folder-scoped tokens never manage transforms.
	scoped := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "scoped", "root_node_id": lib})["token"].(string)
	e.anon().withToken(scoped).expect(403, "GET", "/api/v1/transforms", nil)

	// Paused writers can look but not change.
	e.exec(`UPDATE users SET writes_paused_at = now() WHERE id = $1`, ch.user["id"])
	ch.ok("GET", "/api/v1/transforms/bindings", nil)
	ch.ok("POST", "/api/v1/transforms/bindings/preview", bind(lib, "*/*", "copies"))
	ch.errOf(423, "writes_paused", "POST", "/api/v1/transforms/bindings", bind(lib, "open/*", "more"))
	ch.errOf(423, "writes_paused", "DELETE", "/api/v1/transforms/bindings/"+pubID, nil)
	ch.errOf(423, "writes_paused", "POST", "/api/v1/transforms", map[string]any{"name": "Other", "graph": copyGraph()})
}

func (e *env) childID(c *client, parent string, names ...string) string {
	e.t.Helper()
	id := parent
	for _, name := range names {
		found := ""
		for _, n := range list(c.ok("GET", "/api/v1/nodes/"+id+"/children?limit=500", nil)["items"]) {
			if n["name"] == name {
				found = n["id"].(string)
			}
		}
		if found == "" {
			e.t.Fatalf("no %s in %s", name, id)
		}
		id = found
	}
	return id
}

func TestTransformManageLimits(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Lib")
	tid := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})["id"].(string)
	bind := func(pattern string) map[string]any {
		return map[string]any{"anchor_id": lib, "pattern": pattern, "transform_id": tid, "folder_name": "copies"}
	}

	// Patterns are capped: length, brace groups, and alternatives per segment.
	h.expect(422, "POST", "/api/v1/transforms/bindings", bind(strings.Repeat("a", 513)))
	h.expect(422, "POST", "/api/v1/transforms/bindings", bind(strings.Repeat("{a,b}/", 8)+"{a,b}"))
	h.expect(422, "POST", "/api/v1/transforms/bindings/preview", bind("{a,b,c,d,e}{a,b,c,d,e}{a,b,c,d,e}"))
	h.expect(201, "POST", "/api/v1/transforms/bindings", bind(strings.Repeat("{a,b}/", 7)+"{a,b}"))

	// A PUT that drops a node the bindings' settings still name is refused,
	// naming the bindings.
	b := bind("x/*")
	b["settings"] = map[string]any{"copy": map[string]any{}}
	bid := h.expect(201, "POST", "/api/v1/transforms/bindings", b)["id"].(string)
	renamed := copyGraph()
	renamed["nodes"].([]any)[0].(map[string]any)["id"] = "dup"
	renamed["outputs"].([]any)[0].(map[string]any)["from"].(map[string]any)["node"] = "dup"
	bad := h.expect(422, "PUT", "/api/v1/transforms/"+tid, map[string]any{"name": "Copy", "graph": renamed})
	if ids, _ := bad["bindings"].([]any); len(ids) != 1 || ids[0] != bid {
		t.Fatalf("bindings not named: %v", bad)
	}

	// Deleting a transform while a binding to it is being saved ends in 409.
	other := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Other", "graph": copyGraph()})["id"].(string)
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `DELETE FROM transforms WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		code, _, _ := h.do("POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "y/*", "transform_id": other, "folder_name": "racy"})
		done <- code
	}()
	waitForLockWait(e)
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 409 {
		t.Fatalf("save racing a delete: got %d, want 409", code)
	}

	// The run list and reference cleanup have indexes.
	for _, ix := range []string{"generated_refs_binding", "transform_runs_binding", "transform_runs_item", "transform_runs_state"} {
		var ok bool
		if err := e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = $1)`, ix).Scan(&ok); err != nil || !ok {
			t.Errorf("missing index %s (%v)", ix, err)
		}
	}
}

// waitForLockWait waits until some session of this test database is blocked on a lock.
func waitForLockWait(e *env) {
	e.t.Helper()
	for i := 0; i < 200; i++ {
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			e.t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("nothing waited on the lock")
}
