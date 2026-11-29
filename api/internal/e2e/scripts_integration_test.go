package e2e

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Scripting v2 integration: what lies BETWEEN the workstreams F1 (the
// operations), F2 (automation), F3 (composition) and the foundation, which
// no single team could test because the other's code was not there yet.
// Each test names the teams it joins.

// setSlots replaces the env's scripts with ones holding n run slots (and
// automation slots aut), keeping the runner and limits.
func setSlots(e *env, n, aut int) {
	old := e.svc.Scripts
	e.svc.Scripts = core.NewScripts(core.ScriptsConfig{Runner: old.Runner, Limits: old.Limits, Slots: n,
		QueueWait: 200 * time.Millisecond, Automation: old.Automation, Parts: old.Parts})
	if aut > 0 {
		e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: aut, HookAttempts: 3}
		e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true
	}
}

// F3 x foundation (slots): a called action's worker takes a run slot of its
// own, so live workers never exceed the slots (docs/scripts.md, "Memory").
// With one slot, the caller holds it and its call is refused unavailable;
// with two, the call runs.
func TestScriptsCallTakesASlot(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm := e.as(admin)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	bindScript(t, adm, "peek", peekSrc, box) // the callee may call peek: bound first
	bindScript(t, adm, "callee", calleeSrc, box)
	_, bc := bindScript(t, adm, "caller", callerSrc, box)
	call := func() map[string]any {
		t.Helper()
		r := adm.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/call/runs",
			map[string]any{"input": map[string]any{"target": "callee:scripts/callee.lua", "action": "go"}})
		if r["state"] != "succeeded" {
			t.Fatalf("call: %v", r)
		}
		return r["result"].(map[string]any)
	}
	setSlots(e, 1, 0)
	if r := call(); r["ok"] != false || r["code"] != "unavailable" {
		t.Fatalf("a call with the caller holding the only slot: %v", r)
	}
	setSlots(e, 2, 0)
	if r := call(); r["ok"] != true {
		t.Fatalf("a call with a slot free: %v", r)
	}
}

// ---- F3's two caller checks in actions.call and people fields (gap h) ----

const pickerSrc = `
return drive.script {
  api = 1, title = "Picker",
  rights = { { "drive.read", "binding" } },
  actions = { pick = { label = "Pick", who = { run = { min_role = "viewer" } },
    form = { { name = "team", type = "people", label = "Team", max = 3 } },
    run = function(ctx, input) return { n = #input.team } end } },
}`

// F3's peopleExist: a people field takes only people. A script's identity
// is never one: it is a service (kind), and, should one ever be stored as
// a person, it is still refused (the NOT EXISTS on scripts). Both clauses
// are pinned here; a person passes.
func TestScriptsPeopleFieldRefusesScriptIdentities(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, viewer, "viewer")
	sid, b := bindScript(t, adm, "picker", pickerSrc, box)
	principal := adm.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["principal"].(map[string]any)["id"].(string)
	run := func(ids ...string) (int, string) {
		t.Helper()
		code, body, _ := viewer.do("POST", "/api/v1/nodes/"+box+"/actions/"+b[0]+"/pick/runs", map[string]any{"input": map[string]any{"team": ids}})
		return code, string(body)
	}
	if code, body := run(adm.user["id"].(string)); code != 200 {
		t.Fatalf("a person: %d %s", code, body)
	}
	missing, _ := run(uuid.NewString())
	for _, kind := range []string{"service", "person"} {
		e.exec(`UPDATE users SET kind = $2 WHERE id = $1`, principal, kind)
		code, body := run(principal)
		if code != 422 || !strings.Contains(body, "pick people from the list") || code != missing {
			t.Fatalf("the script's identity (stored as %s) picked: %d %s", kind, code, body)
		}
	}
	e.exec(`UPDATE users SET kind = 'service' WHERE id = $1`, principal)
}

// F3's actionsCall checks the calling script may reach the folder it calls
// on (in its right's scope, readable by its identity) before the person
// check: a folder the person reads but the caller's binding doesn't cover,
// or one its identity can't read, is one not_found, even where the target
// is bound.
func TestScriptsCallChecksTheCallersReach(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, person := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, person, "editor")
	wing := adm.mkdir(tower, "Wing")
	vault := adm.mkdir(wing, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	shareWith(adm, vault, person, "editor") // the person reads Vault; the caller's identity doesn't
	other := adm.mkdir(tower, "Other")
	bindScript(t, adm, "peek", peekSrc, tower)
	// The callee is bound (its action admits each) on all three folders.
	bindScript(t, adm, "callee", calleeSrc, wing, vault, other)
	// Bound without the override: the caller's binding doesn't cross Vault
	// (review 2, High 2 part 1), so its identity can't read there.
	cid, _ := bindScript(t, adm, "caller", callerSrc)
	bc := []string{bindPlain(t, adm, cid, wing)}
	call := func(folder string) map[string]any {
		t.Helper()
		r := person.ok("POST", "/api/v1/nodes/"+wing+"/actions/"+bc[0]+"/call/runs",
			map[string]any{"input": map[string]any{"target": "callee:scripts/callee.lua", "action": "go", "folder": folder}})
		if r["state"] != "succeeded" {
			t.Fatalf("call: %v", r)
		}
		return r["result"].(map[string]any)
	}
	if r := call(wing); r["ok"] != true {
		t.Fatalf("on its own folder: %v", r)
	}
	person.ok("GET", "/api/v1/nodes/"+other, nil)
	person.ok("GET", "/api/v1/nodes/"+vault, nil)
	for name, f := range map[string]string{"outside its binding": other, "its identity can't read": vault} {
		if r := call(f); r["ok"] != false || r["code"] != "not_found" {
			t.Fatalf("a folder %s: %v", name, r)
		}
	}
}

// ---- F1's tags.list and store quota (gap i) ----

const tagListSrc = `
return drive.script {
  api = 1, title = "Tag lister",
  rights = { { "drive.read", "binding" } },
  actions = { list = { label = "List", who = { run = { min_role = "viewer" } },
    form = { { name = "x", type = "text", label = "x", max_length = 100 } },
    run = function(ctx, input)
      local ok, v = pcall(drive.tags.list, input.x)
      if ok then return { ok = true, v = v } end
      return { ok = false, code = v.code }
    end } },
}`

// F1's drive.tags.list where the script's identity sees a tag the person
// does not reach: a tag on a folder hidden from the person, inherited by an
// item they read through a grant below it. The item is missing to their
// run (every folder from the binding down must be theirs), whatever the
// identity reads; an admin's run lists the inherited tag with no origin.
// For an item the person does reach, the run lists exactly their own tags.
// (The drive's effective tags don't depend on who reads them, so the
// person/identity intersection in opTagsList removes nothing today; it is
// kept as a guard.)
func TestScriptsTagsListAsThePerson(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, viewer, "viewer")
	vault := adm.mkdir(tower, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	adm.ok("POST", "/api/v1/nodes/"+vault+"/tags", map[string]any{"add": []string{"project.phase:vault"}})
	room := adm.mkdir(vault, "Room")
	shareWith(adm, room, viewer, "viewer")
	file := adm.upload(room, "plan.txt", "text/plain", []byte("plan"))["id"].(string)
	adm.ok("POST", "/api/v1/nodes/"+file+"/tags", map[string]any{"add": []string{"doc.kind:plan"}})
	open := adm.mkdir(tower, "Open")
	adm.ok("POST", "/api/v1/nodes/"+open+"/tags", map[string]any{"add": []string{"project.phase:design"}})
	mine := adm.upload(open, "notes.txt", "text/plain", []byte("notes"))["id"].(string)
	viewer.expect(404, "GET", "/api/v1/nodes/"+vault, nil)
	viewer.ok("GET", "/api/v1/nodes/"+file, nil)
	_, b := bindScript(t, adm, "lister", tagListSrc, tower, vault)
	run := func(c *client, id string) map[string]any {
		t.Helper()
		r := c.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+b[0]+"/list/runs", map[string]any{"input": map[string]any{"x": id}})
		return adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["result"].(map[string]any)
	}
	// Under a folder hidden from the viewer: missing, as a random id.
	if r := run(viewer, file); r["ok"] != false || r["code"] != "not_found" {
		t.Fatalf("an item under a hidden folder: %v", r)
	}
	// The admin reads it all: both tags, the inherited one marked, no origin.
	r := run(adm, file)
	got, _ := json.Marshal(r["v"])
	if !strings.Contains(string(got), `"tag":"project.phase:vault"`) || !strings.Contains(string(got), `"inherited":true`) ||
		strings.Contains(string(got), vault) || strings.Contains(string(got), "Vault") {
		t.Fatalf("admin's list: %s", got)
	}
	// The viewer's list of their own item is their own GET /tags, tag for tag.
	r = run(viewer, mine)
	var own []string
	for _, tg := range list(viewer.ok("GET", "/api/v1/nodes/"+mine+"/tags", nil)["tags"]) {
		own = append(own, fmt.Sprint(tg["tag"]))
	}
	var listed []string
	for _, tg := range r["v"].(map[string]any)["tags"].([]any) {
		listed = append(listed, fmt.Sprint(tg.(map[string]any)["tag"]))
	}
	if strings.Join(listed, ",") != strings.Join(own, ",") || len(own) != 1 {
		t.Fatalf("the viewer's list %v, their own tags %v", listed, own)
	}
}

const quotaSrc = `
return drive.script {
  api = 1, title = "Hoarder",
  rights = { { "drive.read", "binding" }, { "store", "binding" } },
  actions = { fill = { label = "Fill", who = { run = { min_role = "editor" } }, run = function(ctx)
    local v = string.rep("x", 60000)
    for i = 1, 4 do drive.store.set("k" .. i, v) end
    local ok, e = pcall(drive.store.set, "k5", v)
    local ok2, e2 = pcall(drive.store.set, "k1", string.rep("y", 50000))
    local ok3 = pcall(drive.store.set, "small", "z")
    return { fifth = ok and "ok" or e.code, smaller = ok2 and "ok" or e2.code, small = ok3 }
  end } },
}`

// F1's store: 256 KiB of encoded values per binding in total, besides the
// 64 KiB per value and 128 keys F1 tested. Four values of about 60 KB fit;
// a fifth is quota; replacing a value counts the new size, not both.
func TestScriptsStoreTotalQuota(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm := e.as(admin)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	_, b := bindScript(t, adm, "hoarder", quotaSrc, tower)
	r := adm.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+b[0]+"/fill/runs", map[string]any{"input": map[string]any{}})
	res, _ := r["result"].(map[string]any)
	if r["state"] != "succeeded" || res["fifth"] != "quota" || res["smaller"] != "ok" || res["small"] != true {
		t.Fatalf("store quota: %v %v", r["state"], res)
	}
	var total int
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(sum(size), 0) FROM script_store WHERE binding_id = $1`, b[0]).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > 256<<10 || total < 4*50000 {
		t.Fatalf("stored %d bytes", total)
	}
}

// ---- The validate route in two worlds (gap f) ----

const pickSrc = `
return drive.script {
  api = 1, title = "Pick",
  rights = { { "drive.read", "binding" } },
  actions = { pick = { label = "Pick", who = { run = { min_role = "viewer" } },
    steps = { { title = "Where and who", fields = {
      { name = "home", type = "folder", label = "Under Team", under = "Team/*" },
      { name = "any", type = "folder", label = "Anywhere" },
      { name = "who", type = "people", label = "Who", max = 2 } } } },
    run = function(ctx, input) return {} end } },
}`

// F3's validate route (POST .../validate), as F2's and F1's tests treat
// every route: in two worlds that differ only in what the person can't
// read (the restricted folder's name, Team or Elsewhere, and whether the
// person picked is a disabled one or one who never existed), every per-field answer is
// the same, and validating leaves no event (R1). The folder field's
// "under" is matched on what the person reads, never on the hidden name.
func TestScriptsNonInterferenceValidate(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, viewer, "editor")
	team := adm.mkdir(tower, "Team")
	adm.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	inner := adm.mkdir(team, "Inner")
	shareWith(adm, inner, viewer, "editor") // opens Inner, never Team
	open := adm.mkdir(tower, "Open")
	_, b := bindScript(t, adm, "pick", pickSrc, tower)
	ben := e.as(member2).user["id"].(string)
	e.exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, ben)
	base := "/api/v1/nodes/" + tower + "/actions/" + b[0] + "/pick/validate"
	inputs := []map[string]any{
		{"home": inner}, {"home": team}, {"home": open}, {"any": team}, {"any": inner}, {"any": open},
		{"who": []string{"PERSON"}}, {"who": []string{uuid.NewString()}},
	}
	world := func(name string, disabled bool) []string {
		e.exec(`UPDATE nodes SET name = $2 WHERE id = $1`, team, name)
		gone := uuid.NewString() // a person who never existed
		if disabled {
			gone = ben // a disabled one
		}
		var mark int64
		_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&mark)
		var out []string
		for _, in := range inputs {
			if w, ok := in["who"].([]string); ok && w[0] == "PERSON" {
				in = map[string]any{"who": []string{gone}}
			}
			code, body, _ := viewer.do("POST", base, map[string]any{"input": in})
			s := strings.NewReplacer(team, "<id>", inner, "<id>", open, "<open>", gone, "<id>").Replace(string(body))
			out = append(out, fmt.Sprintf("%v -> %d %s", in, code, niUUID.ReplaceAllString(s, "<id>")))
		}
		if n := countRows(t, e, `SELECT count(*) FROM events WHERE seq > $1`, mark); n != 0 {
			t.Fatalf("validating left %d events", n)
		}
		return out
	}
	a := world("Team", true)
	b2 := world("Elsewhere", false)
	for i := range a {
		x := strings.SplitN(a[i], " -> ", 2)[1]
		y := strings.SplitN(b2[i], " -> ", 2)[1]
		if x != y {
			t.Errorf("the worlds differ for %v:\n  Team, disabled:     %s\n  Elsewhere, missing: %s", inputs[i], x, y)
		}
	}
	// The worlds are told apart where the person may read: Open is accepted.
	if !strings.Contains(a[5], `"ok":true`) {
		t.Fatalf("a folder the person reads: %s", a[5])
	}
}

// ---- F3 x F2: actions.call and custom events in one chain (gap b) ----

const relaySrc = `
return drive.script {
  api = 1, title = "Relay",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "pinged" } } },
  events = { namespace = "relay", emits = { pinged = { about = "the relay was called" } } },
  actions = { relay = { label = "Relay", who = { run = { min_role = "viewer", automations = true } }, run = function(ctx)
    drive.events.emit("pinged", ctx.folder.id, { depth = ctx.run.depth })
    return { depth = ctx.run.depth, person = ctx.caller ~= nil }
  end } },
}`

const looperSrc = `
return drive.script {
  api = 1, title = "Looper",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "relay:scripts/relay.lua#relay" } } },
  actions = { start = { label = "Start", who = { run = { min_role = "viewer" } }, run = function(ctx)
    return drive.actions.call("relay:scripts/relay.lua", "relay", {}).result
  end } },
  on = { ["script.relay.pinged"] = { reentrant = true, max_repeats = 3, run = function(ctx) -- may come back (lineage): the depth limit stops it
    return drive.actions.call("relay:scripts/relay.lua", "relay", {}).result
  end } },
}`

// A calls B; B announces an event; A's hook on it calls B again; and so on.
// The loop is built from both mechanisms (F3's synchronous call, F2's
// asynchronous event) and shares one chain: depths 0..4 run, the run that
// would be depth 5 is recorded skipped (chain_limit), the chain says
// limited "depth", and nothing runs after. The person running it is the
// clicker for the click and the action it called (depths 0, 1), and nobody
// from the first hook on (depth 2+): those runs, and their writes, carry no
// person, and the clicker can read only the first two run records.
func TestScriptsCallAndEventLoop(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	setSlots(e, 3, 2) // a hook that calls an action holds two of automation's slots
	adm, editor := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, editor, "editor")
	bindScript(t, adm, "relay", relaySrc, tower)
	_, lb := bindScript(t, adm, "looper", looperSrc, tower)
	runAutomation(t, e, false)

	run := editor.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+lb[0]+"/start/runs", map[string]any{"input": map[string]any{}})
	if run["state"] != "succeeded" {
		t.Fatalf("start: %v", run)
	}
	runAutomation(t, e, false)
	var chain string
	if err := e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE id = $1`, run["id"]).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	c := adm.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	var got []string
	for _, r := range list(c["runs"]) {
		got = append(got, fmt.Sprintf("%v:%v@%v", r["trigger"], r["state"], r["depth"]))
	}
	want := []string{"click:succeeded@0", "call:succeeded@1", "event:succeeded@2", "call:succeeded@3", "event:failed@4", "call:skipped@5"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("chain runs:\n  got  %s\n  want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
	ch := c["chain"].(map[string]any)
	if ch["limited"] != "depth" || ch["root_kind"] != "click" || ch["max_depth"].(float64) != 4 {
		t.Fatalf("chain: %v", ch)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state IN ('queued', 'running')`); n != 0 {
		t.Fatalf("%d deliveries left", n)
	}
	// Who: the clicker for depths 0 and 1, nobody after.
	type rr struct {
		id     string
		person bool
	}
	var runs []rr
	rows, err := e.pool.Query(e.ctx, `SELECT id::text, caller_id IS NOT NULL FROM script_runs WHERE chain_id = $1`, chain)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var x rr
		if err := rows.Scan(&x.id, &x.person); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, x)
	}
	rows.Close()
	persons := 0
	for _, x := range runs {
		code, _, _ := editor.do("GET", "/api/v1/script-runs/"+x.id, nil)
		adm.ok("GET", "/api/v1/script-runs/"+x.id, nil)
		if x.person {
			persons++
			if code != 200 {
				t.Errorf("the clicker can't read their run %s: %d", x.id, code)
			}
		} else if code != 404 {
			t.Errorf("the clicker reads a run with no person (%s): %d", x.id, code)
		}
	}
	if persons != 2 {
		t.Fatalf("%d runs for the clicker, want the click and its call", persons)
	}
	// Writes (the announcements) on behalf of the clicker: only depth 0-1.
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type = 'script.relay.pinged' AND client->'cause'->>'on_behalf_of' IS NOT NULL
		AND (client->'cause'->>'depth')::int > 1`); n != 0 {
		t.Fatalf("%d announcements past the first hook on behalf of the clicker", n)
	}
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type = 'script.relay.pinged' AND (client->'cause'->>'depth')::int = 1
		AND client->'cause'->>'on_behalf_of' = $1`, editor.user["id"]); n != 1 {
		t.Fatalf("the called action's announcement on behalf of the clicker: %d", n)
	}
	// The graph shows the loop: looper calls relay, relay emits, looper subscribes.
	g, _ := json.Marshal(adm.ok("GET", "/api/v1/admin/scripts/graph", nil))
	for _, want := range []string{`"kind":"calls"`, `"kind":"emits","to":"event:script.relay.pinged"`, `"from":"event:script.relay.pinged"`} {
		if !strings.Contains(string(g), want) {
			t.Errorf("graph lacks %s: %s", want, g)
		}
	}
}

// ---- F0/F3 previews of F1 writes, F2's emit and F3's call (gap c) ----

const makerSrc = `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "events.emit", "binding", { "made" } } },
  events = { namespace = "maker", emits = { made = { about = "the maker made a folder" } } },
  actions = { make = { label = "Make", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local f = drive.folders.ensure(ctx.folder.id, "Made by the maker")
    drive.events.emit("made", f.id, { n = 1 })
    return { id = f.id }
  end } },
}`

const listenerSrc = `
return drive.script {
  api = 1, title = "Listener",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = {
    ["script.planner.planned"] = { run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Heard planned") end },
    ["script.maker.made"] = { run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Heard made") end },
    ["node.tagged"] = { run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Heard tagged") end },
  },
}`

const plannerSrc = `
return drive.script {
  api = 1, title = "Planner",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.rename", "binding" }, { "drive.move", "binding" },
    { "tags.write", "binding", { "doc.kind" } }, { "links.create", "binding", { "view" } }, { "store", "binding" },
    { "events.emit", "binding", { "planned" } }, { "actions.call", "binding", { "maker:scripts/maker.lua#make" } } },
  events = { namespace = "planner", emits = { planned = { about = "the planner planned" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "editor" } }, run = function(ctx)
    local f = drive.folders.ensure(ctx.folder.id, "Planned")
    local g = drive.folders.ensure(f.id, "Inner")
    local h = drive.folders.ensure(ctx.folder.id, "Shelf")
    local in_planned = #drive.nodes.list(f.id).items
    drive.tags.add({ f.id }, { "doc.kind:plan" })
    local l = drive.links.create(f.id, { mode = "view" })
    drive.nodes.rename(g.id, "Inner two")
    drive.nodes.move(g.id, h.id)
    drive.store.set("last", f.id)
    drive.events.emit("planned", f.id, { n = 1 })
    local c = drive.actions.call("maker:scripts/maker.lua", "make", {})
    local tagged_called = pcall(drive.tags.add, { c.result.id }, { "doc.kind:made" })
    return { f = f.id, stored = drive.store.get("last"), in_planned = in_planned, in_shelf = #drive.nodes.list(h.id).items, link = l.id ~= nil,
      called = c.result and c.result.id, tagged_called = tagged_called }
  end } },
}`

// A preview of every kind of write in one run: F1's (tags, link, rename,
// move, store), F2's emit, F3's call (whose own writes and emit are planned
// too) makes nothing anyone can observe: no event, no delivery, no hook
// run, no store value, no link, no folder. Placeholders flow from one
// operation to the next (the folder it plans is listed with what it plans
// in it, tagged, linked, announced, remembered; a planned folder is renamed
// and moved into another planned one; the called action's planned folder
// comes back as its own placeholder, renamed into the caller's call, never
// the caller's "plan:1", and isn't the caller's to act on). A preview's
// listing doesn't follow planned moves (the shelf lists empty until the
// real run): a preview shows less, never more. The real run then does all
// of it, and the hooks react.
func TestScriptsPreviewMakesNothingObservable(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, editor := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, editor, "manager") // links.create: a manager's
	bindScript(t, adm, "maker", makerSrc, tower)
	bindScript(t, adm, "listener", listenerSrc, tower)
	_, pb := bindScript(t, adm, "planner", plannerSrc, tower)
	runAutomation(t, e, false)
	var mark int64
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&mark)
	counts := func() string {
		return fmt.Sprint(
			countRows(t, e, `SELECT count(*) FROM events WHERE seq > $1`, mark),
			countRows(t, e, `SELECT count(*) FROM script_deliveries`),
			countRows(t, e, `SELECT count(*) FROM script_store`),
			countRows(t, e, `SELECT count(*) FROM share_links`),
			countRows(t, e, `SELECT count(*) FROM nodes WHERE name IN ('Planned', 'Shelf', 'Made by the maker', 'Heard planned', 'Heard made', 'Heard tagged')`),
			countRows(t, e, `SELECT count(*) FROM script_runs WHERE NOT dry_run`),
			countRows(t, e, `SELECT count(*) FROM script_chains`))
	}
	before := counts()

	pv := editor.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+pb[0]+"/go/runs", map[string]any{"input": map[string]any{}, "preview": true})
	if pv["state"] != "succeeded" {
		t.Fatalf("preview: %v", adm.ok("GET", "/api/v1/script-runs/"+pv["id"].(string), nil)["error"])
	}
	res := pv["result"].(map[string]any)
	if res["f"] != "plan:1" || res["stored"] != "plan:1" || res["in_planned"] != float64(1) || res["link"] != true ||
		!regexp.MustCompile(`^plan:\d+~1$`).MatchString(fmt.Sprint(res["called"])) || res["tagged_called"] != false {
		t.Fatalf("placeholders didn't flow: %v", res)
	}
	plan := pv["plan"].(map[string]any)
	ops := map[string]int{}
	via := 0
	for _, it := range list(plan["items"]) {
		ops[fmt.Sprint(it["op"])]++
		if it["via"] == "maker:scripts/maker.lua#make" {
			via++
		}
	}
	for _, op := range []string{"drive.folders.ensure", "drive.tags.add", "drive.links.create", "drive.nodes.rename", "drive.nodes.move",
		"drive.store.set", "drive.events.emit"} {
		if ops[op] == 0 {
			t.Errorf("the plan has no %s: %v", op, plan["items"])
		}
	}
	if via != 2 {
		t.Errorf("the called action's ensure and emit are not in the plan via it: %v", plan["items"])
	}
	runAutomation(t, e, false)
	if after := counts(); after != before {
		t.Fatalf("a preview left something (events deliveries store links folders runs chains): %s, was %s", after, before)
	}

	// The real run: everything happens, and the hooks hear it.
	r := editor.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+pb[0]+"/go/runs", map[string]any{"input": map[string]any{}})
	if res := r["result"].(map[string]any); r["state"] != "succeeded" || res["in_shelf"] != float64(1) || res["tagged_called"] != true {
		t.Fatalf("run: %v", r)
	}
	runAutomation(t, e, false)
	for _, name := range []string{"Heard planned", "Heard made", "Heard tagged"} {
		if countRows(t, e, `SELECT count(*) FROM nodes WHERE name = $1 AND parent_id = $2`, name, tower) != 1 {
			t.Errorf("the listener did not hear: %s", name)
		}
	}
}

// ---- F1 writes setting off F2 hooks (gap d) ----

const selfTaggerSrc = `
return drive.script {
  api = 1, title = "Self tagger",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "tags.write", "binding", { "doc.kind" } } },
  actions = { tag = { label = "Tag", who = { run = { min_role = "editor" } },
    form = { { name = "x", type = "text", label = "x", max_length = 100 } },
    run = function(ctx, input) return drive.tags.add({ input.x }, { "doc.kind:plan" }) end } },
  on = { ["node.tagged"] = { REENTRANT run = function(ctx)
    local f = drive.folders.ensure(ctx.binding.folder_id, "Loop " .. ctx.run.depth)
    drive.tags.add({ f.id }, { "doc.kind:loop" })
  end } },
}`

const tagWatcherSrc = `
return drive.script {
  api = 1, title = "Tag watcher",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["node.tagged"] = { run = function(ctx) return { depth = ctx.run.depth, caller = ctx.caller ~= nil } end } },
}`

// A script's F1 write (a tag) is an event with the run as its cause; F2's
// hooks join the run's chain one level down, with no person. The script
// that wrote it is not set off by its own write unless its hook says
// reentrant; then the loop shares the chain's budget with the click and
// stops at the depth limit, visibly.
func TestScriptsHooksOnScriptWrites(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, editor := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, editor, "editor")
	plan := adm.upload(tower, "plan.txt", "text/plain", []byte("plan"))["id"].(string)
	_, sb := bindScript(t, adm, "selftagger", strings.Replace(selfTaggerSrc, "REENTRANT", "", 1), tower)
	_, wb := bindScript(t, adm, "tagwatcher", tagWatcherSrc, tower)
	runAutomation(t, e, false)

	r := editor.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+sb[0]+"/tag/runs", map[string]any{"input": map[string]any{"x": plan}})
	if r["state"] != "succeeded" {
		t.Fatalf("tag: %v", r)
	}
	runAutomation(t, e, false)
	var chain string
	_ = e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&chain)
	// The watcher ran in the click's chain at depth 1, with no person; the
	// tagger's own hook did not run (its own write).
	var wchain, res string
	var caller *string
	if err := e.pool.QueryRow(e.ctx, `SELECT chain_id::text, result::text, caller_id::text FROM script_runs WHERE binding_id = $1`, wb[0]).
		Scan(&wchain, &res, &caller); err != nil {
		t.Fatal(err)
	}
	if wchain != chain || !strings.Contains(res, `"depth": 1`) || !strings.Contains(res, `"caller": false`) || caller != nil {
		t.Fatalf("the watcher: chain %s (click's %s), result %s, caller %v", wchain, chain, res, caller)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_runs WHERE binding_id = $1 AND trigger = 'event'`, sb[0]); n != 0 {
		t.Fatalf("the tagger was set off by its own write %d times", n)
	}
	if n := countRows(t, e, `SELECT skipped_self FROM script_subscriptions WHERE binding_id = $1`, sb[0]); n != 1 {
		t.Fatalf("skipped_self: %d", n)
	}
	var cause string
	_ = e.pool.QueryRow(e.ctx, `SELECT client->'cause'::text FROM events WHERE type = 'node.tagged' AND node_id = $1`, plan).Scan(&cause)
	if !strings.Contains(cause, r["id"].(string)) || !strings.Contains(cause, chain) {
		t.Fatalf("the tag's cause: %s", cause)
	}

	// Reentrant: its own writes set it off, down the same chain, until the
	// depth limit; the watcher's runs share the chain's run budget.
	adm.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+wb[0], nil)
	adm.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+sb[0], nil)
	_, sb = bindScript(t, adm, "selftagger", strings.Replace(selfTaggerSrc, "REENTRANT", "reentrant = true, max_repeats = 3,", 1), tower)
	runAutomation(t, e, false)
	plan2 := adm.upload(tower, "plan2.txt", "text/plain", []byte("plan"))["id"].(string)
	r = editor.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+sb[0]+"/tag/runs", map[string]any{"input": map[string]any{"x": plan2}})
	runAutomation(t, e, false)
	_ = e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&chain)
	c := adm.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	var got []string
	for _, x := range list(c["runs"]) {
		got = append(got, fmt.Sprintf("%v@%v", x["state"], x["depth"]))
	}
	if strings.Join(got, " ") != "succeeded@0 succeeded@1 succeeded@2 succeeded@3 succeeded@4 skipped@5" {
		t.Fatalf("reentrant chain: %v", got)
	}
	if ch := c["chain"].(map[string]any); ch["limited"] != "depth" || ch["writes"].(float64) < 9 {
		t.Fatalf("chain: %v", ch)
	}
}

// ---- F1's operations in runs with no person (F2), gap a ----

const noPersonSrc = `
local function try(f, ...)
  local ok, v = pcall(f, ...)
  if ok then return { ok = true, v = v } end
  return { ok = false, code = type(v) == "table" and v.code or tostring(v) }
end
return drive.script {
  api = 1, title = "Night shift",
  rights = { { "drive.read", "binding" }, { "search", "binding" }, { "db.read", "binding" }, { "drive.create", "binding" },
    { "drive.rename", "binding" }, { "drive.move", "binding" }, { "drive.trash", "binding" },
    { "tags.write", "binding", { "doc.kind" } }, { "links.create", "binding", { "view" } }, { "store", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Inbox" }, run = function(ctx)
    local R = {}
    R.text = try(drive.files.text, "DOC", {})
    R.versions = try(drive.files.versions, "DOC")
    R.tags = try(drive.tags.list, "DOC")
    R.suggest = try(drive.tags.suggest, "DOC")
    R.search = try(drive.search, "notes", {})
    R.query = try(drive.db.query, "DB", "SELECT count(*) AS n FROM sqlite_master")
    R.vault_text = try(drive.files.text, "VAULTDOC", {})
    R.hidden_text = try(drive.files.text, "HIDDENDOC", {})
    R.hidden_tag = try(drive.tags.add, { "HIDDENDOC" }, { "doc.kind:x" })
    R.tag = try(drive.tags.add, { "DOC" }, { "doc.kind:hooked" })
    R.unlisted_tag = try(drive.tags.add, { "DOC" }, { "project.phase:x" })
    local f = drive.folders.ensure(ctx.binding.folder_id, "Hook made")
    R.rename = try(drive.nodes.rename, f.id, "Hook renamed")
    R.move = try(drive.nodes.move, f.id, "OPEN")
    R.link = try(drive.links.create, f.id, { mode = "view" })
    R.links = try(drive.links.list, f.id)
    R.store = try(drive.store.set, "k", "v")
    R.storeget = try(drive.store.get, "k")
    R.trash = try(drive.nodes.trash, f.id)
    R.dbcreate = try(drive.db.create, "OPEN", "x.sqlite", { schema_sql = "CREATE TABLE t (a)" })
    return R
  end } },
}`

// F1's reads and writes in a hook (F2): no person, so the script acts as
// itself within its approved rights and scope, with no caller filter (it
// reads what its identity reads, here a restricted folder it is bound at,
// which the person whose change set it off can't see), refused as missing
// where its identity can't reach, refused outside its only-lists and
// rights; its reads leave no trace (R1), its writes carry no person, and
// its record is admins' only.
func TestScriptsHookUsesOperations(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	f1Databases(t, e)
	adm, editor := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, editor, "editor")
	inbox := adm.mkdir(tower, "Inbox")
	open := adm.mkdir(tower, "Open")
	doc := adm.upload(open, "notes.txt", "text/plain", []byte("tower notes"))["id"].(string)
	db := createDB(adm, open, "todo.sqlite")["node_id"].(string)
	vault := adm.mkdir(tower, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	vaultDoc := adm.upload(vault, "vault notes.txt", "text/plain", []byte("vault notes"))["id"].(string)
	hidden := adm.mkdir(tower, "Hidden")
	adm.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
	hiddenDoc := adm.upload(hidden, "hidden.txt", "text/plain", []byte("hidden"))["id"].(string)
	editor.expect(404, "GET", "/api/v1/nodes/"+vaultDoc, nil)
	src := strings.NewReplacer(`"DOC"`, `"`+doc+`"`, `"DB"`, `"`+db+`"`, `"VAULTDOC"`, `"`+vaultDoc+`"`, `"HIDDENDOC"`, `"`+hiddenDoc+`"`,
		`"OPEN"`, `"`+open+`"`).Replace(noPersonSrc)
	// The tower bound without the override (the admin manages the tower,
	// not Vault or Hidden): its binding crosses neither (review 2, High 2
	// part 1); Vault is bound on its own.
	shareWith(adm, tower, adm, "manager")
	sid, bv := bindScript(t, adm, "nightshift", src, vault)
	b := []string{bindPlain(t, adm, sid, tower), bv[0]}
	runAutomation(t, e, false)
	var mark int64
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&mark)

	editor.mkdir(inbox, "Mark 42")
	runAutomation(t, e, false)
	var runID string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM script_runs WHERE binding_id = $1 AND trigger = 'event'`, b[0]).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	run := adm.ok("GET", "/api/v1/script-runs/"+runID, nil)
	if run["state"] != "succeeded" || run["caller"] != nil {
		t.Fatalf("hook run: %v %v %v", run["state"], run["caller"], run["error"])
	}
	R := run["result"].(map[string]any)
	for _, k := range []string{"text", "versions", "tags", "suggest", "search", "query", "tag", "rename", "move", "link", "links",
		"store", "storeget", "trash"} {
		if r, _ := R[k].(map[string]any); r == nil || r["ok"] != true {
			t.Errorf("%s: %v", k, R[k])
		}
	}
	// vault_text: the vault binding's grant lets the identity read the
	// vault, but a hook of the tower's binding reads only through its own
	// binding (review B), so the vault reads as missing, as Hidden does.
	for k, code := range map[string]string{"vault_text": "not_found", "hidden_text": "not_found", "hidden_tag": "not_found", "unlisted_tag": "forbidden", "dbcreate": "forbidden"} {
		if r, _ := R[k].(map[string]any); r == nil || r["ok"] != false || r["code"] != code {
			t.Errorf("%s: want %s, got %v", k, code, R[k])
		}
	}
	// Its record is admins' only, even for the person whose change set it off.
	editor.expect(404, "GET", "/api/v1/script-runs/"+runID, nil)
	// Its reads left nothing; its writes carry the script and no person.
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE seq > $1 AND type IN ('file.previewed', 'search.performed', 'folder.listed')`, mark); n != 0 {
		t.Fatalf("the hook's reads left %d events", n)
	}
	rows, err := e.pool.Query(e.ctx, `SELECT type, client->'cause'->>'kind', client->'cause'->>'on_behalf_of' FROM events
		WHERE seq > $1 AND client->'cause'->>'run_id' = $2`, mark, runID)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for rows.Next() {
		var typ, kind string
		var onBehalf *string
		_ = rows.Scan(&typ, &kind, &onBehalf)
		if kind != "script" || onBehalf != nil {
			t.Errorf("%s: cause %s on behalf of %v", typ, kind, onBehalf)
		}
		types = append(types, typ)
	}
	rows.Close()
	for _, want := range []string{"node.tagged", "folder.created", "node.renamed", "node.moved", "link.created", "node.trashed"} {
		if !strings.Contains(strings.Join(types, " "), want) {
			t.Errorf("no %s from the hook: %v", want, types)
		}
	}
}
