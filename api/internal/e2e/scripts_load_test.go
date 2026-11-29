package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

const spinner = `
return drive.script {
  api = 1, title = "Spinner",
  rights = { { "drive.read", "binding" } },
  actions = {
    spin = { label = "Spin", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx) while true do end end },
    quick = { label = "Quick", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
  },
}`

// waitRun polls the newest run of a script until done(state) holds, and
// returns its id, state and error code.
func (e *env) waitRun(t *testing.T, scriptID string, done func(state string) bool, within time.Duration) (string, string, string) {
	t.Helper()
	var id, state string
	var errJSON []byte
	for deadline := time.Now().Add(within); ; time.Sleep(50 * time.Millisecond) {
		err := e.pool.QueryRow(e.ctx, `SELECT id::text, state, coalesce(error, 'null'::jsonb) FROM script_runs WHERE script_id = $1 ORDER BY queued_at DESC LIMIT 1`, scriptID).
			Scan(&id, &state, &errJSON)
		if err == nil && done(state) {
			var e struct{ Code string }
			_ = json.Unmarshal(errJSON, &e)
			return id, state, e.Code
		}
		if time.Now().After(deadline) {
			t.Fatalf("run state %q after %v", state, within)
		}
	}
}

// Review M1: one run in flight per person; a request that goes away stops
// its run; finished runs are reaped by age and per binding.
func TestScriptsRunLoadBounds(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer, other := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, viewer, "viewer")
	shareWith(admin, box, other, "viewer")
	scriptID, bs := bindScript(t, admin, "spinner", spinner, box)
	path := func(action string) string {
		return "/api/v1/nodes/" + box + "/actions/" + bs[0] + "/" + action + "/runs"
	}

	// One in flight per person: a second click is refused while the first
	// spins; someone else may still run.
	first := make(chan int, 1)
	go func() { code, _, _ := viewer.do("POST", path("spin"), map[string]any{}); first <- code }()
	e.waitRun(t, scriptID, func(s string) bool { return s == "running" }, 10*time.Second)
	viewer.expect(429, "POST", path("quick"), map[string]any{})
	other.ok("POST", path("quick"), map[string]any{})
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": true, "reason": "test"})
	<-first
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": false})
	viewer.ok("POST", path("quick"), map[string]any{}) // the place is given back

	// The rule holds across replicas (second review L-d): a run of theirs
	// still running on another server, within its lease, refuses the
	// click here; once its lease runs out (the server died), it no longer
	// counts.
	var last string
	if err := e.pool.QueryRow(e.ctx, `UPDATE script_runs SET state = 'running', lease_until = now() + interval '1 minute'
		WHERE id = (SELECT id FROM script_runs WHERE caller_id = $1 ORDER BY queued_at DESC LIMIT 1) RETURNING id::text`, viewer.user["id"]).Scan(&last); err != nil {
		t.Fatal(err)
	}
	viewer.expect(429, "POST", path("quick"), map[string]any{})
	if _, err := e.pool.Exec(e.ctx, `UPDATE script_runs SET lease_until = now() - interval '1 second' WHERE id = $1`, last); err != nil {
		t.Fatal(err)
	}
	viewer.ok("POST", path("quick"), map[string]any{})
	if _, err := e.pool.Exec(e.ctx, `UPDATE script_runs SET state = 'succeeded' WHERE id = $1`, last); err != nil {
		t.Fatal(err)
	}

	// The request goes away: the run stops well before its 30 s deadline,
	// recorded as stopped.
	ctx, cancel := context.WithTimeout(e.ctx, 700*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+path("spin"), bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Drive-Request", "1")
	start := time.Now()
	if resp, err := viewer.http.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("the spin answered %d", resp.StatusCode)
	}
	_, state, code := e.waitRun(t, scriptID, func(s string) bool { return s != "running" }, 10*time.Second)
	if state != "failed" || code != "stopped" || time.Since(start) > 8*time.Second {
		t.Fatalf("after the request went away: %s %s in %v", state, code, time.Since(start))
	}
	viewer.ok("POST", path("quick"), map[string]any{}) // and its place is free again

	// Retention: by count per binding, then by age; never a run in flight.
	count := func() (n int) {
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_runs WHERE script_id = $1`, scriptID).Scan(&n)
		return n
	}
	for i := 0; i < 3; i++ {
		other.ok("POST", path("quick"), map[string]any{})
	}
	var newest string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM script_runs WHERE script_id = $1 ORDER BY queued_at DESC LIMIT 1`, scriptID).Scan(&newest)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO script_runs (id, script_id, version_id, binding_id, trigger, entry, key, state, queued_at)
		SELECT gen_random_uuid(), script_id, version_id, binding_id, 'click', 'spin', 'k-live', 'running', now() - interval '400 days'
		FROM script_runs WHERE id = $1`, newest); err != nil {
		t.Fatal(err)
	}
	e.svc.Scripts.RunsPerBinding = 2
	if _, err := e.svc.ReapScriptRuns(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 3 { // the newest two finished, and the one in flight
		t.Fatalf("%d runs after the per-binding cap", n)
	}
	var kept bool
	_ = e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM script_runs WHERE id = $1)`, newest).Scan(&kept)
	if !kept {
		t.Fatal("the newest run was reaped")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE script_runs SET finished_at = now() - interval '31 days' WHERE id = $1`, newest); err != nil {
		t.Fatal(err)
	}
	e.svc.Scripts.RunsPerBinding = 1000
	if _, err := e.svc.ReapScriptRuns(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("%d runs after the age limit", n)
	}
}
