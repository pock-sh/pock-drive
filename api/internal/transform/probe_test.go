package transform

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func probedGraph(t *testing.T) (Graph, Registry) {
	t.Helper()
	g, r := graph(false), registry()
	r["pack"] = Provider{ID: "pack", Digest: "1", Operations: []Operation{
		{ID: "pack.names", Class: "inline", Deterministic: true, Inputs: []Port{{Name: "in", Kind: "image"}}, Outputs: []Port{{Name: "list", Kind: "json"}}},
		{ID: "pack.extract", Class: "job", Inputs: []Port{{Name: "in", Kind: "image"}}, Outputs: []Port{{Name: "files", Kind: "image", Set: true}}},
	}}
	g.Nodes = append(g.Nodes, Node{ID: "probe", Op: "pack.names", In: map[string]Ref{"in": {Input: "maps"}}}, Node{ID: "extract", Op: "pack.extract", In: map[string]Ref{"in": {Input: "maps"}}})
	g.Nodes[0].Each = "extract.files"
	g.Nodes[0].In["image"] = Ref{Node: "extract", Port: "files"}
	g.Outputs = nil
	if err := json.Unmarshal([]byte(`[{"probe":{"node":"probe","port":"list"},"from":{"node":"extract","port":"files"}},{"path":"small/{extract.files.stem}.jpg","from":{"node":"resize","port":"image"}}]`), &g.Outputs); err != nil {
		t.Fatal(err)
	}
	return g, r
}

func TestProbeValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Graph, []Operation)
	}{
		{"job", func(_ *Graph, ops []Operation) { ops[0].Class = "job" }},
		{"non-deterministic", func(_ *Graph, ops []Operation) { ops[0].Deterministic = false }},
		{"image list", func(_ *Graph, ops []Operation) { ops[0].Outputs[0].Kind = "image" }},
		{"set list", func(_ *Graph, ops []Operation) { ops[0].Outputs[0].Set = true }},
		{"scalar producer", func(_ *Graph, ops []Operation) { ops[1].Outputs[0].Set = false }},
		{"missing list", func(g *Graph, _ []Operation) { g.Outputs[0].Probe.Port = "missing" }},
		{"path and probe", func(g *Graph, _ []Operation) { g.Outputs[0].Path = "other" }},
		{"source reference", func(g *Graph, _ []Operation) { g.Outputs[0].Probe = &Ref{Input: "maps"} }},
		{"requires full run", func(g *Graph, _ []Operation) { g.Nodes[1].In["in"] = Ref{Node: "resize", Port: "image"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, r := probedGraph(t)
			tc.change(&g, r["pack"].Operations)
			if ps := Validate(g, r); len(ps) == 0 {
				t.Fatal("accepted invalid probe graph")
			}
		})
	}
}

func TestExpandProbed(t *testing.T) {
	g, r := probedGraph(t)
	g.Nodes = append(g.Nodes, Node{ID: "collect", Op: "magick.collect", In: map[string]Ref{"images": {Node: "resize", Port: "image"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "all.jpg", From: Ref{Node: "collect", Port: "image"}})
	base := mustPlan(t, g, r, inputs(), "")
	probes := g.ProbeSteps(base)
	if len(probes) != 1 || probes[0].NodeID != "probe" || len(base.Outputs) != 0 {
		t.Fatalf("unexpanded: %+v; probes %+v", base, probes)
	}
	key := probes[0].Key
	expand := func(names ...string) Plan {
		t.Helper()
		p, problems, err := ExpandProbed(base, map[string][]string{key: append([]string{}, names...)})
		if err != nil || len(problems) > 0 {
			t.Fatal(err, problems)
		}
		return p
	}
	p := expand("b.png", "sub/a.png")
	one := p.For("small/a.jpg")
	if len(p.Outputs) != 5 || len(one.Steps) != 2 || len(one.Outputs) != 1 {
		t.Fatalf("expanded %+v; pruned %+v", p, one)
	}
	in := one.Steps[1].Inputs[0]
	if in.Output != "files/sub/a.png" || in.Name != "sub/a.png" || in.StepKey != one.Steps[0].Key {
		t.Fatalf("member input %+v", in)
	}
	if direct := p.For("sub/a.png"); len(direct.Steps) != 1 || direct.Outputs[0].Output != "files/sub/a.png" || direct.Outputs[0].Open {
		t.Fatalf("direct %+v", direct)
	}
	if len(p.For("all.jpg").Steps) != 4 || len(expand().For("all.jpg").Steps) != 1 {
		t.Fatal("aggregate requires a known, possibly empty list")
	}
	reordered := expand("sub/a.png", "b.png")
	if reordered.Key != p.Key || !reflect.DeepEqual(reordered.Steps, p.Steps) {
		t.Fatal("list order changed plan")
	}
	changed := expand("sub/a.png", "c.png")
	if changed.Key == p.Key || changed.For("small/a.jpg").Steps[1].Key != one.Steps[1].Key || changed.For("small/c.jpg").Steps[1].Key == p.For("small/b.jpg").Steps[1].Key {
		t.Fatal("unexpected member invalidation")
	}
	other := inputs()
	other["maps"][0].VersionID = "new"
	newBase := mustPlan(t, g, r, other, "")
	newPlan, problems, err := ExpandProbed(newBase, map[string][]string{g.ProbeSteps(newBase)[0].Key: {"sub/a.png"}})
	if len(problems) > 0 || err != nil || newPlan.For("small/a.jpg").Steps[1].Key == one.Steps[1].Key {
		t.Fatalf("new producer key: %v", err)
	}
	for _, bad := range [][]string{{"../bad"}, {"a", "a"}, {"a", "a/b"}, {"all.jpg"}, {"a.png", "other/a.png"}} {
		if _, ps, err := ExpandProbed(base, map[string][]string{key: bad}); err != nil || len(ps) != 1 || ps[0].StepKey != key {
			t.Errorf("accepted names %q", bad)
		}
	}
	if len(base.Outputs) != 0 {
		t.Fatal("expansion mutated original plan")
	}
}

func TestPartiallyProbedSourceFanout(t *testing.T) {
	g, r := probedGraph(t)
	spec := g.Inputs["maps"]
	spec.Max = nil
	g.Inputs["maps"] = spec
	g.Nodes[1].Each, g.Nodes[2].Each = "maps", "maps"
	g.Outputs[0].Path = "{maps.stem}/"
	g.Outputs[1].Path = "small/{maps.stem}/{extract.files.stem}.jpg"
	provider := r["pack"]
	provider.Operations = append(provider.Operations, Operation{ID: "pack.bundle", Class: "job", Inputs: []Port{{Name: "source", Kind: "image"}, {Name: "files", Kind: "image", Set: true}}, Outputs: []Port{{Name: "out", Kind: "any"}}})
	r["pack"] = provider
	g.Nodes = append(g.Nodes, Node{ID: "bundle", Op: "pack.bundle", Each: "maps", In: map[string]Ref{"source": {Input: "maps"}, "files": {Node: "extract", Port: "files"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "bundle/{maps.stem}", From: Ref{Node: "bundle", Port: "out"}})
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "v2"})
	base := mustPlan(t, g, r, in, "")
	probes := g.ProbeSteps(base)
	if len(probes) != 2 {
		t.Fatal(probes)
	}
	lists := map[string][]string{probes[1].Key: {"second.png"}}
	for range 2 {
		p, problems, err := ExpandProbed(base, lists)
		if err != nil || len(problems) > 0 {
			t.Fatal(err, problems)
		}
		bundle := p.For("bundle/b")
		if len(bundle.Steps) != 2 || len(bundle.Steps[1].Inputs) != 2 || bundle.Steps[1].Inputs[0].Output != "files/second.png" {
			t.Fatalf("wrong source group: %+v", bundle)
		}
		if len(lists) == 1 && len(p.For("bundle/a").Steps) != 0 {
			t.Fatal("planned a bundle before its list was known")
		}
		lists[probes[0].Key] = []string{"first.png"}
	}
}

func TestProbeKeyIdentifiesOneList(t *testing.T) {
	g, r := probedGraph(t)
	ops := r["pack"].Operations
	ops[0].Outputs = append(ops[0].Outputs, Port{Name: "more", Kind: "json"})
	ops[1].Outputs = append(ops[1].Outputs, Port{Name: "more", Kind: "image", Set: true})
	other := g.Nodes[1]
	other.ID = "secondProbe"
	g.Nodes = append(g.Nodes, other)
	g.Outputs = append(g.Outputs, OutputSpec{Probe: &Ref{Node: "secondProbe", Port: "more"}, From: Ref{Node: "extract", Port: "more"}})
	if _, err := BuildPlan(g, r, inputs(), nil); err == nil {
		t.Fatal("two different lists share one probe key")
	}
	g.Outputs[2].Probe.Port = "list"
	base := mustPlan(t, g, r, inputs(), "")
	if got := g.ProbeSteps(base); len(got) != 1 {
		t.Fatalf("identical probes ran twice: %+v", got)
	}
}

func TestFanoutAfterOpenSetBuilt(t *testing.T) {
	g, r := probedGraph(t)
	g.Outputs = g.Outputs[1:]
	g.Nodes = append(g.Nodes[:1], g.Nodes[2:]...)
	base := mustPlan(t, g, r, inputs(), "")
	if len(g.ProbeSteps(base)) != 0 || len(base.Steps) != 1 || len(base.Outputs) != 0 {
		t.Fatalf("unbuilt set %+v", base)
	}
	p, problems, err := ExpandProbed(base, map[string][]string{base.Steps[0].Key: {"child.png"}})
	if len(problems) > 0 || err != nil || len(p.For("small/child.jpg").Steps) != 2 {
		t.Fatalf("built set %+v: %v", p, err)
	}
}

func nestedProbe(t *testing.T) (Graph, Registry, map[string][]File) {
	g, r := probedGraph(t)
	g.Inputs = graph(true).Inputs
	g.Nodes[1].Each, g.Nodes[2].Each = "maps", "maps"
	g.Outputs[0].Path = "{maps.stem}/"
	g.Outputs[1].Path = "small/{maps.stem}/{extract.files.stem}.jpg"
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "b"})
	return g, r, in
}

func TestProbeFanoutDirectoryAndNestedIdentity(t *testing.T) {
	g, r, in := nestedProbe(t)
	for _, path := range []string{"", "*", "dir/", "{maps.stem}"} {
		g.Outputs[0].Path = path
		if len(Validate(g, r)) == 0 {
			t.Errorf("accepted %q", path)
		}
	}
	g.Outputs[0].Path = "{maps.stem}/"
	base := mustPlan(t, g, r, in, "")
	lists := map[string][]string{}
	for _, s := range g.ProbeSteps(base) {
		lists[s.Key] = []string{"page1.png"}
	}
	p, ps, err := ExpandProbed(base, lists)
	if err != nil || len(ps) > 0 {
		t.Fatal(ps, err)
	}
	for _, stem := range []string{"a", "b"} {
		o := p.For(stem + "/page1.png")
		if len(o.Outputs) != 1 || o.Outputs[0].Output != "files/page1.png" {
			t.Fatal(o)
		}
		chain := p.For("small/" + stem + "/page1.jpg").Steps
		if len(chain) != 2 || chain[1].Element != "source/"+stem+".png/page1.png" || chain[1].Inputs[0].Output != "files/page1.png" {
			t.Fatal(chain)
		}
	}
}

func TestBadProbeIsLocal(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Nodes = append(g.Nodes, Node{ID: "all", Op: "magick.collect", In: map[string]Ref{"images": {Input: "maps"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "a/dir/keep", From: Ref{Node: "all", Port: "image"}})
	base := mustPlan(t, g, r, in, "")
	probes := g.ProbeSteps(base)
	tooMany := make([]string, 10001)
	for i := range tooMany {
		tooMany[i] = strconv.Itoa(i)
	}
	for _, bad := range [][]string{
		{"../bad"}, {"/abs"}, {"C:/abs"}, {"a\x00b"}, {"a//b"}, {"a\\b"},
		{strings.Repeat("é", 128)}, {strings.Repeat("abc/", 256) + "a"},
		{"dup", "dup"}, {"A", "a"}, {"d", "D/f"}, {"DIR"}, {"Dir/Keep"}, {"dir/KEEP/f"}, tooMany, nil,
	} {
		lists := map[string][]string{probes[0].Key: bad, probes[1].Key: {"page1.png"}}
		p, ps, err := ExpandProbed(base, lists)
		if err != nil || len(ps) != 1 || ps[0].StepKey != probes[0].Key || ps[0].Message == "" {
			t.Fatalf("bad length %d: %v, %v", len(bad), ps, err)
		}
		if len(p.Outputs) != 3 || len(p.For("small/b/page1.jpg").Steps) != 2 || len(p.For("a/dir/keep").Steps) != 1 {
			t.Fatal(p.Outputs)
		}
	}
	for _, raw := range []string{`{`, `null`, `["ok",null]`, `[4]`, `[] []`} {
		names, err := DecodeProbeList(json.RawMessage(raw))
		if names != nil || err == nil {
			t.Fatal(raw, names, err)
		}
	}
	if names, err := DecodeProbeList(json.RawMessage(`[]`)); err != nil || names == nil {
		t.Fatal(names, err)
	}
}

func TestDiscoveryAndDetachedPlans(t *testing.T) {
	g, r := probedGraph(t)
	for _, kind := range []string{"probe", "set"} {
		if kind == "set" {
			g.Outputs = g.Outputs[1:]
			g.Nodes = append(g.Nodes[:1], g.Nodes[2:]...)
		}
		base := mustPlan(t, g, r, inputs(), "")
		needs := base.Pending(nil)
		if len(needs) != 1 || needs[0].Kind != kind || needs[0].StepKey != needs[0].Step.Key || base.Complete(nil) {
			t.Fatal(needs)
		}
		lists := map[string][]string{needs[0].StepKey: {"a.png"}}
		if !base.Complete(lists) || len(base.Pending(lists)) != 0 {
			t.Fatal("not complete")
		}
		data, err := json.Marshal(base)
		if err != nil {
			t.Fatal(err)
		}
		var copied Plan
		if err := json.Unmarshal(data, &copied); err != nil {
			t.Fatal(err)
		}
		expanded, ps, err := ExpandProbed(copied, lists)
		if err != nil || len(ps) > 0 || len(expanded.For("small/a.jpg").Steps) != 2 || !reflect.DeepEqual(copied.Pending(nil), needs) {
			t.Fatalf("JSON round trip: %v, %v, %v", expanded.Outputs, ps, err)
		}
		out := expanded.Outputs[0]
		for _, q := range []Plan{expanded.For(out.Path), expanded.Index().For(out.Path), expanded.Index().ForOutputs(out)} {
			if _, _, err := ExpandProbed(q, lists); err == nil {
				t.Fatal("accepted a pruned worker plan")
			}
		}
	}
}

func TestTwoSetPortsNameTheirMembers(t *testing.T) {
	g, r := probedGraph(t)
	r["pack"].Operations[1].Outputs = append(r["pack"].Operations[1].Outputs, Port{Name: "other", Kind: "image", Set: true})
	g.Outputs[0].Path = "one/"
	g.Outputs = append(g.Outputs, OutputSpec{Path: "two/", Probe: g.Outputs[0].Probe, From: Ref{Node: "extract", Port: "other"}})
	base := mustPlan(t, g, r, inputs(), "")
	p, ps, err := ExpandProbed(base, map[string][]string{g.ProbeSteps(base)[0].Key: {"same.png"}})
	if err != nil || len(ps) > 0 {
		t.Fatal(ps, err)
	}
	one, two := p.For("one/same.png"), p.For("two/same.png")
	if len(one.Outputs) != 1 || len(two.Outputs) != 1 || one.Outputs[0].Output != "files/same.png" || two.Outputs[0].Output != "other/same.png" || one.Outputs[0].StepKey != two.Outputs[0].StepKey {
		t.Fatal(one, two)
	}
}

func TestOpenSetDiscoveryWaves(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Nodes = []Node{g.Nodes[2], {ID: "pages", Op: "pack.extract", Each: "extract.files", In: map[string]Ref{"in": {Node: "extract", Port: "files"}}}, g.Nodes[0]}
	g.Nodes[2].Each = "pages.files"
	g.Nodes[2].In["image"] = Ref{Node: "pages", Port: "files"}
	g.Outputs = []OutputSpec{
		{Path: "{maps.stem}/{extract.files.stem}/", From: Ref{Node: "pages", Port: "files"}},
		{Path: "small/{maps.stem}/{extract.files.stem}/{pages.files.stem}.jpg", From: Ref{Node: "resize", Port: "image"}},
	}
	base := mustPlan(t, g, r, in, "")
	first := base.Pending(nil)
	if len(first) != 2 {
		t.Fatal(first)
	}
	lists := map[string][]string{}
	for _, need := range first {
		if need.Kind != "set" || need.Step.NodeID != "extract" {
			t.Fatal(need)
		}
		lists[need.StepKey] = []string{"chapter.png"}
	}
	second := base.Pending(lists)
	if len(second) != 2 || base.Complete(lists) {
		t.Fatal(second)
	}
	for _, need := range second {
		if need.Step.NodeID != "pages" {
			t.Fatal(need)
		}
		lists[need.StepKey] = []string{"sub/page1.png"}
	}
	p, ps, err := ExpandProbed(base, lists)
	if len(ps) != 0 || err != nil || !p.Complete(lists) {
		t.Fatal(ps, err)
	}
	for _, outer := range []string{"a", "b"} {
		chain := p.For("small/" + outer + "/chapter/page1.jpg").Steps
		if len(chain) != 3 || chain[2].Element != "source/"+outer+".png/chapter.png/sub/page1.png" {
			t.Fatal(chain)
		}
		one := p.For(outer + "/chapter/sub/page1.png")
		if len(one.Outputs) != 1 || one.Outputs[0].Open || one.Outputs[0].Output != "files/sub/page1.png" {
			t.Fatal(one.Outputs)
		}
	}
	g.Outputs[0].Path = "{extract.files.stem}/"
	if len(Validate(g, r)) == 0 {
		t.Fatal("accepted open directory missing the outer variable")
	}
}

func TestOptionalOpenResults(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Nodes = g.Nodes[2:]
	g.Outputs = g.Outputs[:1]
	g.Outputs[0].Probe = nil
	base := mustPlan(t, g, r, in, "")
	lists := map[string][]string{base.Steps[0].Key: {"page.png"}}
	p, ps, err := ExpandProbed(base, lists)
	if err != nil || len(ps) != 0 || len(p.Pending(lists)) != 0 {
		t.Fatal(ps, err, p.Pending(lists))
	}
	if o := p.For("a/page.png").Outputs; len(o) != 1 || o[0].Output != "files/page.png" || o[0].Open {
		t.Fatal(o)
	}
	if o := p.For("b/unknown").Outputs; len(o) != 1 || !o[0].Open {
		t.Fatal(o)
	}
}

func TestOpenMultiportManifest(t *testing.T) {
	g, r := probedGraph(t)
	g.Nodes = g.Nodes[2:]
	r["pack"].Operations[1].Outputs = append(r["pack"].Operations[1].Outputs, Port{Name: "thumbs", Set: true, Kind: "image"})
	g.Outputs = []OutputSpec{{Path: "one/", From: Ref{Node: "extract", Port: "files"}}, {Path: "two/", From: Ref{Node: "extract", Port: "thumbs"}}}
	base := mustPlan(t, g, r, inputs(), "")
	key := base.Steps[0].Key
	p, ps, err := ExpandProbed(base, map[string][]string{key: {"files/same.png", "thumbs/same.png"}})
	if err != nil || len(ps) > 0 {
		t.Fatal(ps, err)
	}
	for path, entry := range map[string]string{"one/same.png": "files/same.png", "two/same.png": "thumbs/same.png"} {
		o := p.For(path).Outputs
		if len(o) != 1 || o[0].Output != entry {
			t.Fatal(o)
		}
	}
}

func TestDeclaredMemberPathWinsAcrossProbes(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Outputs[1].Path = "{extract.files.stem}/fixed"
	base := mustPlan(t, g, r, in, "")
	probes := g.ProbeSteps(base)
	// Put the clashing list first in step-key order.
	if probes[0].Key > probes[1].Key {
		probes[0], probes[1] = probes[1], probes[0]
	}
	from := strings.TrimSuffix(strings.TrimPrefix(probes[0].Element, "source/"), ".png")
	lists := map[string][]string{probes[0].Key: {"fixed"}, probes[1].Key: {from + ".png"}}
	p, ps, err := ExpandProbed(base, lists)
	if err != nil || len(ps) != 1 || ps[0].StepKey != probes[0].Key || len(p.For(from+"/fixed").Steps) != 2 {
		t.Fatal(p.Outputs, ps, err)
	}
}

func TestOpenScalarFanoutNames(t *testing.T) {
	g := graph(true)
	g.Outputs[0].Path = "{maps.stem}/"
	base := mustPlan(t, g, registry(), inputs(), "")
	p, ps, err := ExpandProbed(base, map[string][]string{base.Steps[0].Key: {"image"}})
	if err != nil || len(ps) > 0 || len(p.Outputs) != 1 || p.Outputs[0].Path != "a/image" || p.Outputs[0].Output != "image" || p.Outputs[0].Open {
		t.Fatal(p.Outputs, ps, err)
	}
}

func TestSetOutputRequiresMemberName(t *testing.T) {
	g, r := probedGraph(t)
	g.Outputs = []OutputSpec{{Path: "fixed.jpg", From: Ref{Node: "extract", Port: "files"}}}
	if len(Validate(g, r)) == 0 {
		t.Fatal("an entire set was exposed as a single file")
	}
}

func TestProbeHonorsDeferredDeclaredPath(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Nodes = append(g.Nodes, Node{ID: "all", Op: "magick.collect", In: map[string]Ref{"images": {Node: "resize", Port: "image"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "a/preview/final", From: Ref{Node: "all", Port: "image"}})
	p := mustPlan(t, g, r, in, "")
	key := g.ProbeSteps(p)[0].Key
	got, ps, err := ExpandProbed(p, map[string][]string{key: {"preview"}})
	if err != nil || len(ps) != 1 || ps[0].StepKey != key || len(got.Outputs) != 0 {
		t.Fatal(got.Outputs, ps, err)
	}
}

func TestProbeDirectoryClashIsLocal(t *testing.T) {
	g, r, in := nestedProbe(t)
	g.Nodes = append(g.Nodes, Node{ID: "all", Op: "magick.collect", In: map[string]Ref{"images": {Input: "maps"}}})
	g.Outputs = append(g.Outputs, OutputSpec{Path: "a", From: Ref{Node: "all", Port: "image"}})
	base := mustPlan(t, g, r, in, "")
	probes := g.ProbeSteps(base)
	p, ps, err := ExpandProbed(base, map[string][]string{probes[0].Key: {"page.png"}, probes[1].Key: {"page.png"}})
	if err != nil || len(ps) != 1 || ps[0].StepKey != probes[0].Key || len(p.Outputs) != 3 {
		t.Fatal(p.Outputs, ps, err)
	}
}
