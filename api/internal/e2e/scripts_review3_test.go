package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// probe makes folders the ways a wizard would, and reports what it was
// told: "made" or "found" (with the id), or the refusal's code and words.
const probe = `
local function out(ok, n, made)
  if not ok then return { outcome = n.code, message = n.message } end
  if made then return { outcome = "made", id = n.id } end
  return { outcome = "found", id = n.id }
end
local who = { run = { min_role = "viewer" } }
local function field(name) return { name = name, type = "text", label = name, max_length = 400 } end
return drive.script {
  api = 1, title = "Probe",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } RIGHTS },
  actions = {
    folder = { label = "Folder", who = who, form = { field("name") },
      run = function(ctx) return out(pcall(drive.folders.ensure, ctx.binding.folder_id, ctx.input.name)) end },
    inside = { label = "Inside", who = who, form = { field("parent"), field("name") },
      run = function(ctx) return out(pcall(drive.folders.ensure, ctx.input.parent, ctx.input.name)) end },
    path = { label = "Path", who = who, form = { field("a"), field("b") },
      run = function(ctx) return out(pcall(drive.folders.ensure_path, ctx.binding.folder_id, { ctx.input.a, ctx.input.b })) end },
    plant = { label = "Plant", who = who, form = { field("name") },
      run = function(ctx)
        local ok, f = pcall(drive.folders.ensure, ctx.binding.folder_id, ctx.input.name)
        if ok then return out(pcall(drive.folders.ensure, f.id, "Planted")) end
        return out(ok, f)
      end },
    bad = { label = "Bad", who = who,
      run = function(ctx)
        local function try(f, arg)
          local ok, e = pcall(f, ctx.binding.folder_id, arg)
          if ok then return "ok" end
          return e.code
        end
        local names = { "Board/Planted", "../x", "/abs", "..", ".", "", " Board", "a\1b", string.rep("x", 256), "Board\\Planted", "x/" }
        local paths = { { "Board/Planted" }, { "..", "x" }, { "/abs" }, {}, { "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k" }, "Board/Planted", { "ok", 3 } }
        local got = {}
        for _, n in ipairs(names) do got[#got + 1] = try(drive.folders.ensure, n) end
        for _, p in ipairs(paths) do got[#got + 1] = try(drive.folders.ensure_path, p) end
        return { codes = table.concat(got, ",") }
      end },
    wizard = { label = "New project", who = who, form = { field("name") },
      run = function(ctx)
        local top = drive.folders.ensure(ctx.binding.folder_id, ctx.input.name)
        drive.folders.ensure_path(top.id, { "Models", "Drawings" })
        run.reveal(top.id)
        return { ok = true }
      end },
    slow = { label = "Slow reveal", who = who, form = { field("name") },
      run = function(ctx)
        local top = drive.folders.ensure(ctx.binding.folder_id, ctx.input.name)
        run.reveal(top.id)
        local x = 0
        for i = 1, 4e7 do x = x + i end
        return { ok = true }
      end },
    reveal = { label = "Reveal", who = who, form = { field("id") },
      run = function(ctx)
        local ok, e = pcall(run.reveal, ctx.input.id)
        if ok then return { outcome = "revealed" } end
        return { outcome = e.code, message = e.message }
      end },
  },
}`

type review3 struct {
	e                            *env
	admin, viewer, editor, guest *client
	projects, board, vault, seen string
	seenFile, secretFile         string
	plain, beyond                string // binding ids on Projects
	plainBoard, beyondBoard      string // binding ids on Board
	plainScript, beyondScript    string
}

// review3Setup: Projects (restricted): a viewer (can't add), an editor
// (can), a guest viewer. In it: Seen and seen.txt (visible), Board (hidden,
// bound: the script can read it), Vault (hidden, not bound) and secret.txt
// (hidden file). Two scripts: one without drive.write_beyond_caller, one
// with it, each bound to Projects and Board.
func review3Setup(t *testing.T) *review3 {
	e := setup(t, "")
	e.scriptsOn(t)
	r := &review3{e: e, admin: e.as(admin), viewer: e.as(member), editor: e.as(member2), guest: e.as(contractor)}
	restrict := func(id string) { r.admin.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"restricted": true}) }
	r.projects = r.admin.mkdir(r.admin.root(), "Projects")
	restrict(r.projects)
	shareWith(r.admin, r.projects, r.viewer, "viewer")
	shareWith(r.admin, r.projects, r.editor, "manager")
	shareWith(r.admin, r.projects, r.guest, "viewer")
	r.viewer.expect(403, "POST", "/api/v1/nodes/"+r.projects+"/folders", map[string]any{"name": "Acme"})
	r.seen = r.admin.mkdir(r.projects, "Seen")
	r.seenFile = r.admin.upload(r.projects, "seen.txt", "text/plain", []byte("seen"))["id"].(string)
	r.board = r.admin.mkdir(r.projects, "Board")
	restrict(r.board)
	r.vault = r.admin.mkdir(r.projects, "Vault")
	restrict(r.vault)
	r.secretFile = r.admin.upload(r.projects, "secret.txt", "text/plain", []byte("secret"))["id"].(string)
	restrict(r.secretFile)
	for _, c := range []*client{r.viewer, r.editor} {
		for _, id := range []string{r.board, r.vault, r.secretFile} {
			c.expect(404, "GET", "/api/v1/nodes/"+id, nil)
		}
	}
	var bs []string
	r.plainScript, bs = bindScript(t, r.admin, "plain", strings.Replace(probe, "RIGHTS", "", 1), r.projects, r.board)
	r.plain, r.plainBoard = bs[0], bs[1]
	r.beyondScript, bs = bindScript(t, r.admin, "beyond", strings.Replace(probe, "RIGHTS", `, { "drive.write_beyond_caller", "binding" }`, 1), r.projects, r.board)
	r.beyond, r.beyondBoard = bs[0], bs[1]
	return r
}

// click runs an action on Projects as c; the admin's view of the run.
func (r *review3) click(c *client, binding, action string, input map[string]any) (mine, full map[string]any) {
	mine = c.ok("POST", "/api/v1/nodes/"+r.projects+"/actions/"+binding+"/"+action+"/runs", map[string]any{"input": input})
	return mine, r.admin.ok("GET", "/api/v1/script-runs/"+mine["id"].(string), nil)
}

func (r *review3) outcome(c *client, binding, action string, input map[string]any) string {
	_, full := r.click(c, binding, action, input)
	res, _ := full["result"].(map[string]any)
	if res == nil {
		return fmt.Sprint("run ", full["state"], " ", mustJSON(full["error"]))
	}
	if m, ok := res["message"]; ok {
		return fmt.Sprint(res["outcome"], ": ", m)
	}
	return fmt.Sprint(res["outcome"])
}

func childNames(c *client, id string) []string {
	var out []string
	for _, it := range list(c.ok("GET", "/api/v1/nodes/"+id+"/children", nil)["items"]) {
		out = append(out, fmt.Sprint(it["name"]))
	}
	slices.Sort(out)
	return out
}

// Third review H (ported TestReview3WizardOracleAndPlant): with
// drive.write_beyond_caller, a hidden project the script can read (Board)
// and one it can't (Vault) answer the same, and nothing is made inside one.
func TestScriptsBeyondNeverEntersHiddenFolders(t *testing.T) {
	r := review3Setup(t)
	// What the script is told: the same for both hidden projects.
	board, vault := r.outcome(r.viewer, r.beyond, "folder", map[string]any{"name": "Board"}), r.outcome(r.viewer, r.beyond, "folder", map[string]any{"name": "Vault"})
	if strings.Replace(board, "Board", "Vault", 1) != vault {
		t.Fatalf("Board: %s; Vault: %s", board, vault)
	}
	obs := map[string]string{}
	for _, name := range []string{"Free Name", "Board", "Vault"} {
		before := childNames(r.viewer, r.projects)
		mine, _ := r.click(r.viewer, r.beyond, "plant", map[string]any{"name": name})
		obs[name] = fmt.Sprint(mine["state"], " appeared=", !slices.Equal(childNames(r.viewer, r.projects), before))
	}
	if obs["Board"] != obs["Vault"] {
		t.Fatalf("a hidden project the script can read answers differently: %v", obs)
	}
	if got := r.outcome(r.viewer, r.beyond, "inside", map[string]any{"parent": r.board, "name": "Planted"}); got != r.outcome(r.viewer, r.beyond, "inside", map[string]any{"parent": uuid.NewString(), "name": "Planted"}) {
		t.Fatalf("a hidden parent answers unlike a missing one: %s", got)
	}
	if got := childNames(r.admin, r.board); len(got) != 0 {
		t.Fatalf("planted inside the hidden project: %v", got)
	}
}

// Third review H, rules 1-2, the truth table: every cell for each person
// (viewer: can't add to Projects; editor, here a manager: can), right (absent / present) and name (free,
// visible folder, visible file, hidden folder the script can read, hidden
// folder it can't, hidden file), then a hidden or missing parent.
func TestScriptsEnsureFolderTruthTable(t *testing.T) {
	r := review3Setup(t)
	const (
		noCreate  = "forbidden: the person running this action can't create folders there"
		outside   = "not_found: not found (or outside what this script may see)"
		takenFmt  = "conflict: the name %s is taken there"
		inTheWay  = "conflict: a file named seen.txt is in the way"
		hiddenFmt = "hidden %s"
	)
	type person struct {
		name string
		c    *client
	}
	for _, p := range []person{{"viewer", r.viewer}, {"editor", r.editor}} {
		for _, s := range []struct{ name, binding string }{{"plain", r.plain}, {"beyond", r.beyond}} {
			may := p.name == "editor" || s.name == "beyond"
			free := "Free " + p.name + " " + s.name
			want := map[string]string{free: noCreate, "Seen": "found", "seen.txt": inTheWay,
				"Board": noCreate, "Vault": noCreate, "secret.txt": noCreate}
			if may {
				want[free] = "made"
				for _, n := range []string{"Board", "Vault", "secret.txt"} {
					want[n] = fmt.Sprintf(takenFmt, n)
				}
			}
			for name, w := range want {
				if got := r.outcome(p.c, s.binding, "folder", map[string]any{"name": name}); got != w {
					t.Errorf("%s, %s, %q: %s, want %s", p.name, s.name, name, got, w)
				}
			}
			// The parent: hidden (bound or not) reads as missing, for every name.
			for _, parent := range []string{r.board, r.vault, r.secretFile, uuid.NewString()} {
				for _, name := range []string{"x", "Seen"} {
					if got := r.outcome(p.c, s.binding, "inside", map[string]any{"parent": parent, "name": name}); got != outside {
						t.Errorf("%s, %s, inside %s: %s", p.name, s.name, parent, got)
					}
				}
			}
			// Each ensure_path segment: the same rules.
			if got := r.outcome(p.c, s.binding, "path", map[string]any{"a": "Board", "b": "Planted"}); got != want["Board"] {
				t.Errorf("%s, %s, path Board/Planted: %s", p.name, s.name, got)
			}
			if got := r.outcome(p.c, s.binding, "path", map[string]any{"a": "Seen", "b": "In " + p.name + " " + s.name}); got != map[bool]string{true: "made", false: noCreate}[p.name == "editor" || s.name == "beyond"] {
				t.Errorf("%s, %s, path Seen/new: %s", p.name, s.name, got)
			}
		}
	}
	for _, id := range []string{r.board, r.vault} {
		if got := childNames(r.admin, id); len(got) != 0 {
			t.Fatalf("made inside a hidden folder: %v", got)
		}
	}
}

// Third review H, rule 3: names are names. Separators, dot names, empty,
// padded, control characters and over-long names are refused before any
// lookup; ensure_path takes a list of 1 to 10 names, each checked the same.
// Look-alikes of a separator are ordinary characters: a folder of that
// name, beside the others, never inside one.
func TestScriptsFolderNamesAreNames(t *testing.T) {
	r := review3Setup(t)
	_, full := r.click(r.viewer, r.beyond, "bad", nil)
	if got := fmt.Sprint(full["result"].(map[string]any)["codes"]); got != strings.Repeat("invalid,", 17)+"invalid" {
		t.Fatalf("refusals: %s", got)
	}
	for _, name := range []string{"Board∕Planted", "Board／Planted", "Board⧸Planted"} {
		if got := r.outcome(r.viewer, r.beyond, "folder", map[string]any{"name": name}); got != "made" {
			t.Errorf("%q: %s", name, got)
		}
	}
	if got := childNames(r.admin, r.board); len(got) != 0 {
		t.Fatalf("made inside Board: %v", got)
	}
	if got := len(childNames(r.viewer, r.projects)); got != 5 {
		t.Fatalf("Projects for the viewer: %v", childNames(r.viewer, r.projects))
	}
}

// Third review H, rule 5: a member who can't add to Projects runs the
// wizard; the tree is made, and they get a link to the new project that
// they can open, withheld run or not. reveal shows only what the run made.
func TestScriptsWizardRevealsWhatItMade(t *testing.T) {
	r := review3Setup(t)
	mine, full := r.click(r.viewer, r.beyond, "wizard", map[string]any{"name": "Acme"})
	if mine["state"] != "succeeded" || mine["result"] != nil {
		t.Fatalf("run: %v", mine)
	}
	rev := list(mine["revealed"])
	if len(rev) != 1 || rev[0]["name"] != "Acme" || !strings.HasSuffix(fmt.Sprint(rev[0]["uri"]), "/n/"+fmt.Sprint(rev[0]["id"])) {
		t.Fatalf("revealed: %v", mine["revealed"])
	}
	acme := rev[0]["id"].(string)
	r.viewer.ok("GET", "/api/v1/nodes/"+acme, nil)
	if got := childNames(r.viewer, acme); !slices.Equal(got, []string{"Models"}) {
		t.Fatalf("Acme holds: %v", got)
	}
	// Only the person who ran it gets the link (admins read the record; a
	// manager of the folder can't read the run at all, R2).
	r.editor.expect(404, "GET", "/api/v1/script-runs/"+mine["id"].(string), nil)
	if got := list(full["revealed"]); len(got) != 1 {
		t.Fatalf("admin's record: %v", full["revealed"])
	}

	// reveal of anything the run did not make: refused, one answer.
	const refused = "forbidden: only something this run made (a folder, file, database or link) can be revealed"
	for what, id := range map[string]string{"found": r.seen, "hidden": r.board, "foreign": r.vault, "earlier run's": acme, "missing": uuid.NewString()} {
		if got := r.outcome(r.viewer, r.beyond, "reveal", map[string]any{"id": id}); got != refused {
			t.Errorf("reveal of a %s id: %s", what, got)
		}
	}
	// What is hidden from them by the end of the run is not revealed.
	done := make(chan map[string]any, 1)
	go func() {
		m, _ := r.click(r.viewer, r.beyond, "slow", map[string]any{"name": "Hush"})
		done <- m
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if code, b, _ := r.admin.do("GET", "/api/v1/resolve?path=/Projects/Hush", nil); code == 200 {
			var n map[string]any
			_ = json.Unmarshal(b, &n)
			r.admin.ok("PATCH", "/api/v1/nodes/"+n["id"].(string), map[string]any{"restricted": true})
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Hush never appeared")
		}
	}
	if m := <-done; m["state"] != "succeeded" || len(list(m["revealed"])) != 0 {
		t.Fatalf("revealed what they can no longer open: %v", m)
	}
	// Revealing a folder the run found (Seen) is refused, so the run fails
	// (a failed run reveals nothing at all: TestScriptsFailedRunRevealsNothing).
	m2, _ := r.click(r.viewer, r.beyond, "wizard", map[string]any{"name": "Seen"})
	if m2["state"] != "failed" || len(list(m2["revealed"])) != 0 {
		t.Fatalf("revealing a found folder: %v", m2)
	}
}

// Third review L: an ensure_path that makes folders and then fails is
// recorded with what it made.
func TestScriptsPartialPathIsRecorded(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin := e.as("harrison@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	_, bs := bindScript(t, admin, "partial", `
return drive.script {
  api = 1, title = "Partial",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding:*" } },
  actions = { make = { label = "Make", run = function(ctx) drive.folders.ensure_path(ctx.binding.folder_id, { "Top", "Below" }) end } },
}`, box)
	run := admin.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
	full := admin.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil)
	top := admin.ok("GET", "/api/v1/resolve?path=/Box/Top", nil)["id"]
	w := list(full["writes"])
	if full["state"] != "failed" || len(w) != 1 || w[0]["outcome"] != "forbidden" || w[0]["node"] != nil ||
		fmt.Sprint(w[0]["created"]) != fmt.Sprint([]any{top}) {
		t.Fatalf("record: %s", mustJSON(full["writes"]))
	}
}

// Third review M-1 (ported TestReview3RunFailedEventCarriesRawCode): a
// run's event says nothing of how it ended, for members and guests alike
// (fourth review: one outcome-free event, TestScriptsRunEventIsOutcomeFree
// covers webhooks); a share link reaches no activity at all.
func TestScriptsRunEventsSayNoMore(t *testing.T) {
	r := review3Setup(t)
	for _, b := range []string{r.beyond, r.plain} {
		for _, name := range []string{"Vault", "Fresh " + b} {
			r.click(r.editor, b, "wizard", map[string]any{"name": name})
		}
	}
	for _, c := range []*client{r.viewer, r.guest} {
		evs := scriptEvents(c, r.projects, true)
		if len(evs) != 4 {
			t.Fatalf("%s: %d run events", c.user["email"], len(evs))
		}
		for _, ev := range evs {
			if b, _ := json.Marshal(ev["data"]); ev["type"] != "script.run_started" || strings.Contains(string(b), "code") || strings.Contains(string(b), "Vault") {
				t.Fatalf("%s reads: %s", c.user["email"], mustJSON(ev))
			}
		}
	}
	link := r.admin.expect(201, "POST", "/api/v1/nodes/"+r.projects+"/links", map[string]any{"mode": "download"})
	anon := r.e.anon()
	if code, _, _ := anon.do("GET", "/api/v1/nodes/"+r.projects+"/activity", nil); code < 400 {
		t.Fatalf("anonymous activity: %d", code)
	}
	if _, b, _ := anon.do("GET", linkBase(link)+"/children", nil); strings.Contains(string(b), "script.") {
		t.Fatalf("a share link shows script events: %s", b)
	}
}

// Not reached by any reviewer: a folder a script makes goes through the
// drive's own paths: its event, search for whoever may read it (not for
// someone who can't), and a sealed folder refuses it as it refuses a person.
func TestScriptsWritesTakeTheDrivesPaths(t *testing.T) {
	r := review3Setup(t)
	e := r.e
	// Team: inside Projects, for the viewer alone.
	team := r.admin.mkdir(r.projects, "Team")
	r.admin.ok("PATCH", "/api/v1/nodes/"+team, map[string]any{"restricted": true})
	shareWith(r.admin, team, r.viewer, "viewer")
	_, tb := bindScript(t, r.admin, "team", strings.Replace(probe, "RIGHTS", `, { "drive.write_beyond_caller", "binding" }`, 1), team)
	if run := r.viewer.ok("POST", "/api/v1/nodes/"+team+"/actions/"+tb[0]+"/folder/runs", map[string]any{"input": map[string]any{"name": "Zanzibar Tower"}}); run["state"] != "succeeded" {
		t.Fatalf("make: %v", run)
	}
	var actorKind string
	if err := e.pool.QueryRow(e.ctx, `SELECT u.kind FROM events e JOIN nodes n ON n.id = e.node_id JOIN users u ON u.id = e.actor_id
		WHERE n.name = 'Zanzibar Tower' AND e.type = 'folder.created'`).Scan(&actorKind); err != nil {
		t.Fatal(err)
	}
	if actorKind != "service" {
		t.Fatalf("made as %s", actorKind)
	}
	finds := func(c *client) bool {
		for _, it := range list(c.ok("GET", "/api/v1/search?q=Zanzibar", nil)["items"]) {
			if n, _ := it["node"].(map[string]any); n["name"] == "Zanzibar Tower" {
				return true
			}
		}
		return false
	}
	for deadline := time.Now().Add(15 * time.Second); !finds(r.viewer); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the viewer can't find the folder the script made for them")
		}
	}
	for _, c := range []*client{r.guest, r.editor} {
		if finds(c) {
			t.Fatalf("%s, outside Team, finds the folder", c.user["email"])
		}
	}

	// Sealed: refused for the script as for the editor.
	r.admin.ok("POST", "/api/v1/nodes/"+r.seen+"/seal", nil)
	r.editor.expect(403, "POST", "/api/v1/nodes/"+r.seen+"/folders", map[string]any{"name": "In Seal"})
	for _, b := range []string{r.plain, r.beyond} {
		if got := r.outcome(r.editor, b, "inside", map[string]any{"parent": r.seen, "name": "In Seal"}); !strings.HasPrefix(got, "forbidden") {
			t.Errorf("into a sealed folder: %s", got)
		}
	}
	if got := childNames(r.admin, r.seen); len(got) != 0 {
		t.Fatalf("made in a sealed folder: %v", got)
	}
}

// Third review L (M8c): two clicks by one person at the same moment: one
// runs, the other is refused; the per-person lock makes it so on one
// database whatever the replicas.
func TestScriptsSamePersonClicksOnce(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, member := e.as("harrison@pock.example"), e.as("carl@pock.example")
	box := admin.mkdir(admin.root(), "Box")
	shareWith(admin, box, member, "viewer")
	_, bs := bindScript(t, admin, "slow", `
return drive.script {
  api = 1, title = "Slow",
  rights = { { "drive.read", "binding" } },
  actions = { wait = { label = "Wait", who = { run = { min_role = "viewer" } },
    run = function(ctx) local x = 0 for i = 1, 3e7 do x = x + i end return { x = x } end } },
}`, box)
	path := "/api/v1/nodes/" + box + "/actions/" + bs[0] + "/wait/runs"
	for round := 0; round < 3; round++ {
		const n = 6
		codes := make([]int, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i], _, _ = member.do("POST", path, map[string]any{})
			}()
		}
		close(start)
		wg.Wait()
		ran := 0
		for _, c := range codes {
			switch c {
			case 200, 201:
				ran++
			case http.StatusTooManyRequests:
			default:
				t.Fatalf("round %d: %v", round, codes)
			}
		}
		if ran != 1 {
			t.Fatalf("round %d: %d of %d clicks ran (%v)", round, ran, n, codes)
		}
		var running int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM script_runs WHERE state = 'running'`).Scan(&running); err != nil && err != pgx.ErrNoRows {
			t.Fatal(err)
		}
		if running != 0 {
			t.Fatalf("round %d: %d still running", round, running)
		}
	}
}
