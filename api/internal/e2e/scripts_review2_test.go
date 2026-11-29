package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Second review M-a: children filters before it pages, so a hidden
// sibling leaves no trace: no empty page, no extra cursor, no gap.
func TestScriptsChildrenPagesOverVisibleOnly(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as("harrison@pock.example"), e.as("carl@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	shareWith(admin, tower, viewer, "viewer")
	for _, n := range []string{"Bravo", "Delta"} {
		admin.mkdir(tower, n)
	}
	// The identity reads the hidden ones too, through bindings on them.
	bound := []string{tower}
	for _, n := range []string{"Aardvark Secret", "Charlie Secret", "Zulu Secret"} {
		id := admin.mkdir(tower, n)
		admin.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"restricted": true})
		bound = append(bound, id)
	}
	_, bs := bindScript(t, admin, "pager", `
return drive.script {
  api = 1, title = "Pager",
  rights = { { "drive.read", "binding" } },
  actions = {
    page = { label = "Page", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local pages, cursor = {}, nil
      repeat
        local p = drive.nodes.list(ctx.binding.folder_id, { limit = 1, cursor = cursor })
        local names = {}
        for _, it in ipairs(p.items) do names[#names + 1] = it.name end
        pages[#pages + 1] = table.concat(names, ",")
        cursor = p.next
      until cursor == nil or #pages > 10
      return { pages = table.concat(pages, "|") }
    end },
  },
}`, bound...)
	path := "/api/v1/nodes/" + tower + "/actions/" + bs[0] + "/page/runs"
	if got := string(mustJSON(viewer.ok("POST", path, map[string]any{})["result"])); got != `{"pages":"Bravo|Delta"}` {
		t.Fatalf("pages for someone who sees two of five: %s", got)
	}
}

// Second review H-a: a run's result was filtered by what the person who
// clicked may see, so nobody else but an admin reads it: not a manager of
// the bound folder (who may be kept out of a folder inside it), not the
// script's owner. They see state, times and a generic code.
func TestScriptsOthersReadNoResult(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer, manager := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	shareWith(admin, tower, manager, "manager")
	vault := admin.mkdir(tower, "Vault")
	admin.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	admin.mkdir(vault, "Merger With Acme")
	shareWith(admin, vault, viewer, "viewer")
	manager.expect(404, "GET", "/api/v1/nodes/"+vault, nil)

	who := `who = { run = { principals = { "` + viewer.user["id"].(string) + `" } } }`
	_, bs := bindScript(t, admin, "lister2", `
return drive.script {
  api = 1, title = "Lister",
  rights = { { "drive.read", "binding" } },
  actions = {
    list = { label = "List", where = "subtree", `+who+`,
      form = { { name = "note", type = "text", label = "Note", max_length = 40 } },
      run = function(ctx)
        local names = {}
        for _, it in ipairs(drive.nodes.list(ctx.folder.id).items) do names[#names + 1] = it.name end
        return { names = table.concat(names, ",") }
      end },
    nope = { label = "Nope", where = "subtree", `+who+`, run = function(ctx)
      local names = {}
      for _, it in ipairs(drive.nodes.list(ctx.folder.id).items) do names[#names + 1] = it.name end
      std.fail("found " .. table.concat(names, ","))
    end },
  },
}`, tower, vault)
	run := viewer.ok("POST", "/api/v1/nodes/"+vault+"/actions/"+bs[0]+"/list/runs", map[string]any{"input": map[string]any{"note": "Acme deal"}})
	if run["state"] != "succeeded" || !strings.Contains(string(mustJSON(run["result"])), "Merger With Acme") {
		t.Fatalf("the person who ran it: %v", run)
	}
	manager.expect(404, "GET", "/api/v1/script-runs/"+run["id"].(string), nil) // R2: not theirs to read
	if a := admin.ok("GET", "/api/v1/script-runs/"+run["id"].(string), nil); !strings.Contains(string(mustJSON(a)), "Merger With Acme") {
		t.Fatal("admins read the result")
	}

	failed := viewer.ok("POST", "/api/v1/nodes/"+vault+"/actions/"+bs[0]+"/nope/runs", map[string]any{})
	if e, _ := failed["error"].(map[string]any); e["code"] != "script_failed" || !strings.Contains(string(mustJSON(e)), "Merger") {
		t.Fatalf("the person who ran it reads std.fail: %v", failed["error"])
	}
	manager.expect(404, "GET", "/api/v1/script-runs/"+failed["id"].(string), nil)
}

// maker is a script that makes the folder its form names, and reports what
// it was told: ok, or the refusal's code and words, and the reply's keys.
const maker = `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } RIGHTS },
  actions = {
    make = { label = "Make", who = { run = { min_role = "viewer" } },
      form = { { name = "path", type = "text", label = "Path", max_length = 80 } },
      run = function(ctx)
        local segs = {}
        for seg in string.gmatch(ctx.input.path, "[^/]+") do segs[#segs + 1] = seg end
        local ok, n, made = pcall(drive.folders.ensure_path, ctx.binding.folder_id, segs)
        if not ok then return { error = n.code .. ": " .. n.message } end
        local keys = {}
        for k in pairs(n) do keys[#keys + 1] = k end
        table.sort(keys)
        return { keys = table.concat(keys, ","), made = tostring(made) }
      end },
  },
}`

// Second review M-b: a viewer who types names into a script that makes
// folders learns nothing about hidden ones: a hidden name and a free one
// give the same run (state, result, shape) and the same side effects
// (nothing made), because the script makes a folder only where the person
// running it could.
func TestScriptsEnsureFolderIsNoOracle(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer := e.as("harrison@pock.example"), e.as("carl@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	shareWith(admin, tower, viewer, "viewer")
	layoffs := admin.mkdir(tower, "Layoffs 2027")
	admin.ok("PATCH", "/api/v1/nodes/"+layoffs, map[string]any{"restricted": true})
	admin.mkdir(layoffs, "Names")
	viewer.expect(404, "GET", "/api/v1/nodes/"+layoffs, nil)
	_, bs := bindScript(t, admin, "maker", strings.Replace(maker, "RIGHTS", "", 1), tower, layoffs)
	path := "/api/v1/nodes/" + tower + "/actions/" + bs[0] + "/make/runs"
	probe := func(name string) string {
		r := viewer.ok("POST", path, map[string]any{"input": map[string]any{"path": name}})
		return fmt.Sprint(r["state"], " ", string(mustJSON(r["result"])), " ", r["error"], " ", r["result_withheld"])
	}
	free := probe("Nothing Here")
	if !strings.Contains(free, "the person running this action can't create folders there") {
		t.Fatalf("a free name, for a viewer: %s", free)
	}
	for _, name := range []string{"Layoffs 2027", "Layoffs 2027/Names", "Layoffs 2027/Nothing", "Nothing Here/Names"} {
		if got := probe(name); got != free {
			t.Fatalf("%q: %s, a free name: %s", name, got, free)
		}
	}
	kids := admin.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)
	if n := len(list(kids["items"])); n != 1 {
		t.Fatalf("the probes made folders: %d children", n)
	}
}

// Second review M-b: where the person running it can make folders, the
// script makes them; a hidden name is "taken" (what the drive tells them
// too), whatever it is (folder or not) and whatever is in it.
func TestScriptsEnsureFolderCollisionsInHiddenFolders(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor := e.as("harrison@pock.example"), e.as("carl@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	shareWith(admin, tower, editor, "editor")
	vault := admin.mkdir(tower, "Vault")
	admin.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	admin.mkdir(vault, "Inner")
	ledger := admin.mkdir(tower, "Ledger")
	admin.ok("PATCH", "/api/v1/nodes/"+ledger, map[string]any{"restricted": true})
	_, bs := bindScript(t, admin, "maker", strings.Replace(maker, "RIGHTS", "", 1), tower, vault, ledger)
	path := "/api/v1/nodes/" + tower + "/actions/" + bs[0] + "/make/runs"
	probe := func(p string) string {
		return string(mustJSON(editor.ok("POST", path, map[string]any{"input": map[string]any{"path": p}})["result"]))
	}
	if got := probe("Mine/Sub"); got != `{"keys":"id,kind,name,parent_id,path","made":"true"}` {
		t.Fatalf("a free path: %s", got)
	}
	for p, want := range map[string]string{
		"Vault": "Vault", "Vault/Inner": "Vault", "Vault/Nothing": "Vault", "Vault/Inner/Deeper": "Vault", "Ledger/X": "Ledger",
	} {
		if got := probe(p); got != `{"error":"conflict: the name `+want+` is taken there"}` {
			t.Fatalf("%q: %s", p, got)
		}
	}
}

// Second review M-b, the wizard case: someone who can't make folders in
// Projects starts a project through a script approved to make folders
// where the person running it could not. It works; a name hidden from them
// is "taken" whether the script can read what holds it (Board) or not
// (Secret Co), and nothing is made inside either (third review H); the
// run's result is for admins only.
func TestScriptsWizardWritesBeyondTheCaller(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, member := e.as("harrison@pock.example"), e.as("carl@pock.example")
	projects := admin.mkdir(admin.root(), "Projects")
	admin.ok("PATCH", "/api/v1/nodes/"+projects, map[string]any{"restricted": true})
	shareWith(admin, projects, member, "viewer")
	member.expect(403, "POST", "/api/v1/nodes/"+projects+"/folders", map[string]any{"name": "Acme"})
	// Board: hidden from the member, readable by the script (bound to it).
	board := admin.mkdir(projects, "Board")
	admin.ok("PATCH", "/api/v1/nodes/"+board, map[string]any{"restricted": true})
	// Secret Co: hidden from both; its name is simply taken.
	secret := admin.mkdir(projects, "Secret Co")
	admin.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	sid, bs := bindScript(t, admin, "wizard", strings.Replace(maker, "RIGHTS", `, { "drive.write_beyond_caller", "binding" }`, 1), projects, board)

	vid := admin.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)
	if !strings.Contains(string(mustJSON(rev["rights"])), "where the person running it could not") ||
		fmt.Sprint(rev["trust"]) != scriptdecl.RunsSeen+" "+scriptdecl.WriteBeyondTrust {
		t.Fatalf("approval screen: %v %v", rev["rights"], rev["trust"])
	}

	path := "/api/v1/nodes/" + projects + "/actions/" + bs[0] + "/make/runs"
	runs := map[string]map[string]any{}
	for _, name := range []string{"Acme", "Acme", "Board", "Acme/Brief", "Secret Co"} {
		r := member.ok("POST", path, map[string]any{"input": map[string]any{"path": name}})
		if r["state"] != "succeeded" || r["result"] != nil || r["result_withheld"] != true {
			t.Fatalf("%s, for the member: %v", name, r)
		}
		runs[name] = admin.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	}
	for name, want := range map[string]string{
		"Secret Co":  `{"error":"conflict: the name Secret Co is taken there"}`,
		"Board":      `{"error":"conflict: the name Board is taken there"}`,
		"Acme":       `{"keys":"id,kind,name,parent_id,path","made":"false"}`,
		"Acme/Brief": `{"keys":"id,kind,name,parent_id,path","made":"true"}`,
	} {
		if got := string(mustJSON(runs[name]["result"])); got != want {
			t.Fatalf("what the script was told for %s: %s", name, got)
		}
	}
	if got := admin.ok("GET", "/api/v1/nodes/"+board+"/children", nil); len(list(got["items"])) != 0 {
		t.Fatalf("made inside Board: %v", got["items"])
	}
	acme := member.ok("GET", "/api/v1/nodes/"+projects+"/children", nil)
	if names := fmt.Sprint(list(acme["items"])[0]["name"]); len(list(acme["items"])) != 1 || names != "Acme" {
		t.Fatalf("the member sees: %v", acme["items"])
	}
}
