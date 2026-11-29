package transform

import (
	"reflect"
	"testing"
)

func TestPlanIndexForOutputs(t *testing.T) {
	in := inputs()
	in["maps"] = append(in["maps"], File{Rel: "source/b.png", VersionID: "v2"})
	p := mustPlan(t, chain(graph(true)), registry(), in, "")
	o := p.Outputs[0]
	ix := p.Index()
	got := ix.ForOutputs(o)
	var expected []PlannedStep
	for _, step := range p.Steps {
		if step.Element == "source/a.png" {
			expected = append(expected, step)
		}
	}
	if got.Key != p.Key || len(expected) != 2 || !reflect.DeepEqual(expected, got.Steps) || !reflect.DeepEqual(got.Outputs, []PlannedOutput{o}) {
		t.Fatalf("incorrect pruning: %+v", got)
	}
	o.Path = "../escape"
	if bad := ix.ForOutputs(o); len(bad.Steps)+len(bad.Outputs) != 0 || bad.Key != p.Key {
		t.Fatal("unsafe output accepted")
	}
}
