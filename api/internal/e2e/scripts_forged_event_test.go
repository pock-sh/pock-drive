package e2e

import "testing"

// Review B (namespace ownership at dispatch): a script's own event reaches
// hooks only when the script named on it belongs to the repository that
// owns the event's namespace. drive.events.emit checks this when a script
// announces; the dispatcher checks it again for every event it reads, so
// an event row naming another repository's script (a forged one) reaches
// nobody. The mutation that drops the dispatcher's check must fail here.
func TestScriptsForgedScriptEventReachesNobody(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm := e.as(admin)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	_, mb := bindScript(t, adm, "maker", makerSrc, tower)
	listener, _ := bindScript(t, adm, "listener", listenerSrc, tower)
	runAutomation(t, e, false)
	adm.ok("POST", "/api/v1/nodes/"+tower+"/actions/"+mb[0]+"/make/runs", map[string]any{})
	runAutomation(t, e, false)
	heard := func() int {
		t.Helper()
		return countRows(t, e, `SELECT count(*) FROM script_deliveries d JOIN events ev ON ev.seq = d.event_id WHERE ev.type = 'script.maker.made'`)
	}
	if n := heard(); n != 1 {
		t.Fatalf("the maker's own event: %d deliveries, want 1", n)
	}
	// The same event, naming the listener's script (its repository owns no
	// namespace "maker").
	e.exec(`INSERT INTO events (id, type, actor_id, actor_kind, channel, node_id, data, client)
		SELECT gen_random_uuid(), type, actor_id, actor_kind, channel, node_id, jsonb_set(data, '{script_id}', to_jsonb($1::text)), client
		FROM events WHERE type = 'script.maker.made'`, listener)
	runAutomation(t, e, false)
	if n := heard(); n != 1 {
		t.Fatalf("a forged maker event was delivered: %d deliveries, want 1", n)
	}
}
