package e2e

// Review of #140, item 2: drive.write_beyond_caller lets a run make the
// changes its rights allow where the person running it could not; its
// approval sentence says "it still only changes folders that person can
// see". db.run skipped the person's visibility check when the right was
// granted, and events.emit's target let drive.read_beyond_caller stand in
// for it. Every write-class operation, with both beyond rights granted, now
// refuses a target the person can't see exactly as a missing one, in a run
// and in its preview; the control is the same call by someone who sees it.

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

const beyondWriterSrc = f1Header + `
return drive.script {
  api = 1, title = "Beyond writer",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.move", "binding" },
    { "drive.rename", "binding" }, { "drive.trash", "binding" }, { "tags.write", "binding", { "doc.kind" } },
    { "links.create", "binding", { "view" } }, { "events.emit", "binding", { "noticed" } },
    { "db.run", "binding:**/*.sqlite", { "statement:add" } }, { "db.create", "binding" },
    { "drive.read_beyond_caller", "binding" }, { "drive.write_beyond_caller", "binding" } },
  events = { namespace = "beyondw", emits = { noticed = { about = "it noticed something" } } },
  actions = {
    write = { label = "Write", who = who, form = form, run = function(ctx)
      local id, op = ctx.input.y, ctx.input.x
      local visible = drive.nodes.find(ctx.binding.folder_id, "v.txt")
      local ops = {
        folders_create = function() return drive.folders.create(id, "Made") end,
        folders_ensure = function() return drive.folders.ensure(id, "Made") end,
        folders_ensure_path = function() return drive.folders.ensure_path(id, { "A", "B" }) end,
        db_create = function() return drive.db.create(id, "made.sqlite") end,
        db_run = function() return drive.db.run(id, "statement:add", { title = "t" }) end,
        events_emit = function() return drive.events.emit("noticed", id, { n = 1 }) end,
        links_create = function() return drive.links.create(id, { mode = "view" }) end,
        links_revoke = function() return drive.links.revoke(id) end,
        tags_add = function() return drive.tags.add({ id }, { "doc.kind:plan" }) end,
        tags_remove = function() return drive.tags.remove({ id }, { "doc.kind:plan" }) end,
        rename = function() return drive.nodes.rename(id, "Renamed") end,
        move_into = function() return drive.nodes.move(visible.id, id) end,
        move_item = function() return drive.nodes.move(id, ctx.binding.folder_id) end,
        trash = function() return drive.nodes.trash(id) end,
      }
      return try(ops[op])
    end },
  },
}`

func TestScriptsWriteBeyondStillOnlyWhereThePersonSees(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	f1Databases(t, e)
	adm, editor := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, editor, "editor")
	adm.upload(box, "v.txt", "text/plain", []byte("visible"))
	hidden := adm.mkdir(box, "Hidden")
	adm.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
	hiddenFile := adm.upload(hidden, "h.txt", "text/plain", []byte("hidden"))["id"].(string)
	hiddenDB := createDB(adm, hidden, "h.sqlite")["node_id"].(string)
	editor.expect(404, "GET", "/api/v1/nodes/"+hidden, nil)
	_, bs := bindScript(t, adm, "beyond-writer", beyondWriterSrc, box)
	run := func(c *client, op, id string, preview bool) map[string]any {
		return f1Result(t, f1Run(t, adm, c, box, bs[0], "write", op, id, preview))
	}
	// A link the script made on Hidden (in an admin's run), to revoke.
	made := run(adm, "links_create", hidden, false)
	v, _ := made["v"].(map[string]any)
	hiddenLink, _ := v["id"].(string)
	if hiddenLink == "" {
		t.Fatalf("no link made: %v", made)
	}

	// What each operation acts on: a folder, a file or a database.
	targets := map[string]string{
		"folders_create": hidden, "folders_ensure": hidden, "folders_ensure_path": hidden, "db_create": hidden,
		"db_run": hiddenDB, "events_emit": hidden, "links_create": hidden,
		"tags_add": hiddenFile, "tags_remove": hiddenFile, "rename": hiddenFile,
		"move_into": hidden, "move_item": hiddenFile, "trash": hiddenFile, "links_revoke": hiddenLink,
	}
	// Every write-class operation that acts on an item is here
	// (drive.store.* act on the binding's own store, not on an item).
	for _, op := range scriptapi.Ops {
		if op.Class != scriptapi.Write || op.Scope == scriptapi.NoScope {
			continue
		}
		key := strings.ReplaceAll(strings.TrimPrefix(strings.TrimPrefix(op.Name, "drive."), "nodes."), ".", "_")
		if key == "nodes_move" || key == "move" {
			key = "move_item"
		}
		if _, ok := targets[key]; !ok {
			t.Errorf("%s: a write-class operation not in this table (%s)", op.Name, key)
		}
	}
	// The order the controls run in: the destructive ones last.
	order := []string{"folders_create", "folders_ensure", "folders_ensure_path", "db_create", "db_run", "events_emit",
		"links_create", "tags_add", "tags_remove", "rename", "move_into", "move_item", "links_revoke", "trash"}
	if len(order) != len(targets) {
		t.Fatal("order and targets disagree")
	}
	for _, preview := range []bool{false, true} {
		for _, op := range order {
			missing := run(editor, op, uuid.NewString(), preview)
			got := run(editor, op, targets[op], preview)
			if missing["ok"] != false {
				t.Fatalf("%s (preview %v) on a missing item: %v", op, preview, missing)
			}
			if got["ok"] != false || got["code"] != missing["code"] || got["message"] != missing["message"] {
				t.Errorf("%s (preview %v) on an item the person can't see: %v; on a missing one: %v", op, preview, got, missing)
			}
		}
	}
	// The control: an admin, who sees Hidden, is not answered "missing".
	for _, op := range order {
		got := run(adm, op, targets[op], false)
		if got["ok"] == false && got["code"] == "not_found" {
			t.Errorf("control %s: refused as missing to someone who sees it: %v", op, got)
		} else if got["ok"] == false {
			t.Logf("control %s: %v %v", op, got["code"], strings.SplitN(got["message"].(string), ";", 2)[0])
		}
	}
}
