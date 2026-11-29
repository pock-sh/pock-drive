package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/geocode"
)

// Scripting v2, workstream F3 (docs/scripts-v2-spec.md S-20, §6.1):
// wizards, their per-step check, and the server's check of the whole input
// as the person running it.

const wizardSrc = `
return drive.script {
  api = 1, title = "New project",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    create = {
      label = "Create project", placement = { "new_menu" }, where = "subtree",
      who = { run = { min_role = "viewer" } },
      steps = {
        { title = "The project", fields = {
          { name = "name", type = "text", label = "Name", required = true, max_length = 40, pattern = "[A-Za-z0-9 ]+" },
          { name = "kind", type = "select", label = "Kind", default = "house",
            options = { { value = "tower", label = "A tower" }, { value = "house", label = "A house" } } } } },
        { title = "The tower", when = { field = "kind", is = "tower" }, fields = {
          { name = "floors", type = "number", label = "Floors", required = true, integer = true, min = 1, max = 120 } } },
        { title = "Where and who", fields = {
          { name = "site", type = "address", label = "Site", countries = { "US" } },
          { name = "team", type = "people", label = "Team", max = 3 },
          { name = "home", type = "folder", label = "Put it in" },
          { name = "due", type = "date", label = "Needed by", min = "today", max = "today+90" },
          { name = "labels", type = "tags", label = "Labels", prefix = "doc.kind", max = 2 } } },
      },
      run = function(ctx, input)
        local made = drive.folders.ensure(input.home or ctx.folder.id, input.name)
        return { input = input, made = made.id }
      end,
    },
    secret = { label = "Secret", who = { run = { admins = true } },
      form = { { name = "x", type = "text", label = "X" } }, run = function(ctx) return {} end },
  },
}`

const towerSite = `{"label":"Avengers Tower","line1":"200 Park Avenue","locality":"New York","region":"NY","postcode":"10166","country":"US","lat":40.7536,"lon":-73.9764,"pin_source":"geocoder:nominatim"}`

func TestScriptsWizardEndToEnd(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	adm, viewer, other, guest := e.as(admin), e.as(member), e.as(member2), e.as(contractor)
	tower := adm.mkdir(adm.root(), "Tower")
	adm.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	models := adm.mkdir(tower, "Models")
	vault := adm.mkdir(tower, "Vault")
	adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	outside := adm.mkdir(adm.root(), "Elsewhere")
	inner := adm.mkdir(vault, "Inner")
	shareWith(adm, tower, viewer, "editor")
	shareWith(adm, tower, guest, "editor")
	shareWith(adm, outside, viewer, "viewer")
	shareWith(adm, inner, viewer, "editor")
	viewer.expect(404, "GET", "/api/v1/nodes/"+vault, nil)
	viewer.ok("GET", "/api/v1/nodes/"+inner, nil)
	sid, bs := bindScript(t, adm, "wizard", wizardSrc, tower)
	base := "/api/v1/nodes/" + tower + "/actions/" + bs[0] + "/create"

	// The action carries its steps, its preview and its script.
	acts := list(viewer.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"])
	if len(acts) != 1 || acts[0]["preview"] != "available" || len(list(acts[0]["steps"])) != 3 {
		t.Fatalf("actions: %v", acts)
	}
	if sc := acts[0]["script"].(map[string]any); sc["source"] != "wizard" || sc["path"] != "scripts/wizard.lua" || sc["id"] != sid {
		t.Fatalf("script: %v", sc)
	}
	b, _ := json.Marshal(acts[0]["steps"])
	if !strings.Contains(string(b), `"when":{"field":"kind","is":"tower"}`) || !strings.Contains(string(b), `{"label":"A tower","value":"tower"}`) {
		t.Fatalf("steps: %s", b)
	}

	count := func() (runs, events int) {
		if err := e.pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM script_runs), (SELECT count(*) FROM events)`).Scan(&runs, &events); err != nil {
			t.Fatal(err)
		}
		return
	}
	file := adm.upload(models, "plan.txt", "text/plain", []byte("x"))["id"].(string)
	runs0, events0 := count()

	// The per-step check: step 0 asks nothing of later steps; step 1 of a
	// tower asks for floors.
	v := viewer.ok("POST", base+"/validate", map[string]any{"input": map[string]any{"name": "Stark", "kind": "tower"}, "step": 0})
	if v["ok"] != true || len(list(v["problems"])) != 0 || !sameInts(v["active_steps"], 0, 1, 2) {
		t.Fatalf("step 0: %v", v)
	}
	v = viewer.ok("POST", base+"/validate", map[string]any{"input": map[string]any{"name": "Stark", "kind": "tower"}, "step": 1})
	if p := list(v["problems"]); v["ok"] != false || len(p) != 1 || p[0]["field"] != "floors" {
		t.Fatalf("step 1: %v", v)
	}
	v = viewer.ok("POST", base+"/validate", map[string]any{"input": map[string]any{"name": "Stark", "kind": "house"}})
	if v["ok"] != true || !sameInts(v["active_steps"], 0, 2) {
		t.Fatalf("a house: %v", v)
	}
	viewer.expect(422, "POST", base+"/validate", map[string]any{"input": map[string]any{}, "step": 7})

	// References are checked as the person, and every reason the person
	// can't use one reads the same: a hidden folder is a missing one, a
	// disabled person or a script's identity is an unknown one.
	problem := func(c *client, input map[string]any) map[string]any {
		t.Helper()
		v := c.ok("POST", base+"/validate", map[string]any{"input": input})
		p := list(v["problems"])
		if v["ok"] != false || len(p) != 1 {
			t.Fatalf("%v: %v", input, v)
		}
		return p[0]
	}
	hidden := problem(viewer, map[string]any{"name": "Stark", "home": vault})
	missing := problem(viewer, map[string]any{"name": "Stark", "home": uuid.NewString()})
	notFolder := problem(viewer, map[string]any{"name": "Stark", "home": file})
	if hidden["message"] != "pick a folder you can use" || hidden["message"] != missing["message"] || notFolder["message"] != missing["message"] {
		t.Fatalf("folder refusals differ: %v %v %v", hidden, missing, notFolder)
	}
	// A folder the person can open through a grant of its own, below one
	// they can't: refused alike, else the field's "under" would be matched
	// on the hidden folder's name.
	if p := problem(viewer, map[string]any{"name": "Stark", "home": inner}); p["message"] != "pick a folder you can use" {
		t.Fatalf("below a hidden folder: %v", p)
	}
	if p := problem(viewer, map[string]any{"name": "Stark", "home": outside}); p["message"] != "pick a folder inside the folder the script is attached to" {
		t.Fatalf("outside the binding: %v", p)
	}
	var principal string
	if err := e.pool.QueryRow(e.ctx, `SELECT principal_id::text FROM scripts WHERE id = $1`, sid).Scan(&principal); err != nil {
		t.Fatal(err)
	}
	// A guest can't browse the directory, so can't name anyone.
	if p := problem(guest, map[string]any{"name": "Stark", "team": []string{other.user["id"].(string)}}); p["message"] != "pick people from the list" {
		t.Fatalf("a guest picks people: %v", p)
	}
	e.exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, guest.user["id"])
	var msgs []any
	for _, id := range []string{uuid.NewString(), principal, guest.user["id"].(string)} {
		msgs = append(msgs, problem(viewer, map[string]any{"name": "Stark", "team": []string{id}})["message"])
	}
	if msgs[0] != "pick people from the list" || msgs[1] != msgs[0] || msgs[2] != msgs[0] {
		t.Fatalf("people refusals differ: %v", msgs)
	}
	if p := problem(viewer, map[string]any{"name": "Stark", "labels": []string{"doc.kind:Bad\u0001"}}); p["field"] != "labels" {
		t.Fatalf("tags: %v", p)
	}
	if r, e2 := count(); r != runs0 || e2 != events0 {
		t.Fatalf("the per-step check left %d runs and %d events", r-runs0, e2-events0)
	}

	// The run checks the whole input again, whatever the per-step check
	// said: a tower without floors is refused there too.
	refused := viewer.expect(422, "POST", base+"/runs", map[string]any{"input": map[string]any{"name": "Stark", "kind": "tower"}})
	if p := list(refused["problems"]); len(p) != 1 || p[0]["field"] != "floors" {
		t.Fatalf("run without floors: %v", refused)
	}
	refused = viewer.expect(422, "POST", base+"/runs", map[string]any{"input": map[string]any{"name": "Stark", "home": vault}})
	if p := list(refused["problems"]); len(p) != 1 || p[0]["message"] != "pick a folder you can use" {
		t.Fatalf("run into a hidden folder: %v", refused)
	}

	// The whole wizard, preview then run.
	var site map[string]any
	_ = json.Unmarshal([]byte(towerSite), &site)
	today := time.Now().UTC().Format("2006-01-02")
	input := map[string]any{"name": "Stark", "kind": "tower", "floors": 93, "site": site, "team": []string{other.user["id"].(string)},
		"home": models, "due": today, "labels": []string{"doc.kind:Drawing"}}
	pre := viewer.ok("POST", base+"/runs", map[string]any{"input": input, "preview": true})
	plan, _ := pre["plan"].(map[string]any)
	if pre["state"] != "succeeded" || plan == nil || !strings.Contains(plan["sentence"].(string), "create a folder") {
		t.Fatalf("preview: %v", pre)
	}
	if kids := list(viewer.ok("GET", "/api/v1/nodes/"+models+"/children", nil)["items"]); len(kids) != 1 {
		t.Fatalf("a preview made something: %v", kids)
	}
	run := viewer.ok("POST", base+"/runs", map[string]any{"input": input})
	res, _ := run["result"].(map[string]any)
	got, _ := res["input"].(map[string]any)
	if run["state"] != "succeeded" || got["floors"] != float64(93) || got["kind"] != "tower" || got["due"] != today {
		t.Fatalf("run: %v", run)
	}
	if addr, _ := got["site"].(map[string]any); addr["country"] != "US" || addr["lat"] != 40.7536 {
		t.Fatalf("address: %v", got["site"])
	}
	if l, _ := got["labels"].([]any); len(l) != 1 {
		t.Fatalf("labels: %v", got["labels"])
	}
	// A house: the floors typed before the person changed their mind are
	// dropped, never handed to the script.
	input["kind"], input["name"] = "house", "Stark Two"
	run = viewer.ok("POST", base+"/runs", map[string]any{"input": input})
	got = run["result"].(map[string]any)["input"].(map[string]any)
	if _, ok := got["floors"]; ok || run["state"] != "succeeded" {
		t.Fatalf("a dropped step's value reached the script: %v", run)
	}

	// The gate: a person with no access gets 404 from both routes, alike.
	stranger := other
	s1 := stranger.expect(404, "POST", base+"/validate", map[string]any{"input": map[string]any{}})
	s2 := stranger.expect(404, "POST", "/api/v1/nodes/"+uuid.NewString()+"/actions/"+bs[0]+"/create/validate", map[string]any{"input": map[string]any{}})
	if s1["error"] != s2["error"] || s1["message"] != s2["message"] {
		t.Fatalf("hidden and missing differ: %v %v", s1, s2)
	}
	stranger.expect(404, "POST", base+"/runs", map[string]any{"input": map[string]any{}})
	// An action the person may neither see nor run reads like one that
	// doesn't exist, on both routes.
	sec := "/api/v1/nodes/" + tower + "/actions/" + bs[0]
	h1 := viewer.expect(404, "POST", sec+"/secret/validate", map[string]any{"input": map[string]any{}})
	h2 := viewer.expect(404, "POST", sec+"/nope/validate", map[string]any{"input": map[string]any{}})
	if h1["message"] != h2["message"] {
		t.Fatalf("a hidden action and a missing one differ: %v %v", h1, h2)
	}
	adm.ok("POST", sec+"/secret/validate", map[string]any{"input": map[string]any{}})
}

func sameInts(v any, want ...int) bool {
	l, _ := v.([]any)
	if len(l) != len(want) {
		return false
	}
	for i, x := range l {
		if f, _ := x.(float64); int(f) != want[i] {
			return false
		}
	}
	return true
}

// The address field's search (spec S-20, §6.1): the drive's geocode route
// answers results with their address parts; one person's searches are
// cached for them alone; a geocoder that is down reads "unavailable". A
// fake Nominatim only.
func TestScriptsGeocodeForWizards(t *testing.T) {
	e := setup(t, "")
	alice, bob := e.as(member), e.as(member2)
	var calls atomic.Int32
	down := atomic.Bool{}
	nom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if down.Load() {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(`[{"display_name":"Avengers Tower, New York","lat":"40.7536","lon":"-73.9764",
			"address":{"house_number":"200","road":"Park Avenue","city":"New York","state":"New York","postcode":"10166","country_code":"us"}}]`))
	}))
	defer nom.Close()
	e.srv.Geocoder = geocode.New(nom.URL, "test")
	e.srv.Geocoder.Wait = 0
	r := alice.ok("GET", "/api/v1/geocode?q=Avengers+Tower", nil)
	res := list(r["results"])
	if len(res) != 1 || len(list(r["items"])) != 1 {
		t.Fatalf("geocode: %v", r)
	}
	addr, _ := res[0]["address"].(map[string]any)
	if addr["line1"] != "200 Park Avenue" || addr["locality"] != "New York" || addr["country"] != "US" || addr["postcode"] != "10166" {
		t.Fatalf("address: %v", res[0])
	}
	if calls.Load() != 1 {
		t.Fatalf("calls %d", calls.Load())
	}
	// Bob's identical search is his own request: Alice's lookup left no
	// trace he could time.
	bob.ok("GET", "/api/v1/geocode?q=Avengers+Tower", nil)
	if calls.Load() != 2 {
		t.Fatalf("bob was answered from alice's cache: %d calls", calls.Load())
	}
	time.Sleep(1100 * time.Millisecond)
	down.Store(true)
	alice.errOf(503, "access_unavailable", "GET", "/api/v1/geocode?q=Stark+Industries", nil)
}
