package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Review 2, Medium 3. Scope stability now compares what actually matches,
// before and after, for the moved or renamed item and everything in it: a
// glob starting with "**" "could" match under any path, so the old check
// let a rename bring items under it.
const r2ShuffleSrc = f1Header + `
return drive.script {
  api = 1, title = "Shuffle2",
  rights = { { "drive.read", "binding" }, { "drive.rename", "binding" }, { "drive.trash", "%s" } },
  actions = {
    go = { label = "Go", who = who, form = form, run = function(ctx)
      local before = try(drive.nodes.trash, ctx.input.y)
      local ren = try(drive.nodes.rename, ctx.input.x, "Inbox")
      local after = try(drive.nodes.trash, ctx.input.y)
      return { before = before, ren = ren, after = after }
    end },
    step = { label = "Step", who = who, form = form, run = function(ctx)
      return try(drive.nodes.rename, ctx.input.x, ctx.input.y)
    end },
  },
}`

func TestScriptsScopeStabilityByActualMatch(t *testing.T) {
	for _, c := range []struct{ name, glob string }{
		{"leading double star", "binding:**/Inbox/*"},
		{"double star at both ends", "binding:**/Inbox/**"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newF1Tower(t, "")
			a := w.admin
			proj := a.mkdir(w.box, "Avengers Tower")
			docs := a.mkdir(proj, "Docs")
			target := docs
			if strings.HasSuffix(c.glob, "**") { // a deep subtree
				for _, n := range []string{"Floors", "Level 9", "Lab"} {
					target = a.mkdir(target, n)
				}
			}
			plan := a.upload(target, "plan.txt", "text/plain", []byte("plan"))["id"].(string)
			_, bs := bindScript(t, a, "shuffle2", strings.Replace(r2ShuffleSrc, "%s", c.glob, 1), w.box)
			res := f1Run(t, a, w.editor, w.box, bs[0], "go", docs, plan, false)["result"].(map[string]any)
			if res["before"].(map[string]any)["ok"] == true {
				t.Fatalf("plan.txt was already under the trash right: %v", res)
			}
			if res["ren"].(map[string]any)["ok"] == true || res["after"].(map[string]any)["ok"] == true {
				t.Fatalf("renaming Docs to Inbox brought plan.txt under %s: %v", c.glob, res)
			}
			// The two-step swap: a harmless name first, then Inbox.
			if r := f1Run(t, a, w.editor, w.box, bs[0], "step", docs, "Inbox2", false)["result"].(map[string]any); r["ok"] != true {
				t.Fatalf("a rename that brings nothing under a right: %v", r)
			}
			if r := f1Run(t, a, w.editor, w.box, bs[0], "step", docs, "Inbox", false)["result"].(map[string]any); r["ok"] == true {
				t.Fatalf("the second step of the swap brought plan.txt under %s: %v", c.glob, r)
			}
			a.ok("GET", "/api/v1/nodes/"+plan, nil)
		})
	}
}

// A subtree larger than the cap is refused, never skipped.
func TestScriptsScopeStabilityRefusesPastTheCap(t *testing.T) {
	w := newF1Tower(t, "")
	a := w.admin
	docs := a.mkdir(a.mkdir(w.box, "Avengers Tower"), "Docs")
	for _, n := range []string{"a", "b", "c", "d"} {
		a.upload(docs, n+".txt", "text/plain", []byte(n))
	}
	_, bs := bindScript(t, a, "shuffle2", strings.Replace(r2ShuffleSrc, "%s", "binding:**/Elsewhere/*", 1), w.box)
	old := core.MaxScopeCheck
	core.MaxScopeCheck = 3
	defer func() { core.MaxScopeCheck = old }()
	r := f1Run(t, a, w.editor, w.box, bs[0], "step", docs, "Notes", false)["result"].(map[string]any)
	if r["ok"] == true || !strings.Contains(string(mustJSON(r)), "too many items") {
		t.Fatalf("a rename past the cap: %v", r)
	}
	core.MaxScopeCheck = old
	if r := f1Run(t, a, w.editor, w.box, bs[0], "step", docs, "Notes", false)["result"].(map[string]any); r["ok"] != true {
		t.Fatalf("the same rename under the cap: %v", r)
	}
}
