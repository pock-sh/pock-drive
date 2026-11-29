package transform

import "testing"

func TestMatchInputs(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files []File
		want  int
		bad   bool
	}{
		{"min", nil, 0, true},
		{"one", []File{{Rel: "source/a.png", VersionID: "v1"}, {Rel: "other/b.png", VersionID: "v2"}}, 1, false},
		{"max", []File{{Rel: "source/a.png"}, {Rel: "source/b.png"}}, 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ps := MatchInputs(graph(false), tt.files)
			if len(got["maps"]) != tt.want || (len(ps) > 0) != tt.bad {
				t.Fatalf("got %+v %+v", got, ps)
			}
		})
	}
	g := graph(true)
	s := g.Inputs["maps"]
	s.Min = 0
	g.Inputs["maps"] = s
	if _, ps := MatchInputs(g, nil); len(ps) > 0 {
		t.Fatal(ps)
	}
	files := []File{{Rel: "source/z.png"}, {Rel: "source/a.png"}}
	got, ps := MatchInputs(g, files)
	if len(ps) > 0 || got["maps"][0].Rel != "source/a.png" || files[0].Rel != "source/z.png" {
		t.Fatalf("sort/copy = %+v %+v", got, ps)
	}
}

func TestInputPatternIgnoresCase(t *testing.T) {
	g := graph(true)
	f := File{Rel: "SOURCE/A.PNG", VersionID: "v1"}
	in, ps := MatchInputs(g, []File{f})
	if len(ps) != 0 || len(in["maps"]) != 1 || in["maps"][0] != f {
		t.Fatalf("matched %+v, problems %+v", in, ps)
	}
	if p := mustPlan(t, g, registry(), in, ""); p.Outputs[0].Path != "A.jpg" {
		t.Errorf("expanded path = %q", p.Outputs[0].Path)
	}
}
