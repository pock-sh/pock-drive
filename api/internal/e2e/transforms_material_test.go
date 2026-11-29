package e2e

import (
	"slices"
	"testing"
	"time"
)

// A material library: one rule three levels down (category/material/variant)
// gives every variant revit-{size} folders whose files are named by the
// export component, listed through its probe before anything slow runs; a
// second rule beside it gives a preview folder from the other target.
// The fake worker's test.material_files / test.material_export stand in for
// rosetta.material_files / rosetta.material_export.
// materialLibrary seeds the stand-in provider and a library with one
// variant (Library/Chairs/Oak/Natural) and binds the revit-{size} and
// preview rules on the library folder.
func materialLibrary(t *testing.T) (*env, *client, string) {
	e := setup(t, "")
	seedTestProvider(e)
	e.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations}',(manifest->'operations')||
 '[{"id":"test.material_files","class":"inline","deterministic":true,"timeout_seconds":30,
    "inputs":[{"name":"in","kind":"usd"},{"name":"deps","kind":"any","set":true}],"outputs":[{"name":"list","kind":"json"}],
    "settings":{"type":"object","properties":{"target":{"type":"string","enum":["revit","preview"],"default":"revit"}}}},
   {"id":"test.material_export","class":"inline","deterministic":true,"timeout_seconds":30,
    "inputs":[{"name":"in","kind":"usd"},{"name":"deps","kind":"any","set":true}],"outputs":[{"name":"files","kind":"any","set":true}],
    "settings":{"type":"object","properties":{"target":{"type":"string","enum":["revit","preview"],"default":"revit"},
      "max_px":{"type":"integer","minimum":64,"maximum":2048,"default":512}}}}]')`)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	variant := h.mkdir(h.mkdir(h.mkdir(lib, "Chairs"), "Oak"), "Natural")
	h.upload(h.mkdir(variant, "source"), "chair.usdz", "model/vnd.usdz+zip", []byte("PK usdz"))
	graph := func(target string) map[string]any {
		return map[string]any{
			"inputs": map[string]any{"pkg": map[string]any{"match": "source/*.usdz", "min": 1, "max": 1},
				"maps": map[string]any{"match": "source/maps/*", "min": 0}},
			"nodes": []any{
				map[string]any{"id": "names", "op": "test.material_files", "settings": map[string]any{"target": target},
					"in": map[string]any{"in": map[string]string{"input": "pkg"}, "deps": map[string]string{"input": "maps"}}},
				map[string]any{"id": "export", "op": "test.material_export", "settings": map[string]any{"target": target, "max_px": 512},
					"in": map[string]any{"in": map[string]string{"input": "pkg"}, "deps": map[string]string{"input": "maps"}}}},
			"outputs": []any{map[string]any{"path": "", "probe": map[string]string{"node": "names", "port": "list"},
				"from": map[string]string{"node": "export", "port": "files"}}},
		}
	}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Revit textures", "graph": graph("revit")})
	rule := map[string]any{"anchor_id": lib, "pattern": "*/*/*", "transform_id": tr["id"], "folder_name": "revit-{size}",
		"params": map[string]any{"size": map[string]any{"setting": "export.max_px", "min": 64, "max": 2048, "step": 64, "presets": []int{512, 2048}}}}
	h.expect(201, "POST", "/api/v1/transforms/bindings", rule)
	pv := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Material preview", "graph": graph("preview")})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*/*/*",
		"transform_id": pv["id"], "folder_name": "preview"})

	return e, h, variant
}

func TestGeneratedMaterialExportFolder(t *testing.T) {
	e, h, variant := materialLibrary(t)
	if listed := names(h.ok("GET", "/api/v1/nodes/"+variant+"/children", nil)); !contains(listed, "revit-512") ||
		!contains(listed, "revit-2048") || !contains(listed, "preview") {
		t.Fatal(listed)
	}
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	folder := h.ok("GET", prefix+"revit-512", nil)["id"].(string)
	if first := names(h.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)); len(first) != 0 {
		t.Fatal("names before the probe ran:", first)
	}
	// The listing started the probe alone: one inline run of one step.
	var probeOnly bool
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*)=1 AND bool_and(jsonb_array_length(plan->'steps')=1 AND plan->'steps'->0->>'op'='test.material_files') FROM transform_runs`).Scan(&probeOnly); err != nil || !probeOnly {
		t.Fatal(probeOnly, err)
	}
	fakeInlineWorker(e, nil)
	want := []string{"base_color.jpg", "glossiness.png", "revit-material.json"}
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := names(h.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)); slices.Equal(got, want) {
			break
		} else if time.Now().After(limit) {
			t.Fatal("probe never expanded:", got)
		}
	}
	for _, size := range []string{"512", "2048", "640"} {
		n := h.ok("GET", prefix+"revit-"+size+"/base_color.jpg", nil)
		code, data, _ := h.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil)
		if code != 200 || string(data) != "base "+size {
			t.Fatalf("revit-%s: %d %s", size, code, data)
		}
	}
	n := h.ok("GET", prefix+"revit-512/revit-material.json", nil)
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil); code != 200 || string(data) != "{}" {
		t.Fatalf("%d %s", code, data)
	}
	h.expect(404, "GET", prefix+"revit-512/bump.png", nil) // not a name the component gave
	// Sizes share the probe: its key ignores max_px.
	var probes int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM transform_results WHERE probe_names ? 'list'`).Scan(&probes); err != nil || probes != 1 {
		t.Fatal(probes, err)
	}
	// The preview target names other files: its own probe, its own folder.
	preview := h.ok("GET", prefix+"preview", nil)["id"].(string)
	want = []string{"preview-material.json", "preview.jpg", "swatch.jpg"}
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := names(h.ok("GET", "/api/v1/nodes/"+preview+"/children", nil)); slices.Equal(got, want) {
			break
		} else if time.Now().After(limit) {
			t.Fatal("preview probe never expanded:", got)
		}
	}
	n = h.ok("GET", prefix+"preview/swatch.jpg", nil)
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil); code != 200 || string(data) != "swatch 512" {
		t.Fatalf("%d %s", code, data)
	}
	h.expect(404, "GET", prefix+"preview/base_color.jpg", nil)
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM transform_results WHERE probe_names ? 'list'`).Scan(&probes); err != nil || probes != 2 {
		t.Fatal(probes, err)
	}
}

// A real folder named like a generated one wins and hides it (a clash):
// with a plain revit-512 folder in the variant, only revit-512 is the real
// one; revit-2048 (and any other size) is still generated. Removing the real
// folder brings the generated one back.
func TestGeneratedMaterialFolderClash(t *testing.T) {
	_, h, variant := materialLibrary(t)
	real := h.mkdir(variant, "revit-512")
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	listed := names(h.ok("GET", "/api/v1/nodes/"+variant+"/children", nil))
	if n := len(slices.DeleteFunc(slices.Clone(listed), func(s string) bool { return s != "revit-512" })); n != 1 ||
		!contains(listed, "revit-2048") || !contains(listed, "preview") {
		t.Fatal(listed)
	}
	if got := h.ok("GET", prefix+"revit-512", nil)["id"]; got != real {
		t.Fatalf("revit-512 is %v, not the real folder %s", got, real)
	}
	h.expect(404, "GET", prefix+"revit-512/base_color.jpg", nil)
	if gen := h.ok("GET", prefix+"revit-2048", nil); gen["id"] == real || gen["generated"] == nil {
		t.Fatalf("revit-2048 not generated: %v", gen)
	}
	h.ok("GET", prefix+"revit-640", nil) // other sizes still open by path
	h.ok("DELETE", "/api/v1/nodes/"+real, nil)
	if gen := h.ok("GET", prefix+"revit-512", nil); gen["id"] == real || gen["generated"] == nil {
		t.Fatalf("revit-512 not generated after removing the real folder: %v", gen)
	}
}
