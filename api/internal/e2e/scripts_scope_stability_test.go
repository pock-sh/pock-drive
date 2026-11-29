package e2e

import (
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

const scopeStableSrc = f1Header + `
local function act(ctx, what, x, y)
  if what == "rename" then return try(drive.nodes.rename, x, y) end
  return try(drive.nodes.move, x, y)
end
return drive.script {
  api = 1, title = "Shuffle",
  rights = { { "drive.read", "binding" }, { "drive.rename", "binding" }, { "drive.move", "binding" }, { "store", "binding" },
    { "drive.trash", "binding:*/Inbox/*" } },
  actions = {
    rename = { label = "Rename", who = who, form = form, run = function(ctx) return act(ctx, "rename", ctx.input.x, ctx.input.y) end },
    move = { label = "Move", who = who, form = form, run = function(ctx) return act(ctx, "move", ctx.input.x, ctx.input.y) end },
  },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Go" then return {} end
    local docs = drive.nodes.find(ctx.binding.folder_id, "Avengers Tower/Docs")
    local inbox = drive.nodes.find(ctx.binding.folder_id, "Avengers Tower/Inbox")
    drive.store.set("hook", { rename = act(ctx, "rename", docs.id, "Inbox2"), move = act(ctx, "move", docs.id, inbox.id) })
    return {}
  end } },
}`

// Review A, Medium (scope stability): paths in rights are matched at each
// call, so a rename or a move that brings an item (and what is in it)
// under a right it wasn't under would widen what the script may do to it.
// Refused, in a click and in a run with no person; the same rename or
// move that brings nothing new under a right still works.
func TestScriptsRenameAndMoveKeepScopes(t *testing.T) {
	if !scriptdecl.CouldMatchUnder("*/Inbox/*", []string{"P", "Inbox"}) || scriptdecl.CouldMatchUnder("*/Inbox/*", []string{"P", "Docs"}) ||
		!scriptdecl.CouldMatchUnder("**/x", []string{"a", "b"}) || scriptdecl.CouldMatchUnder("*/Inbox/*", []string{"P", "Inbox", "a", "b"}) ||
		!scriptdecl.CouldMatchUnder("*", nil) {
		t.Fatal("CouldMatchUnder")
	}
	w := newF1Tower(t, "")
	a := w.admin
	automationOn(w.e)
	proj := a.mkdir(w.box, "Avengers Tower")
	docs := a.mkdir(proj, "Docs")
	a.upload(docs, "plan.txt", "text/plain", []byte("plan"))
	inbox := a.mkdir(proj, "Inbox")
	_, bs := bindScript(t, a, "shuffle", scopeStableSrc, w.box)
	runAutomation(t, w.e, false)

	// A click: renaming Docs to Inbox2 is fine (no right's paths change for
	// it); to "Inbox" it would put plan.txt under drive.trash's
	// */Inbox/*; moving Docs into Inbox puts Docs itself there.
	f1Refused(t, "a rename into a right's paths", f1Run(t, a, w.editor, w.box, bs[0], "rename", docs, "Inbox", false)["result"].(map[string]any), "forbidden", "")
	f1Refused(t, "a move into a right's paths", f1Run(t, a, w.editor, w.box, bs[0], "move", docs, inbox, false)["result"].(map[string]any), "forbidden", "")
	if res := f1Run(t, a, w.editor, w.box, bs[0], "rename", docs, "Papers", false)["result"].(map[string]any); res["ok"] != true {
		t.Fatalf("a rename that brings nothing under a right: %v", res)
	}
	a.ok("PATCH", "/api/v1/nodes/"+docs, map[string]any{"name": "Docs"})

	// No person: a hook. Renaming to Inbox2 is fine; the move is refused.
	a.mkdir(w.box, "Go")
	runAutomation(t, w.e, false)
	st := list(a.ok("GET", "/api/v1/admin/script-bindings/"+bs[0]+"/store", nil)["keys"])
	if len(st) != 1 {
		t.Fatalf("the hook remembered: %v", st)
	}
	v := st[0]["value"].(map[string]any)
	if r := v["rename"].(map[string]any); r["ok"] != true {
		t.Errorf("the hook's harmless rename: %v", r)
	}
	if m := v["move"].(map[string]any); m["ok"] != false || m["code"] != "forbidden" {
		t.Errorf("the hook moved Docs under drive.trash's */Inbox/*: %v", m)
	}
}

// Review A, mutant M14: where a move lands must be in the right's scope,
// not only the item and the destination. With drive.move on "*/*" both
// Avengers Tower/plan.txt and Avengers Tower/Docs are in scope; the move
// would land at Avengers Tower/Docs/plan.txt, which is not.
func TestScriptsMoveLandsInScope(t *testing.T) {
	w := newF1Tower(t, "")
	a := w.admin
	proj := a.mkdir(w.box, "Avengers Tower")
	docs := a.mkdir(proj, "Docs")
	plan := a.upload(proj, "plan.txt", "text/plain", []byte("plan"))["id"].(string)
	_, bs := bindScript(t, a, "lander", f1Header+`
return drive.script {
  api = 1, title = "Lander",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding:*/*" } },
  actions = { move = { label = "Move", who = who, form = form, run = function(ctx) return try(drive.nodes.move, ctx.input.x, ctx.input.y) end } },
}`, w.box)
	f1Refused(t, "a move that lands outside the right's paths", f1Run(t, a, w.editor, w.box, bs[0], "move", plan, docs, false)["result"].(map[string]any), "forbidden", "")
}
