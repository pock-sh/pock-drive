package e2e

import (
	"strings"
	"testing"
)

// Review 2 (low): a withheld run (it reads beyond the person) still shows
// its starter what it revealed: only items it made, that the starter can
// read at the run's end. That is no new channel: the starter can open each
// of them anyway; its result and error stay withheld.
func TestScriptsWithheldRunStillReveals(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, editor := e.as(admin), e.as(member)
	ops, desk, who := beyondWorld(t, adm, editor, "editor")
	_, bs := bindScript(t, adm, "revealer", withWho(`
return drive.script {
  api = 1, title = "Revealer",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" }, { "drive.create", "binding" } },
  actions = {
    go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local f = drive.folders.ensure(ctx.folder.id, "Made")
      run.reveal(f.id)
      return { secret = #drive.nodes.list(ctx.binding.folder_id).items }
    end },
  },
}`, who), ops)
	r := editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+bs[0]+"/go/runs", map[string]any{})
	if r["state"] != "succeeded" || r["result_withheld"] != true || r["result"] != nil {
		t.Fatalf("the run is withheld: %v\n%v", r, adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["error"])
	}
	if rev := list(r["revealed"]); len(rev) != 1 || rev[0]["name"] != "Made" {
		t.Fatalf("what the withheld run revealed to its starter: %v", r["revealed"])
	}
	if !strings.Contains(string(mustJSON(editor.ok("GET", "/api/v1/nodes/"+desk+"/children", nil))), `"Made"`) {
		t.Fatal("the starter can't open what was revealed")
	}
}
