package transform

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustPlan(t *testing.T, g Graph, r Registry, in map[string][]File, overrides string) Plan {
	t.Helper()
	p, err := BuildPlan(g, r, in, json.RawMessage(overrides))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func inputs() map[string][]File {
	return map[string][]File{"maps": {{Rel: "source/a.png", VersionID: "v1"}}}
}

func TestKeys(t *testing.T) {
	base := mustPlan(t, graph(false), registry(), inputs(), "")
	if again := mustPlan(t, graph(false), registry(), inputs(), ""); !reflect.DeepEqual(base, again) {
		t.Fatal("unstable plan")
	}
	for _, what := range []string{"version", "setting", "digest", "relative name", "output path"} {
		t.Run(what, func(t *testing.T) {
			g, r, in := graph(false), registry(), inputs()
			switch what {
			case "version":
				in["maps"][0].VersionID = "v2"
			case "setting":
				g.Nodes[0].Settings = json.RawMessage(`{"width":1024}`)
			case "digest":
				p := r["magick"]
				p.Digest = "digest2"
				r["magick"] = p
			case "relative name":
				in["maps"][0].Rel = "source/b.png"
			case "output path":
				g.Outputs[0].Path = "renamed.jpg"
			}
			p := mustPlan(t, g, r, in, "")
			if p.Key == base.Key {
				t.Fatal("result key unchanged")
			}
			if what == "output path" {
				if p.Steps[0].Key != base.Steps[0].Key {
					t.Fatal("path changed step key")
				}
			} else if p.Steps[0].Key == base.Steps[0].Key {
				t.Fatal("step key unchanged")
			}
		})
	}
}

func chain(g Graph) Graph {
	g.Nodes = append(g.Nodes, Node{ID: "finish", Op: "magick.resize", Settings: json.RawMessage(`{"width":256}`), In: map[string]Ref{"image": {Node: "resize", Port: "image"}}})
	g.Outputs[0].From.Node = "finish"
	return g
}

func TestSharedStepsAndFanout(t *testing.T) {
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "v2"})
	g := chain(graph(true))
	p := mustPlan(t, g, registry(), in, "")
	if len(p.Steps) != 4 || len(p.Outputs) != 2 {
		t.Fatalf("plan = %+v", p)
	}
	first := mustPlan(t, graph(true), registry(), in, "")
	if first.Steps[0].Key != p.Steps[0].Key || first.Steps[1].Key != p.Steps[1].Key {
		t.Fatal("early step not shared")
	}
	in["maps"][0].VersionID = "new"
	changed := mustPlan(t, g, registry(), in, "")
	for i, s := range p.Steps {
		same := s.Key == changed.Steps[i].Key
		if same != (s.Element == "source/b.png") {
			t.Fatalf("unexpected invalidation: %+v", s)
		}
	}
	one := p.For("a.jpg")
	if len(one.Steps) != 2 || len(one.Outputs) != 1 || one.Key != p.Key {
		t.Fatalf("For = %+v", one)
	}
	for _, s := range one.Steps {
		if s.Element != "source/a.png" {
			t.Fatalf("unrelated step: %+v", s)
		}
	}
	if missing := p.For("missing.jpg"); len(missing.Steps) > 0 || len(missing.Outputs) > 0 {
		t.Fatalf("missing = %+v", missing)
	}
	// Node declaration and file enumeration order do not influence keys.
	g.Nodes[0], g.Nodes[1] = g.Nodes[1], g.Nodes[0]
	in["maps"][0], in["maps"][1] = in["maps"][1], in["maps"][0]
	reordered := mustPlan(t, g, registry(), in, "")
	if reordered.Key != changed.Key {
		t.Fatal("order changed result key")
	}
}

func TestCanonicalSettingsAndOverrides(t *testing.T) {
	base := mustPlan(t, graph(false), registry(), inputs(), "")
	for _, settings := range []string{`{}`, `{"format":"jpg","width":512}`, `{"width":512.0,"format":"jpg"}`, `{"width":5.12e2,"format":"jpg"}`} {
		g := graph(false)
		g.Nodes[0].Settings = json.RawMessage(settings)
		p := mustPlan(t, g, registry(), inputs(), "")
		if p.Key != base.Key || string(p.Steps[0].Settings) != `{"format":"jpg","width":512}` {
			t.Fatalf("noncanonical %s: %+v", settings, p)
		}
	}
	g := graph(false)
	g.Nodes[0].Settings = json.RawMessage(`{"width":1024}`)
	want := mustPlan(t, g, registry(), inputs(), "")
	got := mustPlan(t, graph(false), registry(), inputs(), `{"resize":{"width":1024}}`)
	if got.Key != want.Key {
		t.Fatal("override differs from node setting")
	}
	for _, overrides := range []string{`{"missing":{}}`, `{"resize":{"width":0}}`, `[]`, `{`} {
		if _, err := BuildPlan(graph(false), registry(), inputs(), json.RawMessage(overrides)); err == nil {
			t.Errorf("accepted %s", overrides)
		}
	}
}

func TestPlanFailuresAndOpen(t *testing.T) {
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/a.png", VersionID: "v2"})
	if _, err := BuildPlan(graph(true), registry(), in, nil); err == nil {
		t.Fatal("accepted duplicate expanded output")
	}
	if _, err := BuildPlan(graph(false), registry(), nil, nil); err == nil {
		t.Fatal("accepted missing input")
	}
	g := graph(false)
	g.Outputs[0].Path = "*"
	p := mustPlan(t, g, registry(), inputs(), "")
	if !p.Outputs[0].Open || len(p.For("unknown.jpg").Steps) != 1 {
		t.Fatalf("open = %+v", p)
	}
	g = graph(true)
	s := g.Inputs["maps"]
	s.Min = 0
	g.Inputs["maps"] = s
	p = mustPlan(t, g, registry(), nil, "")
	if len(p.Steps) != 0 || len(p.Outputs) != 0 || p.Key == "" {
		t.Fatalf("empty fanout = %+v", p)
	}
}

func TestInputIdentityAndOrder(t *testing.T) {
	g := graph(true)
	g.Nodes[0] = Node{ID: "collect", Op: "magick.collect", In: map[string]Ref{"images": {Input: "maps"}}}
	g.Outputs[0] = OutputSpec{Path: "all.jpg", From: Ref{Node: "collect", Port: "image"}}
	in := map[string][]File{"maps": {{Rel: "source/z.png", VersionID: "z"}, {Rel: "source/a.png", VersionID: "a"}}}
	p := mustPlan(t, g, registry(), in, "")
	if len(p.Steps) != 1 || len(p.Steps[0].Inputs) != 2 || p.Steps[0].Inputs[0].Rel != "source/a.png" {
		t.Fatalf("set input = %+v", p)
	}
	if in["maps"][0].Rel != "source/z.png" {
		t.Fatal("mutated caller's files")
	}
	in["maps"][0], in["maps"][1] = in["maps"][1], in["maps"][0]
	if other := mustPlan(t, g, registry(), in, ""); other.Key != p.Key {
		t.Fatal("file enumeration changed key")
	}
	in["maps"][0].Size, in["maps"][0].Mime = 100, "image/png"
	if other := mustPlan(t, g, registry(), in, ""); other.Key != p.Key {
		t.Fatal("metadata changed identity")
	}
	// Graph-local node and input names are not step identities.
	g.Nodes[0].ID = "renamed"
	g.Outputs[0].From.Node = "renamed"
	g.Inputs["renamed-input"] = g.Inputs["maps"]
	delete(g.Inputs, "maps")
	g.Nodes[0].In["images"] = Ref{Input: "renamed-input"}
	in["renamed-input"] = in["maps"]
	delete(in, "maps")
	if other := mustPlan(t, g, registry(), in, ""); other.Key != p.Key || other.Steps[0].Key != p.Steps[0].Key {
		t.Fatal("local names changed keys")
	}
}

func TestFanoutAggregationAndSharedDependencies(t *testing.T) {
	g := graph(true)
	g.Nodes = append(g.Nodes, Node{ID: "collect", Op: "magick.collect", In: map[string]Ref{"images": {Node: "resize", Port: "image"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "all.jpg", From: Ref{Node: "collect", Port: "image"}})
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "b"})
	p := mustPlan(t, g, registry(), in, "")
	all := p.For("all.jpg")
	if len(all.Steps) != 3 || all.Steps[2].Element != "" || len(all.Steps[2].Inputs) != 2 {
		t.Fatalf("aggregate = %+v", all)
	}
	if one := p.For("a.jpg"); len(one.Steps) != 1 {
		t.Fatalf("one = %+v", one)
	}
	for _, input := range all.Steps[2].Inputs {
		if input.VersionID != "" || input.Rel != "" || input.StepKey == "" || input.Output != "image" {
			t.Fatalf("upstream input = %+v", input)
		}
	}
	// A shared scalar prefix is retained for both independent output branches.
	g = graph(false)
	g.Nodes = append(g.Nodes,
		Node{ID: "a", Op: "magick.resize", In: map[string]Ref{"image": {Node: "resize", Port: "image"}}},
		Node{ID: "b", Op: "magick.resize", Settings: json.RawMessage(`{"width":256}`), In: map[string]Ref{"image": {Node: "resize", Port: "image"}}})
	g.Outputs = []OutputSpec{{Path: "a.jpg", From: Ref{Node: "a", Port: "image"}}, {Path: "b.jpg", From: Ref{Node: "b", Port: "image"}}}
	p = mustPlan(t, g, registry(), inputs(), "")
	for _, name := range []string{"a.jpg", "b.jpg"} {
		one := p.For(name)
		if len(one.Steps) != 2 || one.Steps[0].NodeID != "resize" {
			t.Fatalf("%s = %+v", name, one)
		}
	}
}

func TestExpandedOutputCollisions(t *testing.T) {
	g := graph(true)
	s := g.Inputs["maps"]
	s.Match = "source/**/*.png"
	g.Inputs["maps"] = s
	in := map[string][]File{"maps": {{Rel: "source/a.png", VersionID: "a"}, {Rel: "source/nested/a.png", VersionID: "b"}}}
	if _, err := BuildPlan(g, registry(), in, nil); err == nil {
		t.Fatal("accepted basename collision")
	}
	g.Outputs[0].Path = "fixed.jpg"
	if _, err := BuildPlan(g, registry(), in, nil); err == nil {
		t.Fatal("accepted fixed fan-out collision")
	}
}

func TestPlanInputErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(map[string][]File)
	}{
		{"version", func(in map[string][]File) { in["maps"][0].VersionID = "" }},
		{"relative", func(in map[string][]File) { in["maps"][0].Rel = "../a.png" }},
		{"pattern", func(in map[string][]File) { in["maps"][0].Rel = "other/a.png" }},
		{"unknown", func(in map[string][]File) { in["unknown"] = nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := inputs()
			tt.change(in)
			if _, err := BuildPlan(graph(false), registry(), in, nil); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
	g := graph(false)
	s := g.Inputs["maps"]
	s.Min = 0
	g.Inputs["maps"] = s
	if _, err := BuildPlan(g, registry(), nil, nil); err == nil {
		t.Fatal("missing scalar port accepted")
	}
}

func TestTemplateAttributes(t *testing.T) {
	g := graph(true)
	g.Outputs[0].Path = "{maps.stem}/{maps.name}.{maps.ext}"
	p := mustPlan(t, g, registry(), inputs(), "")
	if p.Outputs[0].Path != "a/a.png.png" {
		t.Fatal(p.Outputs[0].Path)
	}
}

func TestOpenFanout(t *testing.T) {
	g := graph(true)
	g.Outputs[0].Path = "*"
	if len(Validate(g, registry())) == 0 {
		t.Fatal("accepted open fan-out without a directory")
	}
	g.Outputs[0].Path = "{maps.stem}/"
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "b"})
	p := mustPlan(t, g, registry(), in, "")
	if len(p.Outputs) != 2 || len(p.For("a/arbitrary.jpg").Steps) != 1 || len(p.For("arbitrary.jpg").Steps) != 0 {
		t.Fatalf("open fan-out = %+v", p)
	}
}

func TestDeclaredPathCannotExpandToOpen(t *testing.T) {
	g := graph(true)
	s := g.Inputs["maps"]
	s.Match = "source/*"
	g.Inputs["maps"] = s
	g.Outputs[0].Path = "{maps.name}"
	p := mustPlan(t, g, registry(), map[string][]File{"maps": {{Rel: "source/*", VersionID: "v"}}}, "")
	if p.Outputs[0].Open {
		t.Fatal("input name changed declared output to open")
	}
}

func TestForSharedKeys(t *testing.T) {
	g := graph(false)
	other := g.Nodes[0]
	other.ID = "duplicate"
	g.Nodes = append(g.Nodes, other)
	g.Outputs = append(g.Outputs, OutputSpec{Path: "b.jpg", From: Ref{Node: "duplicate", Port: "image"}})
	p := mustPlan(t, g, registry(), inputs(), "")
	if one := p.For("a.jpg"); len(one.Steps) != 1 {
		t.Fatalf("repeated shared work: %+v", one)
	}
}

func TestExpandedFileFolderConflict(t *testing.T) {
	g := graph(true)
	g.Nodes = append(g.Nodes, Node{ID: "preview", Op: "magick.collect", In: map[string]Ref{"images": {Input: "maps"}}})
	g.Outputs[0].Path = "{maps.stem}"
	g.Outputs = append(g.Outputs, OutputSpec{Path: "thumb/preview.jpg", From: Ref{Node: "preview", Port: "image"}})
	in := inputs()
	for range 2 {
		in["maps"][0].Rel = "source/thumbs.png"
		mustPlan(t, g, registry(), in, "")
		in["maps"][0].Rel = "source/thumb.png"
		if _, err := BuildPlan(g, registry(), in, nil); err == nil || !strings.Contains(err.Error(), "thumb") {
			t.Errorf("expected conflict at thumb, got %v", err)
		}
		g.Outputs[0], g.Outputs[1] = g.Outputs[1], g.Outputs[0]
	}
}

func fanoutRun(t testing.TB, count int) func() {
	t.Helper()
	g := chain(graph(true))
	g.Nodes = append(g.Nodes, Node{ID: "final", Op: "magick.resize", In: map[string]Ref{"image": {Node: "finish", Port: "image"}}})
	g.Outputs[0].From.Node = "final"
	r := registry()
	in := map[string][]File{"maps": make([]File, count)}
	for i := range in["maps"] {
		in["maps"][i] = File{Rel: fmt.Sprintf("source/%04d.png", i), VersionID: strconv.Itoa(i)}
	}
	return func() {
		p, err := BuildPlan(g, r, in, nil)
		if err != nil || len(p.Steps) != 3*count || len(p.Outputs) != count {
			t.Fatalf("got %d steps, %d outputs: %v", len(p.Steps), len(p.Outputs), err)
		}
	}
}

func BenchmarkBuildPlanFanout5000(b *testing.B) {
	run := fanoutRun(b, 5000)
	for b.Loop() {
		run()
	}
}

func TestBuildPlanFanoutScaling(t *testing.T) {
	median := func(count int) time.Duration {
		run := fanoutRun(t, count)
		var samples [5]time.Duration
		for i := range samples {
			start := time.Now()
			run()
			samples[i] = time.Since(start)
		}
		slices.Sort(samples[:])
		return samples[len(samples)/2]
	}
	small, large := median(500), median(5000)
	if large > 40*small {
		t.Fatalf("planning 500 took %v and 5,000 took %v (limit 40x)", small, large)
	}
}

func TestPlanIndexFor(t *testing.T) {
	g := chain(graph(true))
	g.Outputs = append(g.Outputs, OutputSpec{Path: "open/{maps.stem}/", From: Ref{Node: "resize", Port: "image"}})
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "b"})
	p := mustPlan(t, g, registry(), in, "")
	ix := p.Index()
	for _, tt := range []struct {
		path    string
		steps   []PlannedStep
		outputs []PlannedOutput
	}{
		{"b.jpg", []PlannedStep{p.Steps[1], p.Steps[3]}, p.Outputs[1:2]},
		{"a.jpg", []PlannedStep{p.Steps[0], p.Steps[2]}, p.Outputs[:1]},
		{"open/a/unknown.jpg", p.Steps[:1], p.Outputs[2:3]},
		{"../escape", []PlannedStep{}, []PlannedOutput{}},
	} {
		want := Plan{Key: p.Key, Steps: tt.steps, Outputs: tt.outputs}
		if got := ix.For(tt.path); !reflect.DeepEqual(got, want) {
			t.Errorf("For(%q) = %+v, want %+v", tt.path, got, want)
		}
	}
}
