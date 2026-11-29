package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// External review (2026-11): findings on the seven project scripts
// (examples/project-scripts, vendored from pock-projects/scripts), run
// as TestScriptsProjectExamples runs them.

type pxWorld struct {
	e                            *env
	adm, lead, creator, stranger *client
	projects, tower, inbox       string
	scripts, bindings            map[string]string
	group                        string
}

func (w *pxWorld) action(folder, path, action string) string {
	return "/api/v1/nodes/" + folder + "/actions/" + w.bindings[path] + "/" + action
}

// pxSetup is TestScriptsProjectExamples' drive: Projects (restricted, the
// admin and the lead manage it, the creator and the stranger view it), the
// "Project creators" group with the creator in it, the seven scripts
// approved and bound to Projects, automation on. With tower, it also
// creates the Avengers Tower project through create_project.
func pxSetup(t *testing.T, tower bool) *pxWorld {
	t.Helper()
	e := dbSetup(t, core.DatabaseLimits{})
	e.scriptsOn(t)
	automationOn(e)
	w := &pxWorld{e: e, adm: e.as(admin), lead: e.as(member), creator: e.as(member2), stranger: e.as(contractor),
		scripts: map[string]string{}, bindings: map[string]string{}}
	w.projects = w.adm.mkdir(w.adm.root(), "Projects")
	w.adm.ok("PATCH", "/api/v1/nodes/"+w.projects, map[string]any{"restricted": true})
	shareWith(w.adm, w.projects, w.adm, "manager")
	shareWith(w.adm, w.projects, w.lead, "manager")
	shareWith(w.adm, w.projects, w.creator, "viewer")
	shareWith(w.adm, w.projects, w.stranger, "viewer")
	w.group = w.adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Project creators"})["id"].(string)
	w.adm.expect(204, "POST", "/api/v1/admin/groups/"+w.group+"/members", map[string]any{"user_id": w.creator.user["id"]})
	bundle, err := scriptdecl.BuildBundle(projectScripts(t))
	if err != nil {
		t.Fatal(err)
	}
	code, up := w.adm.gzipPost("POST", "/api/v1/admin/scripts/bundles", bundle)
	if code != 201 {
		t.Fatalf("upload: %d %v", code, up)
	}
	for _, v := range list(up["versions"]) {
		if v["state"] != "fetched" {
			t.Fatalf("%v: %v", v["path"], w.adm.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)["problems"])
		}
		approveOver(t, w.adm, v["id"].(string), nil)
		w.scripts[v["path"].(string)] = v["script_id"].(string)
	}
	for path, sid := range w.scripts {
		w.bindings[path] = w.adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": w.projects})["id"].(string)
	}
	runAutomation(t, e, false)
	if tower {
		run := w.creator.ok("POST", w.action(w.projects, "scripts/create_project.lua", "create_project")+"/runs", map[string]any{"input": pxInput("Avengers Tower")})
		if run["state"] != "succeeded" {
			t.Fatalf("create_project: %v", w.adm.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil))
		}
		w.tower = pxChild(t, w.adm, w.projects, "Avengers Tower")
		w.inbox = pxChild(t, w.adm, w.tower, "Inbox")
		runAutomation(t, e, false)
	}
	return w
}

func pxInput(name string) map[string]any {
	var site map[string]any
	_ = json.Unmarshal([]byte(atSite), &site)
	return map[string]any{"name": name, "code": "AT-0001", "site": site, "kind": "tower", "storeys": 3, "basements": 1}
}

// faultOnce makes the n-th host call of method (counting from 1, across
// runs) fail as a run whose worker died would (stopped), once.
func faultOnce(t *testing.T, method string, n int) *int {
	t.Helper()
	seen, fired := 0, new(int)
	core.ScriptCallFault = func(m string) *scriptexec.HostError {
		if m != method {
			return nil
		}
		if seen++; seen == n && *fired == 0 {
			*fired = 1
			return &scriptexec.HostError{Code: scriptexec.CodeStopped, Message: "injected: the worker died here"}
		}
		return nil
	}
	t.Cleanup(func() { core.ScriptCallFault = nil })
	return fired
}

// ---- E: tidy trashes a request folder with a hidden child ----------------

func TestScriptsXReviewETidyKeepsNonEmptyRequests(t *testing.T) {
	w := pxSetup(t, true)
	old := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	req := w.lead.mkdir(w.inbox, old+" Survey photos")
	// A private folder in the request the editor running tidy can't see.
	private := w.adm.mkdir(req, "Client private")
	w.adm.ok("PATCH", "/api/v1/nodes/"+private, map[string]any{"restricted": true})
	empty := w.lead.mkdir(w.inbox, old+" Nothing came")
	editor := w.stranger // a viewer of Projects, made an editor of it
	shareWith(w.adm, w.projects, editor, "editor")
	ti := w.action(w.tower, "scripts/tidy.lua", "tidy")
	r := editor.ok("POST", ti+"/runs", map[string]any{"input": map[string]any{"older_than": 31}})
	if r["state"] != "succeeded" {
		t.Fatalf("tidy: %v", w.adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil))
	}
	trashed := func(id string) bool {
		return countRows(t, w.e, `SELECT count(*) FROM nodes WHERE id = $1 AND trashed_at IS NOT NULL`, id) == 1
	}
	if !trashed(empty) {
		t.Errorf("the empty request was kept")
	}
	if trashed(req) || trashed(private) {
		t.Fatalf("tidy trashed a request folder holding a child the editor can't see: %v", r["result"])
	}
}

// ---- F: at-least-once delivery ------------------------------------------

func pxUploadDrawing(t *testing.T, w *pxWorld) (box, file string) {
	t.Helper()
	req := w.lead.ok("POST", w.action(w.tower, "scripts/request_files.lua", "request_files")+"/runs",
		map[string]any{"input": map[string]any{"subject": "Architect upload", "days": "14"}})
	for _, r := range list(req["revealed"]) {
		if r["kind"] == "folder" {
			box = r["id"].(string)
		}
	}
	if box == "" {
		t.Fatalf("request_files: %v", req)
	}
	for _, n := range []string{"AT-A-141 Level 41 Plan.pdf", "AT-A-142 Level 42 Plan.pdf"} {
		f := w.lead.upload(box, n, "application/pdf", []byte("%PDF-1.4 "+n))["id"].(string)
		w.lead.ok("POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"doc.kind:drawing"}})
	}
	runAutomation(t, w.e, false)
	file = w.lead.upload(box, "AT-A-143 Level 43 Plan.pdf", "application/pdf", []byte("%PDF-1.4 L43"))["id"].(string)
	return box, file
}

func (w *pxWorld) counts(t *testing.T) string {
	t.Helper()
	for _, k := range list(w.adm.ok("GET", "/api/v1/admin/script-bindings/"+w.bindings["scripts/classified_log.lua"]+"/store", nil)["keys"]) {
		if k["key"] == "counts" {
			b, _ := json.Marshal(k["value"])
			return string(b)
		}
		if k["key"] == "log" {
			b, _ := json.Marshal(k["value"].(map[string]any)["counts"])
			return string(b)
		}
	}
	return ""
}

// The tagger dies after tagging and before announcing: its retry must
// still announce, exactly once in effect.
func TestScriptsXReviewFTaggerAnnouncesAfterARetry(t *testing.T) {
	w := pxSetup(t, true)
	_, file := pxUploadDrawing(t, w)
	fired := faultOnce(t, "drive.events.emit", 1)
	runAutomation(t, w.e, true)
	if *fired != 1 {
		t.Fatal("the fault was not injected")
	}
	if n := countRows(t, w.e, `SELECT count(*) FROM events WHERE type = 'script.project.file_classified' AND node_id = $1`, file); n < 1 {
		t.Fatalf("after a retry, the classification was never announced")
	}
	if got := w.counts(t); got != `{"Avengers Tower":{"drawing":1}}` {
		t.Fatalf("counts: %s", got)
	}
}

// The counter dies after each of its writes in turn, and an announcement
// comes twice: the count is one.
func TestScriptsXReviewFCounterCountsOnce(t *testing.T) {
	for n := 1; n <= 2; n++ {
		t.Run("after store write "+string(rune('0'+n)), func(t *testing.T) {
			w := pxSetup(t, true)
			_, file := pxUploadDrawing(t, w)
			// The n-th store write of the counter fails after it was made:
			// fail the call that follows it (the next store.set, or the
			// run's end is reached: inject on the call after).
			fired := faultOnce(t, "drive.store.set", n+1)
			runAutomation(t, w.e, true)
			_ = fired
			// The same announcement delivered again (a late redelivery).
			w.e.exec(`UPDATE script_deliveries SET state = 'queued', next_at = now(), finished_at = NULL
				WHERE subscription_id IN (SELECT id FROM script_subscriptions WHERE binding_id = $1)`, w.bindings["scripts/classified_log.lua"])
			runAutomation(t, w.e, true)
			if got := w.counts(t); got != `{"Avengers Tower":{"drawing":1}}` {
				t.Fatalf("counts after a retry and a redelivery: %s (file %s)", got, file)
			}
		})
	}
}

// ---- H: a failed create_project blocks its own retry --------------------

func TestScriptsXReviewHCreateProjectResumes(t *testing.T) {
	w := pxSetup(t, false)
	cp := w.action(w.projects, "scripts/create_project.lua", "create_project")
	fired := faultOnce(t, "drive.db.create", 1)
	first := w.creator.ok("POST", cp+"/runs", map[string]any{"input": pxInput("Avengers Tower")})
	if *fired != 1 || first["state"] == "succeeded" {
		t.Fatalf("the first run should fail part way: %v", first)
	}
	if got := strings.Join(pxNames(w.adm, w.projects), ","); got != "Avengers Tower" {
		t.Fatalf("the first run left %q", got)
	}
	again := w.creator.ok("POST", cp+"/runs", map[string]any{"input": pxInput("Avengers Tower")})
	if again["state"] != "succeeded" {
		full := w.adm.ok("GET", "/api/v1/script-runs/"+again["id"].(string), nil)
		t.Fatalf("retrying the same project after a partial failure: %v %v (as an admin sees it: %v %v)", again["state"], again["error"], full["error"], full["calls"])
	}
	tower := pxChild(t, w.adm, w.projects, "Avengers Tower")
	if got := strings.Join(pxNames(w.adm, tower), ","); got != "Deliverables,Inbox,Models,Reference,Working,project.sqlite" {
		t.Fatalf("the resumed project: %s", got)
	}
	// A folder of that name the script did not make is never adopted.
	w.adm.mkdir(w.projects, "Stark Expo")
	other := w.creator.ok("POST", cp+"/runs", map[string]any{"input": pxInput("Stark Expo")})
	if er := mapOf(other["error"]); other["state"] != "failed" || !strings.Contains(fmt.Sprint(er["message"]), "already a project with this name") {
		t.Fatalf("someone else's folder: %v", other)
	}
	if got := strings.Join(pxNames(w.adm, pxChild(t, w.adm, w.projects, "Stark Expo")), ","); got != "" {
		t.Fatalf("someone else's folder was adopted: %s", got)
	}
}

// ---- I: preview vs confirm (a design question) --------------------------

// Confirm runs the action anew: it binds nothing to what was previewed. A
// request that became stale between preview and confirm is trashed though
// the preview did not list it; and in a preview a planned move is not seen
// by a later read.
func TestScriptsXReviewIConfirmIsNotThePreview(t *testing.T) {
	w := pxSetup(t, true)
	old := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	w.lead.mkdir(w.inbox, old+" First")
	ti := w.action(w.tower, "scripts/tidy.lua", "tidy")
	pv := w.lead.ok("POST", ti+"/runs", map[string]any{"input": map[string]any{"older_than": 31}, "preview": true})
	if plan := planText(pv); !strings.Contains(plan, "First") || strings.Contains(plan, "Second") {
		t.Fatalf("preview: %s", plan)
	}
	w.lead.mkdir(w.inbox, old+" Second")
	r := w.lead.ok("POST", ti+"/runs", map[string]any{"input": map[string]any{"older_than": 31}})
	res, _ := json.Marshal(r["result"])
	if !strings.Contains(string(res), "Second") {
		t.Fatalf("confirm: %s", res)
	}
	t.Logf("I (design): the confirm trashed %s; the preview had listed only First", res)
}

// ---- J: who may run (decided: external review 2026-11, item 5) ----------

// request_files judges the manager role at the project (who's at =
// "folder"): the project's own manager, who only looks at Projects, may
// run it (the stranger here is an outside account, capped at editor, so
// still refused). And a group named in a rule is the group that had the
// name at approval: a new group given the name admits nobody, and the
// renamed group's members are still admitted.
func TestScriptsXReviewJGatesByRoleAndName(t *testing.T) {
	w := pxSetup(t, true)
	shareWith(w.adm, w.tower, w.creator, "manager") // a viewer of Projects
	code, b, _ := w.creator.do("POST", w.action(w.tower, "scripts/request_files.lua", "request_files")+"/runs",
		map[string]any{"input": map[string]any{"subject": "x", "days": "14"}})
	if code/100 != 2 {
		t.Fatalf("the project's own manager, a viewer of Projects, running request_files: %d %s", code, clip(string(b)))
	}
	pm := w.stranger // a viewer of Projects, an outside account
	shareWith(w.adm, w.tower, pm, "manager")
	if code, _, _ := pm.do("POST", w.action(w.tower, "scripts/request_files.lua", "request_files")+"/runs",
		map[string]any{"input": map[string]any{"subject": "x", "days": "14"}}); code/100 == 2 {
		t.Fatalf("an outside account (at most editor) was admitted as a manager: %d", code)
	}
	// Reusing the group name.
	w.adm.ok("PATCH", "/api/v1/admin/groups/"+w.group, map[string]any{"name": "Former creators"})
	g2 := w.adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Project creators"})["id"].(string)
	w.adm.expect(204, "POST", "/api/v1/admin/groups/"+g2+"/members", map[string]any{"user_id": w.stranger.user["id"]})
	if code, _, _ := w.stranger.do("POST", w.action(w.projects, "scripts/create_project.lua", "create_project")+"/runs", map[string]any{"input": pxInput("Stark Expo")}); code/100 == 2 {
		t.Fatalf("a member of a new group given the old name ran create_project: %d", code)
	}
	if r := w.creator.ok("POST", w.action(w.projects, "scripts/create_project.lua", "create_project")+"/runs", map[string]any{"input": pxInput("Stark Expo 2")}); r["state"] != "succeeded" {
		t.Fatalf("the renamed group's member: %v", r)
	}
}
