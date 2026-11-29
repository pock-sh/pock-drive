package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Review 2, High 1. Probe holds read-beyond and no write right: it
// succeeds iff the bound folder has a child named input.guess.
const r2ProbeSrc = `
return drive.script {
  api = 1, title = "Probe",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = {
    probe = { label = "Probe", who = { run = { min_role = "viewer" } },
      form = { { name = "guess", type = "text", label = "Guess", max_length = 200 } },
      run = function(ctx, input)
        for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do
          if it.name == input.guess then return {} end
        end
        std.fail("no", "no")
      end },
  },
}`

// Launder holds no read-beyond: it calls Probe and writes what it learned
// where everyone who can see the clicked folder sees it.
const r2LaunderSrc = `
return drive.script {
  api = 1, title = "Launder",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" },
    { "actions.call", "binding", { "probe:scripts/probe.lua#probe" } } },
  actions = {
    go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
      for _, g in ipairs({ "Ledger", "Payroll", "Merger" }) do
        local ok = pcall(drive.actions.call, "probe:scripts/probe.lua", "probe", { guess = g })
        if ok then drive.folders.ensure(ctx.folder.id, "has-" .. g) end
      end
      return {}
    end },
  },
}`

// The reviewer's proof: an untainted caller learned whether a withheld
// callee succeeded, and wrote it, untainted, where the person sees it. Now
// every guess gets the same answer (all three folders, or none, never by
// what exists), the caller is withheld, and its events are marked.
func TestScriptsUntaintedCallerLearnsNothingFromWithheldCallee(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, editor := e.as(admin), e.as(member)
	ops, desk, who := beyondWorld(t, adm, editor, "editor")
	bindScript(t, adm, "probe", withWho(r2ProbeSrc, who), ops)
	sid, bl := bindScript(t, adm, "launder", withWho(r2LaunderSrc, who), ops)

	r := editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+bl[0]+"/go/runs", map[string]any{})
	if r["state"] != "succeeded" || r["result_withheld"] != true {
		t.Fatalf("the caller of a withheld callee is withheld: %v", r)
	}
	var names []string
	for _, it := range list(editor.ok("GET", "/api/v1/nodes/"+desk+"/children", nil)["items"]) {
		names = append(names, it["name"].(string))
	}
	if got := strings.Join(names, ","); got != "has-Ledger,has-Merger,has-Payroll" {
		t.Fatalf("the caller told hits from misses (Ledger exists, the others don't): %s", got)
	}
	var untainted int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'folder.created' AND client->'cause'->>'run_id' = $1
		AND coalesce((client->'cause'->>'tainted')::bool, false) = false`, r["id"]).Scan(&untainted); err != nil || untainted != 0 {
		t.Fatalf("%d of the caller's folder events are not marked tainted (%v)", untainted, err)
	}
	// Approval names the target that reads beyond the person.
	vid := adm.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	ver := adm.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)
	if risk := mapOf(ver["risk"]); risk["level"] != "high" || !strings.Contains(fmt.Sprint(risk["reason"]), "probe:scripts/probe.lua#probe") ||
		!strings.Contains(fmt.Sprint(ver["trust"]), "It calls “probe:scripts/probe.lua#probe”") {
		t.Fatalf("approval of a caller of a read-beyond target: %v %v", ver["risk"], ver["trust"])
	}
	_ = core.CallsBeyondTrust
}

// The answer an untainted caller gets from a withheld callee is exactly
// the same however the callee ended (out of time included), the caller is
// tainted (withheld, its write marked) on every path, and the answer comes
// at the same time on every path: a caller that got it sooner would have
// more of its time left to write in, and how long the callee took can
// follow what it read beyond the person.
func TestScriptsWithheldCalleeAnswerIsOpaque(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.Limits.Timeout = 2 * time.Second // the timeout case, without waiting 30 s
	adm, editor := e.as(admin), e.as(member)
	ops, desk, who := beyondWorld(t, adm, editor, "editor")
	bindScript(t, adm, "callee", withWho(`
return drive.script {
  api = 1, title = "Callee",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = {
    go = { label = "Go", who = { run = { min_role = "viewer" } },
      form = { { name = "mode", type = "text", label = "Mode", max_length = 20 } },
      refusals = { nope = { message = "Nope." } },
      run = function(ctx, input)
        if input.mode == "fail" then std.fail("no", "secret words", { mode = "Ledger" }) end
        if input.mode == "refuse" then run.refuse("nope") end
        if input.mode == "error" then error("Ledger") end
        if input.mode == "quota" then while true do drive.nodes.get(ctx.binding.folder_id) end end
        if input.mode == "timeout" then while true do end end
        return { secret = "Ledger" }
      end },
  },
}`, who), ops)
	_, bc := bindScript(t, adm, "caller", withWho(`
return drive.script {
  api = 1, title = "Caller",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" },
    { "actions.call", "binding", { "callee:scripts/callee.lua#go" } } },
  actions = {
    go = { label = "Go", who = { run = { min_role = "viewer" } },
      form = { { name = "mode", type = "text", label = "Mode", max_length = 20 } },
      run = function(ctx, input)
        local ok, v = pcall(drive.actions.call, "callee:scripts/callee.lua", "go", { mode = input.mode })
        drive.folders.ensure(ctx.folder.id, "after-" .. input.mode)
        return { ok = ok, v = v }
      end },
  },
}`, who), ops)
	var first string
	after := map[string]float64{} // ms from the caller's start to its write after the call
	for _, mode := range []string{"ok", "fail", "refuse", "error", "quota", "timeout"} {
		r := editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+bc[0]+"/go/runs", map[string]any{"input": map[string]any{"mode": mode}})
		if r["state"] != "succeeded" || r["result_withheld"] != true || r["result"] != nil {
			t.Fatalf("%s: the caller's own view: %v\nadmin: %v", mode, r, mapOf(adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil))["error"])
		}
		full := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
		got := string(mustJSON(full["result"]))
		if got != `{"ok":true,"v":{"withheld":true}}` {
			t.Errorf("%s: the caller's code got %s", mode, got)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Errorf("%s: answer %s differs from %s", mode, got, first)
		}
		var tainted bool
		if err := e.pool.QueryRow(e.ctx, `SELECT coalesce((client->'cause'->>'tainted')::bool, false) FROM events WHERE type = 'folder.created'
			AND client->'cause'->>'run_id' = $1`, r["id"]).Scan(&tainted); err != nil || !tainted {
			t.Errorf("%s: the caller's write after the call is not marked tainted (%v)", mode, err)
		}
		var ms float64
		if err := e.pool.QueryRow(e.ctx, `SELECT extract(epoch FROM ev.at - r.started_at) * 1000 FROM events ev JOIN script_runs r ON r.id::text = ev.client->'cause'->>'run_id'
			WHERE ev.type = 'folder.created' AND r.id = $1`, r["id"]).Scan(&ms); err != nil {
			t.Fatal(err)
		}
		after[mode] = ms
	}
	// The same moment on every path (half the caller's time: ~875 ms here),
	// to well within what a write or a loop could tell apart.
	lo, hi := after["ok"], after["ok"]
	for _, ms := range after {
		lo, hi = min(lo, ms), max(hi, ms)
	}
	if hi-lo > 300 || lo < 600 {
		t.Errorf("the answer comes at different times by how the callee ended (ms after the caller started): %v", after)
	}
}

// A target that gains drive.read_beyond_caller in a new version sends its
// callers' bindings back to their folders' managers (needs_rebind).
func TestScriptsCallTargetGainingReadBeyondPausesCallers(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, editor := e.as(admin), e.as(member)
	ops, _, who := beyondWorld(t, adm, editor, "editor")
	plain := strings.Replace(r2ProbeSrc, `, { "drive.read_beyond_caller", "binding" }`, ``, 1)
	bindScript(t, adm, "probe", withWho(plain, who), ops)
	sid, bl := bindScript(t, adm, "launder", withWho(r2LaunderSrc, who), ops)
	vid := adm.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	if lvl := mapOf(adm.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)["risk"])["level"]; lvl == "high" {
		t.Fatalf("the caller of a plain target rated high")
	}
	v2, _ := uploadVersion(t, adm, "probe", withWho(r2ProbeSrc, who))
	approve(t, adm, v2)
	found := false
	for _, b := range list(adm.ok("GET", "/api/v1/admin/script-bindings?script="+sid, nil)["bindings"]) {
		if b["id"] == bl[0] {
			found = true
			if b["state"] != "paused" || !strings.Contains(string(mustJSON(b)), "needs_rebind") {
				t.Fatalf("the caller's binding after its target gained read-beyond: %v", b)
			}
		}
	}
	if !found {
		t.Fatal("the caller's binding is not listed")
	}
}
