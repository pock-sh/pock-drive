package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// External review (2026-11), finding B: binding checked only folder
// write for db.run, while a run with no person executes the operations
// its approval names without the per-operation role or principal check a
// click gets. Is an elevation reachable? Binding is for admins only
// (scriptAdmin), and an admin can run every operation by hand: outside a
// restricted folder an admin manages everything, and inside one where
// they hold a lesser grant, through the admin override. So the binder
// never delegates more than they hold; what was missing is the binder
// rule's other half (spec S-05): a power held only through the admin
// override counts only when the binder asks for it (use_override). An
// admin with an editor's grant in a restricted folder bound, without the
// override, a hook that runs a managers' operation there.

const xrDBHookSrc = `
return drive.script {
  api = 1, title = "Ledger hook",
  rights = { { "drive.read", "binding" }, { "db.run", "binding:*/ops.sqlite", { "OPS" } } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "*" }, run = function(ctx)
    local parts = {}
    for p in ctx.event.node.path:gmatch("[^/]+") do parts[#parts + 1] = p end
    local db = drive.nodes.find(ctx.binding.folder_id, parts[1] .. "/ops.sqlite")
    local ok, r = pcall(drive.db.run, db.id, ctx.event.node.name:match("^(%S+)"), { building = "B1" })
    return { ok = ok, code = (not ok) and r.code or nil }
  end } },
}`

func xrOps(minRole string) []map[string]any {
	return []map[string]any{
		{"name": "managers_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "add_building"}, {"statement": "bump"}}, "min_role": "manager"},
		{"name": "editors_op", "params": []string{"building"}, "steps": []map[string]any{{"statement": "add_building"}, {"statement": "bump"}}, "min_role": minRole},
	}
}

func TestScriptsXReviewBBinderMustHoldEachOperation(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	f1Databases(t, e)
	automationOn(e)
	adm, mgr := e.as(admin), e.as(member)
	projects := adm.mkdir(adm.root(), "Projects")
	ledger := adm.mkdir(projects, "Ledger")
	adm.ok("PATCH", "/api/v1/nodes/"+ledger, map[string]any{"restricted": true})
	shareWith(adm, ledger, adm, "editor") // the admin's own grant: editor, not manager
	shareWith(adm, projects, mgr, "manager")
	odb := adm.expect(201, "POST", "/api/v1/nodes/"+ledger+"/databases", map[string]any{"name": "ops.sqlite", "schema_sql": floorSchema, "statements": floorStatements})["node_id"].(string)
	adm.ok("PUT", "/api/v1/nodes/"+odb+"/database/statements", map[string]any{"statements": floorStatements, "operations": xrOps("editor")})

	// By hand, the admin runs the managers' operation only through the
	// override (the event says so).
	if code, out := txn(adm, odb, "hand-1", nil, map[string]any{"operation": "managers_only", "params": map[string]any{"building": "B1"}}); code != 200 {
		t.Fatalf("the admin by hand: %d %v", code, out)
	}
	// A non-admin can't bind at all (scriptAdmin): no binder below admin.
	vid := xrUpload(t, adm, "ledger", strings.Replace(xrDBHookSrc, "OPS", `managers_only", "editors_op`, 1))
	approveOver(t, adm, vid, nil)
	sid := adm.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)["script_id"].(string)
	mgr.expect(403, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": projects})

	// Without the override, the binding is refused for managers_only, by
	// name, on the database it matches now.
	code, body, _ := adm.do("POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": projects})
	if code == 201 {
		// The defect: bound without the override; the hook then runs it.
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		runAutomation(t, e, false)
		adm.mkdir(ledger, "managers_only")
		runAutomation(t, e, false)
		t.Fatalf("bound without the override, the hook ran a managers' operation the binder holds only through it: %s", xrLastResult(t, e, sid))
	}
	if code != 422 && code != 403 || !strings.Contains(string(body), "managers_only") || !strings.Contains(string(body), "override") {
		t.Fatalf("binding without the override: %d %s", code, body)
	}
	bid := adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": projects, "use_override": true})["id"].(string)
	runAutomation(t, e, false)
	adm.mkdir(ledger, "managers_only")
	runAutomation(t, e, false)
	if got := xrLastResult(t, e, sid); !strings.Contains(got, `"ok": true`) {
		t.Fatalf("with the override asked for, the hook runs it: %s", got)
	}

	// A second script names only editors_op, bound without the override
	// (the admin's editor grant suffices); the operation is later made the
	// managers': the hook no longer runs it until an eligible admin
	// confirms the binding again.
	vid2 := xrUpload(t, adm, "ledger-editors", strings.Replace(xrDBHookSrc, "OPS", `editors_op`, 1))
	approveOver(t, adm, vid2, nil)
	sid2 := adm.ok("GET", "/api/v1/admin/script-versions/"+vid2, nil)["script_id"].(string)
	bid2 := adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid2+"/bindings", map[string]any{"folder_id": projects})["id"].(string)
	runAutomation(t, e, false)
	adm.mkdir(ledger, "editors_op")
	runAutomation(t, e, false)
	if got := xrLastResult(t, e, sid2); !strings.Contains(got, `"ok": true`) {
		t.Fatalf("editors_op as bound: %s", got)
	}
	adm.ok("PUT", "/api/v1/nodes/"+odb+"/database/statements", map[string]any{"statements": floorStatements, "operations": xrOps("manager")})
	adm.mkdir(ledger, "editors_op 2")
	runAutomation(t, e, false)
	// Either the binding is paused for an admin to confirm it again (the
	// binder check at run start, as the admin who confirmed it), or, had
	// the operation changed during the run, the call is refused.
	var state, reason string
	if err := e.pool.QueryRow(e.ctx, `SELECT state, coalesce(state_reason, '') FROM script_bindings WHERE id = $1`, bid2).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	got := xrLastResult(t, e, sid2)
	paused := state == "paused" && strings.Contains(reason, "db.run")
	if !paused && !strings.Contains(got, `"code": "forbidden"`) || countRows(t, e, `SELECT count(*) FROM script_runs WHERE script_id = $1 AND state = 'succeeded'`, sid2) != 1 {
		t.Fatalf("an operation made the managers' after binding ran without anyone confirming: %s (runs: %s)", got, xrRuns(t, e, sid2))
	}
	// An admin confirms it (the override asked for): it runs again.
	adm.ok("POST", "/api/v1/admin/script-bindings/"+bid2+"/resume", map[string]any{"use_override": true})
	adm.mkdir(ledger, "editors_op 3")
	runAutomation(t, e, false)
	if got := xrLastResult(t, e, sid2); !strings.Contains(got, `"ok": true`) {
		t.Fatalf("after the binding was confirmed again: %s", got)
	}
	_ = bid
}

func xrLastResult(t *testing.T, e *env, scriptID string) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(result::text, error::text, state) FROM script_runs WHERE script_id = $1 ORDER BY queued_at DESC LIMIT 1`, scriptID).Scan(&s); err != nil {
		return "no run: " + err.Error()
	}
	return s
}

func xrRuns(t *testing.T, e *env, scriptID string) string {
	t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT state || ' ' || coalesce(result::text, error::text, '') FROM script_runs WHERE script_id = $1 ORDER BY queued_at`, scriptID)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	var d []string
	drows, _ := e.pool.Query(e.ctx, `SELECT d.state || ' ' || coalesce(d.reason, '') FROM script_deliveries d JOIN script_bindings b ON b.id = d.binding_id WHERE b.script_id = $1 ORDER BY d.created_at`, scriptID)
	for drows.Next() {
		var s string
		_ = drows.Scan(&s)
		d = append(d, s)
	}
	drows.Close()
	var bstate string
	_ = e.pool.QueryRow(e.ctx, `SELECT string_agg(b.state || ' ' || coalesce(b.state_reason, '') || ' v=' || coalesce(b.version_id::text, 'null') || ' approved=' || coalesce(sc.approved_version_id::text, 'null'), ', ') FROM script_bindings b JOIN scripts sc ON sc.id = b.script_id WHERE b.script_id = $1`, scriptID).Scan(&bstate)
	return strings.Join(out, " | ") + " ; deliveries: " + strings.Join(d, " | ") + " ; bindings: " + bstate
}
