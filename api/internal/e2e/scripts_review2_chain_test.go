package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Review 2, Medium 4: a chain's run count counted nested calls, so a run
// that only reads and calls decided, by how many calls it made after
// reading something, whether a later delivery in its chain ran. A call is
// now held by a per-run cap of its own (scriptapi.MaxCallsPerRun) and the
// chain's run count counts only the runs its events set off; what bounds
// each run is its depth's time and writes.

const r2NoopSrc = `
return drive.script {
  api = 1, title = "Noop",
  rights = { { "drive.read", "binding" } },
  actions = { ok = { label = "Ok", who = { run = { min_role = "viewer", automations = true } }, run = function(ctx) return {} end } },
}`

const r2ManySrc = `
return drive.script {
  api = 1, title = "Many",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "noop:scripts/noop.lua#ok" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local n, code = 0, nil
    for i = 1, 7 do
      local ok, err = pcall(drive.actions.call, "noop:scripts/noop.lua", "ok", {})
      if ok then n = n + 1 elseif code == nil then code = type(err) == "table" and err.code or tostring(err) end
    end
    return { n = n, code = code }
  end } },
}`

// A run calls at most MaxCallsPerRun actions; the next call fails quota
// and the run goes on. The calls are not counted as the chain's runs.
func TestScriptsCallsHaveAPerRunCap(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a := e.as(admin)
	box := a.mkdir(a.root(), "Avengers Tower")
	bindScript(t, a, "noop", r2NoopSrc, box)
	_, bm := bindScript(t, a, "many", r2ManySrc, box)
	r := a.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bm[0]+"/go/runs", map[string]any{})
	res, _ := r["result"].(map[string]any)
	if r["state"] != "succeeded" || res["n"] != float64(5) || res["code"] != "quota" {
		t.Fatalf("seven calls in one run: %v %v", r["state"], res)
	}
	var runs int
	if err := e.pool.QueryRow(e.ctx, `SELECT c.runs FROM script_chains c JOIN script_runs r ON r.chain_id = c.id WHERE r.id = $1`, r["id"]).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("the chain counted %d runs; its calls are not its runs", runs)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_runs WHERE parent_run_id = $1 AND state = 'succeeded'`, r["id"]); n != 5 {
		t.Fatalf("%d calls ran", n)
	}
}

const r2GoSrc = `
return drive.script {
  api = 1, title = "Go",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = { go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
    drive.folders.ensure(drive.nodes.find(ctx.binding.folder_id, "Open").id, "Go") return {} end } },
}`

const r2WideSrc = `
return drive.script {
  api = 1, title = "Wide",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    local out = drive.nodes.find(ctx.binding.folder_id, "Out")
    for i = 1, 60 do drive.folders.ensure(out.id, "n" .. i) end
    return {} end } },
}`

const r2BurnSrc = `
return drive.script {
  api = 1, title = "Burn",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx) while true do end end } },
}`

// hopWorld: Box with Open and Out, and a Go click that makes Open/Go (the
// chain's root, depth 0) so the hooks run at depth 1.
func hopWorld(t *testing.T, e *env) (*client, string, string) {
	t.Helper()
	a := e.as(admin)
	box := a.mkdir(a.root(), "Box")
	a.mkdir(box, "Open")
	a.mkdir(box, "Out")
	_, g := bindScript(t, a, "go", r2GoSrc, box)
	return a, box, g[0]
}

// A run at depth 1 writes at most HopWrites(1) = 50 times; the 51st write
// stops it (chain_limit), whatever the chain's other runs wrote.
func TestScriptsChainHopWritesCap(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	a, box, g := hopWorld(t, e)
	_, bw := bindScript(t, a, "wide", r2WideSrc, box)
	runAutomation(t, e, false)
	a.ok("POST", "/api/v1/nodes/"+box+"/actions/"+g+"/go/runs", map[string]any{})
	runAutomation(t, e, false)
	var code string
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(error->>'code', state) FROM script_runs WHERE binding_id = $1`, bw[0]).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e, `SELECT count(*) FROM nodes n JOIN nodes o ON o.id = n.parent_id WHERE o.name = 'Out' AND n.trashed_at IS NULL`); n != 50 || code != "chain_limit" {
		t.Fatalf("a depth-1 run wrote %d times and ended %s; at most 50, then chain_limit", n, code)
	}
}

// A run at depth 1 runs for at most HopTime(chain, 1), half the chain's
// time, however long a run may otherwise take.
func TestScriptsChainHopTimeCap(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: 2, HookAttempts: 1, ChainBudget: 2 * time.Second}
	e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true
	e.svc.Scripts.Limits.Timeout = 10 * time.Second
	a, box, g := hopWorld(t, e)
	_, bb := bindScript(t, a, "burn", r2BurnSrc, box)
	runAutomation(t, e, false)
	a.ok("POST", "/api/v1/nodes/"+box+"/actions/"+g+"/go/runs", map[string]any{})
	runAutomation(t, e, false)
	var code string
	var ms float64
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(error->>'code', state), extract(epoch FROM finished_at - started_at) * 1000 FROM script_runs WHERE binding_id = $1`,
		bb[0]).Scan(&code, &ms); err != nil {
		t.Fatal(err)
	}
	if code != "timeout" || ms > 2500 {
		t.Fatalf("a depth-1 run burned %.0f ms and ended %s; at most HopTime(2 s, 1) = 1 s", ms, code)
	}
}

// Reads Box/Team/Plans and, only if it is there, calls Noop thirty times
// (the per-run cap stops it at five).
// Its rights are read and call: it writes nothing.
const r2CallerHookSrc = `
return drive.script {
  api = 1, title = "Caller",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "noop:scripts/noop.lua#ok" } } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    if ctx.event.node.name ~= "Go" then return {} end
    if drive.nodes.find(ctx.binding.folder_id, "Team/Plans") ~= nil then
      for i = 1, 30 do pcall(drive.actions.call, "noop:scripts/noop.lua", "ok", {}) end
    end
    return {} end } },
}`

// Step, on Go, makes Open/Next; Finish, on Next, makes Done: a later
// delivery in the same chain than the callers'.
const r2StepSrc = `
return drive.script {
  api = 1, title = "Step",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    if ctx.event.node.name == "Go" then drive.folders.ensure(drive.nodes.find(ctx.binding.folder_id, "Open").id, "Next") end
    return {} end } },
}`

const r2FinishSrc = `
return drive.script {
  api = 1, title = "Finish",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    if ctx.event.node.name == "Next" then drive.folders.ensure(ctx.binding.folder_id, "Done") end
    return {} end } },
}`

// The two worlds differ only in Box/Team/Plans. A hook that only reads and
// calls makes its calls only where Plans exists; the finish hook's run on
// Next, a later delivery in the same chain, runs in both worlds.
func TestScriptsCallingHopCantStarveASibling(t *testing.T) {
	world := func(plans bool) (done bool, calls int) {
		e := setup(t, "")
		e.scriptsOn(t)
		// Three run slots, two of them automation's: deliveries run one
		// after another (runAutomation), and a hook's call takes the second.
		e.svc.Scripts = core.NewScripts(core.ScriptsConfig{Runner: e.svc.Scripts.Runner, Limits: e.svc.Scripts.Limits, Slots: 3,
			Parts: core.ScriptParts{Hooks: true, Schedules: true, Calls: true}})
		e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: 2, HookAttempts: 1}
		a, box, g := hopWorld(t, e)
		team := a.mkdir(box, "Team")
		if plans {
			a.mkdir(team, "Plans")
		}
		bindScript(t, a, "noop", r2NoopSrc, box)
		// Four callers: within the per-run cap (5 each), their calls would
		// fill the chain's 20 runs (1 click and 6 deliveries on Go before
		// them) if calls were counted as its runs.
		var bc []string
		for i := range 4 {
			_, b := bindScript(t, a, fmt.Sprint("caller", i), r2CallerHookSrc, box)
			bc = append(bc, b[0])
		}
		_, bs := bindScript(t, a, "step", r2StepSrc, box)
		_, bf := bindScript(t, a, "finish", r2FinishSrc, box)
		runAutomation(t, e, false)
		// The step's binding was served a moment ago, the caller's never:
		// the caller runs first, so its calls come before Next is queued.
		for _, b := range []string{bs[0], bf[0]} {
			e.exec(`INSERT INTO script_automation_bindings (binding_id, last_started_at, window_start, window_runs) VALUES ($1, now(), now() - interval '2 minutes', 0)`, b)
		}
		a.ok("POST", "/api/v1/nodes/"+box+"/actions/"+g+"/go/runs", map[string]any{})
		runAutomation(t, e, false)
		for _, k := range list(a.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
			done = done || k["name"] == "Done"
		}
		calls = countRows(t, e, `SELECT count(*) FROM script_runs c JOIN script_runs p ON p.id = c.parent_run_id WHERE p.binding_id = ANY($1::uuid[]) AND c.state = 'succeeded'`, bc)
		return done, calls
	}
	with, callsWith := world(true)
	without, callsWithout := world(false)
	if callsWith != 20 || callsWithout != 0 {
		t.Fatalf("the callers' calls: %d with Plans (want the cap, 5 each), %d without", callsWith, callsWithout)
	}
	if with != without || !with {
		t.Fatalf("a read-and-call hop decided whether a later delivery ran (Plans there: Done=%v; not there: Done=%v)", with, without)
	}
}
