package e2e

import (
	"strings"
	"testing"
)

// Scripting v2, workstream F3 (docs/scripts-v2-spec.md S-16):
// drive.actions.call. The target runs under its own rights and binding for
// the same person, one level down the same chain, and the caller gets what
// the person would read of that run.

const calleeSrc = `
return drive.script {
  api = 1, title = "Callee",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "actions.call", "binding", { "peek:scripts/peek.lua#peek" } } },
  actions = {
    go = { label = "Go", who = { run = { min_role = "viewer" } },
      form = { { name = "n", type = "number", label = "N", required = true, max = 10 } },
      run = function(ctx, input) return { twice = input.n * 2, by = ctx.called_by and ctx.called_by.action, trigger = ctx.run.trigger } end },
    make = { label = "Make", who = { run = { min_role = "viewer" } }, run = function(ctx)
      drive.folders.ensure(ctx.binding.folder_id, "Made by callee")
      return { ok = true } end },
    top = { label = "Top", where = "anchor", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
    admins = { label = "Admins", who = { run = { admins = true } }, run = function(ctx) return { ok = true } end },
    fails = { label = "Fails", who = { run = { min_role = "viewer" } }, run = function(ctx) std.fail("no", "the callee says no") end },
    crashes = { label = "Crashes", who = { run = { min_role = "viewer" } }, run = function(ctx) error("secret detail") end },
    again = { label = "Again", who = { run = { min_role = "viewer" } }, run = function(ctx)
      return drive.actions.call("peek:scripts/peek.lua", "peek", {}) end },
  },
}`

const peekSrc = `
return drive.script {
  api = 1, title = "Peek",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = {
    peek = { label = "Peek", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local names = {}
      for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
      return { names = names } end },
  },
}`

const callerSrc = `
return drive.script {
  api = 1, title = "Caller",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "callee:scripts/callee.lua#go", "callee:scripts/callee.lua#make",
    "callee:scripts/callee.lua#admins", "callee:scripts/callee.lua#fails", "callee:scripts/callee.lua#crashes",
    "callee:scripts/callee.lua#again", "callee:scripts/callee.lua#top", "peek:scripts/peek.lua#peek" } } },
  actions = {
    call = { label = "Call", who = { run = { min_role = "viewer" } },
      form = { { name = "target", type = "text", label = "Target", max_length = 100 }, { name = "action", type = "text", label = "Action", max_length = 40 },
        { name = "folder", type = "text", label = "Folder", max_length = 40 } },
      run = function(ctx, input)
        local args = {}
        if input.action == "go" then args = { n = 4 } end
        local ok, out = pcall(drive.actions.call, input.target, input.action, args, { folder = input.folder })
        if ok then return { ok = true, out = out } end
        return { ok = false, code = out.code, message = out.message }
      end },
    unlisted = { label = "Unlisted", who = { run = { min_role = "viewer" } }, run = function(ctx)
      -- Spelled without its source: the only-list matches as written.
      local ok, e = pcall(drive.actions.call, "scripts/callee.lua", "go", { n = 1 }, { folder = ctx.binding.folder_id })
      return { ok = ok, code = e.code }
    end },
  },
}`

func TestScriptsActionsCall(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer, other := e.as(admin), e.as(member), e.as(member2)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	adm.ok("PATCH", "/api/v1/nodes/"+box, map[string]any{"restricted": true})
	vault := adm.mkdir(box, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	shareWith(adm, box, viewer, "viewer")
	viewer.expect(404, "GET", "/api/v1/nodes/"+vault, nil)

	// The binder check: the caller's targets must be bound at or above the
	// folder first, with run rules that admit the binder.
	sid, ver := uploadApprove(t, adm, "caller", callerSrc)
	approve(t, adm, ver)
	refused := adm.expect(403, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": box, "use_override": true})
	if !strings.Contains(refused["message"].(string), "is not bound here or above") {
		t.Fatalf("binding a caller before its targets: %v", refused)
	}
	_, pb := bindScript(t, adm, "peek", peekSrc, box)
	peekBinding := pb[0]
	bindScript(t, adm, "callee", calleeSrc, box)
	bc := adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": box, "use_override": true})["id"].(string)
	callIn := func(c *client, target, action, folder string, preview bool) map[string]any {
		t.Helper()
		in := map[string]any{"target": target, "action": action}
		if folder != "" {
			in["folder"] = folder
		}
		r := c.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc+"/call/runs", map[string]any{"input": in, "preview": preview})
		if r["state"] != "succeeded" {
			t.Fatalf("%s#%s: %v", target, action, r)
		}
		return r
	}
	call := func(c *client, target, action string, preview bool) map[string]any {
		t.Helper()
		return callIn(c, target, action, "", preview)
	}
	callee := "callee:scripts/callee.lua"

	// A plain call: the target's result, its own run, one level down.
	r := call(viewer, callee, "go", false)
	res := r["result"].(map[string]any)
	out := res["out"].(map[string]any)
	inner := out["result"].(map[string]any)
	if res["ok"] != true || inner["twice"] != float64(8) || inner["by"] != "call" || inner["trigger"] != "call" || out["withheld"] != false {
		t.Fatalf("call: %v", r)
	}
	child := out["run"].(string)
	var trigger, parent, callerID string
	var depth, runs, maxDepth int
	if err := e.pool.QueryRow(e.ctx, `SELECT c.trigger, c.parent_run_id::text, c.caller_id::text, ch.runs, ch.max_depth
		FROM script_runs c JOIN script_chains ch ON ch.id = c.chain_id WHERE c.id = $1`, child).Scan(&trigger, &parent, &callerID, &runs, &maxDepth); err != nil {
		t.Fatal(err)
	}
	_ = depth
	// A call is not one of the chain's runs (review 2, Medium 4: it is held
	// by its caller's per-run cap); it is one level down.
	if trigger != "call" || parent != r["id"] || callerID != viewer.user["id"] || runs != 1 || maxDepth != 1 {
		t.Fatalf("the nested run: %s %s %s runs=%d depth=%d", trigger, parent, callerID, runs, maxDepth)
	}
	var started int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'script.run_started' AND data->>'trigger' = 'call'`).Scan(&started); err != nil || started != 1 {
		t.Fatalf("the nested run's run_started: %d %v", started, err)
	}
	// R2: the person and admins read the nested run; anyone else finds no
	// such run.
	viewer.ok("GET", "/api/v1/script-runs/"+child, nil)
	adm.ok("GET", "/api/v1/script-runs/"+child, nil)
	other.expect(404, "GET", "/api/v1/script-runs/"+child, nil)

	// B can read what A cannot: the target reads beyond the person, so its
	// result is withheld from the caller, and the caller's from the person.
	r = call(viewer, "peek:scripts/peek.lua", "peek", false)
	if r["result"] != nil || r["result_withheld"] != true {
		t.Fatalf("a withheld target's caller: %v", r)
	}
	whole := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	wout := whole["result"].(map[string]any)["out"].(map[string]any)
	if wout["withheld"] != true || wout["result"] != nil {
		t.Fatalf("the caller script saw the target's result: %v", whole["result"])
	}

	// The person can run A but not B: refused, without running B.
	r = call(viewer, callee, "admins", false)
	if res := r["result"].(map[string]any); res["ok"] != false || res["code"] != "forbidden" {
		t.Fatalf("a target the person may not run: %v", r)
	}
	// An admin may.
	if res := call(adm, callee, "admins", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("admin: %v", res)
	}

	// Errors are what the person would read: std.fail's words, never a
	// script error's.
	if res := call(viewer, callee, "fails", false)["result"].(map[string]any); res["code"] != "script_failed" || res["message"] != "the callee says no" {
		t.Fatalf("std.fail: %v", res)
	}
	res = call(adm, callee, "crashes", false)["result"].(map[string]any)
	if res["code"] != "failed" || strings.Contains(res["message"].(string), "secret") {
		t.Fatalf("a script error through a call, even for an admin: %v", res)
	}
	// A nested run may not call again.
	if res := call(viewer, callee, "again", false)["result"].(map[string]any); res["code"] != "failed" {
		t.Fatalf("a nested call: %v", res)
	}
	var nestedErr string
	if err := e.pool.QueryRow(e.ctx, `SELECT error->>'message' FROM script_runs WHERE trigger = 'call' AND entry = 'again' ORDER BY queued_at DESC LIMIT 1`).Scan(&nestedErr); err != nil ||
		!strings.Contains(nestedErr, "can't call one itself") {
		t.Fatalf("the nested call's refusal: %q %v", nestedErr, err)
	}
	// A target the only-list doesn't name is refused before anything.
	if un := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc+"/unlisted/runs", map[string]any{}); un["result"].(map[string]any)["code"] != "forbidden" {
		t.Fatalf("unlisted: %v", un)
	}
	// A target whose where refuses the folder and one whose binding is
	// paused read the same; so does a folder the person can't see.
	models := adm.mkdir(box, "Models")
	a1 := callIn(viewer, callee, "top", models, false)["result"].(map[string]any)
	a3 := callIn(viewer, callee, "go", vault, false)["result"].(map[string]any)
	adm.ok("POST", "/api/v1/admin/script-bindings/"+peekBinding+"/pause", map[string]any{"reason": "checking"})
	a2 := call(viewer, "peek:scripts/peek.lua", "peek", false)["result"].(map[string]any)
	adm.ok("POST", "/api/v1/admin/script-bindings/"+peekBinding+"/resume", map[string]any{"use_override": true})
	if a1["code"] != "not_found" || a1["code"] != a2["code"] || a1["message"] != a2["message"] || a3["code"] != a1["code"] || a3["message"] != a1["message"] {
		t.Fatalf("unknown targets differ: %v %v %v", a1, a2, a3)
	}

	// A preview through a call: the target previews too; its planned
	// folder joins the caller's plan, marked via the target; nothing made.
	editor := other
	shareWith(adm, box, editor, "editor")
	p := call(editor, callee, "make", true)
	plan, _ := p["plan"].(map[string]any)
	items := list(plan["items"])
	if len(items) != 1 || items[0]["via"] != callee+"#make" || !strings.HasPrefix(items[0]["result"].(string), "plan:") {
		t.Fatalf("preview through a call: %v", p)
	}
	for _, k := range list(adm.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		if k["name"] == "Made by callee" {
			t.Fatal("a preview through a call made a folder")
		}
	}
	// And for real: made, as the callee.
	call(editor, callee, "make", false)
	found := false
	for _, k := range list(adm.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		found = found || k["name"] == "Made by callee"
	}
	if !found {
		t.Fatal("the real call made nothing")
	}
}
