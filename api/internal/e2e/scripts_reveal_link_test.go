package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

const revealLinkSrc = `
return drive.script {
  api = 1, title = "Hand out",
  rights = { { "drive.read", "binding" }, { "links.create", "binding", { "view" } } RIGHTS },
  actions = { give = { label = "Give", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local l = drive.links.create(ctx.binding.folder_id, { mode = "view" })
    run.reveal(l.id)
    return {}
  end } },
}`

// A link a run made is revealed to the person who ran it, with its
// address, only if they could have made that link themselves; the address
// is never stored on the run (an admin reading it, or its record, sees
// none).
func TestScriptsRevealLink(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, mgr, ed := e.as(admin), e.as(member), e.as(member2)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, mgr, "manager")
	shareWith(adm, box, ed, "editor")
	_, bs := bindScript(t, adm, "handout", strings.Replace(revealLinkSrc, "RIGHTS", "", 1), box)
	_, beyond := bindScript(t, adm, "handout-beyond", strings.Replace(revealLinkSrc, "RIGHTS", `, { "drive.write_beyond_caller", "binding" }`, 1), box)

	r := mgr.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/give/runs", map[string]any{})
	rev := list(r["revealed"])
	if r["state"] != "succeeded" || len(rev) != 1 || rev[0]["kind"] != "link" || !strings.Contains(rev[0]["url"].(string), "/s/") {
		t.Fatalf("the manager's run: %v", r)
	}
	again := mgr.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if u, _ := list(again["revealed"])[0]["url"].(string); u != rev[0]["url"] {
		t.Errorf("the starter's view of the run lost the address: %v", again["revealed"])
	}
	whole := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if b, _ := json.Marshal(whole); strings.Contains(string(b), rev[0]["url"].(string)) {
		t.Errorf("an admin reading the run sees the link's address: %s", b)
	}
	var stored string
	if err := e.pool.QueryRow(e.ctx, `SELECT revealed::text || coalesce(result::text, '') || log::text || calls::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "/s/") {
		t.Errorf("the run's record keeps the address: %s", stored)
	}

	// An editor can't make a link: the write-beyond script makes it, and
	// reveals nothing of it.
	r = ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+beyond[0]+"/give/runs", map[string]any{})
	if r["state"] != "succeeded" {
		t.Fatalf("the editor's run: %v", r)
	}
	if b, _ := json.Marshal(r); len(list(r["revealed"])) != 0 || strings.Contains(string(b), "/s/") {
		t.Errorf("a link made beyond the editor was revealed to them: %s", b)
	}
}
