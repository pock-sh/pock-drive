package transform

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The operations the worker registers for a material library: rosetta's
// material export (only once the component supports it) and the magick
// image steps, with the worker's settings schemas.
func materialRegistry() Registry {
	usd := []Port{{Name: "in", Kind: "usd"}, {Name: "deps", Kind: "any", Set: true}}
	target := `"target":{"type":"string","enum":["revit","preview"],"default":"revit"}`
	image := `"format":{"type":"string","enum":["jpg","png","webp"]},"quality":{"type":"integer","minimum":1,"maximum":100,"default":85},"max_px":{"type":"integer","minimum":16,"maximum":8192}`
	return Registry{
		"rosetta": {ID: "rosetta", Digest: "rosetta-digest", Operations: []Operation{
			{ID: "rosetta.material_export", Class: "inline", Deterministic: true, Inputs: usd,
				Outputs:  []Port{{Name: "files", Kind: "any", Set: true}},
				Settings: json.RawMessage(`{"type":"object","properties":{` + target + `,"max_px":{"type":"integer","minimum":64,"maximum":2048,"default":512}},"required":[]}`)},
			{ID: "rosetta.material_files", Class: "inline", Deterministic: true, Inputs: usd,
				Outputs:  []Port{{Name: "list", Kind: "json"}},
				Settings: json.RawMessage(`{"type":"object","properties":{` + target + `},"required":[]}`)},
		}},
		"magick": {ID: "magick", Digest: "magick-digest", Operations: []Operation{
			{ID: "magick.resize", Class: "inline", Deterministic: true, Inputs: []Port{{Name: "in", Kind: "image"}}, Outputs: []Port{{Name: "out", Kind: "image"}},
				Settings: json.RawMessage(`{"type":"object","properties":{` + image + `},"required":["format","max_px"]}`)},
			{ID: "magick.negate", Class: "inline", Deterministic: true, Inputs: []Port{{Name: "in", Kind: "image"}}, Outputs: []Port{{Name: "out", Kind: "image"}},
				Settings: json.RawMessage(`{"type":"object","properties":{` + image + `,"channel":{"type":"string","enum":["all","luminance","r","g","b","a"],"default":"all"}},"required":["format"]}`)},
		}},
	}
}

// The graph as it was asked for: one export step, its set port at the root.
const materialGraph = `{"inputs": {"pkg": {"match": "source/*.usdz", "min": 1, "max": 1}, "maps": {"match": "source/maps/*", "min": 0}},
 "nodes": [{"id": "export", "op": "rosetta.material_export", "settings": {"target": "revit", "max_px": 512},
            "in": {"in": {"input": "pkg"}, "deps": {"input": "maps"}}}],
 "outputs": [{"path": "", "from": {"node": "export", "port": "files"}}]}`

var materialNames = []string{"base_color.jpg", "bump.png", "glossiness.png", "revit-material.json"}

func materialGraphWith(t *testing.T, outputs string) Graph {
	t.Helper()
	var g Graph
	if err := json.Unmarshal([]byte(materialGraph), &g); err != nil {
		t.Fatal(err)
	}
	if outputs != "" {
		if err := json.Unmarshal([]byte(outputs), &g.Outputs); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

func variant(maps ...string) map[string][]File {
	in := map[string][]File{"pkg": {{Rel: "source/chair.usdz", VersionID: "v-pkg"}}, "maps": {}}
	for i, name := range maps {
		in["maps"] = append(in["maps"], File{Rel: "source/maps/" + name, VersionID: "v-map-" + string(rune('a'+i))})
	}
	return in
}

func outputNames(p Plan) []string {
	var names []string
	for _, o := range p.Outputs {
		names = append(names, o.Path)
	}
	return names
}

// A set port has no names until something runs, so the requested form (a
// plain path) is refused: it must be an open output or a probed one.
func TestMaterialExportNeedsOpenOrProbedOutput(t *testing.T) {
	r := materialRegistry()
	ps := Validate(materialGraphWith(t, ""), r)
	want := []Problem{{"outputs[0].path", "a set output requires a probed or open member path"},
		{"outputs[0].path", "invalid output path or directory template"}}
	if !reflect.DeepEqual(ps, want) {
		t.Fatalf("problems %+v", ps)
	}
}

// Open form: no names before the export has run once; afterwards the
// listing shows the component's file names at the folder root.
func TestMaterialExportOpenOutput(t *testing.T) {
	g, r := materialGraphWith(t, `[{"path": "*", "from": {"node": "export", "port": "files"}}]`), materialRegistry()
	if ps := Validate(g, r); len(ps) > 0 {
		t.Fatal(ps)
	}
	if got := Class(g, r); got != "inline" {
		t.Fatal(got)
	}
	base := mustPlan(t, g, r, variant("roughness.png", "base_color.png"), "")
	step := base.Steps[0]
	if len(base.Steps) != 1 || len(step.Inputs) != 3 || step.Inputs[0].Port != "deps" || step.Inputs[2].Port != "in" {
		t.Fatalf("steps %+v", base.Steps)
	}
	if string(step.Settings) != `{"max_px":512,"target":"revit"}` {
		t.Fatal(string(step.Settings))
	}
	if !reflect.DeepEqual(base.Outputs, []PlannedOutput{{"*", step.Key, "files", true}}) {
		t.Fatalf("unbuilt %+v", base.Outputs)
	}
	built, problems, err := ExpandProbed(base, map[string][]string{step.Key: append([]string{}, materialNames...)})
	if err != nil || len(problems) > 0 {
		t.Fatal(err, problems)
	}
	if !slices.Equal(outputNames(built), materialNames) {
		t.Fatal(outputNames(built))
	}
	for _, o := range built.Outputs {
		if o.StepKey != step.Key || o.Output != "files/"+o.Path || o.Open {
			t.Fatalf("output %+v", o)
		}
	}
	// A material without maps: an export with no deps, the same open folder.
	if p := mustPlan(t, g, r, variant(), ""); len(p.Steps[0].Inputs) != 1 || p.Steps[0].Key == step.Key {
		t.Fatalf("no maps %+v", p.Steps)
	}
}

// Probed form: a quick inline step names the files; listing runs only it.
// The probe's key ignores max_px, so revit-512 and revit-2048 share it.
func TestMaterialExportProbedOutput(t *testing.T) {
	g := materialGraphWith(t, `[{"path": "", "probe": {"node": "names", "port": "list"}, "from": {"node": "export", "port": "files"}}]`)
	g.Nodes = append(g.Nodes, Node{ID: "names", Op: "rosetta.material_files", In: map[string]Ref{"in": {Input: "pkg"}, "deps": {Input: "maps"}}})
	r := materialRegistry()
	if ps := Validate(g, r); len(ps) > 0 {
		t.Fatal(ps)
	}
	in := variant("roughness.png")
	base := mustPlan(t, g, r, in, "")
	probes := g.ProbeSteps(base)
	if len(probes) != 1 || probes[0].Op != "rosetta.material_files" || len(base.Outputs) != 0 {
		t.Fatalf("probes %+v outputs %+v", probes, base.Outputs)
	}
	if dirs := g.ProbeDirectories(base, probes[0].Key); !slices.Equal(dirs, []string{""}) {
		t.Fatal(dirs)
	}
	lists := map[string][]string{probes[0].Key: append([]string{}, materialNames...)}
	p, problems, err := ExpandProbed(base, lists)
	if err != nil || len(problems) > 0 {
		t.Fatal(err, problems)
	}
	if !slices.Equal(outputNames(p), materialNames) {
		t.Fatal(outputNames(p))
	}
	one := p.For("glossiness.png")
	if len(one.Steps) != 1 || one.Steps[0].Op != "rosetta.material_export" || one.Outputs[0].Output != "files/glossiness.png" {
		t.Fatalf("read of one file %+v", one)
	}
	large := mustPlan(t, g, r, in, `{"export":{"max_px":2048}}`)
	if g.ProbeSteps(large)[0].Key != probes[0].Key {
		t.Fatal("the probe key depends on max_px")
	}
	big, _, _ := ExpandProbed(large, lists)
	if big.For("glossiness.png").Steps[0].Key == one.Steps[0].Key {
		t.Fatal("max_px does not change the export key")
	}
	// The preview target names other files, so its probe is a different step.
	preview := mustPlan(t, g, r, in, `{"export":{"target":"preview"},"names":{"target":"preview"}}`)
	if key := g.ProbeSteps(preview)[0].Key; key == probes[0].Key {
		t.Fatal("the probe key ignores target")
	}
	if string(g.ProbeSteps(preview)[0].Settings) != `{"target":"preview"}` {
		t.Fatal(string(g.ProbeSteps(preview)[0].Settings))
	}
	for _, bad := range [][]string{{"../x.png"}, {"a.png", "A.png"}, {"maps", "maps/a.png"}} {
		if _, ps, err := ExpandProbed(base, map[string][]string{probes[0].Key: bad}); err != nil || len(ps) != 1 {
			t.Errorf("accepted %q", bad)
		}
	}
}

// What a node gets when the map it needs is absent from a variant, and the
// magick-only recipe in docs/transforms.md section 12.
func TestMaterialMissingMaps(t *testing.T) {
	r := materialRegistry()
	one := 1
	required := Graph{
		Inputs:  map[string]InputSpec{"rough": {Match: "source/maps/roughness.*", Min: 1, Max: &one, Kind: "image"}},
		Nodes:   []Node{{ID: "gloss", Op: "magick.negate", Settings: json.RawMessage(`{"format":"png"}`), In: map[string]Ref{"in": {Input: "rough"}}}},
		Outputs: []OutputSpec{{Path: "glossiness.png", From: Ref{Node: "gloss", Port: "out"}}},
	}
	// min 1: the variant is not an item, so the whole folder is absent.
	if _, ps := MatchInputs(required, nil); len(ps) != 1 || ps[0].Message != "matched 0 files, minimum is 1" {
		t.Fatal(ps)
	}
	// min 0, max 1: an item, but its plan fails, so the folder is shown failed.
	optional := required
	optional.Inputs = map[string]InputSpec{"rough": {Match: "source/maps/roughness.*", Min: 0, Max: &one, Kind: "image"}}
	if _, ps := MatchInputs(optional, nil); len(ps) > 0 {
		t.Fatal(ps)
	}
	if _, err := BuildPlan(optional, r, map[string][]File{}, nil); err == nil || !strings.Contains(err.Error(), "requires one file, got 0") {
		t.Fatal(err)
	}
	// each over it is refused, and a fanned-out output needs a template variable.
	optional.Nodes = []Node{{ID: "gloss", Op: "magick.negate", Each: "rough", Settings: json.RawMessage(`{"format":"png"}`), In: map[string]Ref{"in": {Input: "rough"}}}}
	want := []Problem{{"nodes[0].each", "each requires an input set"},
		{"outputs[0].path", `output requires a template variable for fan-out input "rough"`}}
	if ps := Validate(optional, r); !reflect.DeepEqual(ps, want) {
		t.Fatal(ps)
	}

	var g Graph
	recipe := `{"inputs":{"base":{"match":"source/maps/base_color.*","min":1,"max":1,"kind":"image"},
	  "rough_png":{"match":"source/maps/roughness.png","min":0,"kind":"image"},
	  "rough_jpg":{"match":"source/maps/roughness.{jpg,jpeg}","min":0,"kind":"image"}},
	 "nodes":[{"id":"base","op":"magick.resize","settings":{"format":"jpg","max_px":512},"in":{"in":{"input":"base"}}},
	  {"id":"gloss_png","op":"magick.negate","each":"rough_png","settings":{"format":"png","max_px":512},"in":{"in":{"input":"rough_png"}}},
	  {"id":"gloss_jpg","op":"magick.negate","each":"rough_jpg","settings":{"format":"jpg","max_px":512},"in":{"in":{"input":"rough_jpg"}}}],
	 "outputs":[{"path":"base_color.jpg","from":{"node":"base","port":"out"}},
	  {"path":"glossiness.{rough_png.ext}","from":{"node":"gloss_png","port":"out"}},
	  {"path":"glossiness.{rough_jpg.ext}","from":{"node":"gloss_jpg","port":"out"}}]}`
	if err := json.Unmarshal([]byte(recipe), &g); err != nil {
		t.Fatal(err)
	}
	if ps := Validate(g, r); len(ps) > 0 {
		t.Fatal(ps)
	}
	for _, tc := range []struct {
		files []string
		want  []string
	}{
		{[]string{"base_color.png"}, []string{"base_color.jpg"}},
		{[]string{"base_color.png", "roughness.png"}, []string{"base_color.jpg", "glossiness.png"}},
		{[]string{"base_color.tif", "roughness.jpg"}, []string{"base_color.jpg", "glossiness.jpg"}},
	} {
		var files []File
		for _, f := range tc.files {
			files = append(files, File{Rel: "source/maps/" + f, VersionID: "v-" + f})
		}
		matched, ps := MatchInputs(g, files)
		if len(ps) > 0 {
			t.Fatal(ps)
		}
		if p := mustPlan(t, g, r, matched, ""); !slices.Equal(outputNames(p), tc.want) {
			t.Errorf("%v: %v", tc.files, outputNames(p))
		}
	}
}
