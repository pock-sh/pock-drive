package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The event call tree (external review 2026-11; scripts_lineage.go):
// composition by events, the lineage each run carries, loops stopped
// exactly, the fan-out cap, the static graph's warnings, and the lineage
// kept from everyone but admins.

// lcClick is an action that sets off other scripts only by an event.
const lcClick = `
return drive.script {
  api = 1, title = "Go",
  rights = { { "events.emit", "binding", { "go" } } },
  events = { namespace = "lc", emits = { go = { about = "someone pressed Go" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "editor" } }, run = function(ctx)
    drive.events.emit("go", ctx.binding.folder_id, { n = 1 })
    return { chain = ctx.chain }
  end } },
}`

// lcHook: a hook (or hooks) on the given events, each emitting emit (if
// any) and recording ctx.chain in its result. REENTRANT is replaced.
func lcHook(title, ns string, on []string, emit string) string {
	var hooks []string
	for _, ev := range on {
		body := `return { chain = ctx.chain }`
		if emit != "" {
			body = `drive.events.emit("` + emit + `", ctx.binding.folder_id, { n = 1 }) ` + body
		}
		hooks = append(hooks, `["`+ev+`"] = { REENTRANT run = function(ctx) `+body+` end }`)
	}
	rights, events := `{ "drive.read", "binding" }`, ""
	if emit != "" {
		rights += `, { "events.emit", "binding", { "` + emit + `" } }`
		events = `events = { namespace = "` + ns + `", emits = { ` + emit + ` = { about = "passed on" } } },`
	}
	return `
return drive.script {
  api = 1, title = "` + title + `",
  rights = { ` + rights + ` },
  ` + events + `
  actions = {},
  on = { ` + strings.Join(hooks, ", ") + ` },
}`
}

func lcRuns(t *testing.T, e *env, script string) []map[string]any {
	t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT id::text, trigger, state, coalesce(lineage, 'null'::jsonb), coalesce(result, 'null'::jsonb) FROM script_runs
		WHERE script_id = $1 ORDER BY queued_at, id`, script)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, trig, state string
		var lin, res []byte
		if err := rows.Scan(&id, &trig, &state, &lin, &res); err != nil {
			t.Fatal(err)
		}
		r := map[string]any{"id": id, "trigger": trig, "state": state}
		var l, v any
		_ = json.Unmarshal(lin, &l)
		_ = json.Unmarshal(res, &v)
		r["lineage"], r["result"] = l, v
		out = append(out, r)
	}
	return out
}

func lcWorld(t *testing.T) (*env, *client, *client, string) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, ed := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, box, ed, "editor")
	runAutomation(t, e, true) // the follower starts at the log's end
	return e, adm, ed, box
}

// A click sets off another script's hook through an event (no direct
// call): the hook runs as its own identity, with no person, one deeper in
// the click's chain; each run's lineage is its path from the click; a
// script sees only ctx.chain; the person sees none of it.
func TestScriptsLineageClickEventHook(t *testing.T) {
	e, adm, ed, box := lcWorld(t)
	e.svc.Scripts.Parts.Calls = false // the pilot: composition by events only
	_, bc := bindScript(t, adm, "go", lcClick, box)
	hs, bh := bindScript(t, adm, "listener", strings.ReplaceAll(lcHook("Listener", "", []string{"script.lc.go"}, ""), "REENTRANT", ""), box)
	r := ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/go/runs", map[string]any{})
	if r["state"] != "succeeded" {
		t.Fatalf("the click: %v", r)
	}
	if res, _ := r["result"].(map[string]any); fmt.Sprint(res["chain"]) != "map[depth:0 hop:1 root:click]" {
		t.Fatalf("the click's ctx.chain: %v", res["chain"])
	}
	runAutomation(t, e, true)
	runs := lcRuns(t, e, hs)
	if len(runs) != 1 || runs[0]["state"] != "succeeded" || runs[0]["trigger"] != "event" {
		t.Fatalf("the hook's runs: %v", runs)
	}
	if res, _ := runs[0]["result"].(map[string]any); fmt.Sprint(res["chain"]) != "map[depth:1 hop:2 root:click]" {
		t.Fatalf("the hook's ctx.chain (depth, root, hop and nothing else): %v", res["chain"])
	}
	lin, _ := runs[0]["lineage"].([]any)
	if len(lin) != 2 {
		t.Fatalf("the hook's lineage: %v", runs[0]["lineage"])
	}
	root, hop := lin[0].(map[string]any), lin[1].(map[string]any)
	if root["kind"] != "click" || root["binding_id"] != bc[0] || root["entry"] != "go" || root["run_id"] != r["id"] || root["hop"] != 1.0 ||
		hop["kind"] != "event" || hop["binding_id"] != bh[0] || hop["entry"] != "script.lc.go" || hop["event_type"] != "script.lc.go" ||
		hop["run_id"] != runs[0]["id"] || hop["hop"] != 2.0 {
		t.Fatalf("the lineage: %v", lin)
	}
	// The person's view of their run: no lineage, nothing of the hook.
	_, body, _ := ed.do("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if strings.Contains(string(body), "lineage") || strings.Contains(string(body), runs[0]["id"].(string)) || strings.Contains(string(body), bh[0]) {
		t.Fatalf("the person's view of their run carries the tree: %s", body)
	}
	// An admin's view of each run shows its place in the tree; the chain's
	// detail shows the click, the delivery and the hook's run.
	if ar := adm.ok("GET", "/api/v1/script-runs/"+runs[0]["id"].(string), nil); len(list(ar["lineage"])) != 2 {
		t.Fatalf("an admin's view of the hook's run: %v", ar["lineage"])
	}
	var chain string
	_ = e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE id = $1`, r["id"]).Scan(&chain)
	cd := adm.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	if len(list(cd["runs"])) != 2 || len(list(cd["deliveries"])) != 1 || len(list(list(cd["deliveries"])[0]["lineage"])) != 1 {
		t.Fatalf("the chain's tree: %v", cd)
	}
	// The event itself carries no lineage where members read it.
	var client string
	_ = e.pool.QueryRow(e.ctx, `SELECT client::text FROM events WHERE type = 'script.lc.go'`).Scan(&client)
	if strings.Contains(client, "lineage") || strings.Contains(client, `"hop"`) {
		t.Fatalf("the event's client record carries the lineage: %s", client)
	}
	// A redelivery of the same event carries the same ancestry and is not a
	// repeat of itself (at least once).
	e.exec(`UPDATE script_deliveries SET state = 'queued', next_at = now(), attempts = 0 WHERE binding_id = $1`, bh[0])
	runAutomation(t, e, true)
	runs = lcRuns(t, e, hs)
	if len(runs) != 2 || runs[1]["state"] != "succeeded" {
		t.Fatalf("the redelivery: %v", runs)
	}
	a0, a1 := runs[0]["lineage"].([]any), runs[1]["lineage"].([]any)
	if fmt.Sprint(a0[0]) != fmt.Sprint(a1[0]) || len(a1) != 2 {
		t.Fatalf("the redelivery's ancestry differs: %v vs %v", a0, a1)
	}
}

// A → B → A: the first time a hook comes back in its own ancestry it is
// skipped, loop_detected (not reentrant); a reentrant hook may come back
// max_repeats times. The person who clicked sees their own run only.
func TestScriptsLineageLoopDetected(t *testing.T) {
	for _, reentrant := range []bool{false, true} {
		t.Run(fmt.Sprint("reentrant=", reentrant), func(t *testing.T) {
			e, adm, ed, box := lcWorld(t)
			_, bc := bindScript(t, adm, "go", lcClick, box)
			// A takes go and pong and emits ping; B takes ping and emits pong.
			srcB := lcHook("Pinger B", "lb", []string{"script.la.ping"}, "pong")
			if reentrant {
				srcB = strings.ReplaceAll(srcB, "REENTRANT", "reentrant = true, max_repeats = 1,")
			}
			as, _ := bindScript(t, adm, "a", strings.ReplaceAll(lcHook("Pinger A", "la", []string{"script.lc.go", "script.lb.pong"}, "ping"), "REENTRANT", ""), box)
			bs, bb := bindScript(t, adm, "b", strings.ReplaceAll(srcB, "REENTRANT", ""), box)
			r := ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/go/runs", map[string]any{})
			runAutomation(t, e, true)
			// Click(0) → A.go(1) → B.ping(2) → A.pong(3) → B.ping(4): B is back.
			ra, rb := lcRuns(t, e, as), lcRuns(t, e, bs)
			var loops int
			_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_deliveries WHERE reason = 'loop_detected'`).Scan(&loops)
			var limited string
			_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(c.limited, '') FROM script_chains c JOIN script_runs x ON x.chain_id = c.id WHERE x.id = $1`, r["id"]).Scan(&limited)
			if !reentrant {
				var bDelivery string
				_ = e.pool.QueryRow(e.ctx, `SELECT binding_id::text FROM script_deliveries WHERE reason = 'loop_detected'`).Scan(&bDelivery)
				if len(ra) != 2 || len(rb) != 1 || loops != 1 || bDelivery != bb[0] || limited != "loop" {
					t.Fatalf("A ran %d, B ran %d, loops %d (on %s), chain limited %q", len(ra), len(rb), loops, bDelivery, limited)
				}
				// Checked again when it runs: B's delivery queued again with
				// an ancestry that holds B (as if queued under a version that
				// was reentrant) is skipped there.
				e.exec(`UPDATE script_deliveries d SET state = 'queued', next_at = now(), attempts = 0, reason = NULL,
					lineage = (SELECT x.lineage FROM script_runs x WHERE x.id = d.last_run_id) WHERE d.binding_id = $1 AND d.state = 'succeeded'`, bb[0])
				runAutomation(t, e, true)
				_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_deliveries WHERE binding_id = $1 AND reason = 'loop_detected'`, bb[0]).Scan(&loops)
				if rb = lcRuns(t, e, bs); len(rb) != 1 || loops != 2 {
					t.Fatalf("a delivery whose ancestry holds its own hook, at run time: B ran %d, loops %d", len(rb), loops)
				}
			} else {
				// B comes back once (max_repeats 1, at depth 4); A.pong would
				// come back at depth 5, past the depth limit, which says why
				// (the depth limit goes first; its run is recorded skipped).
				succeeded := func(rs []map[string]any) (n int) {
					for _, x := range rs {
						if x["state"] == "succeeded" {
							n++
						}
					}
					return n
				}
				if succeeded(rb) != 2 || succeeded(ra) != 2 || limited != "depth" {
					t.Fatalf("A ran %d, B ran %d, loops %d, chain limited %q", succeeded(ra), succeeded(rb), loops, limited)
				}
			}
			// What the person sees of it: their own run, succeeded; no word
			// of the loop.
			_, body, _ := ed.do("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
			if strings.Contains(string(body), "loop") || strings.Contains(string(body), "lineage") {
				t.Fatalf("the person's view mentions the loop: %s", body)
			}
		})
	}
}

// A hook that sets itself off: reentrant with max_repeats 1, it runs
// once more and then is stopped, loop_detected; never by the depth.
func TestScriptsLineageReentrantMaxRepeats(t *testing.T) {
	e, adm, ed, box := lcWorld(t)
	_, bc := bindScript(t, adm, "go", lcClick, box)
	src := strings.ReplaceAll(lcHook("Ticker", "lt", []string{"script.lc.go", "script.lt.tick"}, "tick"), "REENTRANT", "reentrant = true, max_repeats = 1,")
	ts, tb := bindScript(t, adm, "ticker", src, box)
	r := ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/go/runs", map[string]any{})
	runAutomation(t, e, true)
	// Click(0) → go(1) → tick(2) → tick(3, back once) → tick(4): stopped.
	ticks := 0
	for _, x := range lcRuns(t, e, ts) {
		if res, _ := x["result"].(map[string]any); x["state"] == "succeeded" && res != nil {
			ticks++
		}
	}
	var loops int
	var limited string
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_deliveries WHERE binding_id = $1 AND reason = 'loop_detected'`, tb[0]).Scan(&loops)
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(c.limited, '') FROM script_chains c JOIN script_runs x ON x.chain_id = c.id WHERE x.id = $1`, r["id"]).Scan(&limited)
	if ticks != 3 || loops != 1 || limited != "loop" {
		t.Fatalf("the ticker ran %d times (go and 2 ticks), loops %d, chain limited %q", ticks, loops, limited)
	}
}

// One event that sets off more than ChainMaxPerHop hooks at one depth:
// the rest are skipped, chain_limit, and the chain says fanout.
func TestScriptsLineageFanoutCap(t *testing.T) {
	e, adm, ed, box := lcWorld(t)
	_, bc := bindScript(t, adm, "go", lcClick, box)
	for i := 0; i < 9; i++ {
		bindScript(t, adm, fmt.Sprintf("listener-%d", i), strings.ReplaceAll(lcHook(fmt.Sprintf("Listener %d", i), "", []string{"script.lc.go"}, ""), "REENTRANT", ""), box)
	}
	r := ed.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bc[0]+"/go/runs", map[string]any{})
	runAutomation(t, e, true)
	var ran, cut int
	var limited string
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE state = 'succeeded'), count(*) FILTER (WHERE reason = 'chain_limit') FROM script_deliveries`).Scan(&ran, &cut)
	_ = e.pool.QueryRow(e.ctx, `SELECT coalesce(c.limited, '') FROM script_chains c JOIN script_runs x ON x.chain_id = c.id WHERE x.id = $1`, r["id"]).Scan(&limited)
	if ran != 8 || cut != 1 || limited != "fanout" {
		t.Fatalf("9 hooks on one event: %d ran, %d cut, chain limited %q", ran, cut, limited)
	}
}

// The static graph: approving a version, or binding it, that makes a loop
// possible says so with the path (a warning; it is approved and bound).
// Bindings in folders apart are not a loop.
func TestScriptsLineageStaticGraphWarns(t *testing.T) {
	e, adm, _, box := lcWorld(t)
	apart := adm.mkdir(adm.root(), "Stark Industries")
	srcP := strings.ReplaceAll(lcHook("Ping P", "lp", []string{"script.lq.pong"}, "ping"), "REENTRANT", "")
	srcQ := strings.ReplaceAll(lcHook("Pong Q", "lq", []string{"script.lp.ping"}, "pong"), "REENTRANT", "")
	bindScript(t, adm, "p", srcP, box)
	// Q's review: with P approved, Q makes P → Q → P possible.
	qv := xrUpload(t, adm, "q", srcQ)
	rev := adm.ok("GET", "/api/v1/admin/script-versions/"+qv, nil)
	w := list(rev["cycle_warnings"])
	if len(w) == 0 || !strings.Contains(fmt.Sprint(w[0]["path"]), "script.lp.ping") || w[0]["all_reentrant"] != false {
		t.Fatalf("the review's cycle warnings: %v", rev["cycle_warnings"])
	}
	adm.ok("POST", "/api/v1/admin/script-versions/"+qv+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	var qid string
	_ = e.pool.QueryRow(e.ctx, `SELECT script_id::text FROM script_versions WHERE id = $1`, qv).Scan(&qid)
	// Bound apart from P: no loop; bound with P: the warning, and bound.
	b1 := adm.expect(201, "POST", "/api/v1/admin/scripts/"+qid+"/bindings", map[string]any{"folder_id": apart})
	if len(list(b1["cycle_warnings"])) != 0 {
		t.Fatalf("bound apart: %v", b1["cycle_warnings"])
	}
	b2 := adm.expect(201, "POST", "/api/v1/admin/scripts/"+qid+"/bindings", map[string]any{"folder_id": box})
	if len(list(b2["cycle_warnings"])) == 0 || b2["id"] == nil {
		t.Fatalf("bound with P: %v", b2)
	}
}
