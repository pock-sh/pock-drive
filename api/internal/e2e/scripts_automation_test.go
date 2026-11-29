package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Workstream F2: hooks, the script's own events, chains, schedules and the
// automation admin routes (docs/scripts-v2-spec.md S-09 to S-15).

const watcherSrc = `
return drive.script {
  api = 1, title = "Watcher",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Inbox" }, run = function(ctx)
    drive.folders.ensure(ctx.binding.folder_id, "Seen " .. ctx.event.node.name)
    return { event = ctx.event, caller = ctx.caller, trigger = ctx.run.trigger }
  end } },
}`

func countRows(t *testing.T, e *env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dispatchAll runs the follower until it has passed every event.
func dispatchAll(t *testing.T, e *env) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := e.svc.DispatchScripts(e.ctx); err != nil {
			t.Fatal(err)
		}
		var behind bool
		if err := e.pool.QueryRow(e.ctx, `SELECT coalesce((SELECT seq FROM outbox_cursors WHERE name = 'scripts'), 0) < coalesce((SELECT max(seq) FROM events), 0)`).Scan(&behind); err != nil {
			t.Fatal(err)
		}
		if !behind {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("dispatch did not catch up")
		}
	}
}

// Off, nothing happens: no follower position, no delivery.
func TestScriptsAutomationOffTouchesNothing(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true // hooks and schedules may be approved (the release switches); automation itself stays off
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	inbox := admin.mkdir(tower, "Inbox")
	bindScript(t, admin, "watcher", watcherSrc, tower)
	admin.mkdir(inbox, "Mark 42")
	if n, err := e.svc.DispatchScripts(e.ctx); err != nil || n != 0 {
		t.Fatalf("dispatch while off: %d %v", n, err)
	}
	if ran, err := e.svc.RunDueDeliveries(e.ctx); err != nil || ran != 0 {
		t.Fatalf("run while off: %d %v", ran, err)
	}
	if _, err := e.svc.FireSchedules(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries`); n != 0 {
		t.Fatalf("%d deliveries while off", n)
	}
	if n := countRows(t, e, `SELECT count(*) FROM outbox_cursors WHERE name = 'scripts'`); n != 0 {
		t.Fatal("a scripts cursor while off")
	}
	st := admin.ok("GET", "/api/v1/admin/scripts/automation", nil)
	if st["on"] != false || len(list(st["subscriptions"])) != 1 {
		t.Fatalf("status while off: %v", st)
	}
}

// A hook runs on its own, as the script alone, once per event; its own
// writes don't set it off again; ctx.event carries the allowed fields and
// no person.
func TestScriptsAutomationHooks(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	admin, editor := e.as(admin), e.as(member)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	inbox := admin.mkdir(tower, "Inbox")
	shareWith(admin, tower, editor, "editor")
	scriptID, bs := bindScript(t, admin, "watcher", watcherSrc, tower)
	runAutomation(t, e, false) // the follower starts here: nothing before it is delivered

	editor.mkdir(inbox, "Mark 42")
	editor.mkdir(tower, "Not in the inbox")
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'succeeded'`); n != 1 {
		t.Fatalf("%d deliveries succeeded, want 1", n)
	}
	kids := list(admin.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)["items"])
	found := false
	for _, k := range kids {
		found = found || k["name"] == "Seen Mark 42"
	}
	if !found {
		t.Fatalf("the hook made nothing: %v", kids)
	}
	// Its own folder.created was not delivered back to it.
	st := admin.ok("GET", "/api/v1/admin/scripts/automation", nil)
	subs := list(st["subscriptions"])
	if len(subs) != 1 || subs[0]["skipped_self"].(float64) != 1 || subs[0]["binding_id"] != bs[0] {
		t.Fatalf("subscriptions: %v", subs)
	}
	if st["on"] != true || st["automation_slots"].(float64) < 1 {
		t.Fatalf("status: %v", st)
	}

	var runID string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM script_runs WHERE script_id = $1 AND trigger = 'event'`, scriptID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	run := admin.ok("GET", "/api/v1/script-runs/"+runID, nil)
	res, _ := json.Marshal(run["result"])
	if run["caller"] != nil || !strings.Contains(string(res), `"kind":"person"`) || strings.Contains(string(res), editor.user["id"].(string)) ||
		!strings.Contains(string(res), `"path":"Inbox/Mark 42"`) || !strings.Contains(string(res), `"trigger":"event"`) {
		t.Fatalf("run: caller %v, result %s", run["caller"], res)
	}
	if strings.Contains(string(res), `"parent_id"`) {
		t.Fatalf("data outside the allow-list: %s", res)
	}
	// The editor (no runner of it) can't read the run.
	editor.expect(404, "GET", "/api/v1/script-runs/"+runID, nil)
	// A member sees that the hook ran, on the bound folder, and nothing of how.
	act, _ := json.Marshal(editor.ok("GET", "/api/v1/nodes/"+tower+"/activity?include_routine=true", nil))
	if !strings.Contains(string(act), "script.run_started") {
		t.Fatalf("activity: %s", act)
	}
}

const pingSrc = `
return drive.script {
  api = 1, title = "Ping",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "pinged" } } },
  events = { namespace = "ping", emits = { pinged = { about = "a ping" } } },
  actions = { start = { label = "Start", who = { run = { min_role = "editor" } }, run = function(ctx)
    return drive.events.emit("pinged", ctx.folder.id, { n = 0 })
  end } },
  on = { ["script.pong.ponged"] = { reentrant = true, max_repeats = 3, run = function(ctx) -- may come back (lineage), so the depth limit is what stops it
    return drive.events.emit("pinged", ctx.event.node.id, { n = ctx.event.data.payload.n + 1 })
  end } },
}`

const pongSrc = `
return drive.script {
  api = 1, title = "Pong",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "ponged" } } },
  events = { namespace = "pong", emits = { ponged = { about = "a pong" } } },
  actions = {},
  on = { ["script.ping.pinged"] = { reentrant = true, max_repeats = 3, run = function(ctx)
    if ctx.event.data.emitted_by.source ~= "ping" then error("emitted_by: " .. tostring(ctx.event.data.emitted_by.source)) end
    return drive.events.emit("ponged", ctx.event.node.id, { n = ctx.event.data.payload.n + 1 })
  end } },
}`

// A → event → B → event → A … stops at the chain's depth, visibly: the
// run past it is recorded skipped (chain_limit), the chain says limited,
// its delivery says chain_limit, and nothing runs after.
func TestScriptsAutomationChainLoop(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	_, ping := bindScript(t, admin, "ping", pingSrc, tower)
	bindScript(t, admin, "pong", pongSrc, tower)
	runAutomation(t, e, false)

	run := admin.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+ping[0]+"/start/runs", map[string]any{"input": map[string]any{}})
	if run["state"] != "succeeded" {
		t.Fatalf("start: %v", run)
	}
	runAutomation(t, e, false)

	var chain string
	if err := e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE id = $1`, run["id"]).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	c := admin.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	runs := list(c["runs"])
	var states []string
	for _, r := range runs {
		states = append(states, fmt.Sprintf("%v@%v", r["state"], r["depth"]))
	}
	want := "succeeded@0 succeeded@1 succeeded@2 succeeded@3 succeeded@4 skipped@5"
	if strings.Join(states, " ") != want {
		t.Fatalf("chain runs: %s, want %s", strings.Join(states, " "), want)
	}
	ch := c["chain"].(map[string]any)
	if ch["limited"] != "depth" || ch["root_kind"] != "click" || ch["runs"].(float64) != 5 || ch["max_depth"].(float64) != 4 {
		t.Fatalf("chain: %v", ch)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'skipped' AND reason = 'chain_limit'`); n != 1 {
		t.Fatalf("chain_limit deliveries: %d", n)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state IN ('queued', 'running')`); n != 0 {
		t.Fatalf("%d deliveries left", n)
	}
	// Hooks in a click's chain act with no person.
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type LIKE 'script.p%' AND client->'cause'->>'on_behalf_of' IS NOT NULL AND (client->'cause'->>'depth')::int > 0`); n != 0 {
		t.Fatalf("%d hook events on behalf of the clicker", n)
	}
	limited := list(admin.ok("GET", "/api/v1/admin/script-chains?limited=true", nil)["chains"])
	if len(limited) != 1 || limited[0]["id"] != chain {
		t.Fatalf("limited chains: %v", limited)
	}
	g := admin.ok("GET", "/api/v1/admin/scripts/graph", nil)
	gb, _ := json.Marshal(g)
	for _, s := range []string{`"kind":"emits","to":"event:script.ping.pinged"`, `"from":"event:script.pong.ponged"`, `"kind":"subscribes"`} {
		if !strings.Contains(string(gb), s) {
			t.Errorf("graph lacks %s: %s", s, gb)
		}
	}
	// A namespace belongs to the repository that claimed it.
	b := `return drive.script { api = 1, title = "Impostor", actions = {},
  events = { namespace = "ping", emits = { pinged = { about = "not the real one" } } } }`
	_, v := uploadApprove(t, admin, "impostor", b)
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v, nil)
	code, body, _ := admin.do("POST", "/api/v1/admin/script-versions/"+v+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	if code != 409 || !strings.Contains(string(body), "belongs to ping") {
		t.Fatalf("impostor approve: %d %s", code, body)
	}
}

const failerSrc = `
return drive.script {
  api = 1, title = "Failer",
  rights = { { "drive.read", "binding" } },
  actions = {},
  on = { ["folder.created"] = { run = function(ctx) MODE end } },
}`

// Failures: a script error is dead at once; a timeout is tried again with
// backoff, then dead. Admins retry and skip; to members none of it exists.
func TestScriptsAutomationRetriesAndAdmin(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	e.svc.Scripts.Limits.Timeout = time.Second
	admin, editor := e.as(admin), e.as(member)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	shareWith(admin, tower, editor, "editor")
	_, fb := bindScript(t, admin, "failer", strings.Replace(failerSrc, "MODE", `error("nope")`, 1), tower)
	_, tb := bindScript(t, admin, "sleeper", strings.Replace(failerSrc, "MODE", `while true do end`, 1), tower)
	runAutomation(t, e, false)
	editor.mkdir(tower, "Level 1")
	runAutomation(t, e, true)

	dl := admin.ok("GET", "/api/v1/admin/scripts/deliveries?state=dead", nil)
	ds := list(dl["deliveries"])
	if len(ds) != 2 {
		t.Fatalf("dead: %v", ds)
	}
	attempts := map[string]float64{}
	for _, d := range ds {
		attempts[d["binding_id"].(string)] = d["attempts"].(float64)
		if d["event"].(map[string]any)["type"] != "folder.created" || d["last_error"] == nil {
			t.Fatalf("delivery: %v", d)
		}
	}
	if attempts[fb[0]] != 1 || attempts[tb[0]] != 3 {
		t.Fatalf("attempts: %v", attempts)
	}
	// One run_started per delivery, however often it was tried.
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type = 'script.run_started'`); n != 2 {
		t.Fatalf("run_started: %d", n)
	}
	// A dead delivery writes no event: an event's number is visible to
	// members, so one written only on failure would count failures.
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type LIKE 'script.delivery%'`); n != 0 {
		t.Fatalf("delivery events: %d", n)
	}

	id := ds[0]["id"].(string)
	// Members: the routes don't exist for them.
	for _, p := range []string{"/api/v1/admin/scripts/automation", "/api/v1/admin/scripts/deliveries", "/api/v1/admin/script-chains",
		"/api/v1/admin/scripts/graph", "/api/v1/admin/script-chains/" + id} {
		if code, _, _ := editor.do("GET", p, nil); code != 403 && code != 404 {
			t.Errorf("member GET %s: %d", p, code)
		}
	}
	for _, p := range []string{"retry", "skip"} {
		if code, _, _ := editor.do("POST", "/api/v1/admin/script-deliveries/"+id+"/"+p, nil); code != 403 && code != 404 {
			t.Errorf("member %s: %d", p, code)
		}
	}
	admin.expect(404, "POST", "/api/v1/admin/script-deliveries/00000000-0000-7000-8000-000000000000/retry", nil)

	d := admin.ok("POST", "/api/v1/admin/script-deliveries/"+id+"/retry", nil)["delivery"].(map[string]any)
	if d["state"] != "queued" || d["attempts"].(float64) != 0 {
		t.Fatalf("retried: %v", d)
	}
	admin.expect(409, "POST", "/api/v1/admin/script-deliveries/"+id+"/retry", nil)
	d = admin.ok("POST", "/api/v1/admin/script-deliveries/"+id+"/skip", map[string]any{"reason": "known bad"})["delivery"].(map[string]any)
	if d["state"] != "skipped" || d["reason"] != "admin" {
		t.Fatalf("skipped: %v", d)
	}
	admin.expect(409, "POST", "/api/v1/admin/script-deliveries/"+id+"/skip", nil)
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type IN ('script.delivery_retried', 'script.delivery_skipped') AND node_id IS NULL`); n != 2 {
		t.Fatalf("audit: %d", n)
	}
	// Pages.
	p1 := admin.ok("GET", "/api/v1/admin/scripts/deliveries?limit=1", nil)
	if len(list(p1["deliveries"])) != 1 || p1["next_cursor"] == nil {
		t.Fatalf("page: %v", p1)
	}
	p2 := admin.ok("GET", "/api/v1/admin/scripts/deliveries?limit=1&cursor="+p1["next_cursor"].(string), nil)
	if len(list(p2["deliveries"])) != 1 || list(p2["deliveries"])[0]["id"] == list(p1["deliveries"])[0]["id"] {
		t.Fatalf("page 2: %v", p2)
	}
	admin.expect(422, "GET", "/api/v1/admin/scripts/deliveries?state=lost", nil)
}

// At delivery, the identity must still read the item through the binding
// (spec S-11 rule 4); a paused binding's deliveries wait, a revoked one's
// are cancelled.
func TestScriptsAutomationChecksAtDelivery(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	inbox := admin.mkdir(tower, "Inbox")
	scriptID, bs := bindScript(t, admin, "watcher", watcherSrc, tower)
	runAutomation(t, e, false)

	// Restricted between queueing and running: skipped, unreadable.
	admin.mkdir(inbox, "Secret")
	dispatchAll(t, e)
	admin.ok("PATCH", "/api/v1/nodes/"+inbox, map[string]any{"restricted": true})
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'skipped' AND reason = 'unreadable'`); n != 1 {
		t.Fatalf("unreadable: %d", n)
	}
	// Inside a restricted folder, nothing is queued at all.
	admin.mkdir(inbox, "Secret 2")
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries`); n != 1 {
		t.Fatalf("deliveries: %d", n)
	}
	admin.ok("PATCH", "/api/v1/nodes/"+inbox, map[string]any{"restricted": false})

	// Paused after queueing: waits; resumed: runs.
	admin.mkdir(inbox, "Mark 1")
	dispatchAll(t, e)
	admin.ok("POST", "/api/v1/admin/script-bindings/"+bs[0]+"/pause", map[string]any{"reason": "a look"})
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'queued'`); n != 1 {
		t.Fatalf("queued while paused: %d", n)
	}
	// While paused, new events are not queued (counted).
	admin.mkdir(inbox, "Mark 2")
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT skipped_paused FROM script_subscriptions`); n != 1 {
		t.Fatalf("skipped_paused: %d", n)
	}
	admin.ok("POST", "/api/v1/admin/script-bindings/"+bs[0]+"/resume", nil)
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'succeeded'`); n != 1 {
		t.Fatalf("after resume: %d", n)
	}

	// The stop switch holds deliveries queued.
	admin.mkdir(inbox, "Mark 3")
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": true, "reason": "maintenance"})
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'queued'`); n != 1 {
		t.Fatalf("queued while stopped: %d", n)
	}
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": false})

	// Revoked: cancelled.
	admin.ok("POST", "/api/v1/admin/scripts/"+scriptID+"/revoke", map[string]any{"reason": "done"})
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'cancelled'`); n != 1 {
		t.Fatalf("cancelled after revoke: %d", n)
	}
}

const tickerSrc = `
return drive.script {
  api = 1, title = "Ticker",
  rights = { { "drive.read", "binding" } },
  actions = {},
  every = { tidy = { cron = "*/5 * * * *", tz = "Australia/Sydney", run = function(ctx) return { tick = ctx.tick } end } },
}`

// Schedules: one delivery per tick, never two at once; ticks missed while
// one waits (or the drive was down) are counted on the next.
func TestScriptsAutomationSchedules(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	bindScript(t, admin, "ticker", tickerSrc, tower)
	var next time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT next_at FROM script_subscriptions WHERE kind = 'every'`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(next); d <= 0 || d > 5*time.Minute+time.Minute {
		t.Fatalf("next tick in %s", d)
	}
	// Due; fired by two replicas at once: one delivery. Due just after a
	// tick 15 minutes before the last one, so exactly three more ticks have
	// passed ("now() - 16 minutes" put 3 or 4 after it depending on the
	// clock, and failed one run in five). Not within 2 s of a tick.
	for time.Until(time.Now().Truncate(5*time.Minute).Add(5*time.Minute)) < 2*time.Second {
		time.Sleep(500 * time.Millisecond)
	}
	e.exec(`UPDATE script_subscriptions SET next_at = $1`, time.Now().Truncate(5*time.Minute).Add(-15*time.Minute+time.Second))
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.svc.FireSchedules(e.ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries`); n != 1 {
		t.Fatalf("deliveries: %d", n)
	}
	// The three ticks that passed after the due one are counted on it.
	if n := countRows(t, e, `SELECT missed_ticks FROM script_deliveries`); n != 3 {
		t.Fatalf("missed on the first: %d", n)
	}
	// Due again while that one waits: missed, not queued.
	e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second'`)
	if _, err := e.svc.FireSchedules(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries`); n != 1 {
		t.Fatalf("deliveries: %d", n)
	}
	if n := countRows(t, e, `SELECT missed_ticks FROM script_subscriptions`); n != 1 {
		t.Fatalf("missed: %d", n)
	}
	runAutomation(t, e, false)
	e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second'`)
	if _, err := e.svc.FireSchedules(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, e, `SELECT missed_ticks FROM script_deliveries WHERE state = 'queued'`); n != 1 {
		t.Fatalf("the next tick carries the missed one: %d", n)
	}
	runAutomation(t, e, false)
	var res []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT result FROM script_runs WHERE trigger = 'schedule' ORDER BY queued_at DESC LIMIT 1`).Scan(&res); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(res), " ", ""), `"missed":1`) {
		t.Fatalf("ctx.tick: %s", res)
	}
}

// Two replicas, many events: each delivery runs exactly once, never two of
// one binding at a time; a lost lease is taken back; a binding's backlog is
// bounded and shows it fell behind; one busy binding doesn't starve another.
func TestScriptsAutomationReplicasAndBounds(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	e.svc.Scripts.Automation.Backlog = 6
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	inbox := admin.mkdir(tower, "Inbox")
	quiet := admin.mkdir(admin.root(), "Quiet Floor")
	qinbox := admin.mkdir(quiet, "Inbox")
	_, busy := bindScript(t, admin, "watcher", strings.Replace(watcherSrc, `drive.folders.ensure(ctx.binding.folder_id, "Seen " .. ctx.event.node.name)`, ``, 1), tower, quiet)
	runAutomation(t, e, false)
	for i := 0; i < 8; i++ {
		admin.mkdir(inbox, fmt.Sprint("Floor ", i))
	}
	admin.mkdir(qinbox, "One")
	dispatchAll(t, e)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE binding_id = $1 AND state = 'skipped' AND reason = 'backlog'`, busy[0]); n != 2 {
		t.Fatalf("backlog: %d", n)
	}
	st := admin.ok("GET", "/api/v1/admin/scripts/automation", nil)
	behind := false
	for _, s := range list(st["subscriptions"]) {
		if s["binding_id"] == busy[0] {
			behind = s["dropped"].(float64) == 2 && s["fell_behind_at"] != nil
		}
	}
	if !behind {
		t.Fatalf("fell behind not shown: %v", st["subscriptions"])
	}
	// The quiet binding goes first or second, not after the busy one's six.
	ran, err := e.svc.RunDueDeliveries(e.ctx)
	if err != nil || ran == 0 {
		t.Fatal(ran, err)
	}
	_ = ran
	var order []string
	rows, err := e.pool.Query(e.ctx, `SELECT binding_id::text FROM script_runs WHERE trigger = 'event' ORDER BY started_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var b string
		_ = rows.Scan(&b)
		order = append(order, b)
	}
	rows.Close()
	if len(order) != 7 || (order[0] != busy[1] && order[1] != busy[1]) {
		t.Fatalf("order: %v (quiet %s)", order, busy[1])
	}

	// Two replicas over many deliveries.
	e.exec(`DELETE FROM script_deliveries`)
	e.exec(`DELETE FROM script_runs`)
	e.svc.Scripts.Automation.Backlog = 0
	for i := 0; i < 5; i++ {
		admin.mkdir(inbox, fmt.Sprint("Deck ", i))
		admin.mkdir(qinbox, fmt.Sprint("Deck ", i))
	}
	dispatchAll(t, e)
	stop := make(chan struct{})
	var maxRunning int
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			var n int
			_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(max(c), 0) FROM (SELECT count(*) c FROM script_deliveries WHERE state = 'running' GROUP BY binding_id) x`).Scan(&n)
			if n > maxRunning {
				maxRunning = n
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := e.svc.RunDueDeliveries(e.ctx); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'succeeded'`); n != 10 {
		t.Fatalf("succeeded: %d", n)
	}
	if n := countRows(t, e, `SELECT count(*) FROM script_runs WHERE trigger = 'event'`); n != 10 {
		t.Fatalf("runs: %d (a delivery ran twice)", n)
	}
	if maxRunning > 1 {
		t.Fatalf("%d deliveries of one binding ran at once", maxRunning)
	}

	// A replica stopped mid-run: its lease runs out, the reaper queues it
	// again, it runs once more.
	admin.mkdir(inbox, "Lost")
	dispatchAll(t, e)
	e.exec(`UPDATE script_deliveries SET state = 'running', attempts = 1, lease_owner = 'gone', lease_until = now() - interval '1 second' WHERE state = 'queued'`)
	if n, err := e.svc.ReapDeliveries(e.ctx); err != nil || n < 1 {
		t.Fatal(n, err)
	}
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'succeeded' AND attempts = 2`); n != 1 {
		t.Fatalf("reaped delivery: %d", n)
	}
}

const sleeperHookSrc = `
return drive.script {
  api = 1, title = "Sleeper",
  rights = { { "drive.read", "binding" } },
  actions = {
    quick = { label = "Quick", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
    slow = { label = "Slow", who = { run = { min_role = "viewer" } }, run = function(ctx) while true do end end },
  },
  on = { ["folder.created"] = { run = function(ctx) while true do end end } },
}`

// R4 for automation (spec §4.3): automation runs on a pool of its own (at
// most the run slots less one; review B), so a click starts while hooks
// fill theirs; and with every run slot full of clicks a hook still runs on
// its own pool, taking none of theirs.
func TestScriptsAutomationLeavesAClickSlot(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t) // two slots
	automationOn(e)
	e.svc.Scripts.Automation.Slots = 5 // asks for every slot: it gets one
	e.svc.Scripts.Limits.Timeout = 3 * time.Second
	admin, editor := e.as(admin), e.as(member)
	a := admin.mkdir(admin.root(), "Avengers Tower")
	b := admin.mkdir(admin.root(), "Stark Lab")
	shareWith(admin, a, editor, "editor")
	_, bs := bindScript(t, admin, "sleeper", sleeperHookSrc, a, b)
	runAutomation(t, e, false)

	ctx, cancel := context.WithCancel(e.ctx)
	e.svc.StartScriptAutomation(ctx)
	admin.mkdir(a, "Floor 1")
	admin.mkdir(b, "Floor 1")
	for deadline := time.Now().Add(10 * time.Second); countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'running'`) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no hook started")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'running'`); n != 1 {
		t.Fatalf("%d hooks run at once on two slots", n)
	}
	start := time.Now()
	run := admin.ok("POST", "/api/v1/nodes/"+a+"/actions/"+bs[0]+"/quick/runs", map[string]any{"input": map[string]any{}})
	if run["state"] != "succeeded" || time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("a click beside the hooks: %v after %s", run["state"], time.Since(start))
	}
	cancel()
	for deadline := time.Now().Add(20 * time.Second); countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'running'`) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("hooks still running")
		}
	}
	e.exec(`DELETE FROM script_deliveries`)

	// Every run slot a click's: the hook runs on automation's own pool.
	var wg sync.WaitGroup
	for _, c := range []*client{admin, editor} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.do("POST", "/api/v1/nodes/"+a+"/actions/"+bs[0]+"/slow/runs", map[string]any{"input": map[string]any{}})
		}()
	}
	for deadline := time.Now().Add(5 * time.Second); countRows(t, e, `SELECT count(*) FROM script_runs WHERE trigger = 'click' AND state = 'running'`) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the clicks did not start")
		}
	}
	admin.mkdir(a, "Floor 2")
	dispatchAll(t, e)
	if ran, err := e.svc.RunDueDeliveries(e.ctx); err != nil || ran != 1 {
		t.Fatalf("a hook beside clicks holding every run slot: %d %v", ran, err)
	}
	wg.Wait()
}

const emitterSrc = `
return drive.script {
  api = 1, title = "Announcer",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "quiet", "loud" } } },
  events = { namespace = "tower", emits = { quiet = { about = "for scripts" }, loud = { webhook = true, about = "for everyone" } } },
  actions = {
    say = { label = "Say", form = { { name = "what", type = "text", label = "What", max_length = 20 } }, who = { run = { min_role = "viewer" } },
      run = function(ctx)
        if ctx.input.what == "bad" then return drive.events.emit("quiet", ctx.folder.id, { ["Bad Key"] = 1 }) end
        if ctx.input.what == "nested" then return drive.events.emit("quiet", ctx.folder.id, { x = { y = 1 } }) end
        if ctx.input.what == "undeclared" then return drive.events.emit("other", ctx.folder.id, {}) end
        return drive.events.emit(ctx.input.what, ctx.folder.id, { floors = 3, name = "Avengers Tower", ok = true, tags = { "a", "b" } })
      end },
  },
}`

// drive.events.emit: a declared event, a plain payload, on an item the
// person running it could change; it reaches webhooks only when declared so.
func TestScriptsAutomationEmit(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor, viewer := e.as(admin), e.as(member), e.as(member2)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	shareWith(admin, tower, editor, "editor")
	shareWith(admin, tower, viewer, "viewer")
	admin.expect(201, "POST", "/api/v1/nodes/"+tower+"/webhooks", map[string]any{"url": "http://127.0.0.1:9/", "event_types": []string{"*"}})
	_, bs := bindScript(t, admin, "announcer", emitterSrc, tower)
	say := func(c *client, what string) map[string]any { // as an admin reads the run
		r := c.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+bs[0]+"/say/runs", map[string]any{"input": map[string]any{"what": what}})
		return admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	}
	for what, code := range map[string]string{"bad": "invalid", "nested": "invalid", "undeclared": "forbidden"} {
		if r := say(editor, what); r["state"] != "failed" || !strings.Contains(fmt.Sprint(r["error"]), code) {
			t.Errorf("%s: %v", what, r)
		}
	}
	// A viewer can't change the folder: no event in their run.
	if r := say(viewer, "quiet"); r["state"] != "failed" || !strings.Contains(fmt.Sprint(r["error"]), "forbidden") {
		t.Fatalf("viewer: %v", r)
	}
	for _, w := range []string{"quiet", "loud"} {
		if r := say(editor, w); r["state"] != "succeeded" {
			t.Fatalf("%s: %v", w, r)
		}
	}
	var data []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'script.tower.quiet'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"payload": {"ok": true, "name": "Avengers Tower", "tags": ["a", "b"], "floors": 3}`) {
		t.Fatalf("event data: %s", data)
	}
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type LIKE 'script.tower.%'`); n != 2 {
		t.Fatalf("events: %d", n)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
			t.Fatal(err)
		}
		if countRows(t, e, `SELECT count(*) FROM outbox_cursors WHERE name = 'webhooks' AND seq >= (SELECT max(seq) FROM events)`) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("webhooks did not catch up")
		}
	}
	types := map[string]int{}
	rows, _ := e.pool.Query(e.ctx, `SELECT e.type FROM webhook_deliveries d JOIN events e ON e.id = d.event_id WHERE e.type LIKE 'script.tower.%'`)
	for rows.Next() {
		var typ string
		_ = rows.Scan(&typ)
		types[typ]++
	}
	rows.Close()
	if types["script.tower.loud"] != 1 || types["script.tower.quiet"] != 0 {
		t.Fatalf("webhooks: %v", types)
	}
}

// A binding reacts only to what the script reads through it: a restricted
// subfolder stops it, even when the same script, bound there too, reads
// inside (spec S-11 rule 4, F2's ruling).
func TestScriptsAutomationReachIsPerBinding(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	admin := e.as(admin)
	tower := admin.mkdir(admin.root(), "Avengers Tower")
	vault := admin.mkdir(tower, "Inbox")
	admin.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	// The tower bound without the override (the admin manages the tower,
	// not the vault): its binding doesn't cross the vault (review 2, High 2
	// part 1).
	shareWith(admin, tower, admin, "manager")
	sid, bv := bindScript(t, admin, "watcher", strings.Replace(watcherSrc, `where = { under = "Inbox" }, `, ``, 1), vault)
	bs := []string{bindPlain(t, admin, sid, tower), bv[0]}
	runAutomation(t, e, false)
	admin.mkdir(vault, "Mark 7")
	runAutomation(t, e, false)
	rows, err := e.pool.Query(e.ctx, `SELECT binding_id::text FROM script_deliveries`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var b string
		_ = rows.Scan(&b)
		got = append(got, b)
	}
	rows.Close()
	if len(got) != 1 || got[0] != bs[1] {
		t.Fatalf("deliveries for %v, want only the vault's binding %s (tower %s)", got, bs[1], bs[0])
	}
	// An item the identity can no longer read when the hook would run (put
	// in the trash meanwhile): skipped, unreadable.
	doomed := admin.mkdir(tower, "Doomed")
	dispatchAll(t, e)
	if code, b, _ := admin.do("DELETE", "/api/v1/nodes/"+doomed, nil); code >= 300 {
		t.Fatalf("trash: %d %s", code, b)
	}
	runAutomation(t, e, false)
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'skipped' AND reason = 'unreadable'`); n != 1 {
		t.Fatalf("unreadable: %d", n)
	}
}
