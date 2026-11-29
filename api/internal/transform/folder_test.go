package transform

import (
	"encoding/json"
	"reflect"
	"testing"
)

func folderParams(t *testing.T, raw string) FolderParams {
	t.Helper()
	var params FolderParams
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		t.Fatal(err)
	}
	return params
}

func TestFolderName(t *testing.T) {
	params := folderParams(t, `{"size":{"setting":"resize.width","min":256,"max":1024,"step":256,"presets":[1024,256]},"fmt":{"setting":"resize.format","values":["jpg","png"],"presets":["png","jpg"]}}`)
	f, err := ParseFolderName("preview-{size}-{fmt}", params)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range f.Presets() {
		names = append(names, c.Name)
		if resolved, ok := f.Resolve(c.Name); !ok || !reflect.DeepEqual(resolved, c) {
			t.Fatalf("preset %+v resolved as %+v", c, resolved)
		}
	}
	if !reflect.DeepEqual(names, []string{"preview-1024-png", "preview-1024-jpg", "preview-256-png", "preview-256-jpg"}) {
		t.Fatal(names)
	}
	c, ok := f.Resolve("PREVIEW-768-JPG")
	if !ok || c.Name != "preview-768-jpg" || string(c.Overrides) != `{"resize":{"format":"jpg","width":768}}` {
		t.Fatalf("resolved %+v (%t)", c, ok)
	}
	binding := json.RawMessage(`{"resize":{"format":"png","width":100}}`)
	merged, err := MergeOverrides(binding, c)
	if err != nil {
		t.Fatal(err)
	}
	plan := mustPlan(t, graph(false), registry(), inputs(), string(merged))
	if string(plan.Steps[0].Settings) != `{"format":"jpg","width":768}` {
		t.Fatal(string(plan.Steps[0].Settings))
	}
	other, _ := f.Resolve("preview-512-jpg")
	merged, err = MergeOverrides(binding, other)
	if err != nil {
		t.Fatal(err)
	}
	if mustPlan(t, graph(false), registry(), inputs(), string(merged)).Key == plan.Key {
		t.Fatal("concrete widths shared a key")
	}
	for _, bad := range []string{"preview-0-jpg", "preview-1025-jpg", "preview-257-jpg", "preview-0512-jpg", "preview-512-webp", "preview-512-jpg/x"} {
		if _, ok := f.Resolve(bad); ok {
			t.Errorf("resolved %q", bad)
		}
	}
	f, err = ParseFolderName("Preview", nil)
	if err != nil {
		t.Fatal(err)
	}
	presets := f.Presets()
	literal, ok := f.Resolve("preview")
	if len(presets) != 1 || !ok || !reflect.DeepEqual(literal, presets[0]) || literal.Name != "Preview" {
		t.Fatalf("literal: %+v", literal)
	}
}

func TestInvalidFolderParams(t *testing.T) {
	for _, raw := range []string{
		`{"other":{"setting":"resize.width","values":[1]}}`, `{"size":{"setting":"resize.width","min":1}}`,
		`{"size":{"setting":"resize.width","min":1,"max":2,"step":0}}`,
		`{"size":{"setting":"resize.width","min":1,"max":2,"values":[1]}}`,
		`{"size":{"setting":"resize.width","values":[1],"presets":[2]}}`,
		`{"size":{"setting":"width","values":[1]}}`,
		`{"size":{"setting":"resize.width","values":["a/b"]}}`,
		`{"size":{"setting":"resize.width","values":["1",1]}}`,
	} {
		if _, err := ParseFolderName("x-{size}", folderParams(t, raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestFolderRangeExtremes(t *testing.T) {
	params := folderParams(t, `{"n":{"setting":"node.value","min":-9223372036854775808,"max":9223372036854775807,"step":3}}`)
	f, err := ParseFolderName("{n}", params)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Presets()) != 0 {
		t.Fatal("listed an unrequested preset")
	}
	for _, name := range []string{"-9223372036854775808", "9223372036854775807"} {
		c, ok := f.Resolve(name)
		if !ok || string(c.Overrides) != `{"node":{"value":`+name+`}}` {
			t.Fatal(c)
		}
	}
	if _, ok := f.Resolve("9223372036854775806"); ok {
		t.Fatal("accepted off-step value")
	}
}

func TestFolderTwoEnums(t *testing.T) {
	p := folderParams(t, `{"x":{"setting":"n.x","values":[1,12]},"y":{"setting":"n.y","values":[3,23]}}`)
	f, err := ParseFolderName("{x}{y}", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Resolve("123"); ok {
		t.Fatal("ambiguous split")
	}
	if _, ok := f.Resolve("1223"); !ok {
		t.Fatal("unique split")
	}
	f, err = ParseFolderName("{x}-{y}-{x}", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Resolve("12-3-12"); !ok {
		t.Fatal("repeated placeholder")
	}
	if _, ok := f.Resolve("12-3-1"); ok {
		t.Fatal("inconsistent repeated placeholder")
	}
}

func TestLiteralFolderKeepsBraces(t *testing.T) {
	f, err := ParseFolderName("folder-{old}", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := f.Resolve("Folder-{Old}")
	if !ok || got.Name != "folder-{old}" || string(got.Overrides) != "{}" {
		t.Fatal(got)
	}
}

func TestAdjacentRepeatedPlaceholder(t *testing.T) {
	f, err := ParseFolderName("{a}{a}", folderParams(t, `{"a":{"setting":"n.a","values":["a","aa","aaa"],"presets":["aa"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := f.Resolve("AAAA"); !ok || c.Name != "aaaa" || string(c.Overrides) != `{"n":{"a":"aa"}}` {
		t.Fatal(c, ok)
	}
	if _, ok := f.Resolve("aaa"); ok {
		t.Fatal("resolved inconsistent copies")
	}
}

func TestFolderSchemaAndBinding(t *testing.T) {
	r := registry()
	g := graph(false)
	for _, tc := range []struct {
		raw, binding string
		valid        bool
	}{
		{`{"setting":"resize.width","min":1,"max":4096,"step":3}`, `{"resize":{"format":"jpg"}}`, true},
		{`{"setting":"resize.width","values":[512]}`, `{"resize":{"width":512}}`, false},
		{`{"setting":"other.width","values":[1]}`, "", false},
		{`{"setting":"resize.missing","values":[1]}`, "", false},
		{`{"setting":"resize.width","values":[1.5]}`, "", false},
		{`{"setting":"resize.width","min":0,"max":10}`, "", false},
		{`{"setting":"resize.width","min":1,"max":4097}`, "", false},
		{`{"setting":"resize.format","min":1,"max":2}`, "", false},
		{`{"setting":"resize.format","values":["jpg","gif"]}`, "", false},
		{`{"setting":"resize.format","values":["jpg","png"]}`, "", true},
	} {
		p := folderParams(t, `{"p":`+tc.raw+`}`)
		ps := p.Validate(g, r, json.RawMessage(tc.binding))
		if (len(ps) == 0) != tc.valid {
			t.Errorf("%s with %s: %v", tc.raw, tc.binding, ps)
		}
	}
	r["magick"].Operations[0].Settings = json.RawMessage(`{"properties":{"width":{"type":"integer","enum":[1,3,5,5]}}}`)
	for _, tc := range []struct {
		step  int64
		valid bool
	}{{1, false}, {2, true}} {
		p := folderParams(t, `{"p":{"setting":"resize.width","min":1,"max":5}}`)
		q := p["p"]
		q.Step = &tc.step
		p["p"] = q
		if ps := p.Validate(g, r, nil); (len(ps) == 0) != tc.valid {
			t.Fatal(tc, ps)
		}
	}
	got, err := MergeOverrides(json.RawMessage(`{"other":{"a":5},"resize":{"format":"png","width":100}}`), Concrete{Overrides: json.RawMessage(`{"resize":{"width":512}}`)})
	if err != nil || string(got) != `{"other":{"a":5},"resize":{"format":"png","width":512}}` {
		t.Fatal(string(got), err)
	}
}

func TestFolderMatchesAndLiteral(t *testing.T) {
	f, err := ParseFolderName("W{n}", folderParams(t, `{"n":{"setting":"resize.width","min":2,"max":6,"step":2,"presets":[2]}}`))
	if err != nil || !f.Matches("w4") || f.Matches("W3") {
		t.Fatal(f, err)
	}
	if _, ok := f.Literal(); ok {
		t.Fatal("template literal")
	}
	f, err = ParseFolderName("Old-{Name}", nil)
	if literal, ok := f.Literal(); err != nil || !ok || literal != "Old-{Name}" || !f.Matches("old-{name}") {
		t.Fatal(literal, ok, err)
	}
}
