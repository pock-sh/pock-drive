package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/geocode"
)

// Scripting v2 integration (gap e): the web's scripts pages were built by
// the web team against mocked answers. This test makes the real server
// answer every route those pages call, in one small Avengers Tower drive,
// and keeps what it answered in web/src/scripts/__fixtures__/, which the
// web's tests load instead of hand-written mocks.
//
// DRIVE_UPDATE_FIXTURES=1 rewrites the files. Otherwise the test is the
// stale-fixture guard: the shape of every answer (its keys and the type of
// every value, lists by their items) must be the committed file's, so a
// server change that the web would have to follow fails here until the
// fixtures (and with them the web's tests) are regenerated.

const fixturesDir = "../../../web/src/scripts/__fixtures__"

const fixtureWatcherSrc = `
return drive.script {
  api = 1, title = "Watcher",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "events.emit", "binding", { "seen" } } },
  events = { namespace = "watcher", emits = { seen = { about = "the watcher saw a new folder" } } },
  actions = {},
  on = { ["folder.created"] = { where = { under = "Inbox" }, run = function(ctx)
    drive.events.emit("seen", ctx.binding.folder_id, { n = 1 })
  end } },
  every = { tidy = { cron = "0 6 * * *", tz = "Australia/Sydney", run = function(ctx) return {} end } },
}`

const fixtureCallerSrc = `
return drive.script {
  api = 1, title = "Caller",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { "nowhere:scripts/nowhere.lua#go" } } },
  actions = { go = { label = "Go", who = { run = { min_role = "viewer" } }, run = function(ctx) return {} end } },
}`

func TestScriptsWebFixtures(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, viewer := e.as(admin), e.as(member)
	tower := adm.mkdir(adm.root(), "Avengers Tower")
	shareWith(adm, tower, viewer, "editor")
	inbox := adm.mkdir(tower, "Inbox")
	_, wb := bindScript(t, adm, "wizard", wizardSrc, tower)
	bindScript(t, adm, "watcher", fixtureWatcherSrc, tower)
	runAutomation(t, e, false)

	nom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"display_name":"Avengers Tower, 200 Park Avenue, New York","lat":"40.7536","lon":"-73.9764",
			"boundingbox":["40.7531","40.7541","-73.9769","-73.9759"],
			"address":{"house_number":"200","road":"Park Avenue","city":"New York","state":"New York","postcode":"10166","country_code":"us"}}]`))
	}))
	defer nom.Close()
	e.srv.Geocoder = geocode.New(nom.URL, "test")
	e.srv.Geocoder.Wait = 0

	got := map[string]any{}
	keep := func(name string, v any) { got[name] = v }
	base := "/api/v1/nodes/" + tower + "/actions/" + wb[0] + "/create"
	input := map[string]any{"name": "Stark", "kind": "tower", "floors": 93, "site": json.RawMessage(towerSite), "home": tower}

	// The person's routes.
	keep("node-actions", viewer.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil))
	keep("validate-problems", viewer.ok("POST", base+"/validate", map[string]any{"input": map[string]any{"kind": "tower"}, "step": 0}))
	keep("validate-ok", viewer.ok("POST", base+"/validate", map[string]any{"input": input}))
	keep("run-preview", viewer.ok("POST", base+"/runs", map[string]any{"input": input, "preview": true}))
	run := viewer.ok("POST", base+"/runs", map[string]any{"input": input})
	keep("run", run)
	keep("run-status", viewer.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil))
	keep("geocode", viewer.ok("GET", "/api/v1/geocode?q=Avengers+Tower", nil))

	// Automation: a hook runs and announces; the schedule waits.
	viewer.mkdir(inbox, "Mark 42")
	runAutomation(t, e, false)

	// The admin's routes.
	keep("admin-bindings", adm.ok("GET", "/api/v1/admin/script-bindings", nil))
	auto := adm.ok("GET", "/api/v1/admin/scripts/automation", nil)
	keep("admin-automation", auto)
	keep("admin-deliveries", adm.ok("GET", "/api/v1/admin/scripts/deliveries", nil))
	chains := adm.ok("GET", "/api/v1/admin/script-chains", nil)
	keep("admin-chains", chains)
	chain := adm.ok("GET", "/api/v1/admin/script-chains/"+list(chains["chains"])[0]["id"].(string), nil)
	keep("admin-chain", chain)
	graph := adm.ok("GET", "/api/v1/admin/scripts/graph", nil)
	keep("admin-graph", graph)
	// Coordinator S6: every script reference carries its title (the web
	// showed ids and paths otherwise).
	for _, sub := range list(auto["subscriptions"]) {
		if sub["script"].(map[string]any)["title"] == "" {
			t.Errorf("automation: a script without its title: %v", sub["script"])
		}
	}
	for _, r := range list(chain["runs"]) {
		if r["script"].(map[string]any)["title"] == "" {
			t.Errorf("chain: a script without its title: %v", r["script"])
		}
	}
	for _, n := range list(graph["nodes"]) {
		if n["kind"] == "binding" && n["title"] == "" {
			t.Errorf("graph: a binding without its script's title: %v", n)
		}
	}

	// A script bound with read only, then a version that grows a right the
	// admin can't grant there (a call to an action bound nowhere): the
	// review names the binding's problems, the approval pauses it, and
	// binding it again is 403 with the binder's problems.
	sid, _ := bindScript(t, adm, "caller", strings.Replace(fixtureCallerSrc, `, { "actions.call", "binding", { "nowhere:scripts/nowhere.lua#go" } }`, "", 1), tower)
	_, ver := uploadApprove(t, adm, "caller", fixtureCallerSrc)
	keep("admin-version", adm.ok("GET", "/api/v1/admin/script-versions/"+ver, nil))
	keep("admin-approve", approve(t, adm, ver))
	keep("bind-problems", adm.expect(403, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": inbox}))

	names := make([]string, 0, len(got))
	for k := range got {
		names = append(names, k)
	}
	sort.Strings(names)
	ids := map[string]string{}
	update := os.Getenv("DRIVE_UPDATE_FIXTURES") == "1"
	for _, name := range names {
		b, _ := json.Marshal(got[name])
		norm := normalizeFixture(b, ids)
		path := filepath.Join(fixturesDir, name+".json")
		if update {
			if err := os.MkdirAll(fixturesDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, norm, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		old, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v (run with DRIVE_UPDATE_FIXTURES=1)", name, err)
			continue
		}
		if a, b := fixtureShape(t, norm), fixtureShape(t, old); a != b {
			t.Errorf("%s: the server's answer no longer has the committed fixture's shape; regenerate with DRIVE_UPDATE_FIXTURES=1 "+
				"and update the web to match.\n  server:  %s\n  fixture: %s", name, a, b)
		}
	}
	if !update {
		files, _ := filepath.Glob(filepath.Join(fixturesDir, "*.json"))
		for _, f := range files {
			if _, ok := got[strings.TrimSuffix(filepath.Base(f), ".json")]; !ok {
				t.Errorf("%s: a fixture no route answers", f)
			}
		}
	}
}

var (
	fixtureTime     = regexp.MustCompile(`"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})"`)
	fixtureVolatile = regexp.MustCompile(`"(duration_ms|peak_rss_kib|run_ms|lag_seconds|ms|seq|horizon|from_seq|to_seq|attempts)":\d+`)
)

// normalizeFixture makes an answer stable across runs: ids numbered in
// order of first appearance (across all fixtures, so one id is the same
// everywhere), times one fixed instant, timings and log positions zero,
// keys sorted, indented.
func normalizeFixture(b []byte, ids map[string]string) []byte {
	s := niUUID.ReplaceAllStringFunc(string(b), func(id string) string {
		if n, ok := ids[id]; ok {
			return n
		}
		n := fmt.Sprintf("00000000-0000-4000-8000-%012d", len(ids)+1)
		ids[id] = n
		return n
	})
	s = fixtureTime.ReplaceAllString(s, `"2026-01-01T00:00:00Z"`)
	s = fixtureVolatile.ReplaceAllString(s, `"$1":0`)
	var v any
	_ = json.Unmarshal([]byte(s), &v)
	out, _ := json.MarshalIndent(v, "", "  ")
	return append(out, '\n')
}

// fixtureShape is an answer's shape: every key, and the type of every value
// (a list by the union of its items' shapes).
func fixtureShape(t *testing.T, b []byte) string {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	out, _ := json.Marshal(shapeOf(v))
	return string(out)
}

func shapeOf(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := map[string]any{}
		for k, val := range x {
			m[k] = shapeOf(val)
		}
		return m
	case []any:
		var merged any
		for _, it := range x {
			merged = mergeShape(merged, shapeOf(it))
		}
		return []any{merged}
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return fmt.Sprintf("%T", v)
}

func mergeShape(a, b any) any {
	if a == nil {
		return b
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		for k, v := range bm {
			am[k] = mergeShape(am[k], v)
		}
		return am
	}
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
	if as == bs {
		return a
	}
	parts := strings.Split(as+"|"+bs, "|")
	sort.Strings(parts)
	return strings.Join(slicesCompact(parts), "|")
}

func slicesCompact(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
