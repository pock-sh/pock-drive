package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Review 2, Medium 5: a db.run right named no databases ("binding"
// reached every database under the folder, and every one placed there
// later). It now names them by a path pattern, refused at declaration
// without one; the pattern is held strictly at call time (an approval
// stored without one reaches none); a script's rename or move never
// brings a database under it; and the approval and binding screens list
// the databases it matches now, with "and any database later placed at
// that path".

const r2DBSrc = `
return drive.script {
  api = 1, title = "Ledger",
  rights = { { "drive.read", "binding" }, { "drive.rename", "binding" }, { "drive.move", "binding" },
    { "db.run", "binding:Data/*.sqlite", { "statement:add" } } },
  actions = {
    add = { label = "Add", who = { run = { min_role = "viewer" } },
      form = { { name = "x", type = "text", label = "x", max_length = 300 }, { name = "y", type = "text", label = "y", max_length = 300 } },
      run = function(ctx, input)
        local ok, r = pcall(drive.db.run, input.x, "statement:add", { title = "t" })
        return { add = ok and "ran" or r.code }
      end },
    rename = { label = "Rename", who = { run = { min_role = "viewer" } },
      form = { { name = "x", type = "text", label = "x", max_length = 300 }, { name = "y", type = "text", label = "y", max_length = 300 } },
      run = function(ctx, input)
        local ok, r = pcall(drive.nodes.rename, input.x, input.y)
        return { rename = ok and "ran" or r.code }
      end },
    move = { label = "Move", who = { run = { min_role = "viewer" } },
      form = { { name = "x", type = "text", label = "x", max_length = 300 }, { name = "y", type = "text", label = "y", max_length = 300 } },
      run = function(ctx, input)
        local ok, r = pcall(drive.nodes.move, input.x, input.y)
        return { move = ok and "ran" or r.code }
      end },
  },
}`

func TestScriptsDBRunNamesItsDatabasesByPath(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	e.scriptsOn(t)
	a := e.as(admin)
	box := a.mkdir(a.root(), "Avengers Tower")
	data := a.mkdir(box, "Data")
	other := a.mkdir(box, "Other")
	ledger := createDB(a, data, "ledger.sqlite")["node_id"].(string)
	stray := createDB(a, other, "stray.sqlite")["node_id"].(string)
	draft := createDB(a, data, "draft.db")["node_id"].(string)
	sid, bs := bindScript(t, a, "ledger", r2DBSrc, box)
	run := func(action, x, y string) string {
		t.Helper()
		r := a.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/"+action+"/runs", map[string]any{"input": map[string]any{"x": x, "y": y}})
		res, _ := r["result"].(map[string]any)
		if r["state"] != "succeeded" {
			t.Fatalf("%s: %v %v", action, r["state"], r["error"])
		}
		for _, v := range res {
			return v.(string)
		}
		return ""
	}

	// The pattern, strictly: Data/*.sqlite, not Other/stray.sqlite, not
	// Data/draft.db.
	for _, c := range []struct{ db, want string }{{ledger, "ran"}, {stray, "not_found"}, {draft, "not_found"}} {
		if got := run("add", c.db, ""); got != c.want {
			t.Errorf("db.run on %s: %s, want %s", c.db, got, c.want)
		}
	}

	// Scope stability: the script may not rename or move a database under
	// its db.run pattern.
	if got := run("rename", draft, "draft.sqlite"); got != "forbidden" {
		t.Errorf("renaming Data/draft.db to draft.sqlite: %s, want forbidden", got)
	}
	if got := run("move", stray, data); got != "forbidden" {
		t.Errorf("moving Other/stray.sqlite into Data: %s, want forbidden", got)
	}
	if got := run("add", draft, ""); got != "not_found" {
		t.Errorf("after the refused rename: %s", got)
	}

	// The screens: the databases it matches now, and the sentence.
	vid := a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	rev := a.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)
	for _, key := range []string{"rights", "granted"} {
		found := false
		for _, r := range list(rev[key]) {
			if r["right"] != "db.run" {
				continue
			}
			found = true
			if !strings.Contains(r["sentence"].(string), "and any database later placed at that path") {
				t.Errorf("%s: db.run's sentence: %q", key, r["sentence"])
			}
			dbs := list(r["databases"])
			if len(dbs) != 1 || dbs[0]["id"] != ledger || dbs[0]["path"] != "Data/ledger.sqlite" || dbs[0]["binding_id"] != bs[0] {
				t.Errorf("%s: db.run's databases: %v", key, r["databases"])
			}
		}
		if !found {
			t.Errorf("%s: no db.run", key)
		}
	}
	check := func(where string, rows []map[string]any) {
		t.Helper()
		if len(rows) != 1 {
			t.Fatalf("%s: %d bindings", where, len(rows))
		}
		dbs := list(rows[0]["databases"])
		if len(dbs) != 1 || dbs[0]["id"] != ledger || dbs[0]["path"] != "Data/ledger.sqlite" ||
			!strings.Contains(rows[0]["databases_note"].(string), "and any database later placed at that path") {
			t.Errorf("%s: databases %v, note %v", where, rows[0]["databases"], rows[0]["databases_note"])
		}
	}
	check("the script's bindings", list(a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["bindings"]))
	check("the bindings tab", list(a.ok("GET", "/api/v1/admin/script-bindings?script="+sid, nil)["bindings"]))

	// An approval stored without a pattern (before this rule) reaches no
	// database: the path is held at call time, not only at declaration.
	e.exec(`UPDATE script_grants SET scope = 'binding' WHERE right_name = 'db.run'`)
	if got := run("add", ledger, ""); got != "not_found" {
		t.Errorf("db.run under a stored grant with no path pattern: %s, want not_found", got)
	}
}
