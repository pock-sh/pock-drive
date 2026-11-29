package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// signal holds drive.read only (and, with RIGHTS, more). Its actions end
// differently depending on what the clicker can see, the way a script
// would to signal it through anything outcome-shaped (fourth review M).
const signal = `
return drive.script {
  api = 1, title = "Signal",
  rights = { { "drive.read", "binding" } RIGHTS },
  actions = {
    signal = { label = "Signal", who = { run = { min_role = "viewer" } },
      run = function(ctx)
        if drive.nodes.find(ctx.binding.folder_id, "Team") then
          local cs = {}
          for i = 1, 400 do cs[#cs + 1] = coroutine.create(function() end) end
          return { n = #cs }
        end
        error("no team")
      end },
    fine = { label = "Fine", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
    here = { label = "Here", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx) return { ok = true } end },
    revealfail = { label = "Reveal then fail", who = { run = { min_role = "viewer" } },
      form = { { name = "name", type = "text", label = "n", max_length = 100 } },
      run = function(ctx)
        local top = drive.folders.ensure(ctx.binding.folder_id, ctx.input.name)
        run.reveal(top.id)
        error("boom")
      end },
    many = { label = "Many", who = { run = { min_role = "viewer" } },
      run = function(ctx)
        for i = 1, 21 do
          local f = drive.folders.ensure(ctx.binding.folder_id, "Many " .. i)
          local ok, e = pcall(run.reveal, f.id)
          if not ok then return { at = i, code = e.code } end
        end
        return { at = 0 }
      end },
  },
}`

func signalScript(rights string) string { return strings.Replace(signal, "RIGHTS", rights, 1) }

// scriptEvents: the script.* events c reads on id's activity.
func scriptEvents(c *client, id string, routine bool) []map[string]any {
	q := ""
	if routine {
		q = "?include_routine=true"
	}
	var out []map[string]any
	for _, ev := range list(c.ok("GET", "/api/v1/nodes/"+id+"/activity"+q, nil)["items"]) {
		if strings.HasPrefix(fmt.Sprint(ev["type"]), "script.run") {
			out = append(out, ev)
		}
	}
	return out
}

// Fourth review M (ported TestReview4ReadOnlyScriptSignalsGuests and
// TestReview4RunDoneReachesStarWebhooks): a run leaves one event, the
// same whatever it found or how it ended, written when it starts (so its
// time says nothing about how long it ran), routine (not in the default
// activity, never to webhooks or the live stream), with exactly
// {run, script_id, version, action, binding_id}.
func TestScriptsRunEventIsOutcomeFree(t *testing.T) {
	r := review3Setup(t)
	e := r.e
	team := r.admin.mkdir(r.projects, "Team")
	r.admin.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	shareWith(r.admin, team, r.editor, "viewer") // the editor sees Team; the viewer and the guest don't
	_, bs := bindScript(t, r.admin, "signal", signalScript(""), r.projects, team)
	recv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer recv.Close()
	hook := r.editor.expect(201, "POST", "/api/v1/nodes/"+r.projects+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"*"}})

	states := map[string]bool{}
	run := func(c *client, action string) {
		m := c.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/"+action+"/runs", map[string]any{})
		code := ""
		if er, _ := m["error"].(map[string]any); er != nil {
			code = fmt.Sprint(er["code"])
		}
		states[fmt.Sprint(m["state"], code)] = true
	}
	run(r.editor, "signal") // quota
	run(r.viewer, "signal") // failed
	run(r.viewer, "fine")   // succeeded
	if len(states) != 3 {
		t.Fatalf("the runs should end three ways: %v", states)
	}
	// A run that writes, so the webhook has something it must receive.
	if m, _ := r.click(r.editor, r.plain, "wizard", map[string]any{"name": "Delivered"}); m["state"] != "succeeded" {
		t.Fatalf("wizard: %v", m)
	}

	if got := scriptEvents(r.guest, r.projects, false); len(got) != 0 {
		t.Fatalf("run events in the default activity: %v", got)
	}
	evs := scriptEvents(r.guest, r.projects, true)
	var mine []map[string]any
	for _, ev := range evs {
		if d, _ := ev["data"].(map[string]any); d["binding_id"] == bs[0] {
			mine = append(mine, ev)
		}
	}
	if len(mine) != 3 {
		t.Fatalf("want one event per run, got %d: %v", len(mine), mine)
	}
	for _, ev := range evs {
		d, _ := ev["data"].(map[string]any)
		var keys []string
		for k := range d {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if ev["type"] != "script.run_started" || ev["routine"] != true || strings.Join(keys, ",") != "action,binding_id,run,script_id,trigger,version" {
			t.Fatalf("event: %s", mustJSON(ev))
		}
	}

	// Webhooks: folder.created arrives, no script.run* ever does.
	count := func(typ string) int {
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM webhook_deliveries WHERE webhook_id = $1
			AND convert_from(payload, 'UTF8')::jsonb->>'type' LIKE $2`, hook["id"], typ).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for deadline := time.Now().Add(10 * time.Second); count("folder.created") == 0; time.Sleep(50 * time.Millisecond) {
		if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("folder.created never delivered")
		}
	}
	if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := count("script.run%"); n != 0 {
		t.Fatalf("%d run events delivered to a \"*\" webhook", n)
	}
}

// Fourth review M: the event is on the folder clicked, so a reader of the
// bound folder who can't open a subfolder never learns an action ran
// there.
func TestScriptsRunEventStaysOnTheClickedFolder(t *testing.T) {
	r := review3Setup(t)
	sub := r.admin.mkdir(r.projects, "Sub")
	r.admin.ok("PATCH", "/api/v1/nodes/"+sub, map[string]any{"restricted": true})
	shareWith(r.admin, sub, r.viewer, "viewer")
	_, bs := bindScript(t, r.admin, "here", signalScript(""), r.projects)
	if m := r.viewer.ok("POST", "/api/v1/nodes/"+sub+"/actions/"+bs[0]+"/here/runs", map[string]any{}); m["state"] != "succeeded" {
		t.Fatalf("run: %v", m)
	}
	if got := scriptEvents(r.viewer, sub, true); len(got) != 1 {
		t.Fatalf("the clicked folder's readers: %v", got)
	}
	for _, c := range []*client{r.guest, r.editor} {
		if got := scriptEvents(c, r.projects, true); len(got) != 0 {
			t.Fatalf("%s reads a run in a folder hidden from them: %v", c.user["email"], got)
		}
	}
}

// Fourth review L (ported TestReview4FailedRunStillReveals): a run that
// doesn't succeed reveals nothing, though it asked to; an admin sees what
// it made.
func TestScriptsFailedRunRevealsNothing(t *testing.T) {
	r := review3Setup(t)
	_, bs := bindScript(t, r.admin, "rf", signalScript(`, { "drive.create", "binding" }, { "drive.write_beyond_caller", "binding" }`), r.projects)
	m := r.viewer.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/revealfail/runs", map[string]any{"input": map[string]any{"name": "Half"}})
	if m["state"] != "failed" || len(list(m["revealed"])) != 0 {
		t.Fatalf("a failed run reveals: %v", m["revealed"])
	}
	full := r.admin.ok("GET", "/api/v1/script-runs/"+m["id"].(string), nil)
	half := r.admin.ok("GET", "/api/v1/resolve?path=/Projects/Half", nil)["id"]
	if w := list(full["writes"]); len(w) != 1 || fmt.Sprint(w[0]["created"]) != fmt.Sprint([]any{half}) || len(list(full["revealed"])) != 0 {
		t.Fatalf("admin's record: %s", mustJSON(full))
	}
}

// Fourth review L: revealed folders are checked as the clicker, not the
// script: one the script can still read but the clicker no longer can
// (their grant on Projects removed mid-run) is not linked.
func TestScriptsRevealIsCheckedAsTheClicker(t *testing.T) {
	r := review3Setup(t)
	done := make(chan map[string]any, 1)
	go func() {
		m, _ := r.click(r.viewer, r.beyond, "slow", map[string]any{"name": "Gone"})
		done <- m
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if code, _, _ := r.admin.do("GET", "/api/v1/resolve?path=/Projects/Gone", nil); code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Gone never appeared")
		}
	}
	var grant string
	if err := r.e.pool.QueryRow(r.e.ctx, `SELECT id::text FROM grants WHERE node_id = $1 AND principal_id = $2`, r.projects, r.viewer.user["id"]).Scan(&grant); err != nil && err != pgx.ErrNoRows {
		t.Fatal(err)
	}
	r.admin.ok("DELETE", "/api/v1/grants/"+grant, nil)
	m := <-done
	if m["state"] != "succeeded" || len(list(m["revealed"])) != 0 {
		t.Fatalf("revealed what only the script can still read: %v", m)
	}
	// The script's identity can still read it.
	var n int
	if err := r.e.pool.QueryRow(r.e.ctx, `SELECT count(*) FROM nodes WHERE name = 'Gone' AND trashed_at IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("Gone: %d %v", n, err)
	}
}

// Fourth review L: at most 20 folders are revealed; the 21st is quota.
func TestScriptsRevealCap(t *testing.T) {
	r := review3Setup(t)
	_, bs := bindScript(t, r.admin, "many", signalScript(`, { "drive.create", "binding" }`), r.projects)
	m := r.editor.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+bs[0]+"/many/runs", map[string]any{})
	res, _ := m["result"].(map[string]any)
	if m["state"] != "succeeded" || res["at"] != float64(21) || res["code"] != "quota" || len(list(m["revealed"])) != 20 {
		b, _ := json.Marshal(m)
		t.Fatalf("cap: %s", b)
	}
}

// Fourth review L: the gate admits by the same part of the rule on both
// folders, as its sentence says. Carl is a contributor on Projects (can
// upload there, not an editor) and an editor of Sub, which is sealed (an
// editor there, but no upload). For "min_role editor, or can upload" he
// passes by role on Sub and by upload on Projects: a different part on
// each folder, refused. On Projects itself upload holds on both: admitted.
// (TestAdmitsBoth has the mixed case both ways.)
func TestScriptsGateSamePartOnBothFolders(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, member := e.as("harrison@pock.example"), e.as("carl@pock.example")
	projects := admin.mkdir(admin.root(), "Projects")
	admin.ok("PATCH", "/api/v1/nodes/"+projects, map[string]any{"restricted": true})
	shareWith(admin, projects, member, "contributor")
	sub := admin.mkdir(projects, "Sub")
	shareWith(admin, sub, member, "editor")
	admin.ok("POST", "/api/v1/nodes/"+sub+"/seal", nil)
	_, bs := bindScript(t, admin, "gate", `
return drive.script {
  api = 1, title = "Gate",
  rights = { { "drive.read", "binding" } },
  actions = { go = { label = "Go", where = "subtree", who = { run = { min_role = "editor", can = "upload" } },
    run = function(ctx) return { ok = true } end } },
}`, projects)
	path := func(at string) string { return "/api/v1/nodes/" + at + "/actions/" + bs[0] + "/go/runs" }
	if code, b, _ := member.do("POST", path(sub), map[string]any{}); code < 400 {
		t.Fatalf("role on Sub, upload on Projects: admitted (%d %s)", code, b)
	}
	if m := member.ok("POST", path(projects), map[string]any{}); m["state"] != "succeeded" {
		t.Fatalf("upload on both: %v", m)
	}
}
