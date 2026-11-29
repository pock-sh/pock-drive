package transform

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	for _, tt := range []struct {
		name, message string
		change        func(*Graph)
	}{
		{"cycle", "cycle", func(g *Graph) { g.Nodes[0].In["image"] = Ref{Node: "resize", Port: "image"} }},
		{"operation", "unknown operation", func(g *Graph) { g.Nodes[0].Op = "unknown" }},
		{"kind", "kind", func(g *Graph) { s := g.Inputs["maps"]; s.Kind = "usd"; g.Inputs["maps"] = s }},
		{"settings type", "integer", func(g *Graph) { g.Nodes[0].Settings = json.RawMessage(`{"width":"large"}`) }},
		{"settings min", "minimum", func(g *Graph) { g.Nodes[0].Settings = json.RawMessage(`{"width":0}`) }},
		{"settings max", "maximum", func(g *Graph) { g.Nodes[0].Settings = json.RawMessage(`{"width":5000}`) }},
		{"settings enum", "Choose one", func(g *Graph) { g.Nodes[0].Settings = json.RawMessage(`{"format":"bmp"}`) }},
		{"settings malformed", "JSON", func(g *Graph) { g.Nodes[0].Settings = json.RawMessage(`{`) }},
		{"each singleton", "set", func(g *Graph) { g.Nodes[0].Each = "maps" }},
		{"each unknown", "each", func(g *Graph) { g.Nodes[0].Each = "missing" }},
		{"template without each", "template", func(g *Graph) { g.Outputs[0].Path = "{maps.stem}.jpg" }},
		{"template attribute", "template", func(g *Graph) { g.Outputs[0].Path = "{maps.bad}.jpg" }},
		{"duplicate outputs", "duplicate", func(g *Graph) { g.Outputs = append(g.Outputs, g.Outputs[0]) }},
		{"duplicate nodes", "duplicate", func(g *Graph) { g.Nodes = append(g.Nodes, g.Nodes[0]) }},
		{"unknown input", "unknown input", func(g *Graph) { g.Nodes[0].In["image"] = Ref{Input: "nope"} }},
		{"unknown node", "unknown node", func(g *Graph) { g.Nodes[0].In["image"] = Ref{Node: "nope", Port: "image"} }},
		{"unknown port", "port", func(g *Graph) { g.Outputs[0].From.Port = "nope" }},
		{"missing port", "port", func(g *Graph) { delete(g.Nodes[0].In, "image") }},
		{"extra port", "port", func(g *Graph) { g.Nodes[0].In["extra"] = Ref{Input: "maps"} }},
		{"ambiguous ref", "reference", func(g *Graph) { g.Nodes[0].In["image"] = Ref{Input: "maps", Node: "resize", Port: "image"} }},
		{"set to scalar", "set", func(g *Graph) { s := g.Inputs["maps"]; s.Max = nil; g.Inputs["maps"] = s }},
		{"unsafe path", "path", func(g *Graph) { g.Outputs[0].Path = "../x" }},
		{"bad selector", "match", func(g *Graph) { s := g.Inputs["maps"]; s.Match = "../x"; g.Inputs["maps"] = s }},
		{"bad bounds", "max", func(g *Graph) { s := g.Inputs["maps"]; s.Min = 2; g.Inputs["maps"] = s }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := graph(false)
			tt.change(&g)
			ps := Validate(g, registry())
			found := false
			for _, p := range ps {
				if p.Path == "" {
					t.Error("empty problem path")
				}
				if strings.Contains(p.Message, tt.message) {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %q, got %+v", tt.message, ps)
			}
		})
	}
	for _, each := range []bool{false, true} {
		if ps := Validate(graph(each), registry()); len(ps) > 0 {
			t.Fatal(ps)
		}
	}
}

func TestRequiredAndNestedSettings(t *testing.T) {
	r := registry()
	p := r["magick"]
	p.Operations[0].Settings = json.RawMessage(`{"type":"object","properties":{"options":{"type":"object","properties":{"quality":{"type":"number","minimum":0,"maximum":1}},"required":["quality"]}},"required":["options"]}`)
	r["magick"] = p
	for _, raw := range []string{`{}`, `{"options":{}}`, `{"options":{"quality":2}}`} {
		g := graph(false)
		g.Nodes[0].Settings = json.RawMessage(raw)
		if ps := Validate(g, r); len(ps) == 0 {
			t.Errorf("accepted %s", raw)
		}
	}
	g := graph(false)
	g.Nodes[0].Settings = json.RawMessage(`{"options":{"quality":0.5}}`)
	if ps := Validate(g, r); len(ps) > 0 {
		t.Fatal(ps)
	}
}

func TestSchemaSubset(t *testing.T) {
	for _, tt := range []struct {
		name, schema, settings string
		valid                  bool
	}{
		{"nested defaults", `{"properties":{"options":{"type":"object","default":{},"properties":{"quality":{"type":"integer","default":90}}}}}`, `{}`, true},
		{"null union", `{"properties":{"value":{"type":["string","null"]}}}`, `{"value":null}`, true},
		{"boolean", `{"properties":{"value":{"type":"boolean"}}}`, `{"value":false}`, true},
		{"array", `{"properties":{"value":{"type":"array"}}}`, `{"value":[1,"a"]}`, true},
		{"object without properties", `{"type":"object"}`, `{"extra":1}`, true},
		{"declared properties", `{"properties":{}}`, `{"extra":1}`, false},
		{"open properties", `{"properties":{},"additionalProperties":true}`, `{"extra":1}`, true},
		{"closed properties", `{"properties":{},"additionalProperties":false}`, `{"extra":1}`, false},
		{"open nested object", `{"properties":{"options":{"type":"object"}}}`, `{"options":{"extra":1}}`, true},
		{"no schema", "", `{"extra":1}`, true},
		{"exact large integer", `{"properties":{"value":{"type":"integer","maximum":9007199254740992}}}`, `{"value":9007199254740993}`, false},
		{"integer fraction", `{"properties":{"value":{"type":"integer"}}}`, `{"value":0.1}`, false},
		{"integer exponent", `{"properties":{"value":{"type":"integer"}}}`, `{"value":1e30}`, true},
		{"normalized numeric enum", `{"properties":{"value":{"enum":[1.0]}}}`, `{"value":1}`, true},
		{"invalid default", `{"properties":{"value":{"type":"integer","default":"bad"}}}`, `{}`, false},
		{"unsupported schema", `{"additionalProperties":42}`, `{}`, false},
		{"malformed schema", `{`, `{}`, false},
		{"bad type", `{"type":{}}`, `{}`, false},
		{"bad union", `{"type":[]}`, `{}`, false},
		{"bad required", `{"required":[1]}`, `{}`, false},
		{"bad property", `{"properties":{"x":false}}`, `{}`, false},
		{"bad bound", `{"minimum":"1"}`, `{}`, false},
		{"bad enum", `{"enum":[]}`, `{}`, false},
		{"trailing value", `{}`, `{} {}`, false},
		{"null settings", `{}`, `null`, false},
		{"bounded exponent", `{}`, `{"value":1e10001}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := registry()
			p := r["magick"]
			p.Operations[0].Settings = json.RawMessage(tt.schema)
			r["magick"] = p
			g := graph(false)
			g.Nodes[0].Settings = json.RawMessage(tt.settings)
			problems := Validate(g, r)
			if (len(problems) == 0) != tt.valid {
				t.Fatalf("problems = %+v", problems)
			}
		})
	}
}

func TestFanoutValidation(t *testing.T) {
	g := graph(true)
	g.Inputs["other"] = g.Inputs["maps"]
	g.Nodes = append(g.Nodes,
		Node{ID: "other", Op: "magick.resize", Each: "other", In: map[string]Ref{"image": {Input: "other"}}},
		Node{ID: "combine", Op: "magick.combine", In: map[string]Ref{"left": {Node: "resize", Port: "image"}, "right": {Node: "other", Port: "image"}}})
	r := registry()
	p := r["magick"]
	p.Operations = append(p.Operations, Operation{ID: "magick.combine", Inputs: []Port{{Name: "left", Kind: "image"}, {Name: "right", Kind: "image"}}, Outputs: []Port{{Name: "image", Kind: "image"}}, Class: "inline"})
	r["magick"] = p
	if ps := Validate(g, r); len(ps) == 0 {
		t.Fatal("accepted cross-product fan-out")
	}
	g = chain(graph(true))
	g.Nodes[1].Each = "maps"
	if ps := Validate(g, registry()); len(ps) > 0 {
		t.Fatal(ps)
	}
	g.Nodes[0].Each = "missing"
	if ps := Validate(g, registry()); len(ps) == 0 {
		t.Fatal("accepted missing each input")
	}
}

func TestDeclaredFanoutPathNeedsElement(t *testing.T) {
	for _, g := range []Graph{graph(true), chain(graph(true))} {
		g.Outputs[0].Path = "thumb/preview.jpg"
		ps := Validate(g, registry())
		if len(ps) != 1 || ps[0].Path != "outputs[0].path" || !strings.Contains(ps[0].Message, "maps") {
			t.Errorf("fixed output of %s: got %+v", g.Outputs[0].From.Node, ps)
		}
	}
}

func TestValidateFileFolderConflict(t *testing.T) {
	for _, paths := range [][2]string{{"a.jpg", "a.jpg/x.jpg"}, {"a.jpg/sub/x.jpg", "a.jpg"}} {
		g := graph(false)
		g.Outputs = []OutputSpec{{Path: paths[0], From: g.Outputs[0].From}, {Path: paths[1], From: g.Outputs[0].From}}
		ps := Validate(g, registry())
		if len(ps) != 1 || ps[0].Path != "outputs[1].path" || !strings.Contains(ps[0].Message, "a.jpg") {
			t.Errorf("paths %v: got %+v", paths, ps)
		}
	}
}

func TestEmptyGraphValidation(t *testing.T) {
	for _, field := range []string{"nodes", "outputs"} {
		g := graph(false)
		if field == "nodes" {
			g.Nodes = nil
		} else {
			g.Outputs = nil
		}
		found := false
		for _, p := range Validate(g, registry()) {
			found = found || p.Path == field
		}
		if !found {
			t.Errorf("missing problem at %s", field)
		}
	}
}
