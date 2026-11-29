package e2e

import "testing"

// Review A, mutant M5: the tag rules hold for the script's identity, not
// only for the person. Tags under "compliance" are for admins; an admin
// running the script may write them, its identity may not, so the call is
// refused, in a preview (where nothing else would refuse it) as in the
// run.
func TestScriptsTagRulesHoldForTheIdentity(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a := e.as(admin)
	box := a.mkdir(a.root(), "Avengers Tower")
	file := a.upload(box, "plan.txt", "text/plain", []byte("plan"))["id"].(string)
	a.expect(200, "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "compliance", "write": "admins"})
	_, bs := bindScript(t, a, "tagger", f1Header+`
return drive.script {
  api = 1, title = "Tagger",
  rights = { { "drive.read", "binding" }, { "tags.write", "binding" } },
  actions = { tag = { label = "Tag", who = who, form = form, run = function(ctx) return try(drive.tags.add, { ctx.input.x }, { ctx.input.y }) end } },
}`, box)
	for _, preview := range []bool{true, false} {
		res := f1Run(t, a, a, box, bs[0], "tag", file, "compliance.reviewed", preview)["result"].(map[string]any)
		f1Refused(t, "a tag only admins may write, by a script run by an admin", res, "forbidden", "this script may not write those tags")
	}
	if res := f1Run(t, a, a, box, bs[0], "tag", file, "doc.kind.plan", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("a tag anyone may write: %v", res)
	}
}
