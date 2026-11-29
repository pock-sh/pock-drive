package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// scriptsOn turns the feature on for this env (DRIVE_SCRIPTS=1), its
// workers being this test binary (TestMain).
func (e *env) scriptsOn(t *testing.T) {
	t.Helper()
	r, err := scriptexec.New(scriptexec.Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// Calls on (they are off unless switched on): most tests of calls start
	// here; TestScriptsReleaseSwitchesE2E covers each switch off.
	e.svc.Scripts = core.NewScripts(core.ScriptsConfig{Runner: r, Limits: scriptexec.DefaultLimits(), Parts: core.ScriptParts{Calls: true}})
}

func (c *client) gzipPost(method, path string, body []byte) (int, map[string]any) {
	c.e.t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, method, c.e.ts.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/gzip")
	req.Header.Set("X-Drive-Request", "1")
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func exampleBundle(t *testing.T, edit func(string) string) []byte {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "examples", "avengers-tower-scripts")
	rel, err := os.ReadFile(filepath.Join(dir, "release.json"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "scripts", "tower.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		src = []byte(edit(string(src)))
	}
	b, err := scriptdecl.BuildBundle(map[string][]byte{"release.json": rel, "scripts/tower.lua": src})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The whole path of the worked example: upload → approve → bind → run as
// an allowed person → refused for a disallowed one → refused after revoke.
func TestScriptsAvengersTower(t *testing.T) {
	e := setup(t, "")
	admin, editor, other := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")

	// Off: no routes, and the config says so.
	if cfg := admin.ok("GET", "/api/v1/config", nil); cfg["scripts"] != false {
		t.Fatalf("config: %v", cfg["scripts"])
	}
	admin.expect(404, "GET", "/api/v1/admin/scripts", nil)
	if code, _ := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles", exampleBundle(t, nil)); code != 404 {
		t.Fatalf("upload while off: %d", code)
	}
	e.scriptsOn(t)
	if cfg := admin.ok("GET", "/api/v1/config", nil); cfg["scripts"] != true {
		t.Fatalf("config: %v", cfg["scripts"])
	}

	// Only an admin uploads.
	if code, _ := editor.gzipPost("POST", "/api/v1/admin/scripts/bundles", exampleBundle(t, nil)); code != 403 {
		t.Fatalf("member upload: %d", code)
	}
	code, up := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles", exampleBundle(t, nil))
	if code != 201 || up["repo"] != "avengers-tower-scripts" {
		t.Fatalf("upload: %d %v", code, up)
	}
	vers := list(up["versions"])
	if len(vers) != 1 || vers[0]["state"] != "fetched" || vers[0]["title"] != "Avengers Tower floors" {
		t.Fatalf("versions: %v", vers)
	}
	v1, scriptID := vers[0]["id"].(string), vers[0]["script_id"].(string)
	// The same bundle again is the same upload.
	if code, again := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles", exampleBundle(t, nil)); code != 200 || again["existed"] != true {
		t.Fatalf("re-upload: %d %v", code, again)
	}

	// Review: rights in words; nothing runs or binds before approval.
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v1, nil)
	if rights := list(rev["rights"]); len(rights) != 2 || !strings.Contains(rights[1]["sentence"].(string), "Create folders") {
		t.Fatalf("rights: %v", rev["rights"])
	}
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	admin.expect(409, "POST", "/api/v1/admin/scripts/"+scriptID+"/bindings", map[string]any{"folder_id": tower})
	admin.expect(409, "POST", "/api/v1/admin/script-versions/"+v1+"/approve", map[string]any{"version_sha256": strings.Repeat("0", 64)})
	admin.expect(422, "POST", "/api/v1/admin/script-versions/"+v1+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"],
		"rights": []map[string]any{{"right": "drive.read", "scope": "binding:**"}}})
	admin.ok("POST", "/api/v1/admin/script-versions/"+v1+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	bnd := admin.expect(201, "POST", "/api/v1/admin/scripts/"+scriptID+"/bindings", map[string]any{"folder_id": tower})
	if bnd["role"] != "editor" {
		t.Fatalf("binding: %v", bnd)
	}
	binding := bnd["id"].(string)

	// The script's identity can't be given a token.
	sc := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil)
	principal := sc["principal"].(map[string]any)["id"].(string)
	admin.expect(403, "POST", "/api/v1/admin/services/"+principal+"/tokens", map[string]any{"name": "nope"})

	// The gate: editors of the tower (and nobody else; admins are not
	// named by this script's rule).
	admin.ok("POST", "/api/v1/nodes/"+tower+"/grants", map[string]any{"principal_type": "user", "principal_id": editor.user["id"], "role": "editor"})
	acts := list(editor.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"])
	if len(acts) != 1 || acts[0]["action"] != "add_floor" || acts[0]["can_run"] != true {
		t.Fatalf("editor actions: %v", acts)
	}
	if acts := list(other.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"]); len(acts) != 0 {
		t.Fatalf("other actions: %v", acts)
	}
	runPath := "/api/v1/nodes/" + tower + "/actions/" + binding + "/add_floor/runs"
	editor.expect(422, "POST", runPath, map[string]any{"input": map[string]any{"floor": "../roof"}})
	editor.expect(422, "POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 1", "extra": true}})
	run := editor.ok("POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 88"}, "request_id": "r1"})
	if run["state"] != "succeeded" {
		t.Fatalf("run: %v", run)
	}
	res := run["result"].(map[string]any)
	if res["created"] != true || res["path"] != "Floors/Level 88" {
		t.Fatalf("result: %v", res)
	}
	if run["caller"].(map[string]any)["id"] != editor.user["id"] || run["version_id"] != v1 || run["redacted"] != true {
		t.Fatalf("record: %v", run)
	}
	// Its calls and log are for admins.
	if full := admin.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil); len(list(full["calls"])) != 2 || len(list(full["log"])) != 1 {
		t.Fatalf("admin's record: %v", full)
	}
	// The folder exists, made by the script's identity.
	floors := list(admin.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)["items"])
	if len(floors) != 1 || floors[0]["name"] != "Floors" {
		t.Fatalf("children: %v", floors)
	}
	// A retried click is the same run.
	if again := editor.ok("POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 88"}, "request_id": "r1"}); again["id"] != run["id"] {
		t.Fatal("request_id did not dedupe")
	}
	// Others can't see the run; the starter and admins can.
	other.expect(404, "GET", "/api/v1/script-runs/"+run["id"].(string), nil)
	editor.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil)
	admin.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil)

	// Refused for a disallowed person, who isn't even shown the action.
	other.expect(404, "POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 2"}})

	// The stop switch, then revoke.
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": true, "reason": "drill"})
	editor.expect(403, "POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 3"}})
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": false})
	editor.ok("POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 3"}})

	admin.ok("POST", "/api/v1/admin/scripts/"+scriptID+"/revoke", map[string]any{"reason": "end of the example"})
	editor.expect(404, "POST", runPath, map[string]any{"input": map[string]any{"floor": "Level 4"}})
	if acts := list(editor.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"]); len(acts) != 0 {
		t.Fatalf("actions after revoke: %v", acts)
	}
	if sc := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil); list(sc["bindings"])[0]["role"] != "" {
		t.Fatalf("identity kept its grant: %v", sc["bindings"])
	}

	// A changed bundle is a new version, waiting for approval.
	code, up2 := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles", exampleBundle(t, func(s string) string {
		return strings.Replace(s, `{ "drive.create", "binding" },`, `{ "drive.create", "binding" }, { "db.read", "binding" },`, 1)
	}))
	if code != 201 || list(up2["versions"])[0]["state"] != "fetched" {
		t.Fatalf("second upload: %d %v", code, up2)
	}
	rev2 := admin.ok("GET", "/api/v1/admin/script-versions/"+list(up2["versions"])[0]["id"].(string), nil)
	if ch := rev2["change"].(map[string]any); ch["first_version"] != true || len(list(ch["added_rights"])) != 3 {
		// revoked: no approved version to compare with
		t.Fatalf("change: %v", ch)
	}

	// Every decision is an event.
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type IN ('script.source_added','script.version_fetched','script.approved',
		'script.binding_created','scripts.stopped','scripts.resumed','script.revoked','script.run_done')`).Scan(&n); err != nil || n < 9 {
		t.Fatalf("events: %d %v", n, err)
	}
}

// A script reaches only its scope, never outside the bound folder, and
// a hostile one is stopped and recorded.
func TestScriptsContainment(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor := e.as("harrison@pock.example"), e.as("carl@pock.example")
	outside := admin.mkdir(admin.root(), "Outside")
	src := `
return drive.script {
  api = 1, title = "Probe",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding:Allowed" } },
  actions = {
    outside = { label = "Outside", who = { run = { admins = true } }, run = function(ctx) return { node = drive.nodes.get("` + outside + `") } end },
    allowed = { label = "Allowed", who = { run = { admins = true } }, run = function(ctx)
      local f, made = drive.folders.ensure(ctx.binding.folder_id, "Allowed"); return { made = made } end },
    denied = { label = "Denied", who = { run = { admins = true } }, run = function(ctx)
      return { r = drive.folders.ensure(ctx.binding.folder_id, "Elsewhere") } end },
    nodb = { label = "No db", who = { run = { admins = true } }, run = function(ctx) return drive.db.describe(ctx.binding.folder_id) end },
    spin = { label = "Spin", who = { run = { admins = true } }, run = function(ctx) while true do end end },
  },
}`
	b, _ := scriptdecl.BuildBundle(map[string][]byte{"scripts/probe.lua": []byte(src)})
	code, up := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles?source=probe", b)
	if code != 201 {
		t.Fatalf("upload: %d %v", code, up)
	}
	v := list(up["versions"])[0]
	if v["state"] != "fetched" {
		t.Fatalf("version: %v", v)
	}
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)
	admin.ok("POST", "/api/v1/admin/script-versions/"+v["id"].(string)+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	box := admin.mkdir(admin.root(), "Sandbox")
	binding := admin.expect(201, "POST", "/api/v1/admin/scripts/"+v["script_id"].(string)+"/bindings", map[string]any{"folder_id": box})["id"].(string)
	run := func(action string) map[string]any {
		return admin.ok("POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/"+action+"/runs", map[string]any{})
	}
	errCode := func(r map[string]any) string {
		if er, ok := r["error"].(map[string]any); ok {
			return er["code"].(string)
		}
		return ""
	}
	if r := run("outside"); r["state"] != "failed" || errCode(r) != "not_found" {
		t.Fatalf("outside: %v", r)
	}
	if r := run("allowed"); r["state"] != "succeeded" {
		t.Fatalf("allowed: %v", r)
	}
	if r := run("denied"); r["state"] != "failed" || errCode(r) != "forbidden" {
		t.Fatalf("denied: %v", r)
	}
	if r := run("nodb"); r["state"] != "failed" || errCode(r) != "forbidden" {
		t.Fatalf("nodb: %v", r)
	}
	// A member who isn't an admin can't run admin-gated actions.
	editor.expect(404, "POST", "/api/v1/nodes/"+box+"/actions/"+binding+"/allowed/runs", map[string]any{})

	// An endless loop is stopped at the run's time limit (short here).
	e.svc.Scripts.Limits.Timeout = 2 * time.Second
	if r := run("spin"); r["state"] != "failed" || errCode(r) != "timeout" {
		t.Fatalf("spin: %v", r)
	}
}
