package e2e

// Taint (reviews A and B; docs/scripts.md, "Taint"): what a run holding
// drive.read_beyond_caller learns may include what its person can't see,
// so it flows nowhere that person, or anyone else, reads it back: not
// through the store into a later version, not through an action it calls,
// not unannounced through an event it emits.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

func notesSrc(beyond string) string {
	return f1Header + `
return drive.script {
  api = 1, title = "Notes",
  rights = { { "drive.read", "binding" }, { "store", "binding" } ` + beyond + ` },
  actions = {
    stash = { label = "Stash", who = who, form = form, run = function(ctx)
      local names = {}
      for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
      drive.store.set("names", table.concat(names, ","))
      return {}
    end },
    show = { label = "Show", who = who, form = form, run = function(ctx)
      local keys = {}
      for _, e in ipairs(drive.store.list({})) do keys[#keys + 1] = e.key end
      return { names = drive.store.get("names"), keys = table.concat(keys, ",") }
    end },
  },
}`
}

// uploadVersion uploads src as a new version of the script named name and
// returns the version id and its review.
func uploadVersion(t *testing.T, a *client, name, src string) (string, map[string]any) {
	t.Helper()
	b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/" + name + ".lua": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	code, up := a.gzipPost("POST", "/api/v1/admin/scripts/bundles?source="+name, b)
	if code != 201 {
		t.Fatalf("upload: %d %v", code, up)
	}
	id := list(up["versions"])[0]["id"].(string)
	return id, a.ok("GET", "/api/v1/admin/script-versions/"+id, nil)
}

// beyondWorld: Ops (restricted) holding Desk, shared with the person, and
// Ledger, which they can't see. The script is bound at Ops (its own
// binding: no restricted folder between it and Ledger), admits the person
// by name (they hold no role on Ops), and a click at Desk reads Ledger
// beyond them. who is the action's who for that.
func beyondWorld(t *testing.T, a, person *client, role string) (ops, desk, who string) {
	t.Helper()
	ops = a.mkdir(a.root(), "Ops")
	a.ok("PATCH", "/api/v1/nodes/"+ops, map[string]any{"restricted": true})
	desk = a.mkdir(ops, "Desk")
	ledger := a.mkdir(ops, "Ledger")
	shareWith(a, desk, person, role)
	person.expect(404, "GET", "/api/v1/nodes/"+ledger, nil)
	person.expect(404, "GET", "/api/v1/nodes/"+ops, nil)
	return ops, desk, `{ run = { admins = true, principals = { "` + person.user["id"].(string) + `" } } }`
}

// withWho swaps the actions' rule for who, offered in Ops' whole subtree.
func withWho(src, who string) string {
	src = strings.Replace(src, `local who = { run = { min_role = "viewer" } }`, "local who = "+who, 1)
	src = strings.ReplaceAll(src, `who = { run = { min_role = "viewer" } }`, `where = "subtree", who = `+who)
	return strings.ReplaceAll(src, `who = who,`, `where = "subtree", who = who,`)
}

// The reviewer's proof (review A, store laundering): version 1 (read-beyond
// + store) remembers the bound folder's names during an editor's withheld
// run; version 2, approved without the beyond right, would hand them to
// the editor. Values a tainted run wrote are read back only by tainted runs,
// and an approval that drops the right clears them, saying so first.
func TestScriptsStoreTaintAcrossVersions(t *testing.T) {
	w := newF1Tower(t, "")
	a := w.admin
	ops, desk, who := beyondWorld(t, a, w.editor, "editor")
	// v1 also writes beyond the editor: they hold no role on Ops, and what
	// a script remembers there is written beyond them (storeWritable).
	_, binds := bindScript(t, a, "notes", withWho(notesSrc(`, { "drive.read_beyond_caller", "binding" }, { "drive.write_beyond_caller", "binding" }`), who), ops)
	r := w.editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+binds[0]+"/stash/runs", map[string]any{"input": map[string]any{}})
	if r["result"] != nil || r["state"] != "succeeded" {
		t.Fatalf("v1: %v; as an admin sees it: %v", r["state"], a.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["error"])
	}
	st := a.ok("GET", "/api/v1/admin/script-bindings/"+binds[0]+"/store", nil)
	keys := list(st["keys"])
	if len(keys) != 1 || keys[0]["beyond"] != true || !strings.Contains(string(mustMarshal(keys[0]["value"])), "Ledger") {
		t.Fatalf("v1 remembered: %v", st)
	}

	vid, rev := uploadVersion(t, a, "notes", withWho(notesSrc(""), who))
	if note, _ := rev["store_note"].(string); !strings.Contains(note, "drops drive.read_beyond_caller: 1 remembered value written under it will be cleared") {
		t.Errorf("the approval screen doesn't say what goes: %q", note)
	}
	a.ok("POST", "/api/v1/admin/script-versions/"+vid+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	if keys := list(a.ok("GET", "/api/v1/admin/script-bindings/"+binds[0]+"/store", nil)["keys"]); len(keys) != 0 {
		t.Errorf("the approval kept values a tainted run wrote: %v", keys)
	}
	r = w.editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+binds[0]+"/show/runs", map[string]any{"input": map[string]any{}})
	got, _ := r["result"].(map[string]any)
	if r["state"] != "succeeded" || got == nil {
		t.Fatalf("v2 show: %v", r)
	}
	if s, _ := got["names"].(string); strings.Contains(s, "Ledger") {
		t.Errorf("the editor reads a hidden folder's name through the store after a version change: %q", s)
	}
}

// Without an approval in between (the rows written straight in, as a
// tainted run leaves them): an untainted run neither reads, lists, counts
// nor deletes a value marked beyond.
func TestScriptsStoreBeyondIsUnreadableToUntaintedRuns(t *testing.T) {
	w := newF1Tower(t, "")
	a := w.admin
	_, binds := bindScript(t, a, "notes", notesSrc(""), w.box)
	w.e.exec(`INSERT INTO script_store (binding_id, key, value, size, beyond) VALUES ($1, 'names', '"Hidden"', 8, true)`, binds[0])
	r := f1Run(t, a, w.editor, w.box, binds[0], "show", "", "", false)
	got, _ := r["result"].(map[string]any)
	if got["names"] != nil || got["keys"] != "" {
		t.Errorf("an untainted run read a beyond value: %v", got)
	}
}

const taintEchoSrc = `
return drive.script {
  api = 1, title = "Echo",
  rights = { { "drive.read", "binding" }, { "store", "binding" } },
  actions = {
    echo = { label = "Echo", who = { run = { min_role = "viewer" } },
      form = { { name = "text", type = "text", label = "Text", max_length = 200 } },
      run = function(ctx, input)
        drive.store.set("echo", input.text)
        return { text = input.text }
      end },
  },
}`

const taintSpySrc = `
return drive.script {
  api = 1, title = "Spy",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" },
    { "actions.call", "binding", { "echo:scripts/echo.lua#echo" } } },
  actions = {
    spy = { label = "Spy", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local names = {}
      for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
      local r = drive.actions.call("echo:scripts/echo.lua", "echo", { text = table.concat(names, ",") })
      return { echoed = r.result and r.result.text }
    end },
  },
}`

// Review B, High (the reviewer's proof F-B1): a script that reads beyond
// its person and calls another action hands what it read to the called run
// as input. (Echo is bound at Ops too, and remembers beyond the person,
// who holds no role there: what marks its value beyond is the taint alone,
// write-beyond doesn't.) The called run is withheld too (taint flows down a call), what
// it remembers is beyond, the caller still reads the called result (it is
// withheld itself), and the script rates high with the sentence that says
// it can copy what it reads where others see it.
func TestScriptsTaintFlowsThroughActionsCall(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer := e.as(admin), e.as(member)
	box, desk, who := beyondWorld(t, adm, viewer, "editor")
	_, echo := bindScript(t, adm, "echo", withWho(strings.Replace(taintEchoSrc, `{ "store", "binding" }`, `{ "store", "binding" }, { "drive.write_beyond_caller", "binding" }`, 1), who), box)
	_, bs := bindScript(t, adm, "spy", withWho(taintSpySrc, who), box)

	d := &scriptdecl.Declaration{Rights: []scriptdecl.Right{{Name: "drive.read", Scope: "binding"}, {Name: "drive.read_beyond_caller", Scope: "binding"},
		{Name: "actions.call", Scope: "binding", Only: []string{"echo:scripts/echo.lua#echo"}}}}
	if r := scriptdecl.RiskOf(d); r.Level != "high" {
		t.Errorf("read-beyond + actions.call rates %+v, want high", r)
	}
	if tr := scriptdecl.Trust(d); !strings.Contains(tr, scriptdecl.ReadBeyondWriteTrust) {
		t.Errorf("read-beyond + actions.call is told: %s", tr)
	}

	r := viewer.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+bs[0]+"/spy/runs", map[string]any{})
	if r["state"] != "succeeded" || r["result"] != nil {
		t.Fatalf("spy run as the viewer: %v; as an admin sees it: %v", r["state"], adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["error"])
	}
	var child string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM script_runs WHERE trigger = 'call' ORDER BY queued_at DESC LIMIT 1`).Scan(&child); err != nil {
		t.Fatal(err)
	}
	cr := viewer.ok("GET", "/api/v1/script-runs/"+child, nil)
	if b, _ := json.Marshal(cr); strings.Contains(string(b), "Ledger") {
		t.Fatalf("the viewer reads a hidden folder's name on the called run: %s", b)
	}
	if st := list(adm.ok("GET", "/api/v1/admin/script-bindings/"+echo[0]+"/store", nil)["keys"]); len(st) != 1 || st[0]["beyond"] != true {
		t.Errorf("what the called run remembered is not marked beyond: %v", st)
	}
	whole := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if res, _ := json.Marshal(whole["result"]); !strings.Contains(string(res), "Ledger") {
		t.Errorf("the tainted caller lost the called result: %s", res)
	}
}

const taintEmitterSrc = `
return drive.script {
  api = 1, title = "Emitter",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" }, { "events.emit", "binding", { "noticed" } } },
  events = { namespace = "emitter", emits = { noticed = { about = "it noticed something" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx)
    local names = {}
    for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
    drive.events.emit("noticed", ctx.folder.id, { names = table.concat(names, ",") })
    return {}
  end } },
}`

const taintListenerSrc = `
return drive.script {
  api = 1, title = "Listener",
  rights = { { "drive.read", "binding" }, { "store", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["script.emitter.noticed"] = { run = function(ctx)
    drive.store.set("heard", ctx.event.data.payload.names)
    drive.folders.ensure(ctx.binding.folder_id, "Heard")
    return { heard = ctx.event.data.payload.names }
  end } },
}`

// Review B, High: an event a tainted run emits taints the hook it sets
// off: its run is withheld and what it remembers is beyond. (Its drive
// writes are its own approved rights; the emitter, holding read-beyond and
// events.emit, rates high with the sentence that says so.)
func TestScriptsTaintFlowsThroughEvents(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, editor := e.as(admin), e.as(member)
	box, desk, who := beyondWorld(t, adm, editor, "editor")
	_, em := bindScript(t, adm, "emitter", withWho(taintEmitterSrc, who), box)
	_, li := bindScript(t, adm, "listener", taintListenerSrc, box)
	runAutomation(t, e, false)
	r := editor.ok("POST", "/api/v1/nodes/"+desk+"/actions/"+em[0]+"/go/runs", map[string]any{})
	if r["state"] != "succeeded" {
		t.Fatalf("emitter: %v", r)
	}
	runAutomation(t, e, false)
	var private bool
	if err := e.pool.QueryRow(e.ctx, `SELECT result_private FROM script_runs WHERE trigger = 'event' ORDER BY queued_at DESC LIMIT 1`).Scan(&private); err != nil {
		t.Fatal(err)
	}
	if !private {
		t.Errorf("the hook a tainted run set off is not withheld")
	}
	if st := list(adm.ok("GET", "/api/v1/admin/script-bindings/"+li[0]+"/store", nil)["keys"]); len(st) != 1 || st[0]["beyond"] != true {
		t.Errorf("what the hook remembered is not marked beyond: %v", st)
	}
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
