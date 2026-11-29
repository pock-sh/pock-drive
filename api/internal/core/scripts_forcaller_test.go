package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/google/uuid"
)

// forCaller (second review H-a, M-c): who reads what of a run.
func TestForCaller(t *testing.T) {
	starter, other := uuid.New(), uuid.New()
	now := time.Now()
	ms := 1234
	run := func(private bool, state, code string) *ScriptRun {
		r := &ScriptRun{Caller: &UserRef{ID: starter}, State: state, Input: json.RawMessage(`{"q":"x"}`), Result: json.RawMessage(`{"n":1}`),
			DurationMS: &ms, StartedAt: &now, FinishedAt: &now, private: private}
		if code != "" {
			r.Error = &scriptexec.ScriptError{Code: code, Message: "found Secret Plans", Fields: map[string]any{"x": "Secret"}}
		}
		return r
	}
	as := func(id uuid.UUID) Actor { return Actor{User: &User{ID: id}} }

	// The starter: result, input, std.fail's words, timings.
	if c := forCaller(as(starter), run(false, "succeeded", "")); c.Result == nil || c.Input == nil || c.ResultWithheld || c.DurationMS == nil {
		t.Errorf("starter: %+v", c)
	}
	if c := forCaller(as(starter), run(false, "failed", scriptexec.CodeFail)); c.Error.Message != "found Secret Plans" {
		t.Errorf("starter's std.fail: %+v", c.Error)
	}
	// Anyone else: state, times and a generic code.
	if c := forCaller(as(other), run(false, "succeeded", "")); c.Result != nil || c.Input != nil || !c.ResultWithheld || c.DurationMS == nil {
		t.Errorf("other: %+v", c)
	}
	if c := forCaller(as(other), run(false, "failed", scriptexec.CodeFail)); c.Error.Code != "failed" || c.Error.Fields != nil {
		t.Errorf("other's std.fail: %+v", c.Error)
	}
	if c := forCaller(as(other), run(false, "failed", scriptexec.CodeTimeout)); c.Error.Code != scriptexec.CodeTimeout {
		t.Errorf("other's timeout: %+v", c.Error)
	}
	// Withheld: done or failed, nothing more, even for the starter.
	for _, code := range []string{scriptexec.CodeTimeout, scriptexec.CodeQuota, scriptexec.CodeMemory, scriptexec.CodeStopped, scriptexec.CodeFail, "lost"} {
		c := forCaller(as(starter), run(true, "failed", code))
		if c.Error.Code != "failed" || c.Error.Message != runFailure["failed"] || c.DurationMS != nil || c.StartedAt != nil || c.FinishedAt != nil ||
			c.Result != nil || c.Input != nil || c.State != "failed" {
			t.Errorf("withheld %s: %+v %+v", code, c, c.Error)
		}
	}
	if c := forCaller(as(starter), run(true, "lost", "lost")); c.State != "failed" {
		t.Errorf("withheld lost: %s", c.State)
	}
	// Admins: all of it.
	admin := Actor{User: &User{ID: other, BaseRole: "admin"}}
	if c := forCaller(admin, run(true, "failed", scriptexec.CodeTimeout)); c.Error.Code != scriptexec.CodeTimeout || c.DurationMS == nil || c.Result == nil {
		t.Errorf("admin: %+v", c)
	}
}

// Fourth review M: a run's one event carries no outcome: exactly these
// keys, whatever the run did (a field added here fails this test;
// trigger is spec S-29's, fixed for every trigger).
func TestRunStartedCarriesNoOutcome(t *testing.T) {
	ids := [5]uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	e := runStarted(ids[0], ids[1], ids[2], ids[3], ids[4], "make", "click")
	var k []string
	for key := range e.Data {
		k = append(k, key)
	}
	slices.Sort(k)
	if e.Type != "script.run_started" || !e.Routine || *e.NodeID != ids[1] || strings.Join(k, ",") != "action,binding_id,run,script_id,trigger,version" {
		t.Errorf("%s routine=%v %v", e.Type, e.Routine, e.Data)
	}
	if skipsWebhooks("script.run_started", false) || !skipsWebhooks("script.run_started", true) || skipsWebhooks("link.opened", true) {
		t.Error("webhook filter: script events follow their flag, older types the list")
	}
}

// Third review L (M7c): a run whose writes can't be recorded is cancelled,
// not only answered CodeStopped.
func TestHaltCancelsTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &scriptHost{stop: cancel}
	if herr := h.halt(); herr == nil || herr.Code != scriptexec.CodeStopped {
		t.Fatalf("answer: %+v", herr)
	}
	if ctx.Err() == nil {
		t.Fatal("the run's context was not cancelled")
	}
}
