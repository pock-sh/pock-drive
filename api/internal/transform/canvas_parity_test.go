package transform

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

// testdata/canvas_parity.json holds graphs with the problems Validate reports
// for them. The web app's port of Validate (web/src/lib/transformValidate.ts)
// is tested against the same file, so the two can't drift apart unnoticed:
// when validate.go changes, this test fails until the file is regenerated
//
//	go test ./internal/transform -run TestCanvasParity -update-parity
//
// and the web test then shows where the port needs the same change.
var updateParity = flag.Bool("update-parity", false, "rewrite testdata/canvas_parity.json from Validate")

const parityFile = "testdata/canvas_parity.json"

type parityCase struct {
	Name     string          `json:"name"`
	Graph    json.RawMessage `json:"graph"`
	Problems []Problem       `json:"problems"`
}

func TestCanvasParity(t *testing.T) {
	registry, graphs := parityGraphs()
	var b bytes.Buffer
	reg, err := json.Marshal(registry)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&b, "{\"registry\":%s,\n\"cases\":[\n", reg)
	for i, c := range graphs {
		raw, err := json.Marshal(c.graph)
		if err != nil {
			t.Fatal(err)
		}
		// As the API reads a graph: strictly.
		var g Graph
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&g); err != nil {
			t.Fatalf("%s: fixture graph doesn't decode: %v", c.name, err)
		}
		problems := Validate(g, registry)
		if problems == nil {
			problems = []Problem{}
		}
		line, err := json.Marshal(parityCase{c.name, raw, problems})
		if err != nil {
			t.Fatal(err)
		}
		sep := ","
		if i == len(graphs)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "%s%s\n", line, sep)
	}
	b.WriteString("]}\n")
	if *updateParity {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(parityFile, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	have, err := os.ReadFile(parityFile)
	if err != nil {
		t.Fatalf("%v (run with -update-parity to create it)", err)
	}
	if !bytes.Equal(have, b.Bytes()) {
		haveLines, wantLines := strings.Split(string(have), "\n"), strings.Split(b.String(), "\n")
		for i := 0; i < len(haveLines) && i < len(wantLines); i++ {
			if haveLines[i] != wantLines[i] {
				t.Fatalf("%s is out of date with Validate at line %d:\n have %s\n want %s\nRegenerate with -update-parity and update web/src/lib/transformValidate.ts to match.", parityFile, i+1, haveLines[i], wantLines[i])
			}
		}
		t.Fatalf("%s is out of date with Validate (%d lines, want %d); regenerate with -update-parity", parityFile, len(haveLines), len(wantLines))
	}
}

type parityGraph struct {
	name  string
	graph map[string]any
}

// parityGraphs builds the fixture graphs: hand-written cases for the rules the
// graph editor depends on, then a few hundred random ones from a fixed seed.
func parityGraphs() (Registry, []parityGraph) {
	open := json.RawMessage(`{"type":"object","additionalProperties":true}`)
	port := func(name string, kind Kind, set bool) Port { return Port{Name: name, Kind: kind, Set: set} }
	op := func(id, class string, det bool, in, out []Port) Operation {
		return Operation{ID: id, Inputs: in, Outputs: out, Settings: open, Class: class, TimeoutSeconds: 30, MemoryMB: 512, Deterministic: det}
	}
	registry := Registry{
		"m": {ID: "m", Available: true, Digest: "d1", Operations: []Operation{
			op("m.resize", "inline", true, []Port{port("in", "image", false)}, []Port{port("out", "image", false)}),
			op("m.overlay", "inline", true, []Port{port("base", "image", false), port("top", "image", false)}, []Port{port("out", "image", false)}),
			op("m.montage", "inline", true, []Port{port("in", "image", true)}, []Port{port("out", "image", false)}),
			op("m.split", "inline", true, []Port{port("in", "image", false)}, []Port{port("parts", "image", true)}),
			op("m.names", "inline", true, []Port{port("in", "image", false)}, []Port{port("list", "json", false)}),
			op("m.mix", "inline", true, []Port{port("a", "image", false), port("b", "image", true)}, []Port{port("out", "image", true)}),
			op("m.anything", "inline", true, []Port{port("in", "any", false)}, []Port{port("out", "", false), port("list", "any", false)}),
		}},
		"f": {ID: "f", Available: true, Digest: "d2", Operations: []Operation{
			op("f.frames", "job", true, []Port{port("in", "video", false)}, []Port{port("frames", "image", true)}),
			op("f.list", "inline", true, []Port{port("in", "video", false)}, []Port{port("list", "json", false)}),
			op("f.poster", "inline", true, []Port{port("in", "video", false)}, []Port{port("out", "image", false)}),
			op("f.slowlist", "job", true, []Port{port("in", "video", false)}, []Port{port("list", "json", false)}),
			op("f.randlist", "inline", false, []Port{port("in", "video", false)}, []Port{port("list", "json", false)}),
			op("f.odd", "weird", true, []Port{port("in", "video", false)}, []Port{port("out", "video", false)}),
		}},
	}
	type obj = map[string]any
	inputs := func() obj {
		return obj{
			"imgs":  obj{"match": "*.png", "min": 1, "kind": "image"},
			"masks": obj{"match": "*.m.png", "min": 1, "kind": "image"},
			"logo":  obj{"match": "logo.png", "min": 1, "max": 1, "kind": "image"},
			"vids":  obj{"match": "*.mp4", "min": 1, "kind": "video"},
			"clip":  obj{"match": "c.mp4", "min": 1, "max": 1, "kind": "video"},
		}
	}
	in := func(name string) obj { return obj{"input": name} }
	nr := func(node, port string) obj { return obj{"node": node, "port": port} }
	step := func(id, op string, ins obj, each string) obj {
		s := obj{"id": id, "op": op, "settings": obj{}, "in": ins}
		if each != "" {
			s["each"] = each
		}
		return s
	}
	out := func(path string, from any, probe any) obj {
		o := obj{"path": path, "from": from}
		if probe != nil {
			o["probe"] = probe
		}
		return o
	}
	graph := func(nodes []any, outputs []any) obj { return obj{"inputs": inputs(), "nodes": nodes, "outputs": outputs} }

	cases := []parityGraph{
		{"empty", obj{"inputs": obj{}, "nodes": []any{}, "outputs": []any{}}},
		{"per file", graph([]any{step("a", "m.resize", obj{"in": in("imgs")}, "imgs")}, []any{out("{imgs.stem}.png", nr("a", "out"), nil)})},
		{"inherited fan-out", graph([]any{
			step("s1", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("s2", "m.overlay", obj{"base": nr("s1", "out"), "top": in("imgs")}, ""),
		}, []any{out("{imgs.stem}.png", nr("s2", "out"), nil)})},
		{"inherited fan-out lost", graph([]any{
			step("s1", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("s2", "m.overlay", obj{"base": in("logo"), "top": in("imgs")}, ""),
		}, []any{out("{imgs.stem}.png", nr("s2", "out"), nil)})},
		{"inherited fan-out kept by each", graph([]any{
			step("s1", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("s2", "m.overlay", obj{"base": in("logo"), "top": in("imgs")}, "imgs"),
		}, []any{out("{imgs.stem}.png", nr("s2", "out"), nil)})},
		{"two sets combined", graph([]any{
			step("s1", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("s2", "m.overlay", obj{"base": nr("s1", "out"), "top": in("masks")}, "masks"),
		}, []any{out("{masks.stem}.png", nr("s2", "out"), nil)})},
		{"each unused", graph([]any{step("a", "f.poster", obj{"in": in("clip")}, "vids")}, []any{out("p.png", nr("a", "out"), nil)})},
		{"each on a single file", graph([]any{step("a", "f.poster", obj{"in": in("clip")}, "clip")}, []any{out("p.png", nr("a", "out"), nil)})},
		{"each on an upstream set port", graph([]any{
			step("f", "f.frames", obj{"in": in("clip")}, ""),
			step("r", "m.resize", obj{"in": nr("f", "frames")}, "f.frames"),
		}, []any{out("{f.frames.stem}.png", nr("r", "out"), nil)})},
		{"diamond", graph([]any{
			step("a", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("b", "m.resize", obj{"in": nr("a", "out")}, ""),
			step("c", "m.resize", obj{"in": nr("a", "out")}, ""),
			step("d", "m.overlay", obj{"base": nr("b", "out"), "top": nr("c", "out")}, ""),
		}, []any{out("{imgs.stem}.png", nr("d", "out"), nil)})},
		{"diamond of two sets", graph([]any{
			step("a", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("b", "m.resize", obj{"in": in("masks")}, "masks"),
			step("d", "m.overlay", obj{"base": nr("a", "out"), "top": nr("b", "out")}, ""),
		}, []any{out("{imgs.stem}/", nr("d", "out"), nil)})},
		{"probe", graph([]any{
			step("names", "f.list", obj{"in": in("vids")}, "vids"),
			step("split", "f.frames", obj{"in": in("vids")}, "vids"),
		}, []any{out("{vids.stem}/", nr("split", "frames"), nr("names", "list"))})},
		{"probe fan-out differs", graph([]any{
			step("names", "f.list", obj{"in": in("clip")}, ""),
			step("split", "f.frames", obj{"in": in("vids")}, "vids"),
		}, []any{out("{vids.stem}/", nr("split", "frames"), nr("names", "list"))})},
		{"probe reads a step", graph([]any{
			step("pre", "f.poster", obj{"in": in("vids")}, "vids"),
			step("names", "m.names", obj{"in": nr("pre", "out")}, ""),
			step("split", "f.frames", obj{"in": in("vids")}, "vids"),
		}, []any{out("{vids.stem}/", nr("split", "frames"), nr("names", "list"))})},
		{"probe on a single file", graph([]any{
			step("names", "f.list", obj{"in": in("vids")}, "vids"),
			step("p", "f.poster", obj{"in": in("vids")}, "vids"),
		}, []any{out("{vids.stem}/", nr("p", "out"), nr("names", "list"))})},
		{"probe not quick, not deterministic, not a list", graph([]any{
			step("slow", "f.slowlist", obj{"in": in("clip")}, ""),
			step("rand", "f.randlist", obj{"in": in("clip")}, ""),
			step("split", "f.frames", obj{"in": in("clip")}, ""),
		}, []any{out("a/", nr("split", "frames"), nr("slow", "list")), out("b/", nr("split", "frames"), nr("rand", "list")), out("c/", nr("split", "frames"), nr("split", "frames"))})},
		{"duplicate probed output and one list port", graph([]any{
			step("names", "m.anything", obj{"in": in("clip")}, ""),
			step("split", "f.frames", obj{"in": in("clip")}, ""),
		}, []any{out("a/", nr("split", "frames"), nr("names", "list")), out("b/", nr("split", "frames"), nr("names", "out"))})},
		{"duplicate ids", graph([]any{
			step("x", "f.poster", obj{"in": in("clip")}, ""),
			step("x", "m.resize", obj{"in": in("logo")}, ""),
			step("y", "m.resize", obj{"in": nr("x", "out")}, ""),
		}, []any{out("y.png", nr("y", "out"), nil)})},
		{"empty id and unknown op and odd class", graph([]any{
			step("", "m.resize", obj{"in": in("logo")}, ""),
			step("u", "nobody.knows", obj{"in": in("logo")}, ""),
			step("w", "f.odd", obj{"in": in("clip")}, ""),
		}, []any{out("w.mp4", nr("w", "out"), nil)})},
		{"unknown ports and kinds", graph([]any{
			step("a", "m.resize", obj{"in": in("clip"), "extra": in("logo")}, ""),
			step("b", "m.resize", obj{"in": nr("a", "outt")}, ""),
		}, []any{out("b.png", nr("b", "nope"), nil)})},
		{"odd references", graph([]any{
			step("a", "m.resize", obj{"in": obj{"input": "logo", "node": ""}}, ""),
			step("b", "m.overlay", obj{"base": obj{"input": "logo", "node": "a", "port": "out"}, "top": obj{}}, ""),
			step("c", "m.overlay", obj{"base": obj{"node": "a"}, "top": nil}, ""),
			step("d", "m.resize", nil, ""),
			step("e", "m.resize", obj{"in": in("nope")}, ""),
			step("f", "m.resize", obj{"in": nr("zz", "out")}, ""),
		}, []any{out("a.png", obj{"input": "logo"}, nil), out("b.png", obj{}, nil), out("c/", nr("a", "out"), nil)})},
		{"names like built-in properties", graph([]any{
			step("a", "m.resize", obj{"in": in("constructor")}, "toString"),
			step("b", "m.overlay", obj{"base": nr("__proto__", "out"), "top": nr("a", "hasOwnProperty")}, "a.valueOf"),
		}, []any{out("{toString.stem}.png", nr("b", "out"), nr("constructor", "list"))})},
		{"cycle", graph([]any{
			step("a", "m.resize", obj{"in": nr("b", "out")}, ""),
			step("b", "m.resize", obj{"in": nr("a", "out")}, ""),
		}, []any{out("a.png", nr("a", "out"), nil)})},
		{"paths", graph([]any{
			step("a", "m.resize", obj{"in": in("imgs")}, "imgs"),
			step("s", "m.split", obj{"in": in("logo")}, ""),
			step("one", "m.resize", obj{"in": in("logo")}, ""),
		}, []any{
			out("x.png", nr("a", "out"), nil), out("{imgs.stem}", nr("a", "out"), nil), out("*", nr("a", "out"), nil),
			out("{masks.stem}/", nr("a", "out"), nil), out("parts.png", nr("s", "parts"), nil), out("*", nr("s", "parts"), nil),
			out("one.png", nr("one", "out"), nil), out("one.png", nr("one", "out"), nil), out("one.png/x.png", nr("one", "out"), nil),
			out("{bad}.png", nr("one", "out"), nil), out("{imgs.size}.png", nr("one", "out"), nil), out("a/../b.png", nr("one", "out"), nil),
			out("", nr("s", "parts"), nr("one", "out")), out("*/", nr("s", "parts"), nil), out("{imgs.stem", nr("one", "out"), nil),
		})},
		{"inputs", obj{"inputs": obj{
			"a": obj{"match": "*.png", "min": -1},
			"b": obj{"match": "*.png", "min": 3, "max": 2},
			"c": obj{"match": "*.png", "min": 0, "kind": "pdf"},
		}, "nodes": []any{step("s", "m.montage", obj{"in": in("a")}, "")}, "outputs": []any{out("s.png", nr("s", "out"), nil)}}},
	}

	// Random graphs: steps reading inputs or earlier steps, some `each`, some
	// probes, shuffled, with a few references bent out of shape.
	seed := uint32(20261119)
	rnd := func() float64 {
		seed = seed*1103515245 + 12345
		return float64(seed>>1&0x7fffffff) / float64(0x7fffffff)
	}
	pick := func(n int) int { return int(rnd() * float64(n)) % n }
	var ops []Operation
	for _, name := range sortedKeys(registry) {
		ops = append(ops, registry[name].Operations...)
	}
	inputNames := []string{"clip", "imgs", "logo", "masks", "vids"}
	inputKind := map[string]Kind{"imgs": "image", "masks": "image", "logo": "image", "vids": "video", "clip": "video"}
	odd := []any{obj{}, nil, obj{"input": "logo", "node": ""}, obj{"node": "s0"}, obj{"input": "nope"}, nr("zz", "out"), nr("s0", "nope"), obj{"input": "imgs", "node": "s1", "port": "out"}}
	paths := []string{"o%d/", "{imgs.stem}.png", "*", "", "{vids.stem}/", "o%d.png", "{s0.parts.stem}/", "x/{imgs.name}"}
	for gi := 0; gi < 260; gi++ {
		k := 2 + pick(4)
		ids := make([]string, k)
		for i := range ids {
			ids[i] = fmt.Sprintf("s%d", i)
		}
		if rnd() < 0.05 {
			ids[k-1] = ids[0]
		}
		type made struct {
			id string
			op Operation
		}
		var steps []made
		var nodes []any
		for i := 0; i < k; i++ {
			o := ops[pick(len(ops))]
			ins := obj{}
			for _, p := range o.Inputs {
				if rnd() < 0.15 {
					continue
				}
				if rnd() < 0.06 {
					ins[p.Name] = odd[pick(len(odd))]
					continue
				}
				var cands []any
				for _, name := range inputNames {
					if compatible(inputKind[name], p.Kind) {
						cands = append(cands, in(name))
					}
				}
				for _, s := range steps {
					for _, q := range s.op.Outputs {
						if compatible(q.Kind, p.Kind) {
							cands = append(cands, nr(s.id, q.Name))
						}
					}
				}
				if len(cands) > 0 {
					ins[p.Name] = cands[pick(len(cands))]
				}
			}
			each := ""
			if rnd() < 0.45 {
				cands := append([]string{}, inputNames...)
				for _, s := range steps {
					for _, q := range s.op.Outputs {
						if q.Set {
							cands = append(cands, s.id+"."+q.Name)
						}
					}
				}
				each = cands[pick(len(cands))]
			}
			steps = append(steps, made{ids[i], o})
			nodes = append(nodes, step(ids[i], o.ID, ins, each))
		}
		for i := len(nodes) - 1; i > 0; i-- {
			j := pick(i + 1)
			nodes[i], nodes[j] = nodes[j], nodes[i]
		}
		var outputs []any
		for i, n := 0, 1+pick(2); i < n; i++ {
			s := steps[pick(len(steps))]
			var from any = obj{}
			if len(s.op.Outputs) > 0 {
				from = nr(s.id, s.op.Outputs[pick(len(s.op.Outputs))].Name)
			}
			path := paths[pick(len(paths))]
			if strings.Contains(path, "%d") {
				path = fmt.Sprintf(path, i)
			}
			var probe any
			if rnd() < 0.35 {
				var lists []any
				for _, x := range steps {
					for _, q := range x.op.Outputs {
						if compatible(q.Kind, "json") {
							lists = append(lists, nr(x.id, q.Name))
						}
					}
				}
				if len(lists) > 0 {
					probe = lists[pick(len(lists))]
				}
			}
			outputs = append(outputs, out(path, from, probe))
		}
		cases = append(cases, parityGraph{fmt.Sprintf("random %d", gi), graph(nodes, outputs)})
	}
	return registry, cases
}
