package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Scripting v2, workstream F1 (docs/scripts-v2-spec.md §8 F1): the
// operations a script makes on the drive. Each test runs actions whose
// script pcalls one operation and returns what it got: {ok, v} or
// {ok = false, code, message}, read back as an admin (a withheld run's
// result is admins' only).

const f1Header = `
local who = { run = { min_role = "viewer" } }
local form = {
  { name = "x", type = "text", label = "x", max_length = 300 },
  { name = "y", type = "text", label = "y", max_length = 300 },
}
local function try(f, ...)
  local ok, v = pcall(f, ...)
  if ok then return { ok = true, v = v } end
  if type(v) == "table" then return { ok = false, code = v.code, message = v.message } end
  return { ok = false, code = "lua", message = tostring(v) }
end
`

// f1Run runs action as c with input {x, y} and returns the admin's view of
// the run (its result included).
func f1Run(t *testing.T, admin, c *client, folder, binding, action string, x, y string, preview bool) map[string]any {
	t.Helper()
	body := map[string]any{"input": map[string]any{"x": x, "y": y}}
	if preview {
		body["preview"] = true
	}
	r := c.ok("POST", "/api/v1/nodes/"+folder+"/actions/"+binding+"/"+action+"/runs", body)
	return admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
}

// f1Result is the script's {ok, v | code, message}.
func f1Result(t *testing.T, run map[string]any) map[string]any {
	t.Helper()
	res, ok := run["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v %v", run["state"], run["error"])
	}
	return res
}

// f1Node is an item as c reads it.
func f1Node(c *client, id string) map[string]any {
	c.e.t.Helper()
	return c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
}

// f1Databases switches databases on for e.
func f1Databases(t *testing.T, e *env) {
	t.Helper()
	d, err := core.NewDatabases(core.DatabaseLimits{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Databases = d
	t.Cleanup(func() { e.svc.Databases = nil; d.Close() })
}

func f1Refused(t *testing.T, what string, res map[string]any, code, msg string) {
	t.Helper()
	if res["ok"] != false || res["code"] != code || (msg != "" && res["message"] != msg) {
		t.Fatalf("%s: want %s %q, got %v", what, code, msg, res)
	}
}

const moverSrc = f1Header + `
return drive.script {
  api = 1, title = "Mover",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding" }, { "drive.trash", "binding" }, { "drive.rename", "binding" } RIGHTS },
  actions = {
    move = { label = "Move", who = who, form = form, run = function(ctx) return try(drive.nodes.move, ctx.input.x, ctx.input.y) end },
    rename = { label = "Rename", who = who, form = form, run = function(ctx) return try(drive.nodes.rename, ctx.input.x, ctx.input.y) end },
    trash = { label = "Trash", who = who, form = form, run = function(ctx) return try(drive.nodes.trash, ctx.input.x) end },
  },
}`

// f1Tower is a bound folder with what the move, rename and trash tests need.
type f1Tower struct {
	e                     *env
	admin, editor, viewer *client
	box, src, file, dest  string
	hidden, hiddenFile    string
	inner                 string
	destA, destB, clash   string
	nameA, nameB, fileA   string
	bind                  []string
}

func newF1Tower(t *testing.T, rights string) *f1Tower {
	e := setup(t, "")
	e.scriptsOn(t)
	w := &f1Tower{e: e, admin: e.as(admin), editor: e.as(member), viewer: e.as(member2)}
	a := w.admin
	restrict := func(id string) { a.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"restricted": true}) }
	w.box = a.mkdir(a.root(), "Avengers Tower")
	shareWith(a, w.box, w.editor, "editor")
	shareWith(a, w.box, w.viewer, "viewer")
	w.src = a.mkdir(w.box, "Src")
	w.file = a.upload(w.src, "plan.txt", "text/plain", []byte("floor plan"))["id"].(string)
	w.inner = a.mkdir(w.src, "Vault")
	restrict(w.inner)
	a.upload(w.inner, "secret.txt", "text/plain", []byte("secret"))
	w.dest = a.mkdir(w.box, "Dest")
	w.hidden = a.mkdir(w.box, "Hidden")
	restrict(w.hidden)
	w.hiddenFile = a.upload(w.hidden, "h.txt", "text/plain", []byte("h"))["id"].(string)
	// A name taken at a destination: seen in DestA, hidden in DestB.
	w.destA = a.mkdir(w.box, "DestA")
	a.mkdir(w.destA, "Clash")
	w.destB = a.mkdir(w.box, "DestB")
	hb := a.mkdir(w.destB, "Clash")
	restrict(hb)
	w.clash = a.mkdir(w.box, "Clash")
	// A rename into a name held by a sibling: seen in NameA, hidden in NameB.
	w.nameA = a.mkdir(w.box, "NameA")
	a.mkdir(w.nameA, "Same")
	w.fileA = a.upload(w.nameA, "a.txt", "text/plain", []byte("a"))["id"].(string)
	w.nameB = a.mkdir(w.box, "NameB")
	restrict(a.mkdir(w.nameB, "Same"))
	src := strings.Replace(moverSrc, "RIGHTS", rights, 1)
	// Bound at the hidden folders too, so the script's identity reads them:
	// only the person's access decides.
	_, w.bind = bindScript(t, a, "mover", src, w.box, w.hidden, hb, w.inner)
	w.editor.expect(404, "GET", "/api/v1/nodes/"+w.hidden, nil)
	return w
}

func (w *f1Tower) run(t *testing.T, c *client, action, x, y string) map[string]any {
	t.Helper()
	return f1Result(t, f1Run(t, w.admin, c, w.box, w.bind[0], action, x, y, false))
}

// Move (spec S-22): both ends inside the scope and seen by the person, who
// could move it there themselves; hidden reads as missing; a name taken at
// the destination is one answer, seen or not; the write carries its cause.
func TestScriptsMove(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e

	run := f1Run(t, w.admin, w.editor, w.box, w.bind[0], "move", w.file, w.dest, false)
	res := f1Result(t, run)
	if res["ok"] != true {
		t.Fatalf("editor's move: %v", res)
	}
	if v := res["v"].(map[string]any); v["parent_id"] != w.dest || v["path"] != "Dest/plan.txt" {
		t.Fatalf("moved: %v", v)
	}
	if n := f1Node(w.admin, w.file); n["parent_id"] != w.dest {
		t.Fatalf("not moved: %v", n)
	}
	var raw []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT client FROM events WHERE type = 'node.moved' AND node_id = $1`, w.file).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var cl struct {
		Cause map[string]any `json:"cause"`
	}
	_ = json.Unmarshal(raw, &cl)
	if cl.Cause["kind"] != "script" || cl.Cause["run_id"] != run["id"] || cl.Cause["on_behalf_of"] != w.editor.user["id"] {
		t.Fatalf("the move's cause: %s", raw)
	}
	// Intent and outcome on the run.
	if ws := list(run["writes"]); len(ws) != 1 || ws[0]["method"] != "drive.nodes.move" || ws[0]["outcome"] != "ok" {
		t.Fatalf("writes: %v", run["writes"])
	}

	// A viewer could not move it: fixed words.
	f1Refused(t, "viewer", w.run(t, w.viewer, "move", w.file, w.src), "forbidden", "the person running this action can't move that there")

	// Hidden and missing read the same, at either end.
	missing := uuid.NewString()
	want := w.run(t, w.editor, "move", w.file, missing)
	f1Refused(t, "missing destination", want, "not_found", "")
	for name, got := range map[string]map[string]any{
		"hidden destination": w.run(t, w.editor, "move", w.file, w.hidden),
		"hidden item":        w.run(t, w.editor, "move", w.hiddenFile, w.dest),
		"missing item":       w.run(t, w.editor, "move", missing, w.dest),
	} {
		if got["code"] != want["code"] || got["message"] != want["message"] {
			t.Errorf("%s: %v, missing: %v", name, got, want)
		}
	}

	// A name taken at the destination, seen or hidden: one answer.
	seen := w.run(t, w.editor, "move", w.clash, w.destA)
	f1Refused(t, "taken (seen)", seen, "conflict", "the name Clash is taken there")
	hidden := w.run(t, w.editor, "move", w.clash, w.destB)
	if hidden["code"] != seen["code"] || hidden["message"] != seen["message"] {
		t.Fatalf("taken by a hidden item: %v, by a seen one: %v", hidden, seen)
	}

	// The bound folder stays where it is.
	f1Refused(t, "bound folder", w.run(t, w.editor, "move", w.box, w.dest), "forbidden", "")

	// A folder holding items the person can't see moves with them, as when
	// they move it themselves (the drive's move asks nothing of what is
	// inside but holds).
	if r := w.run(t, w.editor, "move", w.src, w.dest); r["ok"] != true {
		t.Fatalf("a folder with a hidden folder inside: %v", r)
	}
	if n := f1Node(w.admin, w.inner); n["parent_id"] != w.src {
		t.Fatalf("its hidden folder: %v", n)
	}

	// Preview: planned, nothing moves, no event.
	var before int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&before)
	pv := f1Run(t, w.admin, w.editor, w.box, w.bind[0], "move", w.clash, w.dest, true)
	if f1Result(t, pv)["ok"] != true {
		t.Fatalf("preview: %v", pv)
	}
	plan, _ := pv["plan"].(map[string]any)
	if plan == nil || plan["sentence"] != "This will move an item." || len(list(plan["items"])) != 1 {
		t.Fatalf("plan: %v", pv["plan"])
	}
	var after int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&after)
	if after != before {
		t.Fatalf("a preview left %d events", after-before)
	}
	if n := f1Node(w.admin, w.clash); n["parent_id"] != w.box {
		t.Fatalf("a preview moved it: %v", n)
	}
	// The preview's name check: the same one answer.
	pv = f1Run(t, w.admin, w.editor, w.box, w.bind[0], "move", w.clash, w.destB, true)
	f1Refused(t, "preview taken (hidden)", f1Result(t, pv), "conflict", "the name Clash is taken there")
	// The preview refuses the viewer as the real run does.
	pv = f1Run(t, w.admin, w.viewer, w.box, w.bind[0], "move", w.clash, w.dest, true)
	f1Refused(t, "preview viewer", f1Result(t, pv), "forbidden", "the person running this action can't move that there")
}

// drive.write_beyond_caller lifts only the "could" check: the viewer's run
// moves what they see, never into or out of what they don't.
func TestScriptsMoveBeyondTheCaller(t *testing.T) {
	w := newF1Tower(t, `, { "drive.write_beyond_caller", "binding" }`)
	if r := w.run(t, w.viewer, "move", w.file, w.dest); r["ok"] != true {
		t.Fatalf("beyond: %v", r)
	}
	missing := w.run(t, w.viewer, "move", w.file, uuid.NewString())
	hidden := w.run(t, w.viewer, "move", w.file, w.hidden)
	if hidden["ok"] != false || hidden["code"] != missing["code"] || hidden["message"] != missing["message"] {
		t.Fatalf("beyond into a hidden folder: %v (missing: %v)", hidden, missing)
	}
	// The run is withheld from the person.
	r := w.viewer.ok("POST", "/api/v1/nodes/"+w.box+"/actions/"+w.bind[0]+"/move/runs", map[string]any{"input": map[string]any{"x": w.file, "y": w.src}})
	if r["result"] != nil {
		t.Fatalf("a beyond run's result shown to the person: %v", r)
	}
}

// Rename: the item and the new path in scope; the person could rename it;
// a name held by a sibling, seen or hidden, is one answer.
func TestScriptsRename(t *testing.T) {
	w := newF1Tower(t, "")
	if r := w.run(t, w.editor, "rename", w.file, "elevation.txt"); r["ok"] != true || r["v"].(map[string]any)["path"] != "Src/elevation.txt" {
		t.Fatalf("rename: %v", r)
	}
	f1Refused(t, "viewer", w.run(t, w.viewer, "rename", w.file, "x.txt"), "forbidden", "the person running this action can't rename that")
	f1Refused(t, "bad name", w.run(t, w.editor, "rename", w.file, "a/b"), "invalid", "")
	f1Refused(t, "dot dot", w.run(t, w.editor, "rename", w.file, ".."), "invalid", "")
	seen := w.run(t, w.editor, "rename", w.fileA, "Same")
	f1Refused(t, "seen sibling", seen, "conflict", "the name Same is taken there")
	fileB := w.admin.upload(w.nameB, "b.txt", "text/plain", []byte("b"))["id"].(string)
	hidden := w.run(t, w.editor, "rename", fileB, "Same")
	if hidden["code"] != seen["code"] || hidden["message"] != seen["message"] {
		t.Fatalf("hidden sibling: %v, seen: %v", hidden, seen)
	}
	missing := w.run(t, w.editor, "rename", uuid.NewString(), "z")
	if got := w.run(t, w.editor, "rename", w.hiddenFile, "z"); got["code"] != missing["code"] || got["message"] != missing["message"] {
		t.Fatalf("hidden item: %v, missing: %v", got, missing)
	}
	f1Refused(t, "bound folder", w.run(t, w.editor, "rename", w.box, "Elsewhere"), "forbidden", "")
	// Preview: the hidden sibling is the same "taken".
	pv := f1Result(t, f1Run(t, w.admin, w.editor, w.box, w.bind[0], "rename", fileB, "Same", true))
	if pv["code"] != seen["code"] || pv["message"] != seen["message"] {
		t.Fatalf("preview, hidden sibling: %v", pv)
	}
}

// Trash (spec S-22): the normal recoverable trash; a folder goes with what
// the person can't see in it, as their own trash does; held, sealed and
// protected refuse with words that name nothing inside.
func TestScriptsTrash(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	f1Refused(t, "viewer", w.run(t, w.viewer, "trash", w.src, ""), "forbidden", "the person running this action can't move that to the trash")
	missing := w.run(t, w.editor, "trash", uuid.NewString(), "")
	if got := w.run(t, w.editor, "trash", w.hiddenFile, ""); got["code"] != missing["code"] || got["message"] != missing["message"] || got["code"] != "not_found" {
		t.Fatalf("hidden: %v, missing: %v", got, missing)
	}
	f1Refused(t, "bound folder", w.run(t, w.editor, "trash", w.box, ""), "forbidden", "")

	// Preview first: nothing goes.
	pv := f1Run(t, w.admin, w.editor, w.box, w.bind[0], "trash", w.src, "", true)
	if plan, _ := pv["plan"].(map[string]any); plan == nil || plan["sentence"] != "This will move an item to the trash." {
		t.Fatalf("preview: %v", pv["plan"])
	}
	if n := f1Node(w.admin, w.src); n["trashed_at"] != nil {
		t.Fatalf("a preview trashed it: %v", n)
	}

	if r := w.run(t, w.editor, "trash", w.src, ""); r["ok"] != true || r["v"].(map[string]any)["trashed"] != true {
		t.Fatalf("trash: %v", r)
	}
	var hiddenGone bool
	if err := e.pool.QueryRow(e.ctx, `SELECT trashed_at IS NOT NULL FROM nodes WHERE id = $1`, w.inner).Scan(&hiddenGone); err != nil || !hiddenGone {
		t.Fatalf("the hidden folder inside went with it: %v %v", hiddenGone, err)
	}
	// Recoverable: the editor restores it from the trash.
	w.editor.ok("POST", "/api/v1/nodes/"+w.src+"/restore", nil)

	// Held: a hold on a folder the person can't see inside.
	held := w.admin.mkdir(w.box, "Held")
	secret := w.admin.mkdir(held, "Privileged")
	w.admin.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	w.admin.expect(201, "POST", "/api/v1/admin/holds", map[string]any{"node_id": secret, "reason": "litigation"})
	r := w.run(t, w.editor, "trash", held, "")
	f1Refused(t, "held inside", r, "conflict", "it, or something in it, is on legal hold")
	// Sealed: a sealed folder the person can't see inside.
	outer := w.admin.mkdir(w.box, "Outer")
	seal := w.admin.mkdir(outer, "SealedRoom")
	w.admin.ok("PATCH", "/api/v1/nodes/"+seal, map[string]any{"restricted": true})
	w.admin.ok("POST", "/api/v1/nodes/"+seal+"/seal", nil)
	r = w.run(t, w.editor, "trash", outer, "")
	f1Refused(t, "sealed inside", r, "conflict", "it, a folder it is in, or a folder in it is sealed")
	// Protected: a database with registered statements needs its manager.
	f1Databases(t, e)
	dbf := w.admin.mkdir(w.box, "Data")
	createDB(w.admin, dbf, "todo.sqlite")
	f1Refused(t, "protected inside", w.run(t, w.editor, "trash", dbf, ""), "conflict", "it, or something in it, is a protected database")
	for _, s := range []string{"Privileged", "SealedRoom"} {
		if strings.Contains(r["message"].(string), s) {
			t.Fatalf("a refusal names a hidden folder: %v", r)
		}
	}
}

const taggerSrc = f1Header + `
return drive.script {
  api = 1, title = "Tagger",
  rights = { { "drive.read", "binding" }, { "tags.write", "binding", { "doc.kind" } } },
  actions = {
    add = { label = "Add", who = who, form = form, run = function(ctx) return try(drive.tags.add, { ctx.input.x }, { ctx.input.y }) end },
    remove = { label = "Remove", who = who, form = form, run = function(ctx) return try(drive.tags.remove, { ctx.input.x }, { ctx.input.y }) end },
    list = { label = "List", who = who, form = form, run = function(ctx) return try(drive.tags.list, ctx.input.x) end },
    suggest = { label = "Suggest", who = who, form = form, run = function(ctx) return try(drive.tags.suggest, ctx.input.x) end },
  },
}`

// Tags: the only-list narrows by prefix; the person could tag the item;
// hidden reads as missing; list reads as both; suggest runs as the person.
func TestScriptsTags(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	room := w.admin.mkdir(w.box, "Room")
	target := w.admin.upload(room, "t.txt", "text/plain", []byte("target"))["id"].(string)
	// Two folders beside it the editor can't see, tagged alike: evidence
	// for a suggestion, if it were read as the script's identity (bound at
	// them, so it reads them).
	var rs []string
	for _, n := range []string{"R1", "R2"} {
		r := w.admin.mkdir(room, n)
		w.admin.ok("PATCH", "/api/v1/nodes/"+r, map[string]any{"restricted": true})
		w.admin.ok("POST", "/api/v1/nodes/"+r+"/tags", map[string]any{"add": []string{"doc.kind:secret"}})
		shareWith(w.admin, r, w.viewer, "viewer")
		rs = append(rs, r)
	}
	_, bind := bindScript(t, w.admin, "tagger", taggerSrc, append([]string{w.box, w.hidden}, rs...)...)
	run := func(c *client, action, x, y string) map[string]any {
		return f1Result(t, f1Run(t, w.admin, c, w.box, bind[0], action, x, y, false))
	}

	full := f1Run(t, w.admin, w.editor, w.box, bind[0], "add", target, "doc.kind:drawing", false)
	if r := f1Result(t, full); r["ok"] != true || r["v"].(map[string]any)["changed"] != float64(1) {
		t.Fatalf("add: %v", r)
	}
	var raw []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT client FROM events WHERE type = 'node.tagged' AND node_id = $1`, target).Scan(&raw); err != nil ||
		!strings.Contains(string(raw), full["id"].(string)) {
		t.Fatalf("node.tagged cause: %s %v", raw, err)
	}
	if r := run(w.editor, "add", target, "doc.kind:drawing"); r["ok"] != true || r["v"].(map[string]any)["changed"] != float64(0) {
		t.Fatalf("add again: %v", r)
	}
	f1Refused(t, "outside the only-list", run(w.editor, "add", target, "project.phase:x"), "forbidden", "")
	f1Refused(t, "viewer", run(w.viewer, "add", target, "doc.kind:x"), "forbidden", "the person running this action can't tag that")
	missing := run(w.editor, "add", uuid.NewString(), "doc.kind:x")
	if got := run(w.editor, "add", w.hiddenFile, "doc.kind:x"); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("hidden: %v, missing: %v", got, missing)
	}
	l := run(w.editor, "list", target, "")
	if tags := l["v"].(map[string]any)["tags"].([]any); len(tags) != 1 || tags[0].(map[string]any)["tag"] != "doc.kind:drawing" {
		t.Fatalf("list: %v", l)
	}
	if got := run(w.editor, "list", w.hiddenFile, ""); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("list hidden: %v", got)
	}
	// Preview: planned, not written.
	pv := f1Run(t, w.admin, w.editor, w.box, bind[0], "remove", target, "doc.kind:drawing", true)
	if plan, _ := pv["plan"].(map[string]any); plan == nil || plan["sentence"] != "This will remove tags from an item." {
		t.Fatalf("preview: %v", pv)
	}
	if r := run(w.editor, "remove", target, "doc.kind:drawing"); r["ok"] != true || r["v"].(map[string]any)["changed"] != float64(1) {
		t.Fatalf("remove: %v", r)
	}
	// Suggest: as the editor, the hidden folders are no evidence.
	s := run(w.editor, "suggest", target, "")
	if s["ok"] != true || strings.Contains(fmt.Sprint(s["v"]), "secret") {
		t.Fatalf("suggest as the person: %v", s)
	}
	// As the viewer (who reads R1 and R2), they are: the test can see.
	if s := run(w.viewer, "suggest", target, ""); s["ok"] != true || !strings.Contains(fmt.Sprint(s["v"]), "doc.kind:secret") {
		t.Fatalf("suggest as the viewer: %v", s)
	}
	pv = f1Run(t, w.admin, w.editor, w.box, bind[0], "suggest", "plan:1", "", true)
	f1Refused(t, "suggest a planned item", f1Result(t, pv), "not_found", "")
}

const linkerSrc = f1Header + `
return drive.script {
  api = 1, title = "Linker",
  rights = { { "drive.read", "binding" }, { "links.create", "binding", { "view", "upload" } } },
  actions = {
    make = { label = "Make", who = who, form = form, run = function(ctx) return try(drive.links.create, ctx.input.x, { mode = ctx.input.y }) end },
    pw = { label = "Pw", who = who, form = form, run = function(ctx) return try(drive.links.create, ctx.input.x, { mode = "view", password = "secret1" }) end },
    list = { label = "List", who = who, form = form, run = function(ctx) return try(drive.links.list, ctx.input.x) end },
    revoke = { label = "Revoke", who = who, form = form, run = function(ctx) return try(drive.links.revoke, ctx.input.x) end },
  },
}`

// Links (spec S-26): made only where the person could make that link;
// the script's own; listed and revoked only by it; attributed to the
// script and, through the cause, the person.
func TestScriptsLinks(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	for _, c := range []*client{w.editor, w.viewer} {
		w.admin.ok("PATCH", "/api/v1/admin/users/"+c.user["id"].(string), map[string]any{"capabilities": map[string]any{"public_links": true, "upload_links": false}})
	}
	// The editor shares the box as a manager.
	shareWith(w.admin, w.box, w.editor, "manager")
	_, bind := bindScript(t, w.admin, "linker", linkerSrc, w.box, w.hidden)
	run := func(c *client, action, x, y string) map[string]any {
		return f1Result(t, f1Run(t, w.admin, c, w.box, bind[0], action, x, y, false))
	}
	full := f1Run(t, w.admin, w.editor, w.box, bind[0], "make", w.file, "view", false)
	made := f1Result(t, full)
	// The link's id, never its address (external review 2026-11, A).
	if made["ok"] != true || made["v"].(map[string]any)["id"] == nil || made["v"].(map[string]any)["url"] != nil {
		t.Fatalf("make: %v", made)
	}
	linkID := made["v"].(map[string]any)["id"].(string)
	var actor string
	var raw []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT actor_id::text, client FROM events WHERE type = 'link.created' AND data->>'link_id' = $1`, linkID).Scan(&actor, &raw); err != nil {
		t.Fatal(err)
	}
	if actor == w.editor.user["id"] || !strings.Contains(string(raw), w.editor.user["id"].(string)) || !strings.Contains(string(raw), full["id"].(string)) {
		t.Fatalf("link.created: actor %s client %s", actor, raw)
	}
	f1Refused(t, "viewer", run(w.viewer, "make", w.file, "view"), "forbidden", "the person running this action can't make that link")
	f1Refused(t, "no upload capability", run(w.editor, "make", w.dest, "upload"), "forbidden", "the person running this action can't make that link")
	f1Refused(t, "outside the only-list", run(w.editor, "make", w.file, "download"), "forbidden", "")
	f1Refused(t, "a password", run(w.editor, "pw", w.file, ""), "invalid", "")
	missing := run(w.editor, "make", uuid.NewString(), "view")
	if got := run(w.editor, "make", w.hiddenFile, "view"); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("hidden: %v, missing: %v", got, missing)
	}

	// Someone else's link: not listed, not revoked (the same not_found).
	other := w.admin.expect(201, "POST", "/api/v1/nodes/"+w.file+"/links", map[string]any{"mode": "view"})["id"].(string)
	l := run(w.editor, "list", w.file, "")
	if links := l["v"].(map[string]any)["links"].([]any); len(links) != 1 || links[0].(map[string]any)["id"] != linkID {
		t.Fatalf("list: %v", l)
	}
	f1Refused(t, "list as a viewer", run(w.viewer, "list", w.file, ""), "forbidden", "")
	if got := run(w.editor, "revoke", other, ""); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("revoke another's: %v", got)
	}
	if got := run(w.editor, "revoke", uuid.NewString(), ""); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("revoke a missing one: %v", got)
	}
	f1Refused(t, "revoke as a viewer", run(w.viewer, "revoke", linkID, ""), "forbidden", "the person running this action can't revoke that link")

	// Preview: a planned link, no row.
	var before int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM share_links`).Scan(&before)
	pv := f1Run(t, w.admin, w.editor, w.box, bind[0], "make", w.dest, "view", true)
	if r := f1Result(t, pv); r["ok"] != true || r["v"].(map[string]any)["url"] != nil {
		t.Fatalf("preview: %v", pv)
	}
	var after int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM share_links`).Scan(&after)
	if after != before {
		t.Fatal("a preview made a link")
	}
	if r := run(w.editor, "revoke", linkID, ""); r["ok"] != true {
		t.Fatalf("revoke: %v", r)
	}
	var revoked bool
	if err := e.pool.QueryRow(e.ctx, `SELECT revoked_at IS NOT NULL FROM share_links WHERE id = $1`, linkID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("revoked: %v %v", revoked, err)
	}
}

const dbSrc = f1Header + `
local spec = {
  schema_sql = "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT; INSERT INTO floor VALUES ('1', 'Ground');",
  statements = { { name = "rename_floor", sql = "UPDATE floor SET name = :name WHERE id = :id" } },
  operations = { { name = "rename", params = { "id", "name" }, steps = { { statement = "rename_floor" } } } },
}
local bad = {
  statements = { { name = "rename_floor", sql = "UPDATE floor SET name = :name WHERE id = :id" } },
  operations = { { name = "rename", params = { "id", "name" }, steps = { { statement = "nope" } } } },
}
return drive.script {
  api = 1, title = "Databaser",
  rights = { { "drive.read", "binding" }, { "db.read", "binding" }, { "db.create", "binding" } },
  actions = {
    create = { label = "Create", who = who, form = form, run = function(ctx) return try(drive.db.create, ctx.input.x, ctx.input.y, spec) end },
    bad = { label = "Bad", who = who, form = form, run = function(ctx) return try(drive.db.create, ctx.input.x, ctx.input.y, bad) end },
    query = { label = "Query", who = who, form = form, run = function(ctx) return try(drive.db.query, ctx.input.x, ctx.input.y) end },
    param = { label = "Param", who = who, form = form, run = function(ctx)
      return try(drive.db.query, ctx.input.x, "SELECT name FROM floor WHERE id = :id", { id = ctx.input.y }) end },
    chain = { label = "Chain", who = who, form = form, run = function(ctx)
      local d = drive.db.create(ctx.input.x, ctx.input.y, spec)
      return try(drive.db.query, d.id, "SELECT 1") end },
  },
}`

// drive.db.create (with operations, S-27) and drive.db.query (the read rule
// first).
func TestScriptsDB(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	f1Databases(t, e)
	// A folder where they are only a viewer (elsewhere in the box a member
	// may add items).
	ro := w.admin.mkdir(w.box, "Read only")
	w.admin.ok("PATCH", "/api/v1/nodes/"+ro, map[string]any{"restricted": true})
	shareWith(w.admin, ro, w.viewer, "viewer")
	_, bind := bindScript(t, w.admin, "databaser", dbSrc, w.box, w.hidden, ro)
	run := func(c *client, action, x, y string) map[string]any {
		return f1Result(t, f1Run(t, w.admin, c, w.box, bind[0], action, x, y, false))
	}
	// Preview: planned, nothing made; a query of the planned one refuses.
	pv := f1Run(t, w.admin, w.editor, w.box, bind[0], "chain", w.dest, "floors.sqlite", true)
	if plan, _ := pv["plan"].(map[string]any); plan == nil || plan["sentence"] != "This will create a database." {
		t.Fatalf("preview: %v", pv)
	}
	f1Refused(t, "query a planned database", f1Result(t, pv), "invalid", "a planned item has no content yet")
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM nodes WHERE name = 'floors.sqlite'`).Scan(&n)
	if n != 0 {
		t.Fatal("a preview made a database")
	}

	full := f1Run(t, w.admin, w.editor, w.box, bind[0], "create", w.dest, "floors.sqlite", false)
	made := f1Result(t, full)
	if made["ok"] != true {
		t.Fatalf("create: %v", made)
	}
	db := made["v"].(map[string]any)["id"].(string)
	var ops int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM database_registered_operations WHERE node_id = $1`, db).Scan(&ops)
	if ops != 1 {
		t.Fatalf("operations registered: %d", ops)
	}
	var raw []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT client FROM events WHERE type = 'file.created' AND node_id = $1`, db).Scan(&raw); err != nil ||
		!strings.Contains(string(raw), full["id"].(string)) {
		t.Fatalf("file.created cause: %s %v", raw, err)
	}
	f1Refused(t, "taken", run(w.editor, "create", w.dest, "floors.sqlite"), "conflict", "")
	f1Refused(t, "a bad operation", run(w.editor, "bad", w.dest, "bad.sqlite"), "invalid", "")
	f1Refused(t, "not a database name", run(w.editor, "create", w.dest, "floors.txt"), "invalid", "")
	f1Refused(t, "viewer", run(w.viewer, "create", ro, "v.sqlite"), "forbidden", "the person running this action can't create a database there")
	missing := run(w.editor, "create", uuid.NewString(), "m.sqlite")
	if got := run(w.editor, "create", w.hidden, "m.sqlite"); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("hidden parent: %v, missing: %v", got, missing)
	}

	// Query: the viewer reads it; params; writes refused by the drive.
	q := run(w.viewer, "query", db, "SELECT id, name FROM floor")
	if q["ok"] != true || fmt.Sprint(q["v"].(map[string]any)["rows"]) != "[[1 Ground]]" {
		t.Fatalf("query: %v", q)
	}
	if q := run(w.viewer, "param", db, "1"); q["ok"] != true || fmt.Sprint(q["v"].(map[string]any)["rows"]) != "[[Ground]]" {
		t.Fatalf("param: %v", q)
	}
	if q := run(w.editor, "query", db, "DELETE FROM floor"); q["ok"] != false {
		t.Fatalf("a write through query: %v", q)
	}
	hiddenDB := createDB(w.admin, w.hidden, "h.sqlite")["node_id"].(string)
	missingQ := run(w.editor, "query", uuid.NewString(), "SELECT 1")
	if got := run(w.editor, "query", hiddenDB, "SELECT 1"); got["code"] != "not_found" || got["message"] != missingQ["message"] {
		t.Fatalf("hidden database: %v, missing: %v", got, missingQ)
	}
	// The admin (who reads it) gets it: the hidden answer was the caller rule.
	if got := run(w.admin, "query", hiddenDB, "SELECT 1"); got["ok"] != true {
		t.Fatalf("admin query: %v", got)
	}
}

// The HTTP create takes operations too (S-27), all or nothing.
func TestDatabaseCreateWithOperations(t *testing.T) {
	e := setup(t, "")
	f1Databases(t, e)
	a := e.as(admin)
	f := a.mkdir(a.root(), "Avengers Tower")
	st := []map[string]any{{"name": "rename_floor", "sql": "UPDATE floor SET name = :name WHERE id = :id"}}
	schema := "CREATE TABLE floor (id TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT;"
	a.expect(422, "POST", "/api/v1/nodes/"+f+"/databases", map[string]any{"name": "a.sqlite", "schema_sql": schema, "statements": st,
		"operations": []map[string]any{{"name": "rename", "params": []string{"id", "name"}, "steps": []map[string]any{{"statement": "nope"}}}}})
	if n := list(a.ok("GET", "/api/v1/nodes/"+f+"/children", nil)); len(n) != 0 {
		t.Fatalf("a refused create left %v", n)
	}
	info := a.expect(201, "POST", "/api/v1/nodes/"+f+"/databases", map[string]any{"name": "a.sqlite", "schema_sql": schema, "statements": st,
		"operations": []map[string]any{{"name": "rename", "params": []string{"id", "name"}, "steps": []map[string]any{{"statement": "rename_floor"}}}}})
	if ops, _ := info["operations"].([]any); len(ops) != 1 {
		t.Fatalf("operations: %v", info["operations"])
	}
}

const readerSrc = f1Header + `
return drive.script {
  api = 1, title = "Reader",
  rights = { { "drive.read", "binding" }, { "search", "binding" } },
  actions = {
    text = { label = "Text", who = who, form = form, run = function(ctx) return try(drive.files.text, ctx.input.x, { max_bytes = tonumber(ctx.input.y) }) end },
    versions = { label = "Versions", who = who, form = form, run = function(ctx) return try(drive.files.versions, ctx.input.x) end },
    search = { label = "Search", who = who, form = form, run = function(ctx)
      local o = {}
      if ctx.input.y ~= "" then o = { folder = ctx.input.y } end
      return try(drive.search, ctx.input.x, o) end },
  },
}`

func f1Names(r map[string]any) []string {
	var out []string
	if r["ok"] != true {
		return []string{fmt.Sprint(r)}
	}
	for _, it := range r["v"].(map[string]any)["items"].([]any) {
		out = append(out, it.(map[string]any)["path"].(string))
	}
	return out
}

// files.text, files.versions and search: the read rule first; search finds
// only what both the script and the person could find, without counts.
func TestScriptsReads(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	a := w.admin
	a.upload(w.src, "vibranium plan.txt", "text/plain", []byte("vibranium shield plan"))
	a.upload(w.hidden, "vibranium secret.txt", "text/plain", []byte("vibranium secret"))
	outside := a.mkdir(a.root(), "Elsewhere")
	a.upload(outside, "vibranium elsewhere.txt", "text/plain", []byte("vibranium elsewhere"))
	_, bind := bindScript(t, a, "reader", readerSrc, w.box, w.hidden)
	run := func(c *client, action, x, y string) map[string]any {
		return f1Result(t, f1Run(t, a, c, w.box, bind[0], action, x, y, false))
	}

	// Search: the editor finds only what they could; one who reads Hidden
	// finds both; nothing outside the binding; no counts.
	s := run(w.editor, "search", "vibranium", "")
	if got := f1Names(s); len(got) != 1 || got[0] != "Src/vibranium plan.txt" {
		t.Fatalf("editor search: %v", s)
	}
	if len(s["v"].(map[string]any)) != 1 {
		t.Fatalf("search answers more than items: %v", s["v"])
	}
	shareWith(a, w.hidden, w.viewer, "viewer")
	if got := f1Names(run(w.viewer, "search", "vibranium", "")); len(got) != 2 {
		t.Fatalf("search by one who reads Hidden: %v", got)
	}
	missing := run(w.editor, "search", "vibranium", uuid.NewString())
	if got := run(w.editor, "search", "vibranium", w.hidden); got["code"] != "not_found" || got["message"] != missing["message"] {
		t.Fatalf("search a hidden folder: %v, missing: %v", got, missing)
	}
	if got := run(w.editor, "search", "vibranium", outside); got["code"] != "not_found" {
		t.Fatalf("search outside: %v", got)
	}
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'search.performed'`).Scan(&n)
	if n != 0 {
		t.Fatalf("a script's search left %d search.performed events", n)
	}

	// Versions and text: hidden is missing.
	vs := run(w.viewer, "versions", w.file, "")
	if vs["ok"] != true || len(vs["v"].([]any)) < 1 {
		t.Fatalf("versions: %v", vs)
	}
	for _, act := range []string{"versions", "text"} {
		m := run(w.editor, act, uuid.NewString(), "")
		if got := run(w.editor, act, w.hiddenFile, ""); got["code"] != "not_found" || got["message"] != m["message"] {
			t.Fatalf("%s hidden: %v, missing: %v", act, got, m)
		}
	}
	tx := run(w.viewer, "text", w.file, "")
	if tx["ok"] != true {
		t.Fatalf("text: %v", tx)
	}
	f1Refused(t, "text of a folder", run(w.viewer, "text", w.src, ""), "invalid", "only a file has text")
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'file.previewed'`).Scan(&n)
	if n != 0 {
		t.Fatalf("a script's read left %d file.previewed events", n)
	}
}

const storeSrc = f1Header + `
return drive.script {
  api = 1, title = "Rememberer",
  rights = { { "drive.read", "binding" }, { "store", "binding" } },
  actions = {
    set = { label = "Set", who = who, form = form, run = function(ctx) return try(drive.store.set, ctx.input.x, { v = ctx.input.y }) end },
    get = { label = "Get", who = who, form = form, run = function(ctx) return try(drive.store.get, ctx.input.x) end },
    del = { label = "Del", who = who, form = form, run = function(ctx) return try(drive.store.delete, ctx.input.x) end },
    list = { label = "List", who = who, form = form, run = function(ctx) return try(drive.store.list, { prefix = ctx.input.x }) end },
    big = { label = "Big", who = who, form = form, run = function(ctx) return try(drive.store.set, "big", string.rep("x", 70000)) end },
    fill = { label = "Fill", who = who, form = form, run = function(ctx)
      local from = tonumber(ctx.input.x)
      for i = from, from + 69 do
        local r = try(drive.store.set, "k" .. i, i)
        if not r.ok then return { at = i, code = r.code } end
      end
      return { at = 0 } end },
    setget = { label = "SetGet", who = who, form = form, run = function(ctx)
      drive.store.set(ctx.input.x, { v = ctx.input.y })
      return try(drive.store.get, ctx.input.x) end },
  },
}`

// drive.store (S-18): per binding, Write on the bound folder to change it
// in a click run, quotas, previews see their planned values, admins read
// and clear it, no events.
func TestScriptsStore(t *testing.T) {
	w := newF1Tower(t, "")
	e := w.e
	a := w.admin
	_, bind := bindScript(t, a, "rememberer", storeSrc, w.box)
	run := func(c *client, action, x, y string) map[string]any {
		return f1Result(t, f1Run(t, a, c, w.box, bind[0], action, x, y, false))
	}
	var mark int64
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&mark)

	if r := run(w.editor, "set", "floor", "ground"); r["ok"] != true {
		t.Fatalf("set: %v", r)
	}
	// Another person's run reads it; they may not change it (no Write on
	// the bound folder).
	if r := run(w.viewer, "get", "floor", ""); r["ok"] != true || fmt.Sprint(r["v"]) != "map[v:ground]" {
		t.Fatalf("get: %v", r)
	}
	f1Refused(t, "viewer set", run(w.viewer, "set", "floor", "x"), "forbidden", "the person running this action can't change what this script remembers here")
	f1Refused(t, "viewer delete", run(w.viewer, "del", "floor", ""), "forbidden", "the person running this action can't change what this script remembers here")
	if r := run(w.viewer, "get", "nothing", ""); r["ok"] != true || r["v"] != nil {
		t.Fatalf("get missing: %v", r)
	}
	f1Refused(t, "bad key", run(w.editor, "get", "a b", ""), "invalid", "")
	f1Refused(t, "too big", run(w.editor, "big", "", ""), "quota", "")
	l := run(w.viewer, "list", "fl", "")
	if items := l["v"].([]any); len(items) != 1 || items[0].(map[string]any)["key"] != "floor" {
		t.Fatalf("list: %v", l)
	}

	// Preview: get sees the planned value; nothing is written.
	pv := f1Run(t, a, w.editor, w.box, bind[0], "setget", "planned", "p", true)
	if r := f1Result(t, pv); r["ok"] != true || fmt.Sprint(r["v"]) != "map[v:p]" {
		t.Fatalf("preview: %v", pv)
	}
	if plan, _ := pv["plan"].(map[string]any); plan == nil || plan["sentence"] != "This will remember a value." {
		t.Fatalf("preview plan: %v", pv["plan"])
	}
	if r := run(w.editor, "get", "planned", ""); r["v"] != nil {
		t.Fatalf("a preview wrote: %v", r)
	}

	// Quotas: 128 keys ("floor" and 127 more; a run writes at most 100).
	if r := run(w.editor, "fill", "1", ""); r["at"] != float64(0) {
		t.Fatalf("fill: %v", r)
	}
	if r := run(w.editor, "fill", "71", ""); r["at"] != float64(128) || r["code"] != "quota" {
		t.Fatalf("fill: %v", r)
	}

	// Admins read and clear it; no one else.
	st := a.ok("GET", "/api/v1/admin/script-bindings/"+bind[0]+"/store", nil)
	if keys := st["keys"].([]any); len(keys) != 128 || st["limit"] != float64(256<<10) {
		t.Fatalf("admin store: %d keys, %v", len(keys), st["limit"])
	}
	w.editor.expect(403, "GET", "/api/v1/admin/script-bindings/"+bind[0]+"/store", nil)
	a.expect(404, "GET", "/api/v1/admin/script-bindings/"+uuid.NewString()+"/store", nil)
	a.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+bind[0]+"/store/floor", nil)
	a.expect(404, "DELETE", "/api/v1/admin/script-bindings/"+bind[0]+"/store/floor", nil)
	if r := run(w.editor, "del", "k1", ""); r["ok"] != true || r["v"] != true {
		t.Fatalf("delete: %v", r)
	}
	if r := run(w.editor, "del", "k1", ""); r["ok"] != true || r["v"] != false {
		t.Fatalf("delete again: %v", r)
	}
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE seq > $1 AND type NOT IN ('script.run_started')`, mark).Scan(&n)
	if n != 0 {
		t.Fatalf("the store wrote %d events", n)
	}
}
