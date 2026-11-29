package e2e

import (
	"strings"
	"testing"
	"time"
)

// The host-call and input guards no other test pins: reach under the
// binding, the children scope filter, the folder field's checks, and
// scriptHost.live. Each subtest fails if its guard is taken out (each
// proven by removing it in a scratch copy). The gate, tokens, the in-flight
// rule and the writes record have their own tests (docs/scripts.md,
// "Guard tests").
func TestScriptsHostCallGuards(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as("harrison@pock.example"), e.as("carl@pock.example")
	root := admin.mkdir(admin.root(), "Root")
	a := admin.mkdir(root, "A")
	keep := admin.mkdir(a, "Keep")
	admin.mkdir(a, "Other")
	b := admin.mkdir(root, "B")
	far := admin.mkdir(b, "Far")
	shareWith(admin, root, viewer, "viewer")
	runPath := func(node, binding, action string) string {
		return "/api/v1/nodes/" + node + "/actions/" + binding + "/" + action + "/runs"
	}
	result := func(run map[string]any) string {
		if run["state"] != "succeeded" {
			t.Fatalf("run %v: %v", run["state"], run["error"])
		}
		return string(mustJSON(run["result"]))
	}

	// scriptHost.reach's "under the bound folder": the identity can read
	// Far through its second binding (on B), but a run from the binding on
	// A must not reach it.
	t.Run("under the binding", func(t *testing.T) {
		_, bs := bindScript(t, admin, "two", `
return drive.script {
  api = 1, title = "Two",
  rights = { { "drive.read", "binding" } },
  actions = { peek = { label = "Peek", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local ok, n = pcall(drive.nodes.get, "`+far+`")
    return { ok = ok, name = ok and n.name or n.code }
  end } },
}`, a, b)
		if got := result(viewer.ok("POST", runPath(a, bs[0], "peek"), map[string]any{})); got != `{"name":"not_found","ok":false}` {
			t.Fatalf("from A: %s", got)
		}
		if got := result(viewer.ok("POST", runPath(b, bs[1], "peek"), map[string]any{})); got != `{"name":"Far","ok":true}` {
			t.Fatalf("from B: %s", got) // the identity can read it: only the binding stops it
		}
	})

	// The children filter: scopes binding:A and binding:A/Keep list A
	// with Keep only, not Other.
	t.Run("children scope", func(t *testing.T) {
		_, bs := bindScript(t, admin, "scoped", `
return drive.script {
  api = 1, title = "Scoped",
  rights = { { "drive.read", "binding:A" }, { "drive.read", "binding:A/Keep" } },
  actions = { list = { label = "List", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local names = {}
    for _, it in ipairs(drive.nodes.list("`+a+`").items) do names[#names + 1] = it.name end
    return { names = table.concat(names, ",") }
  end } },
}`, root)
		if got := result(viewer.ok("POST", runPath(root, bs[0], "list"), map[string]any{})); got != `{"names":"Keep"}` {
			t.Fatalf("children of A: %s", got)
		}
	})

	// The folder field's checks: inside the bound folder, and the caller's
	// own role on it (caller_role).
	t.Run("folder input", func(t *testing.T) {
		_, bs := bindScript(t, admin, "picker", `
return drive.script {
  api = 1, title = "Picker",
  rights = { { "drive.read", "binding" } },
  actions = {
    pick = { label = "Pick", where = "subtree", who = { run = { min_role = "viewer" } },
      form = { { name = "dest", type = "folder", label = "Where" } },
      run = function(ctx) return { dest = ctx.input.dest } end },
    edit = { label = "Edit", where = "subtree", who = { run = { min_role = "viewer" } },
      form = { { name = "dest", type = "folder", label = "Where", caller_role = "editor" } },
      run = function(ctx) return { dest = ctx.input.dest } end },
  },
}`, a)
		viewer.ok("POST", runPath(a, bs[0], "pick"), map[string]any{"input": map[string]any{"dest": keep}})
		viewer.expect(422, "POST", runPath(a, bs[0], "pick"), map[string]any{"input": map[string]any{"dest": far}})
		viewer.expect(422, "POST", runPath(a, bs[0], "edit"), map[string]any{"input": map[string]any{"dest": keep}})
		shareWith(admin, keep, viewer, "editor")
		viewer.ok("POST", runPath(a, bs[0], "edit"), map[string]any{"input": map[string]any{"dest": keep}})
	})

	// scriptHost.live, on every host call: the stop switch flipped in the
	// database (not through the API, which also cancels runs) stops a run
	// at its next call.
	t.Run("live", func(t *testing.T) {
		sid, bs := bindScript(t, admin, "poller", `
return drive.script {
  api = 1, title = "Poller",
  rights = { { "drive.read", "binding" } },
  actions = { poll = { label = "Poll", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx)
    for i = 1, 400 do
      drive.nodes.get(ctx.binding.folder_id)
      local x = 0 for j = 1, 200000 do x = x + j end
    end
    return { done = true }
  end } },
}`, a)
		done := make(chan map[string]any, 1)
		go func() { done <- viewer.ok("POST", runPath(a, bs[0], "poll"), map[string]any{}) }()
		e.waitRun(t, sid, func(s string) bool { return s == "running" }, 10*time.Second)
		time.Sleep(300 * time.Millisecond)
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO settings (key, value, updated_at) VALUES ('scripts_stopped', '{"stopped":true}', now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM settings WHERE key = 'scripts_stopped'`) }()
		select {
		case run := <-done:
			if run["state"] != "failed" || !strings.Contains(string(mustJSON(run["error"])), `"stopped"`) {
				t.Fatalf("after the switch: %v %v", run["state"], run["error"])
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the run went on after the stop switch")
		}
	})
}
