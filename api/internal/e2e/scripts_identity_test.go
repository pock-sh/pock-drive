package e2e

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// A script's identity gets its access only from its bindings (review L6):
// it is not offered in the sharing search, no one can grant it anything or
// take its binding grant away by hand, it can't join a group, and its
// capabilities and guard exemption can't be edited as a service's.
func TestScriptsIdentityIsNotAPrincipal(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin := e.as("harrison@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	other := admin.mkdir(admin.root(), "Other")
	scriptID, _ := bindScript(t, admin, "quiet", `
return drive.script {
  api = 1, title = "Quiet",
  rights = { { "drive.read", "binding" } },
  actions = { look = { label = "Look", where = "subtree", run = function(ctx) return {} end } },
}`, box)
	principal := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil)["principal"].(map[string]any)
	pid, name := principal["id"].(string), principal["name"].(string)

	for _, q := range []string{name, "Quiet", "quiet", ""} {
		for _, u := range list(admin.ok("GET", "/api/v1/principals?q="+url.QueryEscape(q), nil)["users"]) {
			if u["id"] == pid {
				t.Fatalf("search %q offers the script's identity", q)
			}
		}
	}
	admin.expect(403, "POST", "/api/v1/nodes/"+other+"/grants", map[string]any{"principal_type": "user", "principal_id": pid, "role": "viewer"})
	admin.expect(403, "POST", "/api/v1/nodes/"+box+"/grants", map[string]any{"principal_type": "user", "principal_id": pid, "role": "editor"})

	var grant string
	for _, g := range list(admin.ok("GET", "/api/v1/nodes/"+box+"/access", nil)["direct"]) {
		if p, _ := g["principal"].(map[string]any); p != nil && p["id"] == pid {
			grant = g["id"].(string)
		}
	}
	if grant == "" {
		t.Fatal("no binding grant on the bound folder")
	}
	admin.expect(403, "DELETE", "/api/v1/grants/"+grant, nil)

	grp := admin.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Bots"})["id"].(string)
	admin.expect(403, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": pid})

	admin.expect(403, "PATCH", "/api/v1/admin/services/"+pid, map[string]any{"capabilities": map[string]any{"api_access": true}})
	admin.expect(403, "PATCH", "/api/v1/admin/services/"+pid, map[string]any{"guard_exempt": true})

	// The binding grant is still there.
	found := false
	for _, g := range list(admin.ok("GET", "/api/v1/nodes/"+box+"/access", nil)["direct"]) {
		found = found || g["id"] == grant
	}
	if !found {
		t.Fatal("the binding grant went away")
	}
}

// How a script's identity appears (second review, not reached by either
// review): in "who has access" on its folder it is the script, by name,
// with what it was approved to do for the folder's managers (only its
// name for others); in activity it is a service named for the script,
// with the person it acted for in the event's cause; in the people picker
// it is absent (TestScriptsIdentityIsNotAPrincipal). The drive has no
// mentions.
func TestScriptsIdentityAppearsAsTheScript(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, manager, viewer := e.as("harrison@pock.example"), e.as("ben@pock.example"), e.as("carl@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	admin.ok("PATCH", "/api/v1/nodes/"+box, map[string]any{"restricted": true})
	shareWith(admin, box, manager, "manager")
	shareWith(admin, box, viewer, "editor")
	inner := admin.mkdir(box, "Inner")
	sid, bs := bindScript(t, admin, "labelled", `
return drive.script {
  api = 1, title = "Labelled",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = { make = { label = "Make", who = { run = { min_role = "editor" } }, run = function(ctx)
    local f = drive.folders.ensure(ctx.binding.folder_id, "Made") return { id = f.id } end } },
}`, box)
	pid := admin.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["principal"].(map[string]any)["id"].(string)

	scriptGrant := func(c *client, node, key string) map[string]any {
		t.Helper()
		for _, g := range list(c.ok("GET", "/api/v1/nodes/"+node+"/access", nil)[key]) {
			if p, _ := g["principal"].(map[string]any); p != nil && p["id"] == pid {
				return p
			}
		}
		t.Fatalf("no grant of the script's identity in %s", key)
		return nil
	}
	p := scriptGrant(manager, box, "direct")
	s, _ := p["script"].(map[string]any)
	if s == nil || s["id"] != sid || s["name"] != "labelled/scripts/labelled.lua" || p["email"] != nil ||
		!strings.Contains(fmt.Sprint(s["rights"]), "Create folders in the folder it is attached to") {
		t.Fatalf("the manager sees: %v", p)
	}
	if s := scriptGrant(viewer, box, "direct")["script"].(map[string]any); s["name"] != "labelled/scripts/labelled.lua" || s["rights"] != nil {
		t.Fatalf("an editor sees: %v", s)
	}
	if s := scriptGrant(manager, inner, "inherited")["script"].(map[string]any); s["id"] != sid {
		t.Fatalf("inherited: %v", s)
	}

	made := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})["result"].(map[string]any)["id"].(string)
	var ev map[string]any
	for _, x := range list(manager.ok("GET", "/api/v1/nodes/"+made+"/activity", nil)["items"]) {
		if x["type"] == "folder.created" {
			ev = x
		}
	}
	actor, _ := ev["actor"].(map[string]any)
	cause, _ := ev["client"].(map[string]any)["cause"].(map[string]any)
	if actor["kind"] != "service" || actor["id"] != pid || !strings.HasPrefix(fmt.Sprint(actor["name"]), "Script labelled/") ||
		ev["channel"] != "script" || cause["on_behalf_of"] != viewer.user["id"] {
		t.Fatalf("activity: %v", ev)
	}
}
