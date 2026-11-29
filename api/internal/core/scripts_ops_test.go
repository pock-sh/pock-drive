package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// Every host row of the table has a handler (a real one, or its team's
// stub), every Write row with a planned preview has a plan, and the worker
// offers exactly the host rows.
func TestEveryOperationHasHandler(t *testing.T) {
	for _, op := range scriptapi.HostOps() {
		h, ok := opHandlers[op.Name]
		switch {
		case !ok:
			t.Errorf("%s (%s): no handler; register it, or call registerStubs(%q) in its team's file", op.Name, op.Team, op.Team)
		case !h.stub && op.Class == scriptapi.Write && op.Preview == scriptapi.Planned && h.plan == nil:
			t.Errorf("%s: a write without a plan function", op.Name)
		}
	}
	for name := range opHandlers {
		if op, ok := scriptapi.Find(name); !ok || !op.Host() {
			t.Errorf("handler for %s, which is not a host row", name)
		}
	}
	if len(scriptexec.Methods) != len(scriptapi.HostOps()) {
		t.Errorf("the worker offers %d calls, the table has %d host rows", len(scriptexec.Methods), len(scriptapi.HostOps()))
	}
	// F0's own rows are all built.
	for _, op := range scriptapi.HostOps() {
		if op.Team == "F0" && !ScriptOpBuilt(op.Name) {
			t.Errorf("%s: F0's row is a stub", op.Name)
		}
	}
}

// A stub answers one uniform refusal.
func TestStubsAnswerNotBuilt(t *testing.T) {
	for _, op := range scriptapi.HostOps() {
		h := opHandlers[op.Name]
		if !h.stub {
			continue
		}
		_, herr := h.do(context.Background(), &OpEnv{Op: op})
		if herr == nil || herr.Code != scriptexec.CodeUnavailable || herr.Message != op.Name+" is not built yet" {
			t.Errorf("%s: %+v", op.Name, herr)
		}
	}
}

// Placeholders: one per made item of a call, plan:<seq> then plan:<seq>.<n>.
func TestPlanPlaceholders(t *testing.T) {
	h := &scriptHost{}
	op, _ := scriptapi.Find("drive.folders.ensure_path")
	e := &OpEnv{H: h, Op: op, Seq: 3}
	a := e.Plan(PlanItem{name: "A", parent: "p"}, "folder")
	b := e.Plan(PlanItem{name: "B", parent: *a.Result}, "folder")
	e.Plan(PlanItem{Summary: "x"}, "")
	if *a.Result != "plan:3" || *b.Result != "plan:3.1" || h.planned("plan:3.1") != b || h.plannedChild("plan:3", "b") != b {
		t.Fatalf("%v %v", *a.Result, *b.Result)
	}
	p := h.thePlan()
	got, _ := json.Marshal(p.Counts)
	if len(p.Items) != 3 || string(got) != `{"drive.folders.ensure_path":3}` || p.Sentence == "" {
		t.Fatalf("%+v", p)
	}
}
