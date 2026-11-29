package e2e

import (
	"strings"
	"testing"
)

const groupsByNameSrc = `
return drive.script {
  api = 1, title = "Stamp",
  rights = { { "drive.read", "binding" } },
  actions = { stamp = { label = "Stamp", who = { run = { groups = { "Project Creators", "Night Shift" } } },
    run = function(ctx) return { ok = true } end } },
}`

// Coordinator, G1: who names groups by name, resolved when someone runs
// it: a name no group has admits nobody (the same answer as any other
// person the rule doesn't admit, never an error that says whether it
// exists); a group made later with that name admits its members without a
// new version. The approval screen says which names resolve.
func TestScriptsWhoGroupsByName(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, in, out := e.as(admin), e.as(member), e.as(member2)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, in, "viewer")
	shareWith(adm, box, out, "viewer")
	grp := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Project creators"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": in.user["id"]})

	vid, rev := uploadVersion(t, adm, "stamp", groupsByNameSrc)
	acts := list(rev["actions"])
	if len(acts) != 1 {
		t.Fatalf("actions on the review: %v", rev["actions"])
	}
	got := map[string]bool{}
	for _, g := range list(acts[0]["groups"]) {
		got[g["ref"].(string)] = g["resolved"].(bool)
	}
	if len(got) != 2 || !got["project creators"] || got["night shift"] {
		t.Fatalf("the approval screen's groups: %v", acts[0]["groups"])
	}
	adm.ok("POST", "/api/v1/admin/script-versions/"+vid+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	b := adm.expect(201, "POST", "/api/v1/admin/scripts/"+rev["script_id"].(string)+"/bindings", map[string]any{"folder_id": box, "use_override": true})["id"].(string)

	run := func(c *client) int {
		code, _, _ := c.do("POST", "/api/v1/nodes/"+box+"/actions/"+b+"/stamp/runs", map[string]any{})
		return code
	}
	if code := run(in); code != 201 && code != 200 {
		t.Fatalf("a member of Project creators: %d", code)
	}
	refused := run(out)
	if refused/100 == 2 {
		t.Fatal("someone in neither group ran it")
	}
	// Night Shift doesn't exist: its would-be members are refused as
	// anyone else is.
	adm.expect(204, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": out.user["id"]})
	adm.expect(204, "DELETE", "/api/v1/admin/groups/"+grp+"/members/"+out.user["id"].(string), nil)
	if code := run(out); code != refused {
		t.Fatalf("refused differently: %d then %d", refused, code)
	}
	// Names are pinned when the version is approved (external review
	// 2026-11, item 5): a group made after the approval with a name the
	// rule uses admits nobody until a version is approved again.
	night := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Night shift"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+night+"/members", map[string]any{"user_id": out.user["id"]})
	if code := run(out); code != refused {
		t.Fatalf("a member of a group made after the approval, named by the rule: %d, want %d", code, refused)
	}

	// Review 2 (low): a rule that names a group by its id admits nobody,
	// and the approval screen shows it unresolved.
	vid2, rev2 := uploadVersion(t, adm, "stampid", strings.Replace(groupsByNameSrc, `"Project Creators", "Night Shift"`, `"`+grp+`"`, 1))
	for _, g := range list(list(rev2["actions"])[0]["groups"]) {
		if g["resolved"] != false {
			t.Fatalf("a group named by id resolved on the approval screen: %v", g)
		}
	}
	adm.ok("POST", "/api/v1/admin/script-versions/"+vid2+"/approve", map[string]any{"version_sha256": rev2["sha256"], "baseline": rev2["baseline"]})
	b2 := adm.expect(201, "POST", "/api/v1/admin/scripts/"+rev2["script_id"].(string)+"/bindings", map[string]any{"folder_id": box, "use_override": true})["id"].(string)
	if code, _, _ := in.do("POST", "/api/v1/nodes/"+box+"/actions/"+b2+"/stamp/runs", map[string]any{}); code/100 == 2 {
		t.Fatalf("a member of the group a rule names by id ran it: %d", code)
	}
}
