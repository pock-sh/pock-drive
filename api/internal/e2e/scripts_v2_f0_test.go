package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Scripting v2, workstream F0 (docs/scripts-v2-spec.md): the binder check,
// needs_rebind, previews and chains.

// uploadApprove uploads src as scripts/<name>.lua and approves every right
// it declares; it returns the script and version ids.
func uploadApprove(t *testing.T, admin *client, name, src string) (string, string) {
	t.Helper()
	b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/" + name + ".lua": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	code, up := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles?source="+name, b)
	if code != 201 {
		t.Fatalf("upload %s: %d %v", name, code, up)
	}
	v := list(up["versions"])[0]
	if v["state"] != "fetched" {
		t.Fatalf("%s: %v", name, v)
	}
	return v["script_id"].(string), v["id"].(string)
}

func approve(t *testing.T, admin *client, version string) map[string]any {
	t.Helper()
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+version, nil)
	return admin.ok("POST", "/api/v1/admin/script-versions/"+version+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
}

const binderSrc = `
return drive.script {
  api = 1, title = "Binder",
  rights = { { "drive.read", "binding" } RIGHTS },
  actions = { look = { label = "Look", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end } },
}`

// The binder check (spec S-05; the coordinator's reading of the owner's
// remark): an admin binds only what they could do on the folder, and a
// right held only through the admin override needs use_override.
func TestScriptsBinderCheck(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin := e.as(admin)
	open := admin.mkdir(admin.root(), "Open")
	closed := admin.mkdir(admin.root(), "Closed")
	admin.ok("PATCH", "/api/v1/nodes/"+closed, map[string]any{"restricted": true})
	sid, ver := uploadApprove(t, admin, "binder", strings.Replace(binderSrc, "RIGHTS", `, { "drive.create", "binding" }`, 1))
	approve(t, admin, ver)

	b := admin.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": open})
	if b["bound_with_override"] != false {
		t.Fatalf("an ordinary binding: %v", b)
	}
	refused := admin.expect(403, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": closed})
	ps := list(refused["problems"])
	if len(ps) != 2 || ps[0]["reason"] != "only through your admin override" || ps[0]["scope"] != "binding" {
		t.Fatalf("without use_override: %v", refused)
	}
	b = admin.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": closed, "use_override": true})
	if b["bound_with_override"] != true {
		t.Fatalf("with use_override: %v", b)
	}
	var data string
	if err := e.pool.QueryRow(e.ctx, `SELECT data::text FROM events WHERE type = 'script.binding_created' AND node_id = $1`, closed).Scan(&data); err != nil ||
		!strings.Contains(data, `"bound_with_override": true`) {
		t.Fatalf("binding_created: %s %v", data, err)
	}
	// Not an admin: refused before the check.
	e.as(member).expect(403, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": open})
}

// needs_rebind (spec S-06): approving a version whose rights grow pauses the
// bindings where the approver fails the check (an approval never uses the
// override); an admin who passes it, explicitly, resumes them.
func TestScriptsNeedsRebind(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as(admin), e.as(member)
	open := admin.mkdir(admin.root(), "Open")
	closed := admin.mkdir(admin.root(), "Closed")
	admin.ok("PATCH", "/api/v1/nodes/"+closed, map[string]any{"restricted": true})
	shareWith(admin, closed, viewer, "viewer")
	sid, v1 := uploadApprove(t, admin, "rebind", strings.Replace(binderSrc, "RIGHTS", "", 1))
	approve(t, admin, v1)
	bOpen := admin.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": open})["id"].(string)
	bClosed := admin.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": closed, "use_override": true})["id"].(string)

	_, v2 := uploadApprove(t, admin, "rebind", strings.Replace(binderSrc, "RIGHTS", `, { "drive.create", "binding" }`, 1))
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v2, nil)
	if bp := list(rev["binder_problems"]); len(bp) != 1 || bp[0]["binding_id"] != bClosed {
		t.Fatalf("review binder_problems: %v", rev["binder_problems"])
	}
	out := approve(t, admin, v2)
	if pb := list(out["paused_bindings"]); len(pb) != 1 || pb[0]["id"] != bClosed {
		t.Fatalf("paused_bindings: %v", out["paused_bindings"])
	}
	paused := list(admin.ok("GET", "/api/v1/admin/script-bindings?state=paused", nil)["bindings"])
	if len(paused) != 1 || paused[0]["id"] != bClosed || !strings.HasPrefix(paused[0]["state_reason"].(string), "needs_rebind: drive.create binding") {
		t.Fatalf("paused listing: %v", paused)
	}
	all := list(admin.ok("GET", "/api/v1/admin/script-bindings?script="+sid, nil)["bindings"])
	if len(all) != 2 || all[1]["id"] != bOpen || all[1]["state"] != "on" || all[0]["folder"].(map[string]any)["uri"] == nil {
		t.Fatalf("listing: %v", all)
	}
	// Paused: its actions are gone.
	if as := list(viewer.ok("GET", "/api/v1/nodes/"+closed+"/actions", nil)["actions"]); len(as) != 0 {
		t.Fatalf("a paused binding's actions: %v", as)
	}
	// Resuming asks the binder check again.
	if r := admin.expect(403, "POST", "/api/v1/admin/script-bindings/"+bClosed+"/resume", map[string]any{}); len(list(r["problems"])) == 0 {
		t.Fatalf("resume without the override: %v", r)
	}
	r := admin.ok("POST", "/api/v1/admin/script-bindings/"+bClosed+"/resume", map[string]any{"use_override": true})["binding"].(map[string]any)
	if r["state"] != "on" || r["bound_with_override"] != true {
		t.Fatalf("resumed: %v", r)
	}
	if as := list(viewer.ok("GET", "/api/v1/nodes/"+closed+"/actions", nil)["actions"]); len(as) != 1 {
		t.Fatalf("resumed actions: %v", as)
	}
	// An admin pause, with its reason; both are on the folder.
	p := admin.ok("POST", "/api/v1/admin/script-bindings/"+bOpen+"/pause", map[string]any{"reason": "checking"})["binding"].(map[string]any)
	if p["state"] != "paused" || p["state_reason"] != "checking" {
		t.Fatalf("paused: %v", p)
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type IN ('script.binding_paused', 'script.binding_resumed')`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("pause/resume events: %d %v", n, err)
	}
}

const previewSrc = `
return drive.script {
  api = 1, title = "Plan",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    make = { label = "Make", who = { run = { admins = true } }, run = function(ctx)
      local last = drive.folders.ensure_path(ctx.binding.folder_id, { "A", "B" })
      local again = drive.nodes.find(ctx.binding.folder_id, "A/B")
      local got = drive.nodes.get(last.id)
      return { id = last.id, again = again and again.id, name = got.name }
    end },
    bad = { label = "Bad", who = { run = { admins = true } }, run = function(ctx)
      return drive.folders.create("plan:1", "X")
    end },
  },
}`

// Previews (spec S-25): every write is planned, reads after a planned write
// see it, nothing changes, no event; a real run refuses a placeholder; a
// click run is a chain's root.
func TestScriptsPreviewAndChain(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin := e.as(admin)
	box := admin.mkdir(admin.root(), "Box")
	_, bs := bindScript(t, admin, "plan", previewSrc, box)
	path := "/api/v1/nodes/" + box + "/actions/" + bs[0]
	var before int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	r := admin.ok("POST", path+"/make/runs", map[string]any{"preview": true})
	res, _ := r["result"].(map[string]any)
	id, _ := res["id"].(string)
	if r["state"] != "succeeded" || !strings.HasPrefix(id, "plan:") || !strings.Contains(id, ".") || res["again"] != id || res["name"] != "B" {
		t.Fatalf("preview: %v", r)
	}
	plan, _ := r["plan"].(map[string]any)
	if items := list(plan["items"]); len(items) != 2 || !strings.Contains(plan["sentence"].(string), "2 folders") {
		t.Fatalf("plan: %v", r["plan"])
	}
	var after int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&after); err != nil || after != before {
		t.Fatalf("a preview left %d events", after-before)
	}
	if kids := list(admin.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]); len(kids) != 0 {
		t.Fatalf("a preview made: %v", kids)
	}

	// A real run: no placeholder is an id.
	if bad := admin.ok("POST", path+"/bad/runs", map[string]any{}); bad["state"] != "failed" {
		t.Fatalf("a placeholder in a real run: %v", bad)
	}
	real := admin.ok("POST", path+"/make/runs", map[string]any{})
	if real["state"] != "succeeded" || real["plan"] != nil {
		t.Fatalf("real run: %v", real)
	}
	var kind, root string
	var runs, writes, depth int
	if err := e.pool.QueryRow(e.ctx, `SELECT c.root_kind, c.root_run_id::text, c.runs, c.writes, c.max_depth FROM script_runs r JOIN script_chains c ON c.id = r.chain_id
		WHERE r.id = $1 AND r.parent_run_id IS NULL`, real["id"]).Scan(&kind, &root, &runs, &writes, &depth); err != nil {
		t.Fatal(err)
	}
	if kind != "click" || root != real["id"] || runs != 1 || writes != 1 || depth != 0 { // one write call (ensure_path), as the run counts it
		t.Fatalf("chain: %s %s %d runs %d writes depth %d", kind, root, runs, writes, depth)
	}
}

// A script that reads beyond the person running it withholds its preview's
// plan from them (spec S-25); admins see it.
func TestScriptsPreviewWithheld(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as(admin), e.as(member)
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, viewer, "viewer")
	_, bs := bindScript(t, admin, "beyond", `
return drive.script {
  api = 1, title = "Beyond",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = { look = { label = "Look", who = { run = { min_role = "viewer" } }, run = function(ctx)
    return { n = #drive.nodes.list(ctx.binding.folder_id).items }
  end } },
}`, box)
	r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/look/runs", map[string]any{"preview": true})
	if r["plan_withheld"] != true || r["plan"] != nil {
		t.Fatalf("for the person: %v", r)
	}
	if a := admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil); a["plan"] == nil {
		t.Fatalf("for an admin: %v", a)
	}
}
