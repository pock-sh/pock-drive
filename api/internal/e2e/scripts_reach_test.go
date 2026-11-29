package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// drive.db.run against a real database (review, not reached): only the
// statements the declaration lists, only databases inside the binding, and
// the write rule (second review L-c): a database the person who clicked
// can't see is "not found", checked before anything runs; one they can see
// but not edit is refused; drive.write_beyond_caller lifts both and
// withholds the run's result from them.
func TestScriptsDatabaseRun(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	e.scriptsOn(t)
	admin, viewer, named := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	admin.ok("PATCH", "/api/v1/nodes/"+box, map[string]any{"restricted": true}) // staff see it only by grant
	pub := admin.mkdir(box, "Pub")
	out := admin.mkdir(admin.root(), "Out")
	todos := createDB(admin, box, "todos.sqlite")["node_id"].(string)
	outside := createDB(admin, out, "outside.sqlite")["node_id"].(string)
	shareWith(admin, box, viewer, "viewer")
	shareWith(admin, pub, named, "viewer") // sees Pub only, not the database beside it
	src := `
return drive.script {
  api = 1, title = "Todo",
  rights = { { "db.run", "binding:**/*.sqlite", { "statement:add" } } RIGHTS },
  actions = { add = { label = "Add", where = "subtree",
    who = { run = { min_role = "viewer", principals = { "` + named.user["id"].(string) + `" } } }, run = function(ctx)
    local res = {}
    local ok, r = pcall(drive.db.run, "` + todos + `", "statement:add", { title = "from " .. ctx.caller.name })
    if not ok then res.add = r.code elseif r.hidden then res.add = "hidden:" .. tostring(r.version_id) else res.add = r.version_id and "version" or "none" end
    local ok2, r2 = pcall(drive.db.run, "` + todos + `", "statement:finish", { id = 1 })
    res.unlisted = ok2 and "ran" or r2.code
    local ok3, r3 = pcall(drive.db.run, "` + outside + `", "statement:add", { title = "x" })
    res.outside = ok3 and "ran" or r3.code
    return res
  end } },
}`
	_, bs := bindScript(t, admin, "todo", strings.Replace(src, "RIGHTS", "", 1), box)
	run := func(c *client, binding, node string) map[string]any {
		r := c.ok("POST", "/api/v1/nodes/"+node+"/actions/"+binding+"/add/runs", map[string]any{})
		if r["state"] != "succeeded" {
			t.Fatalf("run: %v %v", r["state"], r["error"])
		}
		return r
	}
	if got := string(mustJSON(run(admin, bs[0], box)["result"])); got != `{"add":"version","outside":"not_found","unlisted":"forbidden"}` {
		t.Fatalf("an editor of the database: %s", got)
	}
	if got := string(mustJSON(run(viewer, bs[0], box)["result"])); got != `{"add":"forbidden","outside":"not_found","unlisted":"forbidden"}` {
		t.Fatalf("a viewer of the database: %s", got)
	}
	named.expect(404, "GET", "/api/v1/nodes/"+todos, nil)
	// Hidden: the same code as a database outside the binding. An unlisted
	// statement is refused before any item is looked at (scripting v2: the
	// db.run right's only-list is checked first, from the script's grants
	// alone), so its answer is the same whatever the database is: no oracle.
	if got := string(mustJSON(run(named, bs[0], pub)["result"])); got != `{"add":"not_found","outside":"not_found","unlisted":"forbidden"}` {
		t.Fatalf("someone who can't read the database: %s", got)
	}
	if n := scalar(admin, todos, "SELECT count(*) FROM todo"); n != float64(1) {
		t.Fatalf("%v rows in todo after the refused runs", n)
	}
	// With drive.write_beyond_caller, a viewer of the database (who can't
	// edit it) adds a row; the person who can't see it still can't (review
	// of #140, item 2: write-beyond still only writes where the person
	// sees), and is answered as for a database outside the binding.
	_, bs2 := bindScript(t, admin, "todobeyond", strings.Replace(src, "RIGHTS", `, { "drive.write_beyond_caller", "binding" }`, 1), box)
	// (What such a run got back is withheld from its person; an admin
	// reads it.)
	asAdmin := func(r map[string]any) string {
		return string(mustJSON(admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["result"]))
	}
	if got := asAdmin(run(viewer, bs2[0], box)); got != `{"add":"version","outside":"not_found","unlisted":"forbidden"}` {
		t.Fatalf("beyond, for a viewer of the database: %s", got)
	}
	if got := asAdmin(run(named, bs2[0], pub)); got != `{"add":"not_found","outside":"not_found","unlisted":"forbidden"}` {
		t.Fatalf("beyond, for the person who can't see it: %s", got)
	}
	// Two adds landed (the editor's, the viewer's beyond), nothing else did.
	if n := scalar(admin, todos, "SELECT count(*) FROM todo"); n != float64(2) {
		t.Fatalf("%v rows in todo", n)
	}
	if n := scalar(admin, todos, "SELECT count(*) FROM todo WHERE done = 1"); n != float64(0) {
		t.Fatalf("an unlisted statement ran: %v", n)
	}
	if n := scalar(admin, outside, "SELECT count(*) FROM todo"); n != float64(0) {
		t.Fatalf("the database outside the binding changed: %v", n)
	}
}

// A bound folder trashed and then purged (review, not reached): in the
// trash, nothing runs and the binding and its grant wait for a restore;
// purged, the binding and the identity's grant are gone and the run
// history stays.
func TestScriptsBoundFolderTrashedAndPurged(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as("harrison@pock.example"), e.as("carl@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, viewer, "viewer")
	scriptID, bs := bindScript(t, admin, "spinner", spinner, box)
	pid := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil)["principal"].(map[string]any)["id"].(string)
	path := "/api/v1/nodes/" + box + "/actions/" + bs[0] + "/quick/runs"
	viewer.ok("POST", path, map[string]any{})
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	grants := func() int { return count(`SELECT count(*) FROM grants WHERE principal_id = $1`, pid) }
	bindings := func() int { return count(`SELECT count(*) FROM script_bindings WHERE script_id = $1`, scriptID) }
	if grants() != 1 || bindings() != 1 {
		t.Fatalf("before: %d grants, %d bindings", grants(), bindings())
	}

	admin.expect(204, "DELETE", "/api/v1/nodes/"+box, nil)
	viewer.expect(404, "POST", path, map[string]any{})
	admin.expect(404, "POST", path, map[string]any{})
	if grants() != 1 || bindings() != 1 {
		t.Fatalf("in the trash: %d grants, %d bindings", grants(), bindings())
	}
	admin.ok("POST", "/api/v1/nodes/"+box+"/restore", map[string]any{})
	viewer.ok("POST", path, map[string]any{}) // restored, it runs again

	admin.expect(204, "DELETE", "/api/v1/nodes/"+box, nil)
	admin.expect(204, "DELETE", "/api/v1/trash/"+box, nil)
	if grants() != 0 || bindings() != 0 {
		t.Fatalf("purged: %d grants, %d bindings", grants(), bindings())
	}
	runs := list(admin.ok("GET", "/api/v1/admin/scripts/"+scriptID+"/runs", nil)["items"])
	if len(runs) != 2 || runs[0]["binding_id"] != nil {
		t.Fatalf("run history after the purge: %d runs, binding %v", len(runs), runs[0]["binding_id"])
	}
	// The script itself stays, unbound, and can be bound again elsewhere.
	again := admin.mkdir(admin.root(), "Again")
	admin.expect(201, "POST", "/api/v1/admin/scripts/"+scriptID+"/bindings", map[string]any{"folder_id": again})
	if grants() != 1 {
		t.Fatalf("bound again: %d grants", grants())
	}
}
