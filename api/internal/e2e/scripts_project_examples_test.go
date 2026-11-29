package e2e

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// examples/project-scripts, end to end: the scripts of the project format
// (pock-projects/scripts, vendored by `tools/opj bundle --dir`) uploaded,
// reviewed, approved and bound to a Projects folder, then used the way a
// team would, with scripts and automation on. Everything is fictional: the
// one project is Avengers Tower, 1 Stark Plaza, Testville.

const projectScriptsDir = "../../../examples/project-scripts"

const atSite = `{"label":"Avengers Tower","line1":"1 Stark Plaza","locality":"Testville","region":"Fictional State","postcode":"00000","country":"US","lat":0,"lon":0,"pin_source":"manual"}`

// projectScripts reads the vendored bundle as it is: create_project names
// its group, "Project creators", by name (G1).
func projectScripts(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(projectScriptsDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "README.md") {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(projectScriptsDir, p)
		files[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["scripts/create_project.lua"]), `local PROJECT_CREATORS = "Project creators"`) {
		t.Fatalf("create_project.lua should name its group, Project creators")
	}
	return files
}

var headerRight = regexp.MustCompile(`^--   (\S+)(?: \[([^\]]+)\])?\s+(binding\S*)\s+\S`)

// headerRights: the rights a script's header comment says it asks for.
func headerRights(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if !strings.HasPrefix(line, "--") {
			break
		}
		if m := headerRight.FindStringSubmatch(line); m != nil {
			only := strings.ReplaceAll(m[2], " ", "")
			out = append(out, strings.TrimSpace(m[1]+" "+m[3]+" "+only))
		}
	}
	sort.Strings(out)
	return out
}

// luaLongString: the text of the Lua long string that follows marker.
func luaLongString(t *testing.T, src, marker string) string {
	t.Helper()
	i := strings.Index(src, marker+"[")
	if i < 0 {
		t.Fatalf("no %s[ in the script", marker)
	}
	rest := src[i+len(marker)+1:]
	eq := rest[:strings.Index(rest, "[")]
	body := strings.TrimPrefix(rest[len(eq)+1:], "\n")
	end := strings.Index(body, "]"+eq+"]")
	if end < 0 {
		t.Fatalf("%s: unterminated long string", marker)
	}
	return body[:end]
}

func approvalRights(rev map[string]any) (rights []string, high []string) {
	for _, r := range list(rev["rights"]) {
		var only []string
		for _, o := range onlyOf(r["only"]) {
			only = append(only, o.(string))
		}
		rights = append(rights, strings.TrimSpace(r["right"].(string)+" "+r["scope"].(string)+" "+strings.Join(only, ",")))
		if r["risk"] == "high" {
			high = append(high, r["right"].(string))
		}
	}
	sort.Strings(rights)
	return rights, high
}

var hostCall = regexp.MustCompile(`\bdrive\.[a-z_]+\.[a-z_]+\b`)

// rightsUsed: the rights the host calls in src need (scriptapi.Ops), and
// any call the table doesn't know.
func rightsUsed(src string) (map[string]bool, []string) {
	need, unknown := map[string]bool{}, []string(nil)
	for _, name := range hostCall.FindAllString(src, -1) {
		op, ok := scriptapi.Find(name)
		if !ok {
			unknown = append(unknown, name)
		} else if op.Right != "" {
			need[op.Right] = true
		}
		// ensure reuses a folder that is there: that is a read.
		if name == "drive.folders.ensure" || name == "drive.folders.ensure_path" {
			need["drive.read"] = true
		}
	}
	return need, unknown
}

func onlyOf(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{}
}

// manifestDB downloads a project.sqlite and opens the copy.
func manifestDB(t *testing.T, c *client, id string) (*sql.DB, []byte) {
	t.Helper()
	code, b, _ := c.do("GET", "/api/v1/nodes/"+id+"/download", nil)
	if code == 302 {
		b = c.fetch("/api/v1/nodes/" + id + "/download")
	} else if code != 200 {
		t.Fatalf("download %s: %d %s", id, code, b)
	}
	p := filepath.Join(t.TempDir(), "project.sqlite")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if keep := os.Getenv("DRIVE_TEST_KEEP_MANIFEST"); keep != "" {
		_ = os.WriteFile(keep, b, 0o600) // for `tools/opj validate` in pock-projects
	}
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, b
}

func one[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func tableNames(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		out = append(out, n)
	}
	return out
}

func pxNames(c *client, id string) []string {
	var out []string
	for _, it := range list(c.ok("GET", "/api/v1/nodes/"+id+"/children", nil)["items"]) {
		out = append(out, it["name"].(string))
	}
	sort.Strings(out)
	return out
}

func pxChild(t *testing.T, c *client, parent, name string) string {
	t.Helper()
	for _, it := range list(c.ok("GET", "/api/v1/nodes/"+parent+"/children", nil)["items"]) {
		if it["name"] == name {
			return it["id"].(string)
		}
	}
	t.Fatalf("no %q in %s: %v", name, parent, pxNames(c, parent))
	return ""
}

func planText(run map[string]any) string {
	plan, _ := run["plan"].(map[string]any)
	if plan == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(fmt.Sprint(plan["sentence"]))
	for _, it := range list(plan["items"]) {
		b.WriteString("\n" + fmt.Sprint(it["op"]) + ": " + fmt.Sprint(it["summary"]))
	}
	return b.String()
}

func TestScriptsProjectExamples(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	e.scriptsOn(t)
	automationOn(e)
	adm, lead, creator, stranger := e.as(admin), e.as(member), e.as(member2), e.as(contractor)

	// The drive: a restricted Projects folder the admin manages through a
	// grant of their own (the binder rule: an admin binds only rights they
	// could use there themselves, not through the admin override), a lead who
	// manages it, a member of the project creators who may only look at it,
	// and someone who may look at it and is in no group.
	projects := adm.mkdir(adm.root(), "Projects")
	adm.ok("PATCH", "/api/v1/nodes/"+projects, map[string]any{"restricted": true})
	shareWith(adm, projects, adm, "manager")
	shareWith(adm, projects, lead, "manager")
	shareWith(adm, projects, creator, "viewer")
	shareWith(adm, projects, stranger, "viewer")
	grp := adm.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Project creators"})["id"].(string)
	adm.expect(204, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": creator.user["id"]})

	// Upload, review, approve, bind.
	files := projectScripts(t)
	bundle, err := scriptdecl.BuildBundle(files)
	if err != nil {
		t.Fatal(err)
	}
	code, up := adm.gzipPost("POST", "/api/v1/admin/scripts/bundles", bundle)
	if code != 201 || up["repo"] != "pock-projects" || len(list(up["versions"])) != 7 {
		t.Fatalf("upload: %d %v", code, up)
	}
	scripts, bindings := map[string]string{}, map[string]string{}
	for _, v := range list(up["versions"]) {
		path, id := v["path"].(string), v["id"].(string)
		rev := adm.ok("GET", "/api/v1/admin/script-versions/"+id, nil)
		if v["state"] != "fetched" {
			t.Fatalf("%s: %v", path, rev["problems"])
		}
		// The approval screen lists exactly the rights the header promises,
		// and rates moving and trashing high.
		got, high := approvalRights(rev)
		if want := headerRights(string(files[path])); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: the approval lists\n%s\nthe header says\n%s", path, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// Each right is one its calls need (the go-beyond rights aside, and
		// drive.read, which only reads), and each call's right is asked for
		// (coordinator: rights against calls).
		need, unknown := rightsUsed(string(files[path]))
		if len(unknown) > 0 {
			t.Fatalf("%s calls what the drive doesn't have: %v", path, unknown)
		}
		asked := map[string]bool{}
		for _, r := range list(rev["rights"]) {
			asked[r["right"].(string)] = true
		}
		for right := range need {
			if !asked[right] {
				t.Errorf("%s calls what needs %s, which it doesn't ask for", path, right)
			}
		}
		for right := range asked {
			if !need[right] && !slices.Contains(scriptapi.BeyondCaller, right) && right != "drive.read" {
				t.Errorf("%s asks for %s and makes no call that needs it", path, right)
			}
		}
		sort.Strings(high)
		wantHigh := map[string]string{"scripts/tidy.lua": "drive.move drive.trash"}[path]
		if strings.Join(high, " ") != wantHigh {
			t.Fatalf("%s: high-risk rights %v", path, high)
		}
		if risk := rev["risk"].(map[string]any); path == "scripts/tidy.lua" && risk["level"] != "high" {
			t.Fatalf("tidy's risk: %v", risk)
		}
		approve(t, adm, id)
		scripts[path] = v["script_id"].(string)
	}
	for path, sid := range scripts {
		bindings[path] = adm.expect(201, "POST", "/api/v1/admin/scripts/"+sid+"/bindings", map[string]any{"folder_id": projects})["id"].(string)
	}
	runAutomation(t, e, false)
	actions := func(c *client, folder, binding, action string) string {
		return "/api/v1/nodes/" + folder + "/actions/" + binding + "/" + action
	}

	// ---- create_project: a wizard, previewed, then run -----------------
	var site map[string]any
	_ = json.Unmarshal([]byte(atSite), &site)
	cp := actions(creator, projects, bindings["scripts/create_project.lua"], "create_project")
	input := map[string]any{"name": "Avengers Tower", "code": "AT-0001", "site": site, "kind": "tower", "storeys": 3, "basements": 1}
	if v := creator.ok("POST", cp+"/validate", map[string]any{"input": map[string]any{"name": "Avengers Tower", "kind": "tower"}, "step": 3}); v["ok"] != false {
		t.Fatalf("a tower without storeys: %v", v)
	}
	// E1: the manifest needs a postcode; the form says so at the address
	// step, before anything runs.
	noPostcode := map[string]any{}
	for k, v := range site {
		if k != "postcode" {
			noPostcode[k] = v
		}
	}
	if v := creator.ok("POST", cp+"/validate", map[string]any{"input": map[string]any{"name": "Avengers Tower", "site": noPostcode}, "step": 1}); v["ok"] != false ||
		!strings.Contains(string(mustJSON(v)), "needs its postcode") || !strings.Contains(string(mustJSON(v)), `"site"`) {
		t.Fatalf("an address without a postcode: %v", v)
	}
	pre := creator.ok("POST", cp+"/runs", map[string]any{"input": input, "preview": true})
	plan := planText(pre)
	if pre["state"] != "succeeded" {
		t.Fatalf("preview: %v", pre)
	}
	for _, want := range []string{"“Avengers Tower”", "“Inbox”", "“Reference”", "“Models”", "“Working”", "“Deliverables”", "“Hero”", "Create the database “project.sqlite”", "seed_project",
		// G2: the operations on the planned manifest are listed, checked.
		"Run the operation “seed_project” on “project.sqlite”", "Run the operation “set_floors” on “project.sqlite”"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("the preview does not mention %s:\n%s", want, plan)
		}
	}
	t.Logf("create_project preview:\n%s", plan)
	if kids := pxNames(adm, projects); len(kids) != 0 {
		t.Fatalf("a preview made %v", kids)
	}
	// Someone the gate doesn't admit can't run it (it is not even shown).
	if code, _, _ := stranger.do("POST", cp+"/runs", map[string]any{"input": input}); code != 404 {
		t.Fatalf("a person outside the gate: %d", code)
	}
	if code, _, _ := creator.do("POST", "/api/v1/nodes/"+projects+"/folders", map[string]any{"name": "Avengers Tower"}); code/100 == 2 {
		t.Fatal("the creator may add to Projects by hand; the test needs them not to")
	}
	run := creator.ok("POST", cp+"/runs", map[string]any{"input": input})
	if run["state"] != "succeeded" || run["result_withheld"] != true {
		t.Fatalf("create_project: %v", adm.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil))
	}
	rev := list(run["revealed"])
	if len(rev) != 1 || rev[0]["name"] != "Avengers Tower" || rev[0]["kind"] != "folder" {
		t.Fatalf("revealed: %v", run["revealed"])
	}
	tower := rev[0]["id"].(string)
	creator.ok("GET", "/api/v1/nodes/"+tower, nil)
	if got := strings.Join(pxNames(creator, tower), ","); got != "Deliverables,Inbox,Models,Reference,Working,project.sqlite" {
		t.Fatalf("the project folder: %s", got)
	}
	// S1: the name is taken now. The run is withheld (write-beyond), yet
	// the creator is told its declared refusal, on the name field.
	again := creator.ok("POST", cp+"/runs", map[string]any{"input": input})
	if er := mapOf(again["error"]); again["state"] != "failed" || er["code"] != "script_failed" ||
		er["message"] != "There is already a project with this name. Choose another name." || mapOf(er["fields"])["field:name"] == nil {
		t.Fatalf("a taken name: %v", again)
	}
	deliverables, inbox := pxChild(t, adm, tower, "Deliverables"), pxChild(t, adm, tower, "Inbox")
	if got := strings.Join(pxNames(adm, deliverables), ","); got != "Hero" {
		t.Fatalf("Deliverables: %s", got)
	}
	manifest := pxChild(t, adm, tower, "project.sqlite")

	// The manifest, by the format's own rules as far as Go can check them.
	checkManifest := func(revision int) *sql.DB {
		t.Helper()
		db, raw := manifestDB(t, adm, manifest)
		if string(raw[:16]) != "SQLite format 3\x00" || binary.BigEndian.Uint32(raw[68:72]) != 0x4F50524A || binary.BigEndian.Uint32(raw[60:64]) != 10000 {
			t.Fatalf("header: application id %x, user version %d", raw[68:72], binary.BigEndian.Uint32(raw[60:64]))
		}
		if id := one[int64](t, db, `PRAGMA application_id`); id != 0x4F50524A {
			t.Fatalf("application_id %x", id)
		}
		if one[int](t, db, `PRAGMA user_version`) != 10000 || one[string](t, db, `PRAGMA integrity_check`) != "ok" {
			t.Fatal("user_version or integrity")
		}
		if n := one[int](t, db, `SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
			t.Fatalf("%d broken references", n)
		}
		if got := one[int](t, db, `SELECT revision FROM manifest WHERE row_id = 1`); got != revision {
			t.Fatalf("revision %d, want %d", got, revision)
		}
		if one[int](t, db, `SELECT count(*) FROM project_change`) != revision ||
			one[int](t, db, `SELECT max(revision) FROM project_change`) != revision {
			t.Fatal("project_change is not 1..revision")
		}
		return db
	}
	db := checkManifest(2)
	// The same tables as the format's own create.sql (carried in the script).
	ref, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	ref.SetMaxOpenConns(1)
	schema := luaLongString(t, string(files["scripts/create_project.lua"]), "schema_sql = ")
	if _, err := ref.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if got, want := tableNames(t, db), tableNames(t, ref); strings.Join(got, ",") != strings.Join(want, ",") || len(want) < 10 {
		t.Fatalf("tables %v, want %v", got, want)
	}
	var pid, pname, line1, locality, country, release, src string
	var lat float64
	if err := db.QueryRow(`SELECT id, name, address_line1, address_locality, address_country_code, location_building_pin_latitude,
		(SELECT value FROM format_meta WHERE key = 'created_release'), (SELECT drive_folder_node_id FROM sources) FROM project`).
		Scan(&pid, &pname, &line1, &locality, &country, &lat, &release, &src); err != nil {
		t.Fatal(err)
	}
	if pid != "AT-0001" || pname != "Avengers Tower" || line1 != "1 Stark Plaza" || locality != "Testville" || country != "US" || lat != 0 ||
		release != "pock-projects 1.0.0-dev" || src != tower {
		t.Fatalf("project row: %s %s %s %s %s %v %s %s", pid, pname, line1, locality, country, lat, release, src)
	}
	if got := one[string](t, db, `SELECT group_concat(id || ':' || name, ',') FROM (SELECT id, name FROM floor ORDER BY floor_number)`); got != "f-b1:Basement 1,f-g:Ground,f-01:Level 1,f-02:Level 2" {
		t.Fatalf("floors: %s", got)
	}
	var ops []string
	for _, o := range list(adm.ok("GET", "/api/v1/nodes/"+manifest+"/database", nil)["operations"]) {
		ops = append(ops, o["name"].(string))
	}
	sort.Strings(ops)
	if strings.Join(ops, ",") != "add_reference,add_still,record_render,seed_project,set_floor,set_floors,set_space,set_twin" {
		t.Fatalf("registered operations: %v", ops)
	}
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type = 'script.project.created' AND node_id = $1`, tower); n != 1 {
		t.Fatalf("script.project.created: %d", n)
	}

	// ---- request_files -> upload -> inbox_tagger -> classified_log -----
	// Its rule says at = "folder" (item 5): a manager of the project who
	// only looks at Projects (the creator, a viewer there) may run it there.
	shareWith(adm, tower, creator, "manager")
	projectManagerMay := false
	for _, a := range list(creator.ok("GET", "/api/v1/nodes/"+tower+"/actions", nil)["actions"]) {
		projectManagerMay = projectManagerMay || a["action"] == "request_files" && a["can_run"] == true
	}
	if !projectManagerMay {
		t.Fatal("request_files: the project's own manager may not run it")
	}
	rf := actions(lead, tower, bindings["scripts/request_files.lua"], "request_files")
	req := lead.ok("POST", rf+"/runs", map[string]any{"input": map[string]any{"subject": "Architect upload", "days": "14", "note": "Drawings for levels 41 to 43, please."}})
	if req["state"] != "succeeded" {
		t.Fatalf("request_files: %v", adm.ok("GET", "/api/v1/script-runs/"+req["id"].(string), nil))
	}
	// The folder and the link are revealed; the person reads the link's
	// address there (never in the result, which keeps the link's id:
	// external review 2026-11, finding A).
	res, _ := req["result"].(map[string]any)
	var box, linkURL string
	for _, r := range list(req["revealed"]) {
		switch r["kind"] {
		case "folder":
			box = r["id"].(string)
		case "link":
			linkURL, _ = r["url"].(string)
			if r["id"] != res["link"] {
				t.Fatalf("the result's link is not the revealed one: %v %v", res["link"], r)
			}
		}
	}
	if b, _ := json.Marshal(req["result"]); strings.Contains(string(b), "/s/") {
		t.Fatalf("request_files' result holds a link's address: %s", b)
	}
	today := time.Now().UTC().Format("2006-01-02")
	if box == "" || res["folder"] != box || !strings.Contains(linkURL, "/s/") || pxChild(t, adm, inbox, today+" Architect upload") != box {
		t.Fatalf("request_files: result %v, revealed %v", req["result"], req["revealed"])
	}
	// Two drawings already in the request, tagged by the team: the evidence
	// for a suggestion. Their own hook runs find them tagged and leave them.
	for _, n := range []string{"AT-A-141 Level 41 Plan.pdf", "AT-A-142 Level 42 Plan.pdf"} {
		f := lead.upload(box, n, "application/pdf", []byte("%PDF-1.4 "+n))["id"].(string)
		lead.ok("POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"doc.kind:drawing"}})
	}
	runAutomation(t, e, false)
	// The client uploads through the link.
	anon := e.anon()
	ub := "/api/public/links/" + linkURL[strings.LastIndex(linkURL, "/s/")+3:]
	tk := anon.expect(201, "POST", ub+"/uploads", map[string]any{"name": "AT-A-143 Level 43 Plan.pdf", "size": 9, "mime": "application/pdf"})
	putParts(t, tk, []byte("%PDF-1.4 "))
	anon.ok("POST", ub+"/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
	runAutomation(t, e, false)
	uploaded := pxChild(t, adm, box, "AT-A-143 Level 43 Plan.pdf")
	var tags []string
	for _, tg := range list(lead.ok("GET", "/api/v1/nodes/"+uploaded+"/tags", nil)["tags"]) {
		tags = append(tags, tg["tag"].(string))
	}
	if strings.Join(tags, ",") != "doc.kind:drawing" {
		t.Fatalf("the uploaded drawing's tags: %v", tags)
	}
	if n := countRows(t, e, `SELECT count(*) FROM events WHERE type = 'script.project.file_classified' AND node_id = $1`, uploaded); n != 1 {
		t.Fatalf("file_classified: %d", n)
	}
	storeOf := func(path, key string) any {
		t.Helper()
		for _, k := range list(adm.ok("GET", "/api/v1/admin/script-bindings/"+bindings[path]+"/store", nil)["keys"]) {
			if k["key"] == key {
				return k["value"]
			}
		}
		return nil
	}
	// The counts and the files counted are one value (external review
	// 2026-11, finding F); the tagger's note is gone once it announced.
	logv, _ := storeOf("scripts/classified_log.lua", "log").(map[string]any)
	if got, _ := json.Marshal(logv["counts"]); string(got) != `{"Avengers Tower":{"drawing":1}}` {
		t.Fatalf("classified_log counts: %s", got)
	}
	if v := storeOf("scripts/inbox_tagger.lua", "c/"+uploaded); v != nil {
		t.Fatalf("the tagger's note outlived its announcement: %v", v)
	}
	// One chain from the client's upload through both hooks.
	var chain string
	if err := e.pool.QueryRow(e.ctx, `SELECT chain_id::text FROM script_runs WHERE script_id = $1 AND state = 'succeeded' AND result::text LIKE '%tagged%drawing%'`,
		scripts["scripts/inbox_tagger.lua"]).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	c := adm.ok("GET", "/api/v1/admin/script-chains/"+chain, nil)
	var steps []string
	for _, r := range list(c["runs"]) {
		steps = append(steps, fmt.Sprintf("%v:%v@%v", r["entry"], r["state"], r["depth"]))
	}
	if strings.Join(steps, " ") != "file.created:succeeded@0 script.project.file_classified:succeeded@1" {
		t.Fatalf("chain: %v", steps)
	}
	ch := c["chain"].(map[string]any)
	if ch["root_kind"] != "event" || ch["person"] != nil {
		t.Fatalf("chain: %v", ch)
	}
	cj, _ := json.Marshal(ch)
	t.Logf("composition chain: %s\n  runs: %s", cj, strings.Join(steps, " -> "))
	if links, _ := storeOf("scripts/stale_requests.lua", "links").(map[string]any); links[box] == nil {
		t.Fatalf("stale_requests did not hear files_requested: %v", links)
	}

	// ---- handover: preview, then real -------------------------------
	penthouse := lead.mkdir(deliverables, "L42 Penthouse")
	stillBytes := []byte("\x89PNG penthouse at dusk")
	still := lead.upload(penthouse, "penthouse_dusk.png", "image/png", stillBytes)["id"].(string)
	ho := actions(lead, penthouse, bindings["scripts/handover.lua"], "handover")
	hi := map[string]any{"days": "30", "note": "The penthouse stills, as agreed."}
	// Before the drive has the file's SHA-256 it hands over nothing.
	if r := lead.ok("POST", ho+"/runs", map[string]any{"input": hi}); r["state"] != "failed" || !strings.Contains(fmt.Sprint(r["error"]), "not_ready") {
		t.Fatalf("handover before the digest: %v %v", r["state"], r["error"])
	}
	e.hashed(still, stillBytes)
	pv := lead.ok("POST", ho+"/runs", map[string]any{"input": hi, "preview": true})
	if pv["state"] != "succeeded" || !strings.Contains(planText(pv), "add_reference") || !strings.Contains(planText(pv), "link") {
		t.Fatalf("handover preview: %v\n%s", pv, planText(pv))
	}
	t.Logf("handover preview:\n%s", planText(pv))
	checkManifest(2)
	if l := list(lead.ok("GET", "/api/v1/nodes/"+penthouse+"/links", nil)["items"]); len(l) != 0 {
		t.Fatalf("a preview made a link: %v", l)
	}
	hr := lead.ok("POST", ho+"/runs", map[string]any{"input": hi})
	if hr["state"] != "succeeded" {
		t.Fatalf("handover: %v", adm.ok("GET", "/api/v1/script-runs/"+hr["id"].(string), nil))
	}
	if res, _ := hr["result"].(map[string]any); res["link"] == nil || strings.Contains(fmt.Sprint(res), "/s/") || res["files"] != float64(1) {
		t.Fatalf("handover result %v", hr["result"])
	}
	if rv := list(hr["revealed"]); len(rv) != 1 || rv[0]["kind"] != "link" || !strings.Contains(fmt.Sprint(rv[0]["url"]), "/s/") {
		t.Fatalf("handover reveals its link, with its address, to the lead: %v", hr["revealed"])
	}
	db = checkManifest(3)
	vers := list(lead.ok("GET", "/api/v1/nodes/"+still+"/versions", nil)["items"])
	var role, name, node, version, sha string
	if err := db.QueryRow(`SELECT role, name, node_id, version_id, sha256 FROM asset_reference WHERE role = 'handover'`).Scan(&role, &name, &node, &version, &sha); err != nil {
		t.Fatal(err)
	}
	if name != "L42 Penthouse/penthouse_dusk.png" || node != still || len(vers) != 1 || version != vers[0]["id"] || sha != vers[0]["sha256"] {
		t.Fatalf("handover record: %s %s %s %s %s; versions %v", role, name, node, version, sha, vers)
	}
	// E2: it is not offered outside a project's Deliverables (where), nor
	// runs there; on an empty deliverable it says why, and changes nothing.
	working := pxChild(t, adm, tower, "Working")
	for _, a := range list(lead.ok("GET", "/api/v1/nodes/"+working+"/actions", nil)["actions"]) {
		if a["binding_id"] == bindings["scripts/handover.lua"] {
			t.Fatalf("handover offered on Working: %v", a)
		}
	}
	lead.expect(404, "POST", actions(lead, working, bindings["scripts/handover.lua"], "handover")+"/runs", map[string]any{"input": hi})
	empty := lead.mkdir(deliverables, "Option 1")
	if r := lead.ok("POST", actions(lead, empty, bindings["scripts/handover.lua"], "handover")+"/runs", map[string]any{"input": hi}); r["state"] != "failed" ||
		!strings.Contains(fmt.Sprint(r["error"]), "nothing in Option 1") {
		t.Fatalf("handover on an empty deliverable: %v", r)
	}

	// ---- stale_requests: the Monday tick ------------------------------
	old := time.Now().UTC().AddDate(0, 0, -60).Format("2006-01-02")
	staleReq := lead.mkdir(inbox, old+" Survey photos")
	answered := lead.mkdir(inbox, old+" Consultant reports")
	lead.upload(answered, "Structural report.pdf", "application/pdf", []byte("%PDF-1.4 report"))
	runAutomation(t, e, false)
	e.exec(`UPDATE script_subscriptions SET next_at = now() - interval '1 second' WHERE kind = 'every' AND binding_id = $1`, bindings["scripts/stale_requests.lua"])
	if _, err := e.svc.FireSchedules(e.ctx); err != nil {
		t.Fatal(err)
	}
	runAutomation(t, e, false)
	staleList, _ := json.Marshal(storeOf("scripts/stale_requests.lua", "stale"))
	if !strings.Contains(string(staleList), `"folder":"`+old+` Survey photos","link":"unknown"`) || strings.Contains(string(staleList), "Consultant") || strings.Contains(string(staleList), "Architect") {
		t.Fatalf("stale list: %s", staleList)
	}
	var payload []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT data->'payload' FROM events WHERE type = 'script.project.requests_stale' AND node_id = $1`, inbox).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"count": 1`) && !strings.Contains(string(payload), `"count":1`) {
		t.Fatalf("requests_stale payload: %s", payload)
	}
	t.Logf("stale_requests: store %s; event payload %s", staleList, payload)

	// ---- tidy: preview (nothing changes), then real -----------------------
	lobby := lead.mkdir(deliverables, "L00 Grand Lobby")
	lead.upload(lobby, "lobby_day.png", "image/png", []byte("\x89PNG lobby by day"))
	lead.ok("POST", "/api/v1/nodes/"+lobby+"/tags", map[string]any{"add": []string{"deliverable.status:superseded"}})
	ti := actions(lead, tower, bindings["scripts/tidy.lua"], "tidy")
	tin := map[string]any{"retire": empty, "older_than": 31}
	before := strings.Join(pxNames(adm, deliverables), ",") + "|" + strings.Join(pxNames(adm, inbox), ",")
	tp := lead.ok("POST", ti+"/runs", map[string]any{"input": tin, "preview": true})
	tplan := planText(tp)
	if tp["state"] != "succeeded" || !strings.Contains(tplan, "L00 Grand Lobby") || !strings.Contains(tplan, "Option 1") ||
		!strings.Contains(tplan, "Survey photos") || strings.Contains(tplan, "Consultant") || strings.Contains(tplan, "Penthouse") {
		t.Fatalf("tidy preview: %v\n%s", tp["state"], tplan)
	}
	t.Logf("tidy preview:\n%s", tplan)
	if after := strings.Join(pxNames(adm, deliverables), ",") + "|" + strings.Join(pxNames(adm, inbox), ","); after != before {
		t.Fatalf("a preview changed things: %s -> %s", before, after)
	}
	if n := countRows(t, e, `SELECT count(*) FROM nodes WHERE trashed_at IS NOT NULL`); n != 0 {
		t.Fatalf("a preview trashed %d items", n)
	}
	tr := lead.ok("POST", ti+"/runs", map[string]any{"input": tin})
	if tr["state"] != "succeeded" {
		t.Fatalf("tidy: %v", adm.ok("GET", "/api/v1/script-runs/"+tr["id"].(string), nil))
	}
	superseded := pxChild(t, adm, deliverables, "Superseded")
	if got := strings.Join(pxNames(adm, superseded), ","); got != "L00 Grand Lobby,Option 1" {
		t.Fatalf("Superseded: %s", got)
	}
	if got := strings.Join(pxNames(adm, deliverables), ","); got != "Hero,L42 Penthouse,Superseded" {
		t.Fatalf("Deliverables after tidy: %s", got)
	}
	if got := pxNames(adm, inbox); strings.Contains(strings.Join(got, ","), "Survey photos") || len(got) != 2 {
		t.Fatalf("Inbox after tidy: %v", got)
	}
	// Trash is recoverable: the lead puts the request back.
	lead.ok("POST", "/api/v1/nodes/"+staleReq+"/restore", map[string]any{})
	if pxChild(t, adm, inbox, old+" Survey photos") != staleReq {
		t.Fatal("restored request is not back in the Inbox")
	}
}
