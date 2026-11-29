package e2e

// Review of #140, item 3: claimDelivery claimed every kind of delivery,
// and a replica with that part switched off (DRIVE_SCRIPTS_HOOKS or
// DRIVE_SCRIPTS_SCHEDULES unset, as during a rolling deploy) cancelled it
// for good as switched_off. A replica now claims only the kinds it runs;
// the others wait for a replica that runs them.

import (
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

const bothPartsSrc = `
return drive.script {
  api = 1, title = "Both parts",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    drive.folders.ensure(ctx.binding.folder_id, "Hooked")
    return {}
  end } },
  every = { tidy = { cron = "*/5 * * * *", run = function(ctx)
    drive.folders.ensure(ctx.binding.folder_id, "Ticked")
    return {}
  end } },
}`

func TestScriptsReplicaClaimsOnlyThePartsItRuns(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm := e.as(admin)
	box := adm.mkdir(adm.root(), "Box")
	bindScript(t, adm, "both-parts", bothPartsSrc, box)
	runAutomation(t, e, false)

	// Another replica of the same drive, with only one part switched on.
	replica := func(hooks, schedules bool) *core.Service {
		r := *e.svc
		r.Scripts = core.NewScripts(core.ScriptsConfig{Runner: e.svc.Scripts.Runner, Limits: e.svc.Scripts.Limits,
			Automation: e.svc.Scripts.Automation, Parts: core.ScriptParts{Hooks: hooks, Schedules: schedules, Calls: e.svc.Scripts.Parts.Calls}})
		return &r
	}
	noHooks, noSchedules := replica(false, true), replica(true, false)

	// One hook delivery and one schedule delivery, queued.
	adm.mkdir(box, "Drop")
	if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second' WHERE kind = 'every'`)
	if _, err := e.svc.FireSchedules(e.ctx); err != nil {
		t.Fatal(err)
	}
	queued := func(kind string) int {
		return countRows(t, e, `SELECT count(*) FROM script_deliveries d JOIN script_subscriptions ss ON ss.id = d.subscription_id
			WHERE d.state = 'queued' AND ss.kind = '`+kind+`'`)
	}
	if queued("on") != 1 || queued("every") != 1 {
		t.Fatalf("queued: on %d every %d", queued("on"), queued("every"))
	}
	// The replica without hooks runs the schedule and leaves the hook; the
	// one without schedules runs the hook.
	if _, err := noHooks.RunDueDeliveries(e.ctx); err != nil {
		t.Fatal(err)
	}
	if queued("on") != 1 || queued("every") != 0 {
		t.Errorf("after the replica without hooks: on %d every %d queued", queued("on"), queued("every"))
	}
	if _, err := noSchedules.RunDueDeliveries(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE reason = 'switched_off'`); n != 0 {
		t.Errorf("%d deliveries cancelled as switched_off", n)
	}
	names := map[string]bool{}
	for _, it := range list(adm.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		names[it["name"].(string)] = true
	}
	if !names["Hooked"] || !names["Ticked"] {
		t.Errorf("not both ran: %v", names)
	}
}
