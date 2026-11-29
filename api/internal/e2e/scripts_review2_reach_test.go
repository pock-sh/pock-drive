package e2e

import (
	"slices"
	"testing"
)

const r2TrashSrc = f1Header + `
return drive.script {
  api = 1, title = "WB",
  rights = { { "drive.read", "binding" }, { "drive.trash", "binding" }, { "drive.write_beyond_caller", "binding" } },
  actions = { trash = { label = "Trash", where = "subtree", who = who, form = form, run = function(ctx) return try(drive.nodes.trash, ctx.input.x) end } },
}`

const r2ReachSrc = f1Header + `
return drive.script {
  api = 1, title = "WB",
  rights = { { "drive.read", "binding" }, { "drive.trash", "binding" }, { "drive.write_beyond_caller", "binding" } },
  actions = {
    look = { label = "Look", where = "subtree", who = who, form = form, run = function(ctx) return try(drive.nodes.get, ctx.input.x) end },
    trash = { label = "Trash", where = "subtree", who = who, form = form, run = function(ctx) return try(drive.nodes.trash, ctx.input.x) end },
  },
}`

// Review 2, High 2 (the reviewer's proof). A click run of the Outer
// binding trashed a file below restricted Inner through the Inner
// binding's grant, even with that binding paused. A paused binding now
// holds no grant, and a run reaches only through its own binding.
func TestScriptsPausedBindingLendsNoGrant(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a, viewer := e.as(admin), e.as(member)
	outer := a.mkdir(a.root(), "Outer")
	inner := a.mkdir(outer, "Inner")
	a.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"restricted": true})
	f := a.upload(inner, "board.txt", "text/plain", []byte("b"))["id"].(string)
	shareWith(a, outer, viewer, "viewer")
	shareWith(a, inner, viewer, "viewer")
	sid, bi := bindScript(t, a, "wb", r2TrashSrc, inner)
	bo := bindPlain(t, a, sid, outer) // crosses nothing: the admin holds no grant in Inner
	bs := []string{bo, bi[0]}
	// Inner's binding paused: not through its grant (nor its own actions).
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[1]+"/pause", nil)
	if res := f1Run(t, a, viewer, outer, bs[0], "trash", f, "", false)["result"].(map[string]any); res["ok"] == true {
		t.Fatalf("through the paused Inner binding's grant: %v", res)
	}
	a.ok("GET", "/api/v1/nodes/"+f, nil)
	// Inner's own binding, on again, may.
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[1]+"/resume", map[string]any{"use_override": true})
	if res := f1Run(t, a, viewer, inner, bs[1], "trash", f, "", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("Inner's own binding: %v", res)
	}
}

// Review 2, High 2 part 1. The same script bound at Outer and at a
// restricted Inner inside it; a person who can see Inner clicks the Outer
// binding's actions. They read and write inside Inner only if Outer's own
// binding crosses Inner: it was bound or resumed by an admin who could
// grant its rights there (here only through the override, asked for),
// never through Inner's binding's grant, and never into a restricted
// folder made after.
func TestScriptsClickReachesOnlyThroughItsOwnBinding(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a, viewer := e.as(admin), e.as(member)
	outer := a.mkdir(a.root(), "Outer")
	inner := a.mkdir(outer, "Inner")
	a.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"restricted": true})
	f := a.upload(inner, "board.txt", "text/plain", []byte("b"))["id"].(string)
	shareWith(a, outer, viewer, "viewer")
	shareWith(a, inner, viewer, "viewer")
	sid, bi := bindScript(t, a, "wb", r2ReachSrc, inner)
	bo := bindPlain(t, a, sid, outer)
	crosses := func(b string) []any {
		for _, x := range list(a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["bindings"]) {
			if x["id"] == b {
				return x["crosses"].([]any)
			}
		}
		t.Fatalf("binding %s not listed", b)
		return nil
	}
	if c := crosses(bo); len(c) != 0 {
		t.Fatalf("Outer bound without the override crosses %v", c)
	}
	// Inner's binding is on (the identity holds a grant on Inner): Outer's
	// run neither reads nor writes there.
	for _, act := range []string{"look", "trash"} {
		if res := f1Run(t, a, viewer, outer, bo, act, f, "", false)["result"].(map[string]any); res["ok"] == true {
			t.Fatalf("Outer's %s reached into Inner through Inner's binding: %v", act, res)
		}
	}
	a.ok("GET", "/api/v1/nodes/"+f, nil)
	if res := f1Run(t, a, viewer, inner, bi[0], "look", f, "", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("Inner's own binding reads there: %v", res)
	}
	// Outer resumed by an admin who uses the override there: it crosses
	// Inner, legitimately, and its runs reach the file.
	a.ok("POST", "/api/v1/admin/script-bindings/"+bo+"/pause", nil)
	a.ok("POST", "/api/v1/admin/script-bindings/"+bo+"/resume", map[string]any{"use_override": true})
	if c := crosses(bo); len(c) != 1 || c[0] != inner {
		t.Fatalf("Outer resumed with the override crosses %v, not Inner", c)
	}
	if res := f1Run(t, a, viewer, outer, bo, "look", f, "", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("Outer crossing Inner reads the file: %v", res)
	}
	// A restricted folder made after: not crossed until Outer is resumed.
	later := a.mkdir(outer, "Later")
	a.ok("PATCH", "/api/v1/nodes/"+later, map[string]any{"restricted": true})
	g := a.upload(later, "late.txt", "text/plain", []byte("l"))["id"].(string)
	shareWith(a, later, viewer, "viewer")
	// The identity holds a grant there, through Later's own binding.
	a.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": later, "use_override": true})
	if res := f1Run(t, a, viewer, outer, bo, "look", g, "", false)["result"].(map[string]any); res["ok"] == true {
		t.Fatalf("Outer reached a restricted folder made after it was bound: %v", res)
	}
	// Inner's binding paused: Outer still crosses Inner by its own.
	a.ok("POST", "/api/v1/admin/script-bindings/"+bi[0]+"/pause", nil)
	if res := f1Run(t, a, viewer, outer, bo, "trash", f, "", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("Outer's own crossing: %v", res)
	}
}

// The identity's grants are exactly the union of its bindings that are on
// and the restricted folders they cross, through every state change: bind,
// pause, resume, needs_rebind, unbind.
func TestScriptsIdentityGrantsFollowBindingsOn(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.Parts.Hooks = true // a version with a hook may be approved (the release switches)
	a := e.as(admin)
	outer := a.mkdir(a.root(), "Outer")
	inner := a.mkdir(outer, "Inner")
	a.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"restricted": true})
	sid, bs := bindScript(t, a, "wb", r2TrashSrc, outer, inner)
	check := func(step string) {
		t.Helper()
		var want, got []string
		rows, err := e.pool.Query(e.ctx, `SELECT anchor_id::text FROM script_bindings WHERE script_id = $1 AND state = 'on'
			UNION SELECT r.node_id::text FROM script_binding_reach r JOIN script_bindings sb ON sb.id = r.binding_id WHERE sb.script_id = $1 AND sb.state = 'on' ORDER BY 1`, sid)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			want = append(want, s)
		}
		rows.Close()
		rows, err = e.pool.Query(e.ctx, `SELECT g.node_id::text FROM grants g JOIN scripts sc ON sc.principal_id = g.principal_id WHERE sc.id = $1 ORDER BY 1`, sid)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			got = append(got, s)
		}
		rows.Close()
		if !slices.Equal(want, got) {
			t.Fatalf("%s: grants on %v, bindings on at %v", step, got, want)
		}
	}
	check("bound twice")
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[1]+"/pause", nil)
	check("inner paused")
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[0]+"/pause", nil)
	check("both paused")
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[0]+"/resume", map[string]any{"use_override": true})
	check("outer resumed")
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[1]+"/resume", map[string]any{"use_override": true})
	check("inner resumed")
	// A version that adds a hook sends every binding to needs_rebind.
	v2, _ := uploadVersion(t, a, "wb", r2TrashSrc[:len(r2TrashSrc)-1]+`  on = { ["folder.created"] = { run = function(ctx) end } },
}`)
	approve(t, a, v2)
	check("needs_rebind")
	a.ok("POST", "/api/v1/admin/script-bindings/"+bs[0]+"/resume", map[string]any{"use_override": true})
	check("outer bound again")
	a.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+bs[0], nil)
	check("outer unbound")
}
