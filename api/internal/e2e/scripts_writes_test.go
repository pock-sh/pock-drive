package e2e

import (
	"encoding/json"
	"testing"
	"time"
)

// What a run wrote is on its record as it happens, with the person who
// clicked, before the run ends (review M3): a run cut off mid-way (here
// revoked while it spins; in production, a server that stops) leaves its
// writes attributable to the run and to that person.
func TestScriptsWritesRecordedAsTheyHappen(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor := e.as("harrison@pock.example"), e.as("carl@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, editor, "editor")
	scriptID, bs := bindScript(t, admin, "maker", `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    make = { label = "Make", where = "subtree", who = { run = { min_role = "editor" } }, run = function(ctx)
      drive.folders.ensure(ctx.binding.folder_id, "Made")
      while true do end
    end },
  },
}`, box)
	principal := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil)["principal"].(map[string]any)["id"].(string)

	done := make(chan map[string]any, 1)
	go func() {
		_, b, _ := editor.do("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		done <- out
	}()

	var runID, caller, state string
	var writes []map[string]any
	// The intent ("started") comes first, then the outcome in its place.
	for deadline := time.Now().Add(15 * time.Second); len(writes) == 0 || writes[0]["outcome"] == "started"; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no write recorded while the run was going")
		}
		var raw []byte
		err := e.pool.QueryRow(e.ctx, `SELECT id::text, caller_id::text, state, writes FROM script_runs WHERE script_id = $1`, scriptID).
			Scan(&runID, &caller, &state, &raw)
		if err == nil {
			_ = json.Unmarshal(raw, &writes)
		}
	}
	if state != "running" || caller != editor.user["id"] {
		t.Fatalf("state %s caller %s", state, caller)
	}
	made := ""
	for _, it := range list(admin.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		if it["name"] == "Made" {
			made = it["id"].(string)
		}
	}
	w := writes[0]
	if len(writes) != 1 || w["method"] != "drive.folders.ensure" || w["target"] != box || w["outcome"] != "ok" || w["node"] != made || made == "" {
		t.Fatalf("writes %v (made %s)", writes, made)
	}
	// The folder's own event names the script's identity.
	var actor string
	if err := e.pool.QueryRow(e.ctx, `SELECT actor_id::text FROM events WHERE type = 'folder.created' AND node_id = $1`, made).Scan(&actor); err != nil || actor != principal {
		t.Fatalf("event actor %s %v, want %s", actor, err, principal)
	}

	admin.ok("POST", "/api/v1/admin/scripts/"+scriptID+"/revoke", map[string]any{"reason": "cut off"})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not stop after revoke")
	}
	run := admin.ok("GET", "/api/v1/script-runs/"+runID, nil)
	if run["state"] != "failed" || len(list(run["writes"])) != 1 || run["caller"].(map[string]any)["id"] != editor.user["id"] {
		t.Fatalf("after: %v", run)
	}
	if calls := list(run["calls"]); len(calls) == 0 || calls[0]["target"] != box {
		t.Fatalf("calls %v", calls)
	}
	// The person who clicked doesn't see what it wrote (admins do).
	if r := editor.ok("GET", "/api/v1/script-runs/"+runID, nil); len(list(r["writes"])) != 0 {
		t.Fatalf("redacted view shows writes: %v", r["writes"])
	}
}

// A write that can't be recorded is not made, and the run stops (second
// review L-b): the record of intent comes before the write, and its
// failure cancels the run, so a pcall can't carry on past it.
func TestScriptsWriteNotRecordedIsNotMade(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor := e.as("harrison@pock.example"), e.as("carl@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, editor, "editor")
	_, bs := bindScript(t, admin, "maker", `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    make = { label = "Make", who = { run = { min_role = "editor" } }, run = function(ctx)
      local ok = pcall(drive.folders.ensure, ctx.binding.folder_id, "First")
      return { carried_on = true }
    end },
  },
}`, box)
	// The record of writes refuses any change.
	for _, q := range []string{
		`CREATE FUNCTION no_writes() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF NEW.writes IS DISTINCT FROM OLD.writes THEN RAISE EXCEPTION 'no writes record'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER no_writes BEFORE UPDATE ON script_runs FOR EACH ROW EXECUTE FUNCTION no_writes()`,
	} {
		if _, err := e.pool.Exec(e.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	r := editor.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
	if r["state"] != "failed" || r["result"] != nil {
		t.Fatalf("run: %v", r)
	}
	if kids := list(admin.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]); len(kids) != 0 {
		t.Fatalf("made without a record: %v", kids)
	}
	if code := admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["error"].(map[string]any)["code"]; code != "stopped" {
		t.Fatalf("error code %v", code)
	}

	// The intent is recorded but the outcome can't be: the write is made
	// (it can't be taken back), stays on the record as "started", and the
	// run stops.
	if _, err := e.pool.Exec(e.ctx, `CREATE OR REPLACE FUNCTION no_writes() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.writes::text LIKE '%"outcome": "ok"%' THEN RAISE EXCEPTION 'no outcome record'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	r = editor.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
	full := admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	writes := list(full["writes"])
	if r["state"] != "failed" || full["error"].(map[string]any)["code"] != "stopped" || len(writes) != 1 || writes[0]["outcome"] != "started" {
		t.Fatalf("outcome not recorded: %v %v", r["state"], full)
	}
	if kids := list(admin.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]); len(kids) != 1 {
		t.Fatalf("children: %v", kids)
	}
}
