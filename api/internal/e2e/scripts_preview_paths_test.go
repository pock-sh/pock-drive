package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// Preview paths (review A, Medium): a preview's plan shows paths the way
// everything else shown to a person does: a folder they can't open reads
// "…". Every previewable operation of the table is run in a preview on an
// item shared directly with the person inside a restricted folder they
// can't open; no plan names that folder. The script is bound at that
// folder (a run reads through its own binding only) and names the person
// in who (they hold no role on it); they click in Shared.

var previewPathActions = map[string]string{
	"drive.nodes.move":          `try(drive.nodes.move, ctx.input.x, ctx.binding.folder_id)`,
	"drive.nodes.rename":        `try(drive.nodes.rename, ctx.input.x, "renamed.sqlite")`,
	"drive.nodes.trash":         `try(drive.nodes.trash, ctx.input.x)`,
	"drive.folders.create":      `try(drive.folders.create, ctx.input.y, "New")`,
	"drive.folders.ensure":      `try(drive.folders.ensure, ctx.input.y, "New")`,
	"drive.folders.ensure_path": `try(drive.folders.ensure_path, ctx.input.y, { "A", "B" })`,
	"drive.tags.add":            `try(drive.tags.add, { ctx.input.x }, { "doc.kind:plan" })`,
	"drive.tags.remove":         `try(drive.tags.remove, { ctx.input.x }, { "doc.kind:plan" })`,
	"drive.links.create":        `try(drive.links.create, ctx.input.y, { mode = "view" })`,
	"drive.links.revoke":        `try(drive.links.revoke, ctx.input.x)`,
	"drive.db.run":              `try(drive.db.run, ctx.input.x, "statement:add", { title = "t" })`,
	"drive.db.create":           `try(drive.db.create, ctx.input.y, "n.sqlite")`,
	"drive.events.emit":         `try(drive.events.emit, "noticed", ctx.input.x, { n = 1 })`,
	"drive.store.set":           `try(drive.store.set, "k", "v")`,
	"drive.store.delete":        `try(drive.store.delete, "k")`,
}

func TestScriptsPreviewPathsHideFolders(t *testing.T) {
	var planned []string
	for _, op := range scriptapi.Ops {
		if op.Preview == scriptapi.Planned {
			planned = append(planned, op.Name)
		}
	}
	for _, name := range planned {
		if previewPathActions[name] == "" {
			t.Fatalf("previewable operation %s has no case here", name)
		}
	}
	w := newF1Tower(t, "")
	f1Databases(t, w.e)
	a := w.admin
	shared := a.mkdir(w.hidden, "Shared")
	db := createDB(a, shared, "todo.sqlite")["node_id"].(string)
	shareWith(a, shared, w.editor, "manager")
	w.editor.ok("GET", "/api/v1/nodes/"+db, nil)
	w.editor.expect(404, "GET", "/api/v1/nodes/"+w.hidden, nil)
	// A database the person may edit below a folder they can't open, which
	// the script reaches (it is not restricted): drive.db.run plans on it
	// (its own check is the person's standing on the database), so its plan
	// has a folder to hide: "…/Deep/floor.sqlite" (mutation: without
	// shownPlan, "Hidden Floor/Deep/floor.sqlite").
	deep := a.mkdir(a.mkdir(w.hidden, "Hidden Floor"), "Deep")
	deepDB := createDB(a, deep, "floor.sqlite")["node_id"].(string)
	shareWith(a, deep, w.editor, "manager")

	var acts []string
	slices.Sort(planned)
	for i, name := range planned {
		acts = append(acts, `a`+itoa(i)+` = { label = "A", who = who, form = form, run = function(ctx) return `+previewPathActions[name]+` end },`)
	}
	src := f1Header + `
return drive.script {
  api = 1, title = "Paths",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding" }, { "drive.rename", "binding" }, { "drive.trash", "binding" },
    { "drive.create", "binding" }, { "tags.write", "binding" }, { "links.create", "binding" }, { "db.run", "binding:**/*.sqlite", { "statement:add" } },
    { "db.create", "binding" }, { "events.emit", "binding", { "noticed" } }, { "store", "binding" } },
  events = { namespace = "paths", emits = { noticed = { about = "a test" } } },
  actions = {
    ` + strings.Join(acts, "\n    ") + `
  },
}`
	src = withWho(src, `{ run = { admins = true, principals = { "`+w.editor.user["id"].(string)+`" } } }`)
	_, binds := bindScript(t, a, "paths", src, w.hidden)
	planShown := 0
	for i, name := range planned {
		x := db
		if name == "drive.db.run" {
			x = deepDB
		}
		r := w.editor.ok("POST", "/api/v1/nodes/"+shared+"/actions/"+binds[0]+"/a"+itoa(i)+"/runs",
			map[string]any{"input": map[string]any{"x": x, "y": shared}, "preview": true})
		b, _ := json.Marshal(r)
		if strings.Contains(string(b), "Hidden") {
			t.Errorf("%s: the editor's preview names a folder they can't open: %s", name, b)
		}
		if items := list(mapOf(r["plan"])["items"]); len(items) > 0 {
			planShown++
		} else {
			t.Logf("%s planned nothing: %v", name, r["result"])
		}
		if items := list(mapOf(r["plan"])["items"]); len(items) == 0 && name == "drive.db.run" {
			// The reviewer's proof (TestReviewAPreviewDBRunNamesHiddenFolder).
			t.Errorf("drive.db.run planned nothing: %s", b)
		}
		if items := list(mapOf(r["plan"])["items"]); len(items) > 0 && name == "drive.db.run" {
			if p := mapOf(items[0]["target"])["path"]; p != "…/Deep/floor.sqlite" {
				t.Errorf("drive.db.run's plan path: %v", p)
			}
		}
	}
	if planShown < 5 {
		t.Fatalf("only %d operations planned anything: the test shows little", planShown)
	}
}

func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}
