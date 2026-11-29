package e2e

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// bindScript uploads src as scripts/<name>.lua (repository name), approves
// every right it declares and binds it to each folder. It returns the
// script id and the bindings, in the order of folders.
func bindScript(t *testing.T, admin *client, name, src string, folders ...string) (string, []string) {
	t.Helper()
	b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/" + name + ".lua": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	code, up := admin.gzipPost("POST", "/api/v1/admin/scripts/bundles?source="+name, b)
	if code != 201 {
		t.Fatalf("upload %s: %d %v", name, code, up)
	}
	v := list(up["versions"])[0]
	if v["state"] != "fetched" {
		rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)
		t.Fatalf("%s: %v", name, rev["problems"])
	}
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)
	admin.ok("POST", "/api/v1/admin/script-versions/"+v["id"].(string)+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	var bs []string
	for _, f := range folders {
		// These tests bind as an admin who holds no grant inside the
		// restricted folders they build; the binder check (spec S-05)
		// asks for that override explicitly (TestScriptsBinderCheck covers
		// the check itself).
		bs = append(bs, admin.expect(201, "POST", "/api/v1/admin/scripts/"+v["script_id"].(string)+"/bindings",
			map[string]any{"folder_id": f, "use_override": true})["id"].(string))
	}
	return v["script_id"].(string), bs
}

// bindPlain binds an approved script at folder as admin without the
// admin override: the binding crosses no restricted folder below it that
// the admin holds no grant in (review 2, High 2 part 1), and binding a
// restricted folder the admin holds no grant on is refused.
func bindPlain(t *testing.T, admin *client, scriptID, folder string) string {
	t.Helper()
	return admin.expect(201, "POST", "/api/v1/admin/scripts/"+scriptID+"/bindings", map[string]any{"folder_id": folder})["id"].(string)
}

func shareWith(admin *client, node string, who *client, role string) {
	admin.ok("POST", "/api/v1/nodes/"+node+"/grants", map[string]any{"principal_type": "user", "principal_id": who.user["id"], "role": role})
}

// The review's proof (TestReviewPoCCallerLearnsHiddenNames): a person who
// can read one subfolder of the bound folder must not learn, through a
// run, the names of folders they can't read: not through the result, the
// log, the error, nor through a token narrowed to their subfolder.
func TestScriptsCallerLearnsNoHiddenNames(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, viewer, manager := e.as("harrison@pock.example"), e.as("carl@pock.example"), e.as("ben@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	public := admin.mkdir(tower, "Public")
	secret := admin.mkdir(tower, "Secret Plans")
	// A restricted folder inside Public: hidden from the viewer, readable by
	// the identity through a binding on it, so only the caller filter on
	// drive.nodes.list keeps it out of "here".
	memo := admin.mkdir(public, "Secret Memo")
	admin.ok("PATCH", "/api/v1/nodes/"+memo, map[string]any{"restricted": true})
	shareWith(admin, public, viewer, "viewer")
	shareWith(admin, tower, manager, "manager")
	viewer.expect(404, "GET", "/api/v1/nodes/"+secret, nil)

	src := `
local function look(ctx)
  local names = {}
  local ok, page = pcall(drive.nodes.list, ctx.binding.folder_id)
  if ok then for _, it in ipairs(page.items) do names[#names + 1] = it.name end end
  local ok2, n = pcall(drive.nodes.get, "` + secret + `")
  if ok2 then names[#names + 1] = n.name end
  local ok3, f = pcall(drive.nodes.find, ctx.binding.folder_id, "Secret Plans")
  if ok3 and f then names[#names + 1] = f.name end
  local here = drive.nodes.list(ctx.folder.id)
  log.info("saw", { names = names })
  return names, here
end
return drive.script {
  api = 1, title = "Lister",
  rights = { { "drive.read", "binding" } },
  actions = {
    -- The proof as the reviewer wrote it: anyone with a role "on the folder".
    list = { label = "List", where = "subtree", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local names = look(ctx)
      error("saw: " .. table.concat(names, ","))
    end },
    -- Named people only (admins are not named).
    named = { label = "Named", where = "subtree", who = { run = { principals = { "` + viewer.user["id"].(string) + `" } } }, run = function(ctx)
      local names, here = look(ctx)
      return { names = names, here = #here.items }
    end },
    boom = { label = "Boom", where = "subtree", who = { run = { principals = { "` + viewer.user["id"].(string) + `" } } }, run = function(ctx)
      log.info("about to fail", { folder = ctx.binding.folder_id })
      error("boom in " .. ctx.binding.folder_id)
    end },
  },
}`
	scriptID, bs := bindScript(t, admin, "lister", src, tower, secret, memo)
	binding := bs[0]
	runPath := func(action string) string {
		return "/api/v1/nodes/" + public + "/actions/" + binding + "/" + action + "/runs"
	}

	// The rule is checked on the bound folder too: a role on Public is not
	// a role on Tower, so the reviewer's action is not even shown.
	viewer.expect(404, "POST", runPath("list"), map[string]any{})
	for _, a := range list(viewer.ok("GET", "/api/v1/nodes/"+public+"/actions", nil)["actions"]) {
		if a["action"] == "list" {
			t.Fatalf("list shown: %v", a)
		}
	}

	// Admitted by name: the reads see only what the viewer could.
	code, body, _ := viewer.do("POST", runPath("named"), map[string]any{})
	if code != 200 || strings.Contains(string(body), "Secret") {
		t.Fatalf("named run: %d %s", code, body)
	}
	run := viewer.ok("POST", runPath("named"), map[string]any{})
	if run["state"] != "succeeded" || run["redacted"] != true || len(list(run["log"])) != 0 {
		t.Fatalf("named: %v", run)
	}
	if res := run["result"].(map[string]any); res["here"] != float64(0) {
		t.Fatalf("result: %v", res)
	}

	// A failure tells the person only that it failed.
	failed := viewer.ok("POST", runPath("boom"), map[string]any{})
	er := failed["error"].(map[string]any)
	if failed["state"] != "failed" || er["code"] != "failed" || strings.Contains(er["message"].(string), tower) || er["trace"] != nil {
		t.Fatalf("boom for the viewer: %v", failed)
	}
	runID := failed["id"].(string)
	if r := viewer.ok("GET", "/api/v1/script-runs/"+runID, nil); r["redacted"] != true || len(list(r["log"])) != 0 {
		t.Fatalf("viewer reads: %v", r)
	}
	// A manager of the bound folder can't read it at all (R2): a
	// restricted folder inside it may be closed to them.
	manager.expect(404, "GET", "/api/v1/script-runs/"+runID, nil)
	// An admin sees all of it.
	full := admin.ok("GET", "/api/v1/script-runs/"+runID, nil)
	fe := full["error"].(map[string]any)
	if full["redacted"] == true || len(list(full["log"])) != 1 || !strings.Contains(fe["message"].(string), "boom in "+tower) || fe["trace"] == "" {
		t.Fatalf("admin reads: %v", full)
	}

	// Tokens: one limited to Public can't start an action bound above it;
	// a read-only one starts none; a full one works.
	narrow := viewer.withToken(viewer.tokenFor("narrow", map[string]any{"root_node_id": public}))
	narrow.expect(403, "POST", runPath("named"), map[string]any{})
	for _, a := range list(narrow.ok("GET", "/api/v1/nodes/"+public+"/actions", nil)["actions"]) {
		if a["can_run"] == true {
			t.Fatalf("narrow token may run: %v", a)
		}
	}
	viewer.withToken(viewer.tokenFor("ro", map[string]any{"read_only": true})).expect(403, "POST", runPath("named"), map[string]any{})
	if r := viewer.withToken(viewer.tokenFor("full", nil)).ok("POST", runPath("named"), map[string]any{}); r["state"] != "succeeded" {
		t.Fatalf("full token: %v", r)
	}

	// The rule names people only: the review says admins can't run it,
	// and they can't; they still inspect, stop and revoke it.
	vid := admin.ok("GET", "/api/v1/admin/scripts/"+scriptID, nil)["approved_version"].(map[string]any)["id"].(string)
	words := map[string]string{}
	for _, a := range list(admin.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)["actions"]) {
		words[a["action"].(string)] = a["run"].(string)
	}
	if !strings.Contains(words["named"], "1 named person") || !strings.Contains(words["named"], "Admins cannot run this") ||
		strings.Contains(words["list"], "Admins cannot") || !strings.Contains(words["list"], "at least viewer") {
		t.Fatalf("who, in words: %v", words)
	}
	admin.expect(404, "POST", runPath("named"), map[string]any{})
	if runs := list(admin.ok("GET", "/api/v1/admin/scripts/"+scriptID+"/runs", nil)["items"]); len(runs) < 4 || runs[0]["redacted"] == true {
		t.Fatalf("admin runs: %v", runs)
	}
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": true, "reason": "check"})
	viewer.expect(403, "POST", runPath("named"), map[string]any{})
	admin.ok("PUT", "/api/v1/admin/scripts/state", map[string]any{"stopped": false})
	admin.ok("POST", "/api/v1/admin/scripts/"+scriptID+"/revoke", map[string]any{"reason": "check"})
	viewer.expect(404, "POST", runPath("named"), map[string]any{})
}

// Each read call answers only for what both the script's identity and the
// person who clicked may read; drive.read_beyond_caller lifts that and
// keeps the result for admins; writes act as the identity where the person
// could write, and say nothing about a hidden folder.
func TestScriptsReadsFollowTheCaller(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	admin, editor := e.as("harrison@pock.example"), e.as("carl@pock.example")
	tower := admin.mkdir(admin.root(), "Tower")
	admin.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
	shareWith(admin, tower, editor, "editor")
	admin.mkdir(tower, "Open")
	vault := admin.mkdir(tower, "Vault")
	admin.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	inner := admin.mkdir(vault, "Inner")
	editor.expect(404, "GET", "/api/v1/nodes/"+vault, nil)

	reads := `
local function read(ctx)
  local names = {}
  for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do names[#names + 1] = it.name end
  local node_ok = pcall(drive.nodes.get, ctx.input.vault)
  local inner_ok = pcall(drive.nodes.get, "` + inner + `")
  local inner_kids = pcall(drive.nodes.list, "` + inner + `")
  return { names = table.concat(names, ","), node = node_ok, inner = inner_ok, inner_kids = inner_kids,
    find = drive.nodes.find(ctx.binding.folder_id, "Vault") ~= nil, find_inner = drive.nodes.find(ctx.binding.folder_id, "Vault/Inner") ~= nil,
    open = drive.nodes.find(ctx.binding.folder_id, "Open") ~= nil }
end`
	form := `form = { { name = "vault", type = "text", label = "Vault", max_length = 40 } }`
	src := reads + `
return drive.script {
  api = 1, title = "Reader",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {
    read = { label = "Read", who = { run = { min_role = "viewer" } }, ` + form + `, run = read },
    write = { label = "Write", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local function try(f, ...)
        local ok, e = pcall(f, ...)
        if ok then return "ok" end
        return e.code .. ": " .. e.message
      end
      local f, fresh = drive.folders.ensure(ctx.binding.folder_id, "Fresh")
      return { vault = try(drive.folders.ensure, ctx.binding.folder_id, "Vault"),
        inner = try(drive.folders.ensure_path, ctx.binding.folder_id, { "Vault", "Inner" }),
        fresh = fresh, fresh_path = f.path }
    end },
  },
}`
	// Bound to the tower with the override, so the binding crosses the
	// vault (review 2, High 2 part 1): its identity can read the vault.
	_, bs := bindScript(t, admin, "reader", src, tower, vault)
	runPath := func(binding, action string) string {
		return "/api/v1/nodes/" + tower + "/actions/" + binding + "/" + action + "/runs"
	}
	in := map[string]any{"input": map[string]any{"vault": vault}}

	got := editor.ok("POST", runPath(bs[0], "read"), in)
	res, _ := got["result"].(map[string]any)
	if got["state"] != "succeeded" || res["names"] != "Open" || res["node"] != false || res["inner"] != false || res["inner_kids"] != false ||
		res["find"] != false || res["find_inner"] != false || res["open"] != true {
		t.Fatalf("editor's read: %v", got)
	}
	// The same script for an admin, who can see the vault.
	got = admin.ok("POST", runPath(bs[0], "read"), in)
	res, _ = got["result"].(map[string]any)
	if res["names"] != "Open,Vault" || res["node"] != true || res["inner"] != true || res["find"] != true || res["find_inner"] != true {
		t.Fatalf("admin's read: %v", got)
	}

	// Writes act as the identity where the editor could write; the hidden
	// vault's name is "taken", what the drive itself tells the editor, and
	// nothing about what it is or holds (second review M-b).
	w := editor.ok("POST", runPath(bs[0], "write"), map[string]any{})
	res, _ = w["result"].(map[string]any)
	if w["state"] != "succeeded" || res["vault"] != "conflict: the name Vault is taken there" || res["inner"] != res["vault"] ||
		res["fresh"] != true || res["fresh_path"] != "Fresh" {
		t.Fatalf("editor's write: %v", w)
	}

	// The right that lifts the rule: approved in plain words; the editor's
	// run then succeeds without its result, which admins read.
	beyond := reads + `
return drive.script {
  api = 1, title = "Auditor",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = { read = { label = "Read", who = { run = { min_role = "viewer" } }, ` + form + `, run = read } },
}`
	// Bound at the vault, and at the tower without the override (the admin
	// manages the tower, not the vault): the tower's binding doesn't cross
	// the vault.
	shareWith(admin, tower, admin, "manager")
	sid, bv := bindScript(t, admin, "auditor", beyond, vault)
	bs2 := []string{bindPlain(t, admin, sid, tower), bv[0]}
	vid := admin.ok("GET", "/api/v1/admin/scripts/"+sid, nil)["approved_version"].(map[string]any)["id"].(string)
	rev := admin.ok("GET", "/api/v1/admin/script-versions/"+vid, nil)
	var sentence string
	for _, r := range list(rev["granted"]) {
		if r["right"] == "drive.read_beyond_caller" {
			sentence = r["sentence"].(string)
		}
	}
	if !strings.Contains(sentence, "the person running it cannot see") {
		t.Fatalf("sentence: %q", sentence)
	}
	code, body, _ := editor.do("POST", runPath(bs2[0], "read"), in)
	if code != 200 || strings.Contains(string(body), "Vault") || !strings.Contains(string(body), `"result_withheld":true`) ||
		!strings.Contains(string(body), `"result":null`) {
		t.Fatalf("editor's run with the right: %d %s", code, body)
	}
	// It lifts the rule only through the run's own binding (review B):
	// bound at the vault as well, the tower's run doesn't read the vault
	// through that binding's grant.
	runs := list(admin.ok("GET", "/api/v1/admin/scripts/"+sid+"/runs", nil)["items"])
	if len(runs) != 1 || runs[0]["result"].(map[string]any)["names"] != "Fresh,Open" || runs[0]["result_withheld"] != true {
		t.Fatalf("admin's view (the vault binding's grant must not reach): %v", runs)
	}
	// Where the binding itself reaches what the editor can't see (they hold
	// a role on Desk only; Board beside it is open to the binding), the
	// right reads it, and the editor's view holds none of it.
	hall := admin.mkdir(admin.root(), "Hall")
	admin.ok("PATCH", "/api/v1/nodes/"+hall, map[string]any{"restricted": true})
	desk := admin.mkdir(hall, "Desk")
	shareWith(admin, desk, editor, "editor")
	admin.mkdir(hall, "Board")
	hallSrc := strings.Replace(beyond, `title = "Auditor",`, `title = "Hall auditor",`, 1)
	hallSrc = strings.Replace(hallSrc, `read = { label = "Read", who = { run = { min_role = "viewer" } }`,
		`read = { label = "Read", where = "subtree", who = { run = { principals = { "`+editor.user["id"].(string)+`" } } }`, 1)
	hid, bs3 := bindScript(t, admin, "hall-auditor", hallSrc, hall)
	code, body, _ = editor.do("POST", "/api/v1/nodes/"+desk+"/actions/"+bs3[0]+"/read/runs", in)
	if code != 200 || strings.Contains(string(body), "Board") || !strings.Contains(string(body), `"result_withheld":true`) {
		t.Fatalf("editor's run on Desk: %d %s", code, body)
	}
	runs = list(admin.ok("GET", "/api/v1/admin/scripts/"+hid+"/runs", nil)["items"])
	if len(runs) != 1 || runs[0]["result"].(map[string]any)["names"] != "Board,Desk" {
		t.Fatalf("admin's view of the hall run (the right must lift the rule): %v", runs)
	}
}
