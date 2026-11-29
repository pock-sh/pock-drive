package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Review B's findings on automation and composition, each as a test.

const rbDropperSrc = `
return drive.script {
  api = 1, title = "Dropper",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    drop = { label = "Drop", who = { run = { min_role = "editor" } }, run = function(ctx)
      local open = drive.nodes.find(ctx.binding.folder_id, "Open")
      drive.folders.ensure(open.id, "Drop")
      return {} end },
  },
}`

// A hook that only reads, and burns its time when it sees Team/Plans.
const rbReaderSrc = `
return drive.script {
  api = 1, title = "Reader",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    if drive.nodes.find(ctx.binding.folder_id, "Team/Plans") ~= nil then while true do end end
    return {} end } },
}`

// An honest writer, unrelated to Team.
const rbWriterSrc = `
return drive.script {
  api = 1, title = "Writer",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Open" }, run = function(ctx)
    drive.folders.ensure(ctx.binding.folder_id, "Made")
    return {} end } },
}`

// Review B, Medium (the reviewer's proof F-B2): a hook with only read
// rights decided, through the chain's shared time, whether another
// script's write in the same chain happened. What a run may spend is now
// fixed by its depth, and the chain's runs are counted when deliveries are
// queued: the writer writes in both worlds.
func TestScriptsChainBudgetIsPerHop(t *testing.T) {
	world := func(plans bool) bool {
		e := setup(t, "")
		e.scriptsOn(t)
		e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: 1, HookAttempts: 1, ChainBudget: 3 * time.Second}
		e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true
		adm, ed := e.as(admin), e.as(member)
		box := adm.mkdir(adm.root(), "Box")
		adm.mkdir(box, "Open")
		// Team is open to the reader through its own binding at Box (a run
		// with no person reads through its own binding only, so a
		// restricted Team would hide Plans from it and the reader would
		// never burn: the test would show nothing). The automation pool
		// has one slot, so the writer starts after the reader has spent
		// its time.
		team := adm.mkdir(box, "Team")
		if plans {
			adm.mkdir(team, "Plans")
		}
		shareWith(adm, box, ed, "editor")
		bindScript(t, adm, "reader", rbReaderSrc, box)
		_, wb := bindScript(t, adm, "writer", rbWriterSrc, box)
		_, db := bindScript(t, adm, "dropper", rbDropperSrc, box)
		runAutomation(t, e, false)
		// The writer's binding was served a moment ago; the reader's never:
		// the reader runs first.
		e.exec(`INSERT INTO script_automation_bindings (binding_id, last_started_at, window_start, window_runs) VALUES ($1, now(), now() - interval '2 minutes', 0)`, wb[0])
		ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+db[0]+"/drop/runs", map[string]any{})
		runAutomation(t, e, false)
		made := false
		for _, k := range list(ed.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
			made = made || k["name"] == "Made"
		}
		return made
	}
	with, without := world(true), world(false)
	if with != without || !with {
		t.Fatalf("a read-only hook decided whether another script's write happened (Plans there: Made=%v; not there: Made=%v)", with, without)
	}
}

const rbClickOnlySrc = `
return drive.script {
  api = 1, title = "Stamp",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = { stamp = { label = "Stamp", who = { run = { min_role = "editor" } }, run = function(ctx)
    drive.folders.ensure(ctx.binding.folder_id, "Stamped") return {} end } },
  ON
}`

// Review B, Low: a version that adds a hook or a schedule runs on its own
// where it is bound; approving it is material whatever its rights. The
// review screen says each binding will wait, and the approval pauses them
// (needs_rebind), so no hook runs until the folder's manager binds it
// again.
func TestScriptsAddedTriggersNeedRebind(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	a := e.as(admin)
	box := a.mkdir(a.root(), "Avengers Tower")
	sid, bs := bindScript(t, a, "stamp", strings.Replace(rbClickOnlySrc, "ON", "", 1), box)
	vid, rev := uploadVersion(t, a, "stamp", strings.Replace(rbClickOnlySrc, "ON",
		`on = { ["folder.created"] = { run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Hooked") return {} end } },`, 1))
	probs := list(rev["binder_problems"])
	if len(probs) != 1 || probs[0]["binding_id"] != bs[0] {
		t.Fatalf("the review screen doesn't say the binding will wait: %v", rev["binder_problems"])
	}
	out := a.ok("POST", "/api/v1/admin/script-versions/"+vid+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	if p := list(out["paused_bindings"]); len(p) != 1 || p[0]["id"] != bs[0] {
		t.Fatalf("approval paused: %v", out["paused_bindings"])
	}
	sc := a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)
	if b := list(sc["bindings"])[0]; b["state"] != "paused" {
		t.Fatalf("binding after the approval: %v", b)
	}
	runAutomation(t, e, false)
	a.mkdir(box, "Inbox")
	runAutomation(t, e, false)
	for _, k := range list(a.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		if k["name"] == "Hooked" {
			t.Fatal("the new hook ran on a binding made for a click-only script")
		}
	}
}

// Review B, Low: MCP's run_script_action skipped the per-person limiter
// the HTTP route applied; it is now RunScriptAction's own.
func TestScriptsRunLimiterCoversMCP(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.RunsPerMinute = 2
	adm, viewer := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Tower")
	shareWith(adm, tower, viewer, "editor")
	_, bs := bindScript(t, adm, "wizard", wizardSrc, tower)
	m := e.scriptsMCPAs(t, viewer.tokenFor("assistant", nil))
	args := map[string]any{"folder_id": tower, "binding_id": bs[0], "action": "create", "preview": true,
		"input": map[string]any{"name": "Stark", "kind": "tower", "floors": 93, "home": tower}}
	for i := 0; i < 2; i++ {
		m.json("run_script_action", args)
	}
	out, isErr, err := m.call("run_script_action", args)
	if err != nil || !isErr || !strings.Contains(out, "rate") {
		t.Fatalf("a third run request in a minute over MCP: %v %v %s", err, isErr, out)
	}
}

// Review B: a binding acts with what its binder could grant when they
// bound it; once the binder can't (here: the binding's binder is someone
// who is only a viewer of the folder, as after a demotion), the next run
// is refused as a paused binding's would be and the binding waits
// (needs_rebind) for the folder's manager to bind it again.
func TestScriptsBinderLosingAbilitiesPausesTheBinding(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a, ed, vw := e.as(admin), e.as(member), e.as(member2)
	box := a.mkdir(a.root(), "Avengers Tower")
	// Restricted, so what each person holds there is their grant alone
	// (a member's base role gives them more elsewhere).
	a.ok("PATCH", "/api/v1/nodes/"+box, map[string]any{"restricted": true})
	shareWith(a, box, ed, "editor")
	shareWith(a, box, vw, "viewer")
	sid, bs := bindScript(t, a, "stamp", strings.Replace(rbClickOnlySrc, "ON", "", 1), box)
	click := func() int {
		code, _, _ := ed.do("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/stamp/runs", map[string]any{})
		return code
	}
	if code := click(); code/100 != 2 {
		t.Fatalf("a click while the binder holds: %d", code)
	}
	a.expect(204, "DELETE", "/api/v1/nodes/"+a.ok("GET", "/api/v1/resolve?path=/Avengers%20Tower/Stamped", nil)["id"].(string), nil)

	// The binder on record is the admin who last confirmed the binding
	// (confirmed_by, external review 2026-11, B), else who made it.
	e.exec(`UPDATE script_bindings SET created_by = $1, confirmed_by = $1 WHERE id = $2`, vw.user["id"], bs[0])
	if code := click(); code != 404 {
		t.Fatalf("a click after the binder lost what the binding needs: %d", code)
	}
	b := list(a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["bindings"])[0]
	if b["state"] != "paused" || !strings.HasPrefix(fmt.Sprint(b["state_reason"]), "needs_rebind") {
		t.Fatalf("binding: %v", b)
	}
	if code, _, _ := a.do("GET", "/api/v1/resolve?path=/Avengers%20Tower/Stamped", nil); code != 404 {
		t.Fatalf("the refused run wrote: %d", code)
	}
}
