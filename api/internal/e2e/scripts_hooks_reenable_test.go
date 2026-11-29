package e2e

// Review of #140, smaller items: hooks switched off and on again replayed
// every event since the switch-off (up to DRIVE_SCRIPTS_HOOK_MAX_AGE_H).
// Now hooks switched on again start from now: what happened while they
// were off is not delivered (and the skip is recorded as the dispatch gap),
// unless the operator asks for it with DRIVE_SCRIPTS_HOOK_CATCH_UP=1. An
// outage with hooks on (no replica noted them off) still delivers what is
// inside the age limit, as before.

import (
	"testing"
)

const reenableSrc = `
return drive.script {
  api = 1, title = "Re-enable",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    drive.folders.ensure(ctx.binding.folder_id, "Hooked")
    return {}
  end } },
}`

func TestScriptsHooksSwitchedOnAgainStartFromNow(t *testing.T) {
	for _, c := range []struct {
		name            string
		off, catchUp    bool
		wantHooked, gap bool
	}{
		{"off then on", true, false, false, true},
		{"off then on, catch-up asked", true, true, true, false},
		{"an outage with hooks on", false, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t, "")
			e.scriptsOn(t)
			automationOn(e)
			adm := e.as(admin)
			box := adm.mkdir(adm.root(), "Box")
			bindScript(t, adm, "reenable", reenableSrc, box)
			runAutomation(t, e, false) // hooks on and dispatching
			if c.off {
				e.svc.Scripts.Parts.Hooks = false
				if _, err := e.svc.DispatchScripts(e.ctx); err != nil { // a replica with hooks off notes it
					t.Fatal(err)
				}
			}
			adm.mkdir(box, "Drop") // while hooks are off (or nothing dispatches)
			// Some minutes pass before hooks are on again.
			e.exec(`UPDATE settings SET updated_at = updated_at - interval '10 minutes' WHERE key LIKE 'scripts_hooks_%'`)
			e.svc.Scripts.Parts.Hooks = true
			e.svc.Scripts.Automation.HookCatchUp = c.catchUp
			runAutomation(t, e, false)
			hooked := countRows(t, e, `SELECT count(*) FROM nodes WHERE parent_id = '`+box+`' AND name = 'Hooked' AND trashed_at IS NULL`) == 1
			gap := countRows(t, e, `SELECT count(*) FROM settings WHERE key = 'scripts_dispatch_gap'`) == 1
			if hooked != c.wantHooked || gap != c.gap {
				t.Errorf("hooked %v (want %v), gap recorded %v (want %v)", hooked, c.wantHooked, gap, c.gap)
			}
			// Either way, what happens from now on is delivered.
			e.exec(`DELETE FROM nodes WHERE parent_id = $1 AND name IN ('Hooked', 'Drop')`, box)
			adm.mkdir(box, "Drop")
			runAutomation(t, e, false)
			if countRows(t, e, `SELECT count(*) FROM nodes WHERE parent_id = '`+box+`' AND name = 'Hooked'`) != 1 {
				t.Error("an event after hooks were on again was not delivered")
			}
		})
	}
}
