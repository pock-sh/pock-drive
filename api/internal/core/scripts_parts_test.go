package core

import (
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/google/uuid"
)

// partsRun is the last of the release switches' layers (approval, the
// dispatcher and the ticker, the delivery's own check, then this): a run
// of a part that is off is refused at its start even if every earlier
// layer let it through.
func TestPartsRunRefusesEachPartOff(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec RunSpec
		on   ScriptParts
	}{
		{"hook", RunSpec{Trigger: "event", EntryKind: scriptexec.EntryOn}, ScriptParts{Hooks: true}},
		{"schedule", RunSpec{Trigger: "schedule", EntryKind: scriptexec.EntryEvery}, ScriptParts{Schedules: true}},
		{"call", RunSpec{Trigger: "call", EntryKind: scriptexec.EntryAction}, ScriptParts{Calls: true}},
	} {
		off := &Service{Scripts: &Scripts{}}
		if err := off.partsRun(tc.spec); err == nil {
			t.Errorf("%s: ran with its part off", tc.name)
		}
		on := &Service{Scripts: &Scripts{Parts: tc.on}}
		if err := on.partsRun(tc.spec); err != nil {
			t.Errorf("%s: refused with its part on: %v", tc.name, err)
		}
	}
	click := RunSpec{Trigger: "click", EntryKind: scriptexec.EntryAction}
	if err := (&Service{Scripts: &Scripts{}}).partsRun(click); err != nil {
		t.Errorf("a click refused with every other part off: %v", err)
	}
}

// The loop rule: (binding, hook) in the ancestry is refused unless the
// hook is reentrant, and then only past max_repeats (clamped to the cap).
func TestLoopRefused(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	anc := Lineage{}.with(LineageHop{Kind: "click", BindingID: a, Entry: "go"}).
		with(LineageHop{Kind: "event", BindingID: b, Entry: "script.x.ping"}).
		with(LineageHop{Kind: "event", BindingID: b, Entry: "script.x.ping"})
	switch {
	case loopRefused(anc, a, "go", false, 0):
		t.Error("an action's name is not a hook's")
	case loopRefused(anc, a, "script.x.ping", false, 0):
		t.Error("another binding's hook of the same name")
	case !loopRefused(anc, b, "script.x.ping", false, 0):
		t.Error("not reentrant, and back")
	case !loopRefused(anc, b, "script.x.ping", true, 1):
		t.Error("reentrant, back twice, max_repeats 1")
	case loopRefused(anc, b, "script.x.ping", true, 2):
		t.Error("reentrant, back twice, max_repeats 2")
	case !loopRefused(append(anc, anc[1], anc[1]), b, "script.x.ping", true, 99):
		t.Errorf("max_repeats over the cap (%d) is the cap", scriptapi.MaxRepeatsCap)
	}
	if anc[2].Hop != 3 {
		t.Errorf("hop numbers: %v", anc)
	}
}
