package transform

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func registry() Registry {
	return Registry{"magick": {ID: "magick", Digest: "digest1", Operations: []Operation{
		{ID: "magick.resize", Inputs: []Port{{Name: "image", Kind: "image"}}, Outputs: []Port{{Name: "image", Kind: "image"}}, Settings: json.RawMessage(`{"type":"object","properties":{"width":{"type":"integer","minimum":1,"maximum":4096,"default":512},"format":{"type":"string","enum":["jpg","png"],"default":"jpg"}},"required":["width"]}`), Class: "inline", Deterministic: true},
		{ID: "magick.collect", Inputs: []Port{{Name: "images", Kind: "image", Set: true}}, Outputs: []Port{{Name: "image", Kind: "image"}}, Class: "job"},
		{ID: "magick.heavy", Inputs: []Port{{Name: "image", Kind: "image"}}, Outputs: []Port{{Name: "image", Kind: "image"}}, Class: "dedicated"},
	}}}
}

func graph(each bool) Graph {
	max := 1
	g := Graph{Inputs: map[string]InputSpec{"maps": {Match: "source/*.png", Min: 1, Max: &max, Kind: "image"}}, Nodes: []Node{{ID: "resize", Op: "magick.resize", In: map[string]Ref{"image": {Input: "maps"}}}}, Outputs: []OutputSpec{{Path: "a.jpg", From: Ref{Node: "resize", Port: "image"}}}}
	if each {
		s := g.Inputs["maps"]
		s.Max = nil
		g.Inputs["maps"] = s
		g.Nodes[0].Each = "maps"
		g.Outputs[0].Path = "{maps.stem}.jpg"
	}
	return g
}

func TestRegistryAndClass(t *testing.T) {
	r := registry()
	if p, o, ok := r.Operation("magick.resize"); !ok || p.ID != "magick" || o.ID != "magick.resize" {
		t.Fatalf("lookup = %+v %+v %v", p, o, ok)
	}
	if _, _, ok := r.Operation("missing"); ok {
		t.Fatal("unknown operation found")
	}
	g := graph(false)
	if got := Class(g, r); got != "inline" {
		t.Fatal(got)
	}
	g.Nodes = append(g.Nodes, Node{Op: "magick.collect"})
	if got := Class(g, r); got != "job" {
		t.Fatal(got)
	}
	g.Nodes = append(g.Nodes, Node{Op: "magick.heavy"})
	if got := Class(g, r); got != "dedicated" {
		t.Fatal(got)
	}
}

func TestGraphJSON(t *testing.T) {
	raw := `{"inputs":{"maps":{"match":"source/*.png","min":1,"kind":"image"}},"nodes":[{"id":"resize","op":"magick.resize","in":{"image":{"input":"maps"}},"each":"maps"}],"outputs":[{"path":"{maps.stem}.jpg","from":{"node":"resize","port":"image"}}]}`
	var g Graph
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatal(err)
	}
	if ps := Validate(g, registry()); len(ps) > 0 {
		t.Fatal(ps)
	}
	got, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != raw {
		t.Fatalf("JSON = %s", got)
	}
}

func TestAmbiguousOperation(t *testing.T) {
	r := registry()
	r["other"] = Provider{ID: "other", Operations: []Operation{r["magick"].Operations[0]}}
	if _, _, ok := r.Operation("magick.resize"); ok {
		t.Error("lookup accepted ambiguous operation")
	}
	if _, _, ok := r.Operation("magick.collect"); !ok {
		t.Error("unique operation missing")
	}
	// Even graphs that do not use the ambiguous operation report the registry problem.
	problems := r.Problems()
	if len(problems) != 1 || !strings.Contains(problems[0].Message, "magick.resize") {
		t.Errorf("registry problems = %+v", problems)
	}
	if ps := Validate(Graph{}, r); !slices.Contains(ps, problems[0]) {
		t.Errorf("validation problems = %+v, want %+v", ps, problems)
	}
}
