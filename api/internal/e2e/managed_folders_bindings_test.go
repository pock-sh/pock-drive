package e2e

import (
	"net/http"
	"testing"
)

// TestManagedFoldersBindings: a transform binding on or inside a managed
// folder adds generated folders there, so saving or deleting one is a
// structural write: only the managing service, or someone who can manage the
// folder and forces it. Bindings made before the claim keep working.
func TestManagedFoldersBindings(t *testing.T) {
	f := mfSetup(t)
	seedTestProvider(f.e)
	fakeInlineWorker(f.e, nil)
	h, o := f.h, f.owner
	h.ok("PATCH", "/api/v1/admin/services/"+f.ownerID, map[string]any{"capabilities": map[string]any{
		"api_access": true, "managed_folders": true, "mount": true, "manage_transforms": true}})
	for _, c := range []*client{f.ch, f.br} {
		h.ok("PATCH", "/api/v1/admin/users/"+c.user["id"].(string), map[string]any{"capabilities": map[string]any{"api_access": true, "manage_transforms": true}})
	}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})
	rule := func(anchor, folder string) map[string]any {
		return map[string]any{"anchor_id": anchor, "pattern": "*", "transform_id": tr["id"], "folder_name": folder}
	}
	const bindings = "/api/v1/transforms/bindings"

	m := o.mkdir(f.lib, "Bound")
	item := o.mkdir(m, "Item")
	src := o.mkdir(item, "source")
	o.upload(src, "a.txt", "text/plain", []byte("first"))
	inner := o.mkdir(m, "Inner")
	// Made before the claim, by the folder's manager.
	before := f.ch.expect(201, "POST", bindings, rule(m, "preview"))["id"].(string)
	o.ok("PATCH", "/api/v1/nodes/"+m, map[string]any{"managed_tree": true, "managed_tree_message": mfMessage})
	outside := f.ch.expect(201, "POST", bindings, rule(f.stage, "outside"))["id"].(string)

	count := func() (n int) {
		if err := f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM transform_bindings`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	refused := func(c *client, method, path string, body any) {
		t.Helper()
		n := count()
		code, b, _ := c.do(method, path, body)
		if code != 423 {
			t.Fatalf("%s %s: %d %s, want 423", method, path, code, b)
		}
		f.managedRefusal(t, method+" "+path, b, m)
		if count() != n {
			t.Fatalf("%s %s: refused but changed the bindings", method, path)
		}
	}

	// Someone else, on the managed folder and inside it, new or changed;
	// the admin too unless forcing; moving a binding in or out of the tree.
	for _, c := range []*client{f.br, f.ch, h} {
		refused(c, "POST", bindings, rule(m, "thumbs"))
		refused(c, "POST", bindings, rule(inner, "thumbs"))
		refused(c, "PUT", bindings+"/"+before, rule(m, "renamed"))
		refused(c, "PUT", bindings+"/"+outside, rule(inner, "outside"))
		refused(c, "PUT", bindings+"/"+before, rule(f.stage, "preview"))
		refused(c, "DELETE", bindings+"/"+before, nil)
	}
	// An editor can't force; the manager can, and it is recorded.
	f.br.expect(403, "POST", bindings+"?force=true", rule(inner, "thumbs"))
	forced := f.ch.expect(201, "POST", bindings+"?force=true", rule(inner, "thumbs"))["id"].(string)
	var overrides int
	if err := f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM events WHERE type = 'node.managed_override' AND node_id = $1`, inner).Scan(&overrides); err != nil || overrides != 1 {
		t.Fatalf("forced binding recorded %d times: %v", overrides, err)
	}
	f.ch.expect(204, "DELETE", bindings+"/"+forced+"?force=true", nil)
	// The service itself.
	mine := o.expect(201, "POST", bindings, rule(inner, "thumbs"))["id"].(string)
	o.ok("PUT", bindings+"/"+mine, rule(inner, "thumbs 2"))
	o.expect(204, "DELETE", bindings+"/"+mine, nil)
	// Outside the tree, as before.
	f.ch.ok("PUT", bindings+"/"+outside, rule(f.stage, "outside 2"))

	// The binding from before the claim still serves its outputs.
	ref := f.ch.ok("GET", "/api/v1/resolve?path=/Library/Bound/Item/preview/a.txt", nil)["id"].(string)
	code, body, _ := f.ch.raw("GET", "/api/v1/nodes/"+ref+"/download", nil, nil)
	if code != http.StatusOK || string(body) != "first" {
		t.Fatalf("existing binding's output: %d %q", code, body)
	}
}
