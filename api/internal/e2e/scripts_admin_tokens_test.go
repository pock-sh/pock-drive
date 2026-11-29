package e2e

// Review of #139, item 2: tokens got past admin checks. What an admin may
// do with scripts (review and approve, bind, the stop switch, the run
// records, the automation and store consoles) is done in the drive app,
// never with a token (scriptAdmin): StopScripts and ScriptsStatus took any
// admin's write token, and GetScriptRun gave an admin's token the full run
// record. The audit found the same class in the people's routes: an
// action whose who rule admits admins only ran for an admin's token (and
// was listed to it, over HTTP and MCP). Every entry point is crossed here
// with a session admin (the control) and three tokens of that admin: read,
// write, and write rooted at one folder.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const adminOnlySrc = `
return drive.script {
  api = 1, title = "Admin only",
  rights = { { "drive.read", "binding" } },
  actions = {
    secret = { label = "Secret", who = { run = { admins = true } }, run = function(ctx) return { ran = true } end },
    open = { label = "Open", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ran = true } end },
  },
}`

func TestScriptsAdminEntryPointsRefuseTokens(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, member := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, member, "viewer")
	script, bs := bindScript(t, adm, "admin-only", adminOnlySrc, box)
	binding := bs[0]
	var version string
	_ = e.pool.QueryRow(e.ctx, `SELECT approved_version_id::text FROM scripts WHERE id = $1`, script).Scan(&version)
	// A run of someone else's (the member's), and one of the admin's own.
	theirs := member.ok("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/open/runs", map[string]any{})["id"].(string)
	mine := adm.ok("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/open/runs", map[string]any{})["id"].(string)
	elsewhere := adm.mkdir(adm.root(), "Elsewhere")

	actors := map[string]*client{
		"admin token read":    adm.withToken(adm.tokenFor("read", map[string]any{"read_only": true})),
		"admin token write":   adm.withToken(adm.tokenFor("write", nil)),
		"folder-scoped token": adm.withToken(adm.tokenFor("folder", map[string]any{"root_node_id": elsewhere})),
	}
	missing := uuid.NewString()
	// Every admin route (httpapi adminScriptRoutes and what it mounts).
	// A mutating route is sent ids that don't exist: the control answers
	// not_found (it got past the admin check), a token forbidden.
	admin := []struct{ method, path string }{
		{"GET", "/api/v1/admin/scripts"},
		{"POST", "/api/v1/admin/scripts/bundles?source=x"},
		{"GET", "/api/v1/admin/scripts/state"},
		{"PUT", "/api/v1/admin/scripts/state"},
		{"GET", "/api/v1/admin/scripts/" + script},
		{"GET", "/api/v1/admin/scripts/" + script + "/runs"},
		{"POST", "/api/v1/admin/scripts/" + missing + "/revoke"},
		{"POST", "/api/v1/admin/scripts/" + missing + "/bindings"},
		{"GET", "/api/v1/admin/script-bindings"},
		{"DELETE", "/api/v1/admin/script-bindings/" + missing},
		{"POST", "/api/v1/admin/script-bindings/" + missing + "/pause"},
		{"POST", "/api/v1/admin/script-bindings/" + missing + "/resume"},
		{"GET", "/api/v1/admin/script-versions/" + version},
		{"POST", "/api/v1/admin/script-versions/" + missing + "/approve"},
		{"POST", "/api/v1/admin/script-versions/" + missing + "/reject"},
		{"GET", "/api/v1/admin/script-bindings/" + binding + "/store"},
		{"DELETE", "/api/v1/admin/script-bindings/" + missing + "/store/k"},
		{"GET", "/api/v1/admin/scripts/automation"},
		{"GET", "/api/v1/admin/scripts/deliveries"},
		{"GET", "/api/v1/admin/scripts/graph"},
		{"POST", "/api/v1/admin/script-deliveries/" + missing + "/retry"},
		{"POST", "/api/v1/admin/script-deliveries/" + missing + "/skip"},
		{"GET", "/api/v1/admin/script-chains"},
		{"GET", "/api/v1/admin/script-chains/" + missing},
	}
	body := func(method, path string) any {
		switch {
		case strings.HasSuffix(path, "/scripts/state") && method == "PUT":
			return map[string]any{"stopped": false}
		case method == "POST" || method == "PUT":
			return map[string]any{}
		}
		return nil
	}
	for _, r := range admin {
		if code, raw, _ := adm.do(r.method, r.path, body(r.method, r.path)); code == 401 || code == 403 {
			t.Errorf("control: a session admin %s %s: %d %.200s", r.method, r.path, code, raw)
		}
		for name, c := range actors {
			if code, raw, _ := c.do(r.method, r.path, body(r.method, r.path)); code != 403 {
				t.Errorf("%s: %s %s: %d %.200s", name, r.method, r.path, code, raw)
			}
		}
	}
	var stopped bool
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce((value->>'stopped')::boolean, false) FROM settings WHERE key = 'scripts_stopped'`).Scan(&stopped)
	if stopped {
		t.Error("scripts were stopped")
	}

	// The run records: the full record only to the session admin. A token
	// is the admin as a person: their own run as its starter sees it (not
	// through a token rooted elsewhere), nobody else's.
	if got := adm.ok("GET", "/api/v1/script-runs/"+theirs, nil); got["redacted"] == true {
		t.Errorf("control: the session admin got a redacted record")
	}
	for name, c := range actors {
		if code, raw, _ := c.do("GET", "/api/v1/script-runs/"+theirs, nil); code != 404 {
			t.Errorf("%s: another person's run: %d %.200s", name, code, raw)
		}
		code, raw, _ := c.do("GET", "/api/v1/script-runs/"+mine, nil)
		switch {
		case name == "folder-scoped token" && code != 404:
			t.Errorf("%s: its own run in a folder outside its root: %d %.200s", name, code, raw)
		case name != "folder-scoped token" && (code != 200 || !strings.Contains(string(raw), `"redacted":true`)):
			t.Errorf("%s: its own run, as its starter sees it: %d %.200s", name, code, raw)
		}
	}

	// The people's routes: an admins-only action is an admin's in the
	// drive app, not a token's (listed, run, validated; over MCP too).
	listed := func(c *client) bool {
		_, raw, _ := c.do("GET", "/api/v1/nodes/"+box+"/actions", nil)
		return strings.Contains(string(raw), `"secret"`)
	}
	if !listed(adm) {
		t.Error("control: the admins-only action isn't listed to a session admin")
	}
	if r := adm.ok("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/secret/runs", map[string]any{}); r["state"] != "succeeded" {
		t.Errorf("control: a session admin's run: %v", r["state"])
	}
	for name, c := range actors {
		if listed(c) {
			t.Errorf("%s: the admins-only action is listed", name)
		}
		if code, raw, _ := c.do("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/secret/runs", map[string]any{}); code < 400 {
			t.Errorf("%s: ran the admins-only action: %d %.200s", name, code, raw)
		}
		if code, raw, _ := c.do("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/secret/validate", map[string]any{"input": map[string]any{}}); code < 400 {
			t.Errorf("%s: validated the admins-only action: %d %.200s", name, code, raw)
		}
	}
	tok := adm.tokenFor("mcp", nil)
	if _, text, _ := mcpRaw(t, e, tok, "script_actions", map[string]any{"folder_id": box}); strings.Contains(text, `"secret"`) {
		t.Errorf("mcp: the admins-only action is listed: %.300s", text)
	}
	if _, text, isErr := mcpRaw(t, e, tok, "run_script_action", map[string]any{"folder_id": box, "binding_id": binding, "action": "secret"}); !isErr {
		t.Errorf("mcp: ran the admins-only action: %.300s", text)
	}
	t.Log(fmt.Sprintf("%d admin routes × %d tokens", len(admin), len(actors)))
}
