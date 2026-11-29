package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// External review (2026-11): "the click flag alone admits more than the
// proposed pilot". What DRIVE_SCRIPTS=1 with DRIVE_SCRIPTS_AUTOMATION off
// admits, measured: a version with hooks and schedules is approved and
// bound (they wait, and run the moment automation is switched on, with no
// new approval); a click runs drive.actions.call; and so does a run over
// MCP.

const xrPilotHookSrc = `
return drive.script {
  api = 1, title = "Hooked",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx) return {} end } },
  every = { weekly = { cron = "0 9 * * 1", run = function(ctx) return {} end } },
}`

func TestScriptsXReviewPilotWhatTheClickFlagAdmits(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t) // DRIVE_SCRIPTS=1; automation off
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, viewer, "editor")

	// Hooks and schedules: approved and bound with automation off.
	hv := xrUpload(t, adm, "hooked", xrPilotHookSrc)
	rev := adm.ok("GET", "/api/v1/admin/script-versions/"+hv, nil)
	body := map[string]any{"version_sha256": rev["sha256"]}
	if rev["baseline"] != nil {
		body["baseline"] = rev["baseline"]
	}
	code, out, _ := adm.do("POST", "/api/v1/admin/script-versions/"+hv+"/approve", body)
	t.Logf("pilot: approving a version with a hook and a schedule, automation off: %d", code)
	hooksApproved := code == 200
	_ = out

	// actions.call in a click, and over MCP.
	bindScript(t, adm, "peek", peekSrc, box)
	bindScript(t, adm, "callee", calleeSrc, box)
	_, bc := bindScript(t, adm, "caller", callerSrc, box)
	r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/call/runs",
		map[string]any{"input": map[string]any{"target": "callee:scripts/callee.lua", "action": "go"}})
	res, _ := r["result"].(map[string]any)
	t.Logf("pilot: a click's drive.actions.call: %v", res)
	clickCalls := res["ok"] == true

	m := e.scriptsMCPAs(t, viewer.tokenFor("assistant", nil))
	mr := m.json("run_script_action", map[string]any{"folder_id": box, "binding_id": bc[0], "action": "call",
		"input": map[string]any{"target": "callee:scripts/callee.lua", "action": "go"}})
	mres, _ := mr["result"].(map[string]any)
	t.Logf("pilot: an MCP run's drive.actions.call: %v", mres)
	mcpCalls := mres["ok"] == true

	if !strings.Contains(t.Name(), "Pilot") || !(hooksApproved && clickCalls && mcpCalls) {
		t.Logf("pilot: with the flag alone, hooks approved %v, click calls %v, MCP calls %v", hooksApproved, clickCalls, mcpCalls)
	}
}

// The release switches (scripts_parts.go; the owner's pilot is clicks and
// hooks): hooks, schedules and calls are each off unless switched on, and
// each is enforced at approval, at run time (web and MCP) and in the
// automation itself, whatever else is on.
const xrHookOnlySrc = `
return drive.script {
  api = 1, title = "Hook only",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx) return {} end } },
}`

const xrScheduleOnlySrc = `
return drive.script {
  api = 1, title = "Schedule only",
  rights = { { "drive.read", "binding" } },
  actions = {},
  every = { minutely = { cron = "*/5 * * * *", run = function(ctx) return {} end } },
}`

func TestScriptsReleaseSwitchesE2E(t *testing.T) {
	type want struct{ hooks, schedules, calls bool }
	for _, tc := range []struct {
		name  string
		parts core.ScriptParts
	}{
		{"clicks only", core.ScriptParts{}},
		{"pilot: clicks and hooks", core.ScriptParts{Hooks: true}},
		{"schedules", core.ScriptParts{Schedules: true}},
		{"calls", core.ScriptParts{Calls: true}},
		{"hooks and schedules", core.ScriptParts{Hooks: true, Schedules: true}},
		{"everything", core.ScriptParts{Hooks: true, Schedules: true, Calls: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t, "")
			e.scriptsOn(t)
			adm, viewer := e.as(admin), e.as(member)
			box := adm.mkdir(adm.root(), "Avengers Tower")
			shareWith(adm, box, viewer, "editor")
			// Approved with everything on (as if switched off later): a
			// caller, its callee, a hook, a schedule.
			e.svc.Scripts.Parts = core.ScriptParts{Hooks: true, Schedules: true, Calls: true}
			bindScript(t, adm, "peek", peekSrc, box)
			bindScript(t, adm, "callee", calleeSrc, box)
			_, bc := bindScript(t, adm, "caller", callerSrc, box)
			hs, _ := bindScript(t, adm, "hooked", xrHookOnlySrc, box)
			ss, _ := bindScript(t, adm, "ticking", xrScheduleOnlySrc, box)
			e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: 2, HookAttempts: 1}
			e.svc.Scripts.Parts = tc.parts
			p := tc.parts

			cfg := e.as(member).ok("GET", "/api/v1/config", nil)
			if got, _ := cfg["scripts_parts"].(map[string]any); got["clicks"] != true || got["hooks"] != p.Hooks || got["schedules"] != p.Schedules || got["calls"] != p.Calls {
				t.Fatalf("config says %v", cfg["scripts_parts"])
			}
			if st := adm.ok("GET", "/api/v1/admin/scripts/automation", nil); fmt.Sprint(st["parts"]) != fmt.Sprint(cfg["scripts_parts"]) {
				t.Fatalf("the admin screen says %v", st["parts"])
			}

			// Approval: a version that declares a part that is off is 422,
			// naming the switch; one whose parts are on is approved.
			approve := func(name, src string, rights []any) (int, string) {
				v := xrUpload(t, adm, name, src)
				rev := adm.ok("GET", "/api/v1/admin/script-versions/"+v, nil)
				body := map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]}
				if rights != nil {
					body["rights"] = rights
				}
				code, b, _ := adm.do("POST", "/api/v1/admin/script-versions/"+v+"/approve", body)
				return code, string(b)
			}
			for _, c := range []struct {
				name, src, sw string
				on            bool
			}{
				{"hooked2", strings.Replace(xrHookOnlySrc, "Hook only", "Hook only 2", 1), "DRIVE_SCRIPTS_HOOKS", p.Hooks},
				{"ticking2", strings.Replace(xrScheduleOnlySrc, "Schedule only", "Schedule only 2", 1), "DRIVE_SCRIPTS_SCHEDULES", p.Schedules},
				{"caller2", callerSrc, "DRIVE_SCRIPTS_CALLS", p.Calls},
			} {
				code, body := approve(c.name, c.src, nil)
				if c.on && code != 200 || !c.on && (code != 422 || !strings.Contains(body, c.sw)) {
					t.Errorf("approving %s with %s %v: %d %s", c.name, c.sw, c.on, code, clip(body))
				}
			}
			// With calls off, the caller's other rights can be approved alone.
			if !p.Calls {
				if code, body := approve("caller3", callerSrc, []any{map[string]any{"right": "drive.read", "scope": "binding"}}); code != 200 {
					t.Errorf("the caller without actions.call: %d %s", code, clip(body))
				}
			}

			// Run time: a click's call and an MCP run's call.
			in := map[string]any{"input": map[string]any{"target": "callee:scripts/callee.lua", "action": "go"}}
			r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/call/runs", in)
			res, _ := r["result"].(map[string]any)
			if p.Calls != (res["ok"] == true) || !p.Calls && res["code"] != "unavailable" {
				t.Errorf("a click's drive.actions.call with calls %v: %v", p.Calls, r["result"])
			}
			m := e.scriptsMCPAs(t, viewer.tokenFor("assistant", nil))
			mr := m.json("run_script_action", map[string]any{"folder_id": box, "binding_id": bc[0], "action": "call", "input": in["input"]})
			if res, _ := mr["result"].(map[string]any); p.Calls != (res["ok"] == true) {
				t.Errorf("an MCP run's drive.actions.call with calls %v: %v", p.Calls, mr)
			}

			// Automation: the hook runs only with hooks on, the schedule only
			// with schedules on.
			_, _ = e.svc.DispatchScripts(e.ctx) // the follower starts at the log's end
			adm.mkdir(box, "Mark 42")
			e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second' WHERE kind = 'every'`)
			for i := 0; i < 3; i++ {
				if _, err := e.svc.FireSchedules(e.ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := e.svc.RunDueDeliveries(e.ctx); err != nil {
					t.Fatal(err)
				}
			}
			ran := func(script string, trigger string) bool {
				var n int
				_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_runs WHERE script_id = $1 AND trigger = $2 AND state = 'succeeded'`, script, trigger).Scan(&n)
				return n > 0
			}
			if ran(hs, "event") != p.Hooks {
				t.Errorf("the hook ran %v with hooks %v", ran(hs, "event"), p.Hooks)
			}
			if ran(ss, "schedule") != p.Schedules {
				t.Errorf("the schedule ran %v with schedules %v", ran(ss, "schedule"), p.Schedules)
			}
			// A part that is off queues nothing (the dispatcher and the
			// ticker), not merely runs nothing.
			queued := func(script string) int {
				var n int
				_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_deliveries d JOIN script_bindings sb ON sb.id = d.binding_id WHERE sb.script_id = $1`, script).Scan(&n)
				return n
			}
			if !p.Hooks && queued(hs) != 0 || !p.Schedules && queued(ss) != 0 {
				t.Errorf("deliveries queued for a part that is off: hooks %v %d, schedules %v %d", p.Hooks, queued(hs), p.Schedules, queued(ss))
			}
		})
	}
}

// A delivery queued while hooks were on is not run by a replica with hooks
// switched off (schedules still on, so its executor runs): it waits.
func TestScriptsReleaseSwitchQueuedDeliveryWaits(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm := e.as(admin)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	_, bs := bindScript(t, adm, "hooked", xrHookOnlySrc, box)
	if _, err := e.svc.DispatchScripts(e.ctx); err != nil { // the follower starts at the log's end
		t.Fatal(err)
	}
	adm.mkdir(box, "Mark 42")
	if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.svc.Scripts.Parts.Hooks = false
	if _, err := e.svc.RunDueDeliveries(e.ctx); err != nil {
		t.Fatal(err)
	}
	var state, reason string
	if err := e.pool.QueryRow(e.ctx, `SELECT state, coalesce(reason, '') FROM script_deliveries WHERE binding_id = $1`, bs[0]).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	// A replica with hooks off leaves it queued for one that runs hooks
	// (review of #140, item 3: it was cancelled for good, so a rolling
	// deploy lost deliveries; TestScriptsReplicaClaimsOnlyThePartsItRuns).
	if state != "queued" || reason != "" {
		t.Fatalf("a queued delivery on a replica with hooks off: %s %s", state, reason)
	}
}
