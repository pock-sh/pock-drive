package e2e

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// By-hand parity (review A, High; docs/scripts.md, "Writes in a person's
// run"). In a person's run without drive.write_beyond_caller, a write
// succeeds only if both the script's identity and the person could make
// exactly that change by hand right now: every guard the drive applies to
// a person's request applies to the person behind a script. Each case is a
// guard fixture an EDITOR of the bound folder (someone who can write, so
// the coarse rights pass) is refused by hand; through a script holding the
// right the same person is refused, in a real run and in a preview, with
// the case's code, and nothing changes.

const paritySrc = f1Header + `
return drive.script {
  api = 1, title = "Parity",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding" }, { "drive.rename", "binding" }, { "drive.trash", "binding" },
    { "drive.create", "binding" }, { "tags.write", "binding" }, { "links.create", "binding" },
    { "db.run", "binding:**/*.sqlite", { "managers_only", "named_only", "statement:add_building" } }, { "db.create", "binding" } },
  actions = {
    move = { label = "Move", who = who, form = form, run = function(ctx) return try(drive.nodes.move, ctx.input.x, ctx.input.y) end },
    rename = { label = "Rename", who = who, form = form, run = function(ctx) return try(drive.nodes.rename, ctx.input.x, ctx.input.y) end },
    trash = { label = "Trash", who = who, form = form, run = function(ctx) return try(drive.nodes.trash, ctx.input.x) end },
    mkdir = { label = "Mkdir", who = who, form = form, run = function(ctx) return try(drive.folders.create, ctx.input.x, ctx.input.y) end },
    tag = { label = "Tag", who = who, form = form, run = function(ctx) return try(drive.tags.add, { ctx.input.x }, { ctx.input.y }) end },
    link = { label = "Link", who = who, form = form, run = function(ctx) return try(drive.links.create, ctx.input.x, { mode = ctx.input.y }) end },
    dbrun = { label = "DB", who = who, form = form, run = function(ctx) return try(drive.db.run, ctx.input.x, ctx.input.y, { building = "B1" }) end },
    dbcreate = { label = "New DB", who = who, form = form, run = function(ctx) return try(drive.db.create, ctx.input.x, ctx.input.y) end },
  },
}`

type parityCase struct {
	name   string
	guards string // the core guards a person's request passes through
	who    *client
	// The by-hand request.
	method, path string
	body         map[string]any
	// The same change through the script.
	action, x, y string
	code         string // the script's refusal code
	watch        []string
}

func TestScriptsByHandParity(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	f1Databases(t, e)
	a, editor, manager := e.as(admin), e.as(member), e.as(member2)
	box := a.mkdir(a.root(), "Avengers Tower")
	shareWith(a, box, editor, "editor")
	shareWith(a, box, manager, "manager")
	dest := a.mkdir(box, "Dest")
	restrict := func(id string) { a.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"restricted": true}) }

	// A protected database (registered statements) in Data.
	data := a.mkdir(box, "Data")
	pdb := createDB(a, data, "todo.sqlite")["node_id"].(string)
	// A sealed folder with a file.
	sealed := a.mkdir(box, "Sealed")
	sf := a.upload(sealed, "s.txt", "text/plain", []byte("s"))["id"].(string)
	a.ok("POST", "/api/v1/nodes/"+sealed+"/seal", nil)
	// A folder on legal hold with a file.
	held := a.mkdir(box, "Held")
	hf := a.upload(held, "h.txt", "text/plain", []byte("h"))["id"].(string)
	a.expect(201, "POST", "/api/v1/admin/holds", map[string]any{"node_id": held, "reason": "litigation"})
	// A restricted folder the editor can't open, with a file.
	vault := a.mkdir(box, "Vault")
	restrict(vault)
	vf := a.upload(vault, "v.txt", "text/plain", []byte("v"))["id"].(string)
	// A trashable folder holding a protected database the editor can't see.
	outer := a.mkdir(box, "Outer")
	inner := a.mkdir(outer, "Inner")
	restrict(inner)
	createDB(a, inner, "hidden.sqlite")
	// Registered operations: one for managers, one naming a principal.
	ops := a.mkdir(box, "Ops")
	odb := a.expect(201, "POST", "/api/v1/nodes/"+ops+"/databases", map[string]any{"name": "ops.sqlite", "schema_sql": floorSchema, "statements": floorStatements})["node_id"].(string)

	sid, binds := bindScript(t, a, "parity", paritySrc, box, vault, inner)
	identity := a.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["principal"].(map[string]any)["id"].(string)
	a.ok("PUT", "/api/v1/nodes/"+odb+"/database/statements", map[string]any{"statements": floorStatements, "operations": []map[string]any{
		{"name": "managers_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "bump"}}, "min_role": "manager"},
		// Names the script's identity: the identity may call it, the editor not.
		{"name": "named_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "bump"}},
			"principals": []map[string]any{{"type": "user", "id": identity}}},
	}})
	// A tag namespace only the script's identity may write.
	e.exec(`INSERT INTO tag_rules (prefix, write, service_id) VALUES ('secret', 'service', '` + identity + `')`)
	// The manager may make view links but not upload links.
	a.ok("PATCH", "/api/v1/admin/users/"+manager.user["id"].(string), map[string]any{"capabilities": map[string]any{"public_links": true, "upload_links": false}})

	cases := []parityCase{
		{name: "rename a protected database", guards: "update: Can.Write, guardManaged, guardProtectedTree", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + pdb, body: map[string]any{"name": "old.sqlite"},
			action: "rename", x: pdb, y: "old.sqlite", code: "conflict", watch: []string{pdb}},
		{name: "move a protected database", guards: "update/move: Can.Write, guardProtectedTree, Can.Upload on dest, holds, cycle, quota", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + pdb, body: map[string]any{"parent_id": dest},
			action: "move", x: pdb, y: dest, code: "conflict", watch: []string{pdb}},
		{name: "trash a folder holding a protected database", guards: "trashTx: Can.Delete, seals, holds, guardManagedTree, guardProtectedTree", who: editor,
			method: "DELETE", path: "/api/v1/nodes/" + data,
			action: "trash", x: data, code: "conflict", watch: []string{data, pdb}},
		{name: "trash a folder holding a protected database hidden from them", guards: "trashTx: guardProtectedTree loads it as the person (404)", who: editor,
			method: "DELETE", path: "/api/v1/nodes/" + outer,
			action: "trash", x: outer, code: "not_found", watch: []string{outer}},
		{name: "rename in a sealed folder", guards: "update: checkUnsealed", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + sf, body: map[string]any{"name": "t.txt"},
			action: "rename", x: sf, y: "t.txt", code: "conflict", watch: []string{sf}},
		{name: "move out of a sealed folder", guards: "update/move: n.Sealed", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + sf, body: map[string]any{"parent_id": dest},
			action: "move", x: sf, y: dest, code: "conflict", watch: []string{sf}},
		{name: "trash in a sealed folder", guards: "trashTx: Can.Delete (sealed), checkUnsealedTree", who: editor,
			method: "DELETE", path: "/api/v1/nodes/" + sf,
			action: "trash", x: sf, code: "forbidden", watch: []string{sf}},
		{name: "create a folder in a sealed folder", guards: "createFolderTx: Can.Upload (sealed)", who: editor,
			method: "POST", path: "/api/v1/nodes/" + sealed + "/folders", body: map[string]any{"name": "New"},
			action: "mkdir", x: sealed, y: "New", code: "forbidden", watch: []string{sealed}},
		{name: "trash a held file", guards: "trashTx: checkHold", who: editor,
			method: "DELETE", path: "/api/v1/nodes/" + hf,
			action: "trash", x: hf, code: "conflict", watch: []string{hf}},
		{name: "move a held file", guards: "move: checkHoldMove", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + hf, body: map[string]any{"parent_id": dest},
			action: "move", x: hf, y: dest, code: "conflict", watch: []string{hf}},
		{name: "rename in a restricted folder", guards: "loadNode as the person (404)", who: editor,
			method: "PATCH", path: "/api/v1/nodes/" + vf, body: map[string]any{"name": "w.txt"},
			action: "rename", x: vf, y: "w.txt", code: "not_found", watch: []string{vf}},
		{name: "an operation for managers", guards: "prepareTransaction: dbRequire Write, planCalls, dbMayCall min_role", who: editor,
			method: "POST", path: "/api/v1/nodes/" + odb + "/database/transactions",
			body:   map[string]any{"operation_id": "hand-1", "statements": []map[string]any{{"operation": "managers_only", "params": map[string]any{"building": "B1"}}}},
			action: "dbrun", x: odb, y: "managers_only", code: "forbidden", watch: []string{odb}},
		{name: "an operation naming principals", guards: "prepareTransaction: dbMayCall principals", who: editor,
			method: "POST", path: "/api/v1/nodes/" + odb + "/database/transactions",
			body:   map[string]any{"operation_id": "hand-2", "statements": []map[string]any{{"operation": "named_only", "params": map[string]any{"building": "B1"}}}},
			action: "dbrun", x: odb, y: "named_only", code: "forbidden", watch: []string{odb}},
		{name: "a tag the person may not write", guards: "applyTagsLocked: tagTargets, tagWriteAllowed", who: editor,
			method: "POST", path: "/api/v1/nodes/" + dest + "/tags", body: map[string]any{"add": []string{"secret.level:top"}},
			action: "tag", x: dest, y: "secret.level:top", code: "forbidden", watch: []string{dest}},
		{name: "a link mode the person may not make", guards: "createLinkTx: Can.Share, checkLinkMode", who: manager,
			method: "POST", path: "/api/v1/nodes/" + dest + "/links", body: map[string]any{"mode": "upload"},
			action: "link", x: dest, y: "upload", code: "forbidden", watch: []string{dest}},
		{name: "a database in a sealed folder", guards: "createDatabaseGate: Can.Upload, checkUnsealed", who: editor,
			method: "POST", path: "/api/v1/nodes/" + sealed + "/databases", body: map[string]any{"name": "n.sqlite"},
			action: "dbcreate", x: sealed, y: "n.sqlite", code: "forbidden", watch: []string{sealed}},
	}
	snap := func(ids []string) string {
		var b strings.Builder
		for _, id := range ids {
			n := a.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
			j, _ := json.Marshal([]any{n["name"], n["parent_id"], n["trashed_at"], n["current_version_id"], n["tags"]})
			b.Write(j)
			if n["kind"] == "folder" {
				kids := list(a.ok("GET", "/api/v1/nodes/"+id+"/children", nil)["items"])
				j, _ = json.Marshal(len(kids))
				b.Write(j)
			}
		}
		links := a.ok("GET", "/api/v1/nodes/"+dest+"/links", nil)
		j, _ := json.Marshal(len(list(links["links"])))
		b.Write(j)
		return b.String()
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := snap(c.watch)
			if code, body, _ := c.who.do(c.method, c.path, c.body); code < 400 {
				t.Fatalf("by hand it was allowed (%s): %d %s", c.guards, code, body)
			}
			if after := snap(c.watch); after != before {
				t.Fatalf("the refused hand request changed something")
			}
			for _, preview := range []bool{true, false} {
				res := f1Result(t, f1Run(t, a, c.who, box, binds[0], c.action, c.x, c.y, preview))
				if res["ok"] != false || res["code"] != c.code {
					t.Errorf("preview=%v: through the script (%s): want %s, got %v", preview, c.guards, c.code, res)
				}
				if after := snap(c.watch); after != before {
					t.Errorf("preview=%v: the script's refused change changed something", preview)
				}
			}
		})
	}
}

// The reviewer's proof (review A, A-1), as found: an editor refused by hand
// renamed a protected database and trashed its folder through a script that
// also held links.create (its identity was then a manager of the folder).
func TestScriptsEditorCantTrashProtectedDatabaseThroughLinksRight(t *testing.T) {
	w := newF1Tower(t, `, { "links.create", "binding" }`)
	f1Databases(t, w.e)
	dbf := w.admin.mkdir(w.box, "Data")
	db := createDB(w.admin, dbf, "todo.sqlite")["node_id"].(string)
	if code, body, _ := w.editor.do("DELETE", "/api/v1/nodes/"+dbf, nil); code < 400 {
		t.Fatalf("by hand the editor could trash it: %d %s", code, body)
	}
	if code, body, _ := w.editor.do("PATCH", "/api/v1/nodes/"+db, map[string]any{"name": "old.sqlite"}); code < 400 {
		t.Fatalf("by hand the editor could rename it: %d %s", code, body)
	}
	if r := w.run(t, w.editor, "rename", db, "old.sqlite"); r["ok"] == true {
		t.Errorf("an editor renamed a protected database through a script: %v", r)
	}
	if r := w.run(t, w.editor, "trash", dbf, ""); r["ok"] == true {
		t.Errorf("an editor trashed a folder holding a protected database through a script: %v", r)
	}
	// links.create no longer makes the identity a manager (RoleFor).
	var role string
	if err := w.e.pool.QueryRow(w.e.ctx, `SELECT g.role FROM grants g JOIN scripts s ON s.principal_id = g.principal_id
		WHERE g.node_id = $1 AND g.principal_type = 'user'`, w.box).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "editor" {
		t.Errorf("the identity's role with links.create: %s, want editor", role)
	}
}

// parityRows: each write-class operation's case in TestScriptsByHandParity
// (its action), or why it has none. Review 2 (low): a write operation added
// without a row fails TestScriptsByHandParityCoversEveryWrite.
var parityRows = map[string]string{
	"drive.nodes.move":          "action:move",
	"drive.nodes.rename":        "action:rename",
	"drive.nodes.trash":         "action:trash",
	"drive.folders.create":      "action:mkdir",
	"drive.tags.add":            "action:tag",
	"drive.links.create":        "action:link",
	"drive.db.run":              "action:dbrun",
	"drive.db.create":           "action:dbcreate",
	"drive.folders.ensure":      "why:ensureChild runs the same guard as drive.folders.create (mayCreateIn), whose case is mkdir",
	"drive.folders.ensure_path": "why:each step goes through mayCreateIn, as drive.folders.create (case mkdir)",
	"drive.tags.remove":         "why:the same checks as drive.tags.add (checkTags, opTagsWrite), whose case is tag",
	"drive.links.revoke":        "why:rehearsed as the person (checkRevoke: personMay with rehearseRevokeLink) and only for links the script's identity made; no by-hand fixture refuses a person on such a link",
	"drive.events.emit":         "why:no by-hand counterpart: a script event is not a drive change a person can make",
	"drive.store.set":           "why:no by-hand counterpart: the script's own store",
	"drive.store.delete":        "why:no by-hand counterpart: the script's own store",
}

func TestScriptsByHandParityCoversEveryWrite(t *testing.T) {
	src, err := os.ReadFile("scripts_parity_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range scriptapi.Ops {
		if op.Class != scriptapi.Write {
			continue
		}
		row, ok := parityRows[op.Name]
		switch {
		case !ok:
			t.Errorf("%s is a write with no by-hand parity row: add a case to TestScriptsByHandParity, or a reason to parityRows", op.Name)
		case strings.HasPrefix(row, "action:"):
			if !strings.Contains(string(src), `action: "`+strings.TrimPrefix(row, "action:")+`"`) {
				t.Errorf("%s: parityRows names %s, which no case uses", op.Name, row)
			}
		case !strings.HasPrefix(row, "why:") || len(row) < 20:
			t.Errorf("%s: %q is neither a case nor a reason", op.Name, row)
		}
	}
}
