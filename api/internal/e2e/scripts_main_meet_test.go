package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// Where scripts meet what main added beside them (merge of 2026-11-24): the
// changes feed shows what a run wrote exactly as it shows what a person
// writes, and nothing of the run itself; the bell says nothing of runs.
func TestScriptsMeetChangesFeedAndBell(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	e.svc.Notifications = true
	adm, editor, watcher := e.as(admin), e.as(member), e.as(member2)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, editor, "editor")
	shareWith(adm, box, watcher, "viewer")
	_, bs := bindScript(t, adm, "maker", `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    make = { label = "Make", where = "subtree", who = { run = { min_role = "editor" } }, run = function(ctx)
      drive.folders.ensure(ctx.binding.folder_id, "Made")
      return { note = "run-private-result" }
    end },
    fail = { label = "Fail", where = "subtree", who = { run = { min_role = "editor" } }, run = function(ctx)
      error("run-private-error")
    end },
  },
}`, box)
	cur := watcher.feed("").Next

	hand := editor.mkdir(box, "ByHand")
	r := editor.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
	runID, _ := r["id"].(string)
	if r["state"] != "succeeded" || runID == "" {
		t.Fatalf("make: %v", r)
	}
	_, fb, _ := editor.do("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/fail/runs", map[string]any{})
	f := map[string]any{}
	_ = json.Unmarshal(fb, &f)
	failID, _ := f["id"].(string)
	made := ""
	for _, it := range list(adm.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		if it["name"] == "Made" {
			made, _ = it["id"].(string)
		}
	}
	if made == "" || failID == "" {
		t.Fatalf("made %q, failed run %q", made, failID)
	}

	cs, _, reset, raws := watcher.pull(cur, "")
	if reset != "" {
		t.Fatalf("a run reset the watcher's feed: %s", reset)
	}
	byHand, byRun := findChange(cs, "upsert", hand), findChange(cs, "upsert", made)
	if byHand == nil || byRun == nil {
		t.Fatalf("feed: by hand %v, by the run %v (all: %v)", byHand, byRun, cs)
	}
	// The same entry, field for field, as a person's write.
	hn, rn := byHand["node"].(map[string]any), byRun["node"].(map[string]any)
	for k := range hn {
		if _, ok := rn[k]; !ok {
			t.Errorf("the run's change lacks %q, which a person's has", k)
		}
	}
	for k := range rn {
		if _, ok := hn[k]; !ok {
			t.Errorf("the run's change has %q, which a person's lacks", k)
		}
	}
	if len(cs) != 2 {
		t.Errorf("feed has %d changes, want the two folders: %v", len(cs), cs)
	}
	for _, raw := range raws {
		for _, private := range []string{runID, failID, "run-private-result", "run-private-error", "script.run_started", bs[0]} {
			if strings.Contains(raw, private) {
				t.Errorf("the changes feed carries %q: %s", private, raw)
			}
		}
	}

	// The bell: whatever it holds for the watcher or the person who ran,
	// nothing of the runs.
	if _, err := e.svc.ProcessNotifications(e.ctx); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*client{"watcher": watcher, "editor": editor} {
		for _, p := range []string{"/api/v1/notifications", "/api/v1/notifications/count"} {
			code, b, _ := c.do("GET", p, nil)
			if code != 200 {
				t.Fatalf("%s %s: %d %s", name, p, code, b)
			}
			for _, private := range []string{runID, failID, "run-private-result", "run-private-error", bs[0]} {
				if strings.Contains(string(b), private) {
					t.Errorf("%s's %s carries %q: %s", name, p, private, b)
				}
			}
		}
	}
}
