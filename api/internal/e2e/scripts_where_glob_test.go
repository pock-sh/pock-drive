package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Coordinator E2: an action's where may be a path under the bound folder
// (where = "binding:*/Deliverables/*"), as a right's scope is: the action
// shows, and runs, only on folders at that path. It matches the names of
// the folders from the binding down, and only when the person can open
// each of them: whether it shows must not depend on a name hidden from
// them.
func TestScriptsWhereGlob(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, ed := e.as(admin), e.as(member)
	projects := adm.mkdir(adm.root(), "Projects")
	shareWith(adm, projects, ed, "editor")
	stark := adm.mkdir(projects, "Avengers Tower")
	deliverables := adm.mkdir(stark, "Deliverables")
	level := adm.mkdir(deliverables, "Level 1")
	working := adm.mkdir(stark, "Working")
	// Hidden from the editor, with a deliverable-shaped path inside: they
	// hold a role on its inner folder only.
	vault := adm.mkdir(projects, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	vaultDeliverables := adm.mkdir(vault, "Deliverables")
	vaultLevel := adm.mkdir(vaultDeliverables, "Level 9")
	shareWith(adm, vaultLevel, ed, "editor")

	_, b := bindScript(t, adm, "handover", `
return drive.script {
  api = 1, title = "Hand over",
  rights = { { "drive.read", "binding" } },
  actions = { go = { label = "Go", where = "binding:*/Deliverables/*", who = { run = { min_role = "editor" } },
    run = function(ctx) return { at = ctx.folder.name } end } },
}`, projects)
	shows := func(c *client, node string) bool {
		for _, a := range list(c.ok("GET", "/api/v1/nodes/"+node+"/actions", nil)["actions"]) {
			if a["binding_id"] == b[0] && a["action"] == "go" {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		name, node string
		want       bool
	}{
		{"a deliverable", level, true},
		{"Deliverables itself", deliverables, false},
		{"Working", working, false},
		{"the project", stark, false},
		{"the bound folder", projects, false},
	} {
		if got := shows(ed, c.node); got != c.want {
			t.Errorf("%s: shown %v, want %v", c.name, got, c.want)
		}
	}
	if r := ed.ok("POST", "/api/v1/nodes/"+level+"/actions/"+b[0]+"/go/runs", map[string]any{}); r["state"] != "succeeded" {
		t.Errorf("run on a deliverable: %v", r)
	}
	ed.expect(404, "POST", "/api/v1/nodes/"+working+"/actions/"+b[0]+"/go/runs", map[string]any{})
	// The admin sees the hidden path; the editor, who can't open Vault,
	// is not shown the action there (nor can run it), though the names
	// match.
	if !shows(adm, vaultLevel) {
		t.Error("the admin is not shown the action on a matching folder")
	}
	if shows(ed, vaultLevel) {
		t.Error("the action shows on a folder whose path is hidden from the person: it tells them its names")
	}
	ed.expect(404, "POST", "/api/v1/nodes/"+vaultLevel+"/actions/"+b[0]+"/go/runs", map[string]any{})

	// A where that is not a path under the bound folder is refused.
	for _, w := range []string{"binding:../x", "binding:", "elsewhere"} {
		src := `return drive.script { api = 1, title = "Bad", rights = { { "drive.read", "binding" } },
  actions = { go = { label = "Go", where = "` + w + `", run = function(ctx) end } } }`
		bundle, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/bad.lua": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		_, up := adm.gzipPost("POST", "/api/v1/admin/scripts/bundles?source=bad", bundle)
		ver := adm.ok("GET", "/api/v1/admin/script-versions/"+list(up["versions"])[0]["id"].(string), nil)
		if !strings.Contains(string(mustJSON(ver["problems"])), "where") {
			t.Errorf("where %q: %s", w, mustJSON(ver["problems"]))
		}
	}
}
