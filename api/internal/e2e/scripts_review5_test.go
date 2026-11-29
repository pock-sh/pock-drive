package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Fifth review H1 (ported TestReview5DbReadAuditSignalsGuests): a script
// with only drive.read and db.read reads a database when the person who
// clicked can see Team. The read leaves no event (R1): a guest who can see
// the database reads the same activity after either person's run. The
// read is on the run, for admins.
func TestScriptsReadsLeaveNoEvent(t *testing.T) {
	r := review3Setup(t)
	d, err := core.NewDatabases(core.DatabaseLimits{TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r.e.svc.Databases = d
	r.e.svc.DatabaseReadAuditEvery = time.Nanosecond // record every read that is recorded at all
	t.Cleanup(func() { r.e.svc.Databases = nil; d.Close() })
	team := r.admin.mkdir(r.projects, "Team")
	r.admin.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	shareWith(r.admin, team, r.editor, "viewer")
	dbID := createDB(r.admin, r.projects, "todo.sqlite")["node_id"].(string)
	_, bs := bindScript(t, r.admin, "r5", `
return drive.script {
  api = 1, title = "R5",
  rights = { { "drive.read", "binding" }, { "db.read", "binding" } },
  actions = {
    signal = { label = "Signal", who = { run = { min_role = "viewer" } },
      form = { { name = "db", type = "text", label = "db", max_length = 100 } },
      run = function(ctx)
        if drive.nodes.find(ctx.binding.folder_id, "Team") then drive.db.describe(ctx.input.db) end
        return { ok = true }
      end },
  },
}`, r.projects, team)
	seen := func() string {
		out := ""
		for _, id := range []string{dbID, r.projects} {
			for _, ev := range list(r.guest.ok("GET", "/api/v1/nodes/"+id+"/activity?include_routine=true", nil)["items"]) {
				if ev["type"] != "script.run_started" { // one per run, whoever ran it
					out += fmt.Sprint(ev["id"], " ")
				}
			}
		}
		return out
	}
	var events int
	count := func() int {
		if err := r.e.pool.QueryRow(r.e.ctx, `SELECT count(*) FROM events WHERE type <> 'script.run_started' AND channel = 'script'`).Scan(&events); err != nil {
			t.Fatal(err)
		}
		return events
	}
	click := func(c *client) map[string]any {
		m := c.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/signal/runs", map[string]any{"input": map[string]any{"db": dbID}})
		return r.admin.ok("GET", "/api/v1/script-runs/"+m["id"].(string), nil)
	}
	reads := func() (n int) {
		if err := r.e.pool.QueryRow(r.e.ctx, `SELECT coalesce(sum(reads), 0) FROM database_read_stats WHERE node_id = $1`, dbID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	click(r.viewer) // can't see Team: no read
	before, counted := seen(), reads()
	full := click(r.editor) // sees Team: reads the database
	if after := seen(); after != before {
		t.Fatalf("the guest's activity changed with what the clicker can see: %s -> %s", before, after)
	}
	if n := count(); n != 0 {
		t.Fatalf("%d events by the script's identity", n)
	}
	if n := reads(); n != counted {
		t.Fatalf("the run's read was counted: %d -> %d", counted, n)
	}
	var described bool
	for _, c := range list(full["calls"]) {
		described = described || c["method"] == "drive.db.describe"
	}
	if !described {
		t.Fatalf("the read is not on the run: %v", full["calls"])
	}
	// The same read by a person is still audited.
	r.editor.ok("GET", "/api/v1/nodes/"+dbID+"/database", nil)
	if after := seen(); after == before || reads() == counted {
		t.Fatal("a person's database read is no longer recorded")
	}
}

// Fifth review H2 (ported TestReview5ManagerReadsOutcomeViaRunID): a
// manager of the bound folder who can't see Team takes run ids from
// script.run_started; each resolves like a missing run (R2). The person
// who ran it and admins read it.
func TestScriptsRunIsReadByItsClickerAndAdminsOnly(t *testing.T) {
	r := review3Setup(t)
	team := r.admin.mkdir(r.projects, "Team")
	r.admin.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	shareWith(r.admin, team, r.viewer, "viewer") // the viewer sees Team; the editor (a manager of Projects) and the guest don't
	r.editor.expect(404, "GET", "/api/v1/nodes/"+team, nil)
	_, bs := bindScript(t, r.admin, "r4ro", signalScript(""), r.projects, team)
	tok := r.editor.withToken(r.editor.tokenFor("projects", map[string]any{"root_node_id": r.projects}))
	runs := map[string]*client{}
	for _, c := range []*client{r.viewer, r.guest} {
		m := c.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/signal/runs", map[string]any{})
		runs[m["id"].(string)] = c
	}
	n := 0
	for _, ev := range list(r.editor.ok("GET", "/api/v1/nodes/"+r.projects+"/activity?include_routine=true", nil)["items"]) {
		d, _ := ev["data"].(map[string]any)
		if ev["type"] != "script.run_started" {
			continue
		}
		id := fmt.Sprint(d["run"])
		n++
		for _, c := range []*client{r.editor, tok, r.guest, r.viewer} {
			if c == runs[id] {
				c.ok("GET", "/api/v1/script-runs/"+id, nil)
				continue
			}
			c.expect(404, "GET", "/api/v1/script-runs/"+id, nil)
		}
		r.admin.ok("GET", "/api/v1/script-runs/"+id, nil)
	}
	if n != 2 {
		t.Fatalf("%d run events", n)
	}
}

// Fifth review L (R4): when every slot stays busy past the queue wait,
// another person's click is refused with one fixed answer; once a slot
// frees, it runs.
func TestScriptsBusyIsOneAnswer(t *testing.T) {
	r := review3Setup(t)
	r.e.svc.Scripts = core.NewScripts(core.ScriptsConfig{Runner: r.e.svc.Scripts.Runner, Limits: r.e.svc.Scripts.Limits,
		Slots: 1, QueueWait: 300 * time.Millisecond, Parts: r.e.svc.Scripts.Parts})
	_, bs := bindScript(t, r.admin, "busy", `
return drive.script {
  api = 1, title = "Busy",
  rights = { { "drive.read", "binding" } },
  actions = {
    slow = { label = "Slow", who = { run = { min_role = "viewer" } },
      run = function(ctx) local x = 0 for i = 1, 8e7 do x = x + i end return { x = x } end },
    fine = { label = "Fine", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
  },
}`, r.projects)
	path := func(a string) string { return "/api/v1/nodes/" + r.projects + "/actions/" + bs[0] + "/" + a + "/runs" }
	done := make(chan int, 1)
	go func() {
		code, _, _ := r.viewer.do("POST", path("slow"), map[string]any{})
		done <- code
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var n int
		_ = r.e.pool.QueryRow(r.e.ctx, `SELECT count(*) FROM script_runs WHERE state = 'running'`).Scan(&n)
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slow run never started")
		}
	}
	start := time.Now()
	code, b, hd := r.guest.do("POST", path("fine"), map[string]any{})
	if code != 429 || hd.Get("Retry-After") != "5" || !strings.Contains(string(b), "the drive is running as many actions as it can; try again in a moment") {
		t.Fatalf("busy: %d %s %v", code, b, hd)
	}
	if waited := time.Since(start); waited < 250*time.Millisecond {
		t.Fatalf("refused after %s, not after the queue wait", waited)
	}
	if code := <-done; code != 200 {
		t.Fatalf("slow run: %d", code)
	}
	r.guest.ok("POST", path("fine"), map[string]any{})
}

// Fifth review L: the run event is written when the run starts, so its
// time is the run's start whatever the run then does.
func TestScriptsRunEventIsWrittenAtStart(t *testing.T) {
	r := review3Setup(t)
	_, bs := bindScript(t, r.admin, "slow", `
return drive.script {
  api = 1, title = "Slow",
  rights = { { "drive.read", "binding" } },
  actions = {
    slow = { label = "Slow", who = { run = { min_role = "viewer" } },
      run = function(ctx) local x = 0 for i = 1, 3e7 do x = x + i end return { x = x } end },
  },
}`, r.projects)
	m := r.viewer.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/slow/runs", map[string]any{})
	full := r.admin.ok("GET", "/api/v1/script-runs/"+m["id"].(string), nil)
	started, _ := time.Parse(time.RFC3339Nano, full["started_at"].(string))
	finished, _ := time.Parse(time.RFC3339Nano, full["finished_at"].(string))
	if finished.Sub(started) < 300*time.Millisecond {
		t.Fatalf("the run was too quick to tell: %s", finished.Sub(started))
	}
	evs := scriptEvents(r.admin, r.projects, true)
	if len(evs) != 1 {
		t.Fatalf("%d run events", len(evs))
	}
	at, _ := time.Parse(time.RFC3339Nano, evs[0]["at"].(string))
	if !at.Equal(started) {
		t.Fatalf("the event's time %s is not the run's start %s (finished %s)", at, started, finished)
	}
}
