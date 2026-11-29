package e2e

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Workstream F2's part of the non-interference harness: drive.events.emit
// is a write (its control below), and hooks get their own two worlds
// (TestScriptsNonInterferenceAutomation): a run with no person acts as the
// script alone, so the worlds differ in a restricted item the script's
// identity reads, not in what a clicker sees.

func init() {
	for _, t := range []string{"script.namespace_claimed", "script.delivery_dead", "script.delivery_retried", "script.delivery_skipped"} {
		niRegisterEventType(t, "admin")
	}
	niRegisterControlDecl(`events = { namespace = "probe", emits = { noticed = { about = "the probe noticed Team" } } }`)
	niRegisterControl("emit", []string{"drive.events.emit"},
		[]string{`{ "events.emit", "binding", { "noticed" } }`, `{ "drive.write_beyond_caller", "binding" }`},
		`act(function(ctx) if team(ctx) then drive.events.emit("noticed", ctx.binding.folder_id, { n = 1 }) end return {} end)`)
	// Integration (F0 placeholders x F2): announced on a folder the run makes,
	// so its preview announces on a placeholder.
	niRegisterControl("emit_planned", []string{"drive.events.emit"},
		[]string{`{ "drive.create", "binding" }`, `{ "events.emit", "binding", { "noticed" } }`, `{ "drive.write_beyond_caller", "binding" }`},
		`act(function(ctx) if team(ctx) then
		  local f = drive.folders.ensure(ctx.binding.folder_id, "Noticed")
		  drive.events.emit("noticed", f.id, { n = 1 }) end return {} end)`)
}

// automationOn turns hooks and schedules on for this test's service.
func automationOn(e *env) {
	e.svc.Scripts.Automation = core.AutomationConfig{On: true, Slots: 2, HookAttempts: 3}
	e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true
}

// runAutomation passes every event to the dispatcher and runs every
// delivery due; with retries, a delivery waiting out its backoff is due at
// once, so it runs until it succeeds or is dead.
func runAutomation(t *testing.T, e *env, retries bool) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); ; {
		if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
			t.Fatal(err)
		}
		if retries {
			e.exec(`UPDATE script_deliveries SET next_at = now() WHERE state = 'queued'`)
		}
		ran, err := e.svc.RunDueDeliveries(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var behind bool
		if err := e.pool.QueryRow(e.ctx, `SELECT coalesce((SELECT seq FROM outbox_cursors WHERE name = 'scripts'), 0) < coalesce((SELECT max(seq) FROM events), 0)`).Scan(&behind); err != nil {
			t.Fatal(err)
		}
		if ran == 0 && !behind {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("automation did not settle")
		}
		if ran == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// The hooks: each is bound at Team (restricted; a run reads through its
// own binding only, review B) and set off by a folder made there, and
// turns "is Plans in Team" into something an observer might see.
var niHooks = map[string]string{
	"outcome":  `if seen() then error("seen") end`,
	"failcode": `if seen() then std.fail("seen", "it is there") end`,
	"timeout":  `if seen() then while true do end end`,
	"quota":    `if seen() then while true do drive.nodes.get(ctx.binding.folder_id) end end`,
	"log":      `if seen() then for i = 1, 40 do log.info("line " .. i) end end`,
	"result":   `if seen() then return { s = string.rep("x", 60000) } end`,
	// F1's reads (integration of F1 with F2): each read runs in both worlds,
	// as the script alone, and must leave nothing (R1); its outcome then
	// branches on Team as the others do.
	"f1_text": `local f = drive.nodes.find(ctx.binding.folder_id, "team.txt")
	  local t, v = drive.files.text(f.id, {}), drive.files.versions(f.id)
	  if seen() then return { n = #t.text + #v } end`,
	"f1_search": `local r = drive.search("team", {}) if seen() then error("seen " .. #r.items) end`,
	"f1_tags": `local f = drive.nodes.find(ctx.binding.folder_id, "team.txt")
	  local l, s = drive.tags.list(f.id), drive.tags.suggest(f.id)
	  if seen() then std.fail("seen", "tags " .. #l.tags .. #s) end`,
	"f1_db": `local r = drive.db.query(drive.nodes.find(ctx.binding.folder_id, "team.sqlite").id, "SELECT count(*) AS n FROM sqlite_master")
	  if seen() then error("seen " .. #r.rows) end`,
	"f1_store": `local v, l = drive.store.get("k"), drive.store.list({}) if seen() then for i = 1, 40 do log.info("line " .. i) end end`,
	"f1_links": `local l = drive.links.list(ctx.binding.folder_id) if seen() then error("seen " .. #l.links) end`,
}

// niHookReadRights: what the read hooks need besides drive.read.
const niHookReadRights = `, { "search", "binding" }, { "db.read", "binding" }, { "store", "binding" }, { "links.create", "binding", { "view" } }`

// niHookControls: F1's writes, made by a hook only where Team holds Plans;
// the harness must tell each apart. A hook bound at Team writes only
// inside Team (its own binding, review B), so each acts in Team/Out, a
// folder shared with the manager directly (an observer sees it, nothing
// else of Team), on a folder the hook makes in both worlds, which the
// reset takes away. drive.store.set is not here: no channel this harness
// reads shows the store; TestScriptsNonInterferenceStore reads it through
// another person's run.
var niHookControls = map[string][2]string{
	"f1_tags": {`local f = drive.folders.ensure(out(), "Hooked") if seen() then drive.tags.add({ f.id }, { "f1.control" }) end`,
		`, { "drive.create", "binding" }, { "tags.write", "binding", { "f1" } }`},
	"f1_rename": {`local f = drive.folders.ensure(out(), "Hooked") if seen() then drive.nodes.rename(f.id, "Rehooked") end`,
		`, { "drive.create", "binding" }, { "drive.rename", "binding" }`},
	"f1_move": {`local f = drive.folders.ensure(out(), "Hooked") if seen() then drive.nodes.move(f.id, ctx.binding.folder_id) end`,
		`, { "drive.create", "binding" }, { "drive.move", "binding" }`},
	"f1_trash": {`local f = drive.folders.ensure(out(), "Hooked") if seen() then drive.nodes.trash(f.id) end`,
		`, { "drive.create", "binding" }, { "drive.trash", "binding" }`},
	"f1_link": {`local f = drive.folders.ensure(out(), "Hooked") if seen() then drive.links.create(f.id, { mode = "view" }) end`,
		`, { "drive.create", "binding" }, { "links.create", "binding", { "view" } }`},
}

func niHookScript(body string, rights ...string) string {
	return `
return drive.script {
  api = 1, title = "Hook probe",
  rights = { { "drive.read", "binding" } ` + strings.Join(rights, "") + ` },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    local function seen() return drive.nodes.find(ctx.binding.folder_id, "Plans") ~= nil end
    local function out() return drive.nodes.find(ctx.binding.folder_id, "Out").id end
    do ` + body + ` end
    return {}
  end } },
}`
}

// hookPair: in each world (Plans in Team, or not), a folder made in Team
// sets the hooks off; then everything each observer reads.
func (h *ni) hookPair(plans string) (diffs []string, written [2][]string) {
	return h.triggerPair(plans, func() { h.admin.mkdir(h.x, "Drop") })
}

// triggerPair is hookPair with what sets the hooks off given (a folder
// made, a schedule's tick); ignore: event types written alike in both
// worlds by design (an announcer's own event).
func (h *ni) triggerPair(plans string, fire func(), ignore ...string) (diffs []string, written [2][]string) {
	var snaps [2]map[string]string
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	for i, there := range []bool{true, false} {
		name := "Plans"
		if !there {
			name = "Notes"
		}
		h.e.exec(`UPDATE nodes SET name = $2 WHERE id = $1`, plans, name)
		fire()
		runAutomation(h.t, h.e, true)
		rows, err := h.e.pool.Query(h.e.ctx, `SELECT type FROM events WHERE seq > $1 AND type NOT IN ('folder.created', 'script.run_started')
			AND type NOT IN ('script.delivery_dead', 'script.chain_limited') AND NOT type = ANY($2) ORDER BY seq`, h.mark, append([]string{""}, ignore...))
		if err != nil {
			h.t.Fatal(err)
		}
		for rows.Next() {
			var typ string
			_ = rows.Scan(&typ)
			written[i] = append(written[i], typ)
		}
		rows.Close()
		var made int
		_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM events WHERE seq > $1 AND type = 'folder.created'`, h.mark).Scan(&made)
		if made > 1 {
			written[i] = append(written[i], fmt.Sprintf("folder.created x%d", made))
		}
		snaps[i] = h.normal(h.snapshot(none))
		h.hookReset()
	}
	h.e.exec(`UPDATE nodes SET name = 'Plans' WHERE id = $1`, plans)
	return differences(snaps[0], snaps[1]), written
}

func (h *ni) hookReset() {
	h.reset()
	h.e.exec(`DELETE FROM script_deliveries`)
	h.e.exec(`DELETE FROM script_chains`)
	h.e.exec(`DELETE FROM script_automation_bindings`)
	h.e.exec(`UPDATE script_subscriptions SET skipped_self = 0, skipped_paused = 0, dropped = 0, fell_behind_at = NULL, missed_ticks = 0`)
}

// A hook that only reads can't cause anything a member can observe that
// depends on what it read: not by how it ends, its log, its result, its
// time, how often it is retried; and a hook that writes is told apart (the
// control). Members see that the hook ran (its run_started, on the bound
// folder), in both worlds alike.
func TestScriptsNonInterferenceAutomation(t *testing.T) {
	h := newNI(t)
	automationOn(h.e)
	plans := h.admin.mkdir(h.x, "Plans")
	createDB(h.admin, h.x, "team.sqlite")
	shareWith(h.admin, h.admin.mkdir(h.x, "Out"), h.manager, "manager")
	var bindings []string
	for name, body := range niHooks {
		_, bs := bindScript(t, h.admin, "hook-"+strings.ReplaceAll(name, "_", "-"), niHookScript(body, niHookReadRights), h.x)
		bindings = append(bindings, bs...)
	}
	runAutomation(t, h.e, true) // starts the follower at the horizon
	h.settle()

	// The hooks do branch on Team's contents.
	h.admin.mkdir(h.x, "Drop")
	runAutomation(t, h.e, true)
	var dead int
	_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM script_deliveries WHERE state = 'dead'`).Scan(&dead)
	if dead < 3 {
		t.Fatalf("with Plans there, only %d hooks failed: the probes don't branch", dead)
	}
	var started int
	_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM events WHERE seq > $1 AND type = 'script.run_started'`, h.mark).Scan(&started)
	if started != len(niHooks) {
		t.Fatalf("run_started: %d, want one per hook (%d), however often each was tried", started, len(niHooks))
	}
	h.hookReset()

	h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
	h.hookReset()
	diffs, written := h.hookPair(plans)
	for w, types := range written {
		if len(types) > 0 {
			t.Errorf("R1: read-only hooks (%s world) wrote: %v", []string{"Plans", "no Plans"}[w], types)
		}
	}
	if len(diffs) > 0 {
		t.Errorf("read-only hooks: an observer tells the worlds apart:\n  %s", strings.Join(diffs, "\n  "))
	}

	// The control: a hook that writes only when Plans is there.
	for _, b := range bindings {
		h.admin.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+b, nil)
	}
	bindScript(t, h.admin, "hook-control", niHookScript(`if seen() then drive.folders.ensure(out(), "Made") end`,
		`, { "drive.create", "binding" }`), h.x)
	h.settle()
	h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
	h.hookReset()
	if diffs, _ := h.hookPair(plans); len(diffs) == 0 {
		t.Error("control: the harness can't tell apart a hook's write made in only one world")
	} else {
		t.Logf("control: %d channels show the hook's write, e.g. %s", len(diffs), strings.SplitN(diffs[0], "\n", 2)[0])
	}

	// F1's write controls, from a hook (integration of F1 with F2).
	names := make([]string, 0, len(niHookControls))
	for n := range niHookControls {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		c := niHookControls[name]
		for _, b := range list(h.admin.ok("GET", "/api/v1/admin/script-bindings", nil)["bindings"]) {
			h.admin.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+b["id"].(string), nil)
		}
		bindScript(t, h.admin, "hook-control-"+strings.ReplaceAll(name, "_", "-"), niHookScript(c[0], c[1]), h.x)
		h.settle()
		h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
		h.hookReset()
		if diffs, _ := h.hookPair(plans); len(diffs) == 0 {
			t.Errorf("control %s: the harness can't tell apart a hook's write made in only one world", name)
		} else {
			t.Logf("control %s: %d channels show the hook's write, e.g. %s", name, len(diffs), strings.SplitN(diffs[0], "\n", 2)[0])
		}
	}
}

// niTriggerScript is niHookScript's probe run by a schedule's tick
// (trigger "every") or by another script's event ("event").
func niTriggerScript(trigger, body string, rights ...string) string {
	run := `run = function(ctx)
    local function seen() return drive.nodes.find(ctx.binding.folder_id, "Plans") ~= nil end
    local function out() return drive.nodes.find(ctx.binding.folder_id, "Out").id end
    do ` + body + ` end
    return {}
  end`
	on := `every = { t = { cron = "*/5 * * * *", tz = "Australia/Sydney", ` + run + ` } },`
	if trigger == "event" {
		on = `on = { ["script.nidrop.dropped"] = { ` + run + ` } },`
	}
	return `
return drive.script {
  api = 1, title = "Trigger probe",
  rights = { { "drive.read", "binding" } ` + strings.Join(rights, "") + ` },
  actions = {},
  ` + on + `
}`
}

const niDropAnnouncer = `
return drive.script {
  api = 1, title = "Drop announcer",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "dropped" } } },
  actions = {},
  events = { namespace = "nidrop", emits = { dropped = { about = "a folder was dropped" } } },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    drive.events.emit("dropped", ctx.binding.folder_id, { n = 1 })
    return {}
  end } },
}`

// Review B: the two-worlds check for hooks run by a schedule's tick and
// by another script's event, not only by a drive event: read-only probes
// leave the worlds alike; a probe that writes where Plans is there (the
// control) is told apart, so the trigger did run them.
func TestScriptsNonInterferenceAutomationTriggers(t *testing.T) {
	h := newNI(t)
	automationOn(h.e)
	plans := h.admin.mkdir(h.x, "Plans")
	shareWith(h.admin, h.admin.mkdir(h.x, "Out"), h.manager, "manager")
	bindScript(t, h.admin, "drop-announcer", niDropAnnouncer, h.x)
	runAutomation(t, h.e, true)
	fires := map[string]func(){
		"every": func() {
			h.e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second' WHERE kind = 'every'`)
			if _, err := h.e.svc.FireSchedules(h.e.ctx); err != nil {
				t.Fatal(err)
			}
		},
		"event": func() { h.admin.mkdir(h.x, "Drop") },
	}
	probes := []string{"outcome", "failcode", "log", "result"}
	for _, trigger := range []string{"every", "event"} {
		var bindings []string
		for _, name := range probes {
			_, bs := bindScript(t, h.admin, trigger+"-"+name, niTriggerScript(trigger, niHooks[name]), h.x)
			bindings = append(bindings, bs...)
		}
		h.settle()
		// The probes ran, and branched: with Plans there they fail.
		fires[trigger]()
		runAutomation(t, h.e, true)
		var dead int
		_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM script_deliveries WHERE state = 'dead'`).Scan(&dead)
		if dead < 2 {
			t.Fatalf("%s: with Plans there, only %d probes failed: they didn't run, or don't branch", trigger, dead)
		}
		h.hookReset()
		h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
		h.hookReset()
		diffs, written := h.triggerPair(plans, fires[trigger], "script.nidrop.dropped")
		for w, types := range written {
			if len(types) > 0 {
				t.Errorf("%s: read-only probes (%s world) wrote: %v", trigger, []string{"Plans", "no Plans"}[w], types)
			}
		}
		if len(diffs) > 0 {
			t.Errorf("%s: read-only probes: an observer tells the worlds apart:\n  %s", trigger, strings.Join(diffs, "\n  "))
		}
		for _, b := range bindings {
			h.admin.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+b, nil)
		}

		_, bs := bindScript(t, h.admin, trigger+"-control", niTriggerScript(trigger, `if seen() then drive.folders.ensure(out(), "Made") end`,
			`, { "drive.create", "binding" }`), h.x)
		h.settle()
		h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
		h.hookReset()
		if diffs, _ := h.triggerPair(plans, fires[trigger], "script.nidrop.dropped"); len(diffs) == 0 {
			t.Errorf("%s control: the harness can't tell apart a write made in only one world", trigger)
		}
		h.admin.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+bs[0], nil)
	}
}
