package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// Review B, Medium: a run reads through its own binding only. The same
// script bound at Box and at Box/Team (restricted) gives its identity a
// grant on each; a run of the Box binding must not read Team through the
// Team binding's grant: not a hook (no person), and not a click's read
// beyond its person. The Team binding's own runs read Team.
const reachSrc = `
return drive.script {
  api = 1, title = "Reach",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" }, { "store", "binding" } },
  actions = { look = { label = "Look", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local names = {}
    for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
    local ok, p = pcall(drive.nodes.find, ctx.binding.folder_id, "Team/Plans")
    return { names = table.concat(names, ","), plans = ok and p ~= nil }
  end } },
  on = { ["folder.created"] = { run = function(ctx)
    local ok, p = pcall(drive.nodes.find, ctx.binding.folder_id, "Team/Plans")
    local ok2, q = pcall(drive.nodes.find, ctx.binding.folder_id, "Plans")
    local names = {}
    for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
    drive.store.set("seen", { team_plans = ok and p ~= nil, plans = ok2 and q ~= nil, names = table.concat(names, ",") })
    return {}
  end } },
}`

func TestScriptsRunsReadThroughTheirOwnBinding(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	team := adm.mkdir(box, "Team")
	adm.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	adm.mkdir(team, "Plans")
	shareWith(adm, box, viewer, "viewer")
	viewer.expect(404, "GET", "/api/v1/nodes/"+team, nil)
	// Box is bound without the override, so it crosses nothing below it
	// (the admin holds no grant in Team): Team is the Team binding's alone.
	sid, bt := bindScript(t, adm, "reach", reachSrc, team)
	bs := []string{bindPlain(t, adm, sid, box), bt[0]}
	runAutomation(t, e, false)

	// A click reading beyond its person, at the Box binding.
	r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/look/runs", map[string]any{})
	whole := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	res, _ := whole["result"].(map[string]any)
	if whole["state"] != "succeeded" || res["plans"] != false || strings.Contains(res["names"].(string), "Team") {
		t.Errorf("a click run of the Box binding read Team through the Team binding: %v %v", whole["state"], res)
	}

	// Hooks: an upload of a folder in Box sets off the Box binding; one in
	// Team, both.
	adm.mkdir(box, "Inbox")
	adm.mkdir(team, "Drop")
	runAutomation(t, e, false)
	seen := func(binding string) map[string]any {
		st := list(adm.ok("GET", "/api/v1/admin/script-bindings/"+binding+"/store", nil)["keys"])
		if len(st) != 1 {
			t.Fatalf("binding %s remembered: %v", binding, st)
		}
		v, _ := st[0]["value"].(map[string]any)
		return v
	}
	if v := seen(bs[0]); v["team_plans"] != false || strings.Contains(v["names"].(string), "Team") {
		b, _ := json.Marshal(v)
		t.Errorf("a hook of the Box binding read Team through the Team binding: %s", b)
	}
	if v := seen(bs[1]); v["plans"] != true {
		t.Errorf("the Team binding's own hook can't read Team: %v", v)
	}
}
