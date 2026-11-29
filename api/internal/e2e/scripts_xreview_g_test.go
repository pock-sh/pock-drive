package e2e

import (
	"strings"
	"testing"
)

// External review (2026-11), finding G: a queued delivery ran under a
// later version and its where filter without the filter being checked
// again, and the review diff compared hooks by event name only.

const xrHookSrc = `
return drive.script {
  api = 1, title = "Watcher",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["folder.created"] = { WHERE run = function(ctx)
    drive.folders.ensure(ctx.binding.folder_id, "Seen " .. ctx.event.node.name)
    return {}
  end } },
}`

// approveOver approves a version as reviewed, against the review's
// baseline (finding D).
func approveOver(t *testing.T, admin *client, vid string, extra map[string]any) map[string]any {
	t.Helper()
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)
	body := map[string]any{"version_sha256": rev["sha256"]}
	if rev["baseline"] != nil {
		body["baseline"] = rev["baseline"]
	}
	for k, v := range extra {
		body[k] = v
	}
	return admin.ok("POST", "/api/v1/admin/script-versions/"+vid+"/approve", body)
}

func TestScriptsXReviewGFilterRecheckedAtDelivery(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm := e.as(admin)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	inbox := adm.mkdir(tower, "Inbox")
	v1 := xrUpload(t, adm, "watcher", strings.Replace(xrHookSrc, "WHERE", `where = { under = "Inbox" },`, 1))
	approveOver(t, adm, v1, nil)
	sid := adm.ok("GET", "/api/v1/admin/script-versions/"+v1, nil)["script_id"].(string)
	adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": tower})
	runAutomation(t, e, false)

	adm.mkdir(inbox, "Mark 42")
	dispatchAll(t, e) // queued under v1, its filter matched
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE state = 'queued'`); n != 1 {
		t.Fatalf("%d queued", n)
	}

	// v2 reacts to the Archive only: the same hook, another filter.
	v2 := xrUpload(t, adm, "watcher", strings.Replace(xrHookSrc, "WHERE", `where = { under = "Archive" },`, 1))
	rev := adm.ok("GET", "/api/v1/admin/script-versions/"+v2, nil)
	ch := rev["change"].(map[string]any)
	if got := list2(ch["changed_hooks"]); got != "folder.created" {
		t.Errorf("the review should show the hook's filter changed: %v", ch)
	}
	if rev["pending_deliveries"] != float64(1) {
		t.Errorf("the review should say one delivery waits under another version: %v", rev["pending_deliveries"])
	}
	approveOver(t, adm, v2, nil)
	runAutomation(t, e, false)

	kids := pxNames(adm, tower)
	for _, k := range kids {
		if k == "Seen Mark 42" {
			t.Fatalf("the delivery ran under v2 although v2's filter does not match: %v", kids)
		}
	}
	var state, reason string
	if err := e.pool.QueryRow(e.ctx, `SELECT state, coalesce(reason, '') FROM script_deliveries`).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "skipped" || reason != "filter_changed" {
		t.Fatalf("the delivery should be skipped, visibly: %s %s", state, reason)
	}
	// Each delivery records the version and the rule it was admitted by.
	if n := countRows(t, e, `SELECT count(*) FROM script_deliveries WHERE version_id = $1 AND filter::text LIKE '%Inbox%'`, v1); n != 1 {
		t.Fatalf("the delivery's admitting version and rule are not recorded")
	}
}

// The diff shows a change of reentrant and of a schedule.
func TestScriptsXReviewGDiffShowsHookChanges(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Scripts.Parts.Hooks, e.svc.Scripts.Parts.Schedules = true, true // hooks and schedules may be approved (the release switches); automation itself stays off
	adm := e.as(admin)
	v1 := xrUpload(t, adm, "watcher", strings.Replace(xrHookSrc, "WHERE", ``, 1))
	approveOver(t, adm, v1, nil)
	v2 := xrUpload(t, adm, "watcher", strings.Replace(xrHookSrc, "WHERE", `reentrant = true,`, 1))
	ch := adm.ok("GET", "/api/v1/admin/script-versions/"+v2, nil)["change"].(map[string]any)
	if got := list2(ch["changed_hooks"]); got != "folder.created" {
		t.Errorf("reentrant changed: %v", ch)
	}
}

func list2(v any) string {
	var out []string
	if a, ok := v.([]any); ok {
		for _, x := range a {
			s, _ := x.(string)
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}
