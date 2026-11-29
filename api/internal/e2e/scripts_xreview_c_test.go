package e2e

import (
	"sync"
	"testing"
	"time"
)

// External review (2026-11), finding C (documented as open in R4): one
// click and its nested drive.actions.call hold both run slots of a
// default replica (S = 2), so an unrelated person's click on that replica
// waits the queue wait and is refused. Measured here: what the other
// person sees, and for how long. Not fixed (a product decision; see the
// options in docs/scripts.md, R4).

const xrSlowSrc = `
return drive.script {
  api = 1, title = "Slow",
  rights = { { "drive.read", "binding" } },
  actions = { spin = { label = "Spin", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local x = 0
    for i = 1, 120000000 do x = x + i end
    return { x = x }
  end } },
}`

const xrCallsSlowSrc = `
return drive.script {
  api = 1, title = "Calls slow",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "slow:scripts/slow.lua#spin" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local ok, out = pcall(drive.actions.call, "slow:scripts/slow.lua", "spin", {}, { folder = ctx.binding.folder_id })
    return { ok = ok }
  end } },
}`

const xrQuickSrc = `
return drive.script {
  api = 1, title = "Quick",
  rights = { { "drive.read", "binding" } },
  actions = { look = { label = "Look", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end } },
}`

func TestScriptsXReviewCOneClickHoldsBothSlots(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t) // S = 2, the default; the click's queue wait is the default 2 s
	adm, a, b := e.as(admin), e.as(member), e.as(member2)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, a, "viewer")
	shareWith(adm, box, b, "viewer")
	bindScript(t, adm, "slow", xrSlowSrc, box)
	_, bc := bindScript(t, adm, "calls", xrCallsSlowSrc, box)
	_, bq := bindScript(t, adm, "quick", xrQuickSrc, box)

	// Calibrate: the quick action alone answers at once.
	if code, _, _ := b.do("POST", "/api/v1/nodes/"+box+"/actions/"+bq[0]+"/look/runs", map[string]any{}); code != 200 {
		t.Fatalf("quick alone: %d", code)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	var aCode int
	go func() {
		defer wg.Done()
		aCode, _, _ = a.do("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/go/runs", map[string]any{})
	}()
	// Wait until both slots are taken (the caller's and its callee's run).
	deadline := time.Now().Add(10 * time.Second)
	for countRows(t, e, `SELECT count(*) FROM script_runs WHERE state = 'running'`) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the call never held two runs")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	code, body, hdr := b.do("POST", "/api/v1/nodes/"+box+"/actions/"+bq[0]+"/look/runs", map[string]any{})
	waited := time.Since(start)
	wg.Wait()
	t.Logf("C measured: the other person's click: %d after %v, Retry-After %q, body %s; the clicker's: %d",
		code, waited.Round(10*time.Millisecond), hdr.Get("Retry-After"), body, aCode)
	if code != 429 {
		t.Fatalf("the unrelated click was not refused while one click and its call held both slots: %d %s", code, body)
	}
}
