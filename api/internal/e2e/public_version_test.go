package e2e

import "testing"

// A share link's node carries the file's current version, which changes
// with a new upload: the share page keys what it learned from a file's
// bytes (an archive listing) by it, as the drive's own pages do.
func TestPublicNodeVersion(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	folder := ch.mkdir(ch.root(), "Shared")
	f := ch.upload(folder, "bundle.tar.gz", "application/gzip", []byte("first bytes"))
	id := f["id"].(string)
	v1 := f["current_version"].(map[string]any)["id"]
	file := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+id+"/links", map[string]any{"mode": "view"}))
	dir := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "view"}))
	anon := e.anon()
	versionOf := func() (any, any) {
		n := anon.ok("GET", file, nil)["node"].(map[string]any)
		var listed any
		for _, it := range list(anon.ok("GET", dir+"/children", nil)["items"]) {
			if it["id"] == id {
				listed = it["version"]
			}
		}
		return n["version"], listed
	}
	if got, listed := versionOf(); got != v1 || listed != v1 {
		t.Fatalf("version %v (listed %v), want %v", got, listed, v1)
	}
	if n := anon.ok("GET", dir, nil)["node"].(map[string]any); n["version"] != nil {
		t.Fatalf("a folder has no version: %v", n["version"])
	}
	g := ch.uploadOver(folder, "bundle.tar.gz", "application/gzip", []byte("second bytes!"))
	v2 := g["current_version"].(map[string]any)["id"]
	if g["id"] != id || v2 == v1 {
		t.Fatal("the upload made no new version")
	}
	if got, listed := versionOf(); got != v2 || listed != v2 {
		t.Fatalf("after a new version: %v (listed %v), want %v", got, listed, v2)
	}
}
