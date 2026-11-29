package e2e

import (
	"slices"
	"testing"
)

// Generated folders (transforms) inside a managed folder: they are computed
// from the files there, never stored in it, so the claim neither hides them
// nor stops them being rebuilt. The transforms worker writes run results and
// content-addressed objects, never drive items, so no guard is on its path.
// A real item with a generated folder's name is a new item like any other.
func TestManagedFoldersGenerated(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	h := f.h
	lib := h.ok("GET", "/api/v1/resolve?path=/Library", nil)["id"].(string)

	// The library service claims Library, holding Item/source/a.txt and its
	// generated Item/preview/a.txt.
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Library service",
		"capabilities": map[string]any{"api_access": true, "managed_folders": true}})["id"].(string)
	h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	owner := f.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "library"})["token"].(string))
	owner.ok("PATCH", "/api/v1/nodes/"+lib, map[string]any{"managed_tree": true, "managed_tree_message": "Drop new materials in Avengers Tower/ingest instead."})

	// Someone else still lists and downloads the generated output.
	r := f.reader
	var names []string
	for _, n := range list(r.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil)["items"]) {
		names = append(names, n["name"].(string))
		if n["name"] == "preview" && n["generated"] == nil {
			t.Fatalf("preview listed as a real folder: %v", n)
		}
	}
	if !slices.Contains(names, "preview") {
		t.Fatalf("generated folder missing from the listing: %v", names)
	}
	f.read("FIRST")
	f.state("built")

	// The service saves a new version of the source; the output is rebuilt
	// from it, through the claim.
	owner.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	f.read("SECOND")

	// A real item with the generated folder's name is refused like any new
	// item; force needs someone who can manage Library.
	r.refusedManaged("POST", "/api/v1/nodes/"+f.item+"/folders", map[string]any{"name": "preview"})
	r.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f.item+"/folders?force=true", map[string]any{"name": "preview"})
	h.refusedManaged("POST", "/api/v1/nodes/"+f.item+"/folders", map[string]any{"name": "preview"})
	for _, b := range list(r.ok("GET", f.itemURL, nil)["items"]) {
		if b["clash"] == true {
			t.Fatalf("a refused folder clashed with the generated one: %v", b)
		}
	}
	f.read("SECOND")
}
