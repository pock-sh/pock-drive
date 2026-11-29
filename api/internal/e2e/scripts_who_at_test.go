package e2e

import (
	"fmt"
	"strings"
	"testing"
)

// Item 5 (external review 2026-11): who's at = "folder" judges min_role
// and can on the folder where the action is used only, so a project's
// manager who holds nothing on Projects may run a Projects-bound action
// on their project; the default still asks for both folders. Nobody is
// admitted outside the folder it is bound to, and the setting adds no
// admins. A rule's group names are pinned to groups at approval.
const whoAtSrc = `
return drive.script {
  api = 1, title = "Project buttons",
  rights = { { "drive.read", "binding" } },
  actions = {
    both = { label = "Both", where = "children", who = { run = { min_role = "manager" } }, run = function(ctx) return { ok = true } end },
    here = { label = "Here", where = "children", who = { run = { min_role = "manager", at = "folder" } }, run = function(ctx) return { ok = true } end },
    leads = { label = "Leads", where = "children", who = { run = { groups = { "Leads" } } }, run = function(ctx) return { ok = true } end },
    ghosts = { label = "Ghosts", where = "children", who = { run = { groups = { "Ghosts" } } }, run = function(ctx) return { ok = true } end },
  },
}`

func TestScriptsWhoAtFolder(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, mgr, other := e.as(admin), e.as(member), e.as(contractor)
	projects := adm.mkdir(adm.root(), "Projects")
	tower := adm.mkdir(projects, "Avengers Tower")
	elsewhere := adm.mkdir(adm.root(), "Stark Industries")
	shareWith(adm, tower, mgr, "manager") // the project's manager, nothing on Projects
	shareWith(adm, elsewhere, mgr, "manager")
	shareWith(adm, tower, other, "viewer")
	leads := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Leads"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+leads+"/members", map[string]any{"user_id": other.user["id"]})

	script, bs := bindScript(t, adm, "project-buttons", whoAtSrc, projects)
	click := func(c *client, node, action string) int {
		code, _, _ := c.do("POST", "/api/v1/nodes/"+node+"/actions/"+bs[0]+"/"+action+"/runs", map[string]any{})
		return code
	}
	ok := func(code int) bool { return code >= 200 && code < 300 }

	// The project's manager: refused by the default, admitted at the folder.
	if c := click(mgr, tower, "both"); ok(c) {
		t.Fatalf("the default (both folders) admitted a manager of the project only: %d", c)
	}
	if c := click(mgr, tower, "here"); !ok(c) {
		t.Fatalf(`at = "folder" refused the project's manager: %d`, c)
	}
	acts := list(mgr.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"])
	canRun := map[string]bool{}
	for _, a := range acts {
		canRun[fmt.Sprint(a["action"])] = a["can_run"] == true
	}
	if !canRun["here"] || canRun["both"] {
		t.Fatalf("the project's buttons: %v", acts)
	}
	// Outside the folder it is bound to: nobody, a manager there included.
	if c := click(mgr, elsewhere, "here"); ok(c) {
		t.Fatalf("admitted outside the binding's folder: %d", c)
	}
	if acts := list(mgr.ok("GET", "/api/v1/nodes/"+elsewhere+"/actions", nil)["actions"]); len(acts) != 0 {
		t.Fatalf("offered outside the binding's folder: %v", acts)
	}
	// No admins added: a rule of groups only admits no admin, at = "folder"
	// on another action notwithstanding.
	if c := click(adm, tower, "leads"); ok(c) {
		t.Fatalf("an admin outside the group was admitted: %d", c)
	}

	// The review says which reading each rule uses, and the groups as
	// pinned at approval.
	var version string
	_ = e.pool.QueryRow(e.ctx, `SELECT approved_version_id::text FROM scripts WHERE id = $1`, script).Scan(&version)
	rev := adm.ok("GET", "/api/v1/admin/script-versions/"+version, nil)
	sentences, groups := map[string]string{}, map[string]map[string]any{}
	for _, a := range list(rev["actions"]) {
		sentences[a["action"].(string)] = a["run"].(string)
		for _, g := range list(a["groups"]) {
			groups[g["ref"].(string)] = g
		}
	}
	if !strings.Contains(sentences["both"], "both on the folder where they use it and on the folder it is attached to") ||
		!strings.Contains(sentences["here"], "on the folder where they use it (inside the folder it is attached to") ||
		!strings.Contains(sentences["leads"], "Admins cannot run this unless they are named") {
		t.Fatalf("the review's sentences: %v", sentences)
	}
	if g := groups["leads"]; g["pinned"] != true || g["id"] != leads || g["name"] != "Leads" {
		t.Fatalf("leads, as pinned: %v", g)
	}
	if g := groups["ghosts"]; g["pinned"] != true || g["resolved"] == true {
		t.Fatalf("ghosts (no such group at approval): %v", g)
	}

	// Pinned: the group's members are admitted whatever it is called now;
	// a new group given the name, or the name no group had, admits nobody.
	if c := click(other, tower, "leads"); !ok(c) {
		t.Fatalf("a member of Leads was refused: %d", c)
	}
	adm.expect(204, "PATCH", "/api/v1/admin/groups/"+leads, map[string]any{"name": "Former leads"})
	impostor := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Leads"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+impostor+"/members", map[string]any{"user_id": mgr.user["id"]})
	ghosts := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Ghosts"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+ghosts+"/members", map[string]any{"user_id": mgr.user["id"]})
	if c := click(mgr, tower, "leads"); ok(c) {
		t.Fatalf("a new group given the name Leads after approval admitted its member: %d", c)
	}
	if c := click(mgr, tower, "ghosts"); ok(c) {
		t.Fatalf("a group made after approval with a name no group had admitted its member: %d", c)
	}
	if c := click(other, tower, "leads"); !ok(c) {
		t.Fatalf("the renamed group's member was refused: %d", c)
	}
}
