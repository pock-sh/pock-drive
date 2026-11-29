package e2e

import (
	"strings"
	"testing"
)

// Review 2, Lows.

const r2BeyondMakeSrc = f1Header + `
return drive.script {
  api = 1, title = "WB",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.write_beyond_caller", "binding" } },
  actions = { make = { label = "Make", who = who, form = form, run = function(ctx) drive.folders.create(ctx.binding.folder_id, ctx.input.x) return {} end } },
}`

// A run with drive.write_beyond_caller is withheld from the person who
// clicked, but they still see whether it succeeded: here, a folder made
// where they can only view fails where a restricted folder they can't see
// holds the name (what the drive tells them by hand too: the name is
// taken). The approval sentence said only that its results are shown to
// admins; it now says the person sees whether it succeeded.
func TestScriptsWriteBeyondSentenceSaysWhatThePersonSees(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a, viewer := e.as(admin), e.as(member)
	outer := a.mkdir(a.root(), "Outer")
	inner := a.mkdir(outer, "Inner")
	a.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"restricted": true})
	shareWith(a, outer, viewer, "viewer")
	viewer.expect(404, "GET", "/api/v1/nodes/"+inner, nil)
	sid, bs := bindScript(t, a, "wb", r2BeyondMakeSrc, outer)
	state := func(x string) string {
		t.Helper()
		r := viewer.ok("POST", "/api/v1/nodes/"+outer+"/actions/"+bs[0]+"/make/runs", map[string]any{"input": map[string]any{"x": x, "y": ""}})
		if r["result_withheld"] != true {
			t.Fatalf("a write-beyond run's result reached the person: %v", r)
		}
		return r["state"].(string)
	}
	if h, f := state("Inner"), state("Fresh"); h != "failed" || f != "succeeded" {
		t.Fatalf("the person saw %s where a hidden folder holds the name and %s where none does", h, f)
	}
	vid := a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	found := false
	for _, r := range list(a.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)["granted"]) {
		if r["right"] == "drive.write_beyond_caller" {
			found = true
			if !strings.Contains(r["sentence"].(string), "still sees whether it succeeded") {
				t.Fatalf("the approval sentence doesn't say the person sees whether it succeeded: %q", r["sentence"])
			}
		}
	}
	if !found {
		t.Fatal("no drive.write_beyond_caller granted")
	}
}

const r2DBCreateSrc = f1Header + `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "db.create", "binding" } },
  actions = { make = { label = "Make", who = who, form = form, run = function(ctx)
    return try(drive.db.create, ctx.binding.folder_id, ctx.input.x, { schema_sql = ctx.input.y })
  end } },
}`

// drive.db.create is checked as the drive's own create would be (the gate
// rehearsed as the person, and as the identity in a preview), but its
// schema is run only by the real create: a preview of a schema SQLite
// refuses says it would make the database, and the real run is refused.
// Pinned so a change to either side is deliberate (docs/scripts.md, Lows).
func TestScriptsDBCreatePreviewDoesNotRunTheSchema(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	f1Databases(t, e)
	a, ed := e.as(admin), e.as(member)
	box := a.mkdir(a.root(), "Avengers Tower")
	shareWith(a, box, ed, "editor")
	_, bs := bindScript(t, a, "maker", r2DBCreateSrc, box)
	bad := "CREATE TABLE floors (id INTEGER PRIMARY KEY,"
	pv := f1Result(t, f1Run(t, a, ed, box, bs[0], "make", "plan.sqlite", bad, true))
	if pv["ok"] != true {
		t.Fatalf("the preview checked the schema after all (update the note in docs/scripts.md): %v", pv)
	}
	real := f1Result(t, f1Run(t, a, ed, box, bs[0], "make", "plan.sqlite", bad, false))
	if real["ok"] != false || real["code"] != "invalid" {
		t.Fatalf("the real create of a bad schema: %v", real)
	}
	// The gate agrees both ways: a taken name is refused by both.
	createDB(a, box, "taken.sqlite")
	for _, preview := range []bool{true, false} {
		if r := f1Result(t, f1Run(t, a, ed, box, bs[0], "make", "taken.sqlite", "", preview)); r["ok"] != false || r["code"] != "conflict" {
			t.Fatalf("a taken name (preview %v): %v", preview, r)
		}
	}
}
