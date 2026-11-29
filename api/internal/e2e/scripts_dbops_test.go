package e2e

import (
	"slices"
	"strings"
	"testing"
)

const dbOpsSrc = f1Header + `
return drive.script {
  api = 1, title = "Floors",
  rights = { { "drive.read", "binding" }, { "db.create", "binding" }, { "db.run", "binding:**/*.sqlite", { ONLY } } RIGHTS },
  actions = {
    bump = { label = "Bump", who = who, form = form, run = function(ctx)
      return try(drive.db.run, ctx.input.x, ctx.input.y, { building = "B1" })
    end },
    fresh = { label = "Fresh", who = who, form = form, run = function(ctx)
      local db = drive.db.create(ctx.binding.folder_id, ctx.input.x, {
        schema_sql = [[FLOOR_SCHEMA]],
        statements = { { name = "add_building", sql = "INSERT INTO building (id) VALUES (:building) ON CONFLICT DO NOTHING" },
                       { name = "bump", sql = "UPDATE building SET revision = revision + 1 WHERE id = :building RETURNING revision", internal = true } },
        operations = { { name = "managers_only", params = { "building" }, steps = { { statement = "add_building" }, { statement = "bump" } }, min_role = "manager" } },
      })
      local op, params = ctx.input.y, { building = "B1" }
      if op == "" then op = "managers_only" end
      if op == "badparam" then op, params = "managers_only", { floor = "F1" } end
      return try(drive.db.run, db.id, op, params)
    end },
  },
}`

func dbOpsScript(only, rights string) string {
	s := strings.Replace(dbOpsSrc, "ONLY", only, 1)
	s = strings.Replace(s, "RIGHTS", rights, 1)
	return strings.Replace(s, "FLOOR_SCHEMA", floorSchema, 1)
}

// Coordinator, bug 2: a script's identity runs the database operations its
// approved db.run right names, min_role manager and named principals
// included, on databases in that right's scope, without a higher folder
// role (it holds an editor's grant). Only those: an operation the right
// doesn't name is refused as before. A person running it without
// write-beyond must be able to run the operation by hand; db.create's
// database, made in the same run, takes its named operations at once.
func TestScriptsDBOperationsForTheIdentity(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	f1Databases(t, e)
	a, mgr, ed := e.as(admin), e.as(member), e.as(member2)
	box := a.mkdir(a.root(), "Avengers Tower")
	shareWith(a, box, mgr, "manager")
	shareWith(a, box, ed, "editor")
	odb := a.expect(201, "POST", "/api/v1/nodes/"+box+"/databases", map[string]any{"name": "ops.sqlite", "schema_sql": floorSchema, "statements": floorStatements})["node_id"].(string)
	a.ok("PUT", "/api/v1/nodes/"+odb+"/database/statements", map[string]any{"statements": floorStatements, "operations": []map[string]any{
		{"name": "managers_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "add_building"}, {"statement": "bump"}}, "min_role": "manager"},
		{"name": "also_managers", "params": []string{"building"}, "steps": []map[string]any{{"statement": "bump"}}, "min_role": "manager"},
	}})

	_, named := bindScript(t, a, "floors", dbOpsScript(`"managers_only"`, ""), box)
	res := mapOf(f1Run(t, a, mgr, box, named[0], "bump", odb, "managers_only", false)["result"])
	if res["ok"] != true {
		t.Fatalf("the identity, holding an editor's grant, can't run the manager-only operation its approved right names: %v", res)
	}
	// The editor could not run it by hand: nor through the script.
	f1Refused(t, "an editor running a managers' operation through a script", mapOf(f1Run(t, a, ed, box, named[0], "bump", odb, "managers_only", false)["result"]), "forbidden", "")
	// db.create then db.run on the new database, in one run.
	if res := mapOf(f1Run(t, a, mgr, box, named[0], "fresh", "fresh.sqlite", "", false)["result"]); res["ok"] != true {
		t.Fatalf("db.create then the named manager-only operation in the same run: %v", res)
	}

	// G2: previewed, the operation on the database the preview plans is
	// listed, and checked against the registry it is about to install.
	pv := f1Run(t, a, mgr, box, named[0], "fresh", "planned.sqlite", "", true)
	var said []string
	for _, it := range list(mapOf(pv["plan"])["items"]) {
		said = append(said, it["summary"].(string))
	}
	if res := mapOf(pv["result"]); res["ok"] != true || !slices.Contains(said, "Run the operation “managers_only” on “planned.sqlite”") {
		t.Fatalf("preview of db.create then db.run: %v %v", res, said)
	}
	f1Refused(t, "a preview passing a param the planned operation doesn't take",
		mapOf(f1Run(t, a, mgr, box, named[0], "fresh", "planned.sqlite", "badparam", true)["result"]), "invalid", "")
	_, wide := bindScript(t, a, "floors-wide", dbOpsScript(`"managers_only", "not_registered"`, ""), box)
	f1Refused(t, "a preview naming an operation the planned registry doesn't have",
		mapOf(f1Run(t, a, mgr, box, wide[0], "fresh", "planned.sqlite", "not_registered", true)["result"]), "invalid", "")

	// A right naming only another operation: managers_only stays the
	// managers' (the only-list refuses it first; also_managers, named,
	// shows the identity gains nothing beyond what is named).
	_, other := bindScript(t, a, "floors-other", dbOpsScript(`"also_managers"`, ""), box)
	f1Refused(t, "an operation the right doesn't name", mapOf(f1Run(t, a, mgr, box, other[0], "bump", odb, "managers_only", false)["result"]), "forbidden", "")
	if res := mapOf(f1Run(t, a, mgr, box, other[0], "bump", odb, "also_managers", false)["result"]); res["ok"] != true {
		t.Fatalf("also_managers: %v", res)
	}

}
