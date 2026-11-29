package core

import (
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// Coordinator S1: only the drive marks a refusal delivered, from the
// declaration's words; a worker's own mark, its own words or an undeclared
// name never reach the person from a withheld run, nor anyone else at all.
func TestDeclaredRefusal(t *testing.T) {
	d := &scriptdecl.Declaration{Actions: map[string]scriptdecl.Action{"go": {Refusals: map[string]scriptdecl.Refusal{
		"needs_postcode": {Field: "site", Message: "Add the postcode."}}}}}
	worker := func(fields map[string]any) *scriptexec.ScriptError {
		return &scriptexec.ScriptError{Code: scriptexec.CodeFail, Message: "found Secret Plans", Fields: fields}
	}
	starter, other := uuid.New(), uuid.New()
	view := func(who uuid.UUID, e *scriptexec.ScriptError) *scriptexec.ScriptError {
		return forCaller(Actor{User: &User{ID: who}}, &ScriptRun{Caller: &UserRef{ID: starter}, State: "failed", Error: e, private: true}).Error
	}

	// Declared, no read-beyond: the declared words, marked, told to the
	// starter of a withheld run without the mark; never to anyone else.
	e := declaredRefusal(worker(map[string]any{"code": "refused", "refusal": "needs_postcode", "field:x": "Secret"}), d, "go", false)
	if e.Message != "Add the postcode." || e.Fields["field:site"] != "Add the postcode." || e.Fields["field:x"] != nil || e.Fields[refusalDelivered] != "yes" {
		t.Errorf("declared: %+v", e)
	}
	if c := view(starter, e); c.Code != scriptexec.CodeFail || c.Message != "Add the postcode." || c.Fields[refusalDelivered] != nil {
		t.Errorf("starter: %+v", c)
	}
	if c := view(other, e); c.Code != "failed" || c.Fields != nil {
		t.Errorf("someone else: %+v", c)
	}
	// Read-beyond: the declared words for admins, not marked.
	if e := declaredRefusal(worker(map[string]any{"refusal": "needs_postcode"}), d, "go", true); e.Fields[refusalDelivered] != nil || view(starter, e).Code != "failed" {
		t.Errorf("read-beyond: %+v", e)
	}
	// A worker's own mark, with or without a refusal it didn't declare.
	for _, f := range []map[string]any{{refusalDelivered: "yes"}, {"refusal": "nope", refusalDelivered: "yes"}} {
		e := declaredRefusal(worker(f), d, "go", false)
		if e.Fields[refusalDelivered] != nil || view(starter, e).Code != "failed" {
			t.Errorf("forged %v: %+v", f, e)
		}
	}
	// Another action's entry point declares nothing.
	if e := declaredRefusal(worker(map[string]any{"refusal": "needs_postcode"}), d, "other", false); e.Fields[refusalDelivered] != nil {
		t.Errorf("another action: %+v", e)
	}
	// Other codes pass untouched.
	if e := declaredRefusal(&scriptexec.ScriptError{Code: scriptexec.CodeTimeout}, d, "go", false); e.Code != scriptexec.CodeTimeout {
		t.Errorf("timeout: %+v", e)
	}
}
