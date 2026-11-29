package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Managed folders (main, #142) meet scripts (review of #140, C): a
// script's structural write in a managed folder (adding an item, renaming,
// moving in or out, trashing, a database, an upload link) is refused as
// the person's own would be, whoever the script's identity is, in a run, a
// preview and a run with no person (a hook), and always in the same words:
// never the drive's own, which name the folder and its service as the
// identity sees them. Nothing in the tree changes.

// mfScriptRefusal is the one answer a script gets.
const mfScriptRefusal = `{"code":"conflict","message":"it, a folder it is in or goes into, or a folder in it is managed by a service, and only that service adds, renames, moves or removes items there","ok":false}`

func TestScriptsManagedFolderRefusesScriptWritesLikeAnyones(t *testing.T) {
	f := mfSetup(t)
	f.e.scriptsOn(t)
	automationOn(f.e)
	tr := f.tree("Scripted")
	// The person (Library's manager, who may make links) is refused by hand.
	f.ch.expect(423, "POST", "/api/v1/nodes/"+tr.m+"/folders", map[string]any{"name": "By hand"})

	cases := [][2]string{
		{"create", `try(drive.folders.create, "` + tr.m + `", "New")`},
		{"create deep", `try(drive.folders.create, "` + tr.deep + `", "New")`},
		{"ensure", `try(drive.folders.ensure, "` + tr.m + `", "New")`},
		{"ensure_path", `try(drive.folders.ensure_path, "` + tr.m + `", { "X", "Y" })`},
		{"db.create", `try(drive.db.create, "` + tr.m + `", "n.sqlite")`},
		{"upload link", `try(drive.links.create, "` + tr.m + `", { mode = "upload" })`},
		{"rename", `try(drive.nodes.rename, "` + tr.sub + `", "renamed")`},
		{"rename deep", `try(drive.nodes.rename, "` + tr.deepSub + `", "renamed")`},
		{"trash", `try(drive.nodes.trash, "` + tr.sub + `")`},
		{"move out", `try(drive.nodes.move, "` + tr.sub + `", "` + f.stage + `")`},
		{"move in", `try(drive.nodes.move, "` + tr.incoming + `", "` + tr.m + `")`},
		{"move in deep", `try(drive.nodes.move, "` + tr.incoming + `", "` + tr.deep + `")`},
	}
	var lua []string
	for _, c := range cases {
		lua = append(lua, `["`+c[0]+`"] = `+c[1]+`,`)
	}
	all := "{\n      " + strings.Join(lua, "\n      ") + "\n    }"
	src := f1Header + `
return drive.script {
  api = 1, title = "Managed",
  rights = { { "drive.read", "binding" }, { "drive.move", "binding" }, { "drive.rename", "binding" }, { "drive.trash", "binding" },
    { "drive.create", "binding" }, { "links.create", "binding" }, { "db.create", "binding" } },
  actions = {
    all = { label = "All", who = who, form = form, run = function(ctx) return ` + all + ` end },
    -- the control: the same kind of write outside the managed folder
    control = { label = "Control", who = who, form = form, run = function(ctx) return try(drive.folders.create, "` + f.stage + `", "Fine") end },
  },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Go" then return {} end
    return ` + all + `
  end } },
}`
	_, bs := bindScript(t, f.h, "managed", src, f.lib)
	before := f.snapshot(tr)

	check := func(how string, result any) {
		t.Helper()
		got := mapOf(result)
		if len(got) != len(cases) {
			t.Fatalf("%s: %d answers: %s", how, len(got), mustJSON(result))
		}
		for _, c := range cases {
			if b := string(mustJSON(got[c[0]])); b != mfScriptRefusal {
				t.Errorf("%s, %s: %s", how, c[0], b)
			}
		}
	}
	click := func(action string, preview bool) map[string]any {
		body := map[string]any{"input": map[string]any{"x": "", "y": ""}}
		if preview {
			body["preview"] = true
		}
		r := f.ch.ok("POST", "/api/v1/nodes/"+f.lib+"/actions/"+bs[0]+"/"+action+"/runs", body)
		return f.h.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	}
	check("a click", click("all", false)["result"])
	check("a preview", click("all", true)["result"])

	// A hook: no person, only the identity, which manages nothing.
	runAutomation(t, f.e, false)
	f.ch.mkdir(f.stage, "Go")
	runAutomation(t, f.e, false)
	var id string
	if err := f.e.pool.QueryRow(f.e.ctx, `SELECT id::text FROM script_runs WHERE delivery_id IS NOT NULL AND result IS NOT NULL
		AND result::text <> '{}' ORDER BY started_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal("no hook run: ", err)
	}
	check("a hook", f.h.ok("GET", "/api/v1/script-runs/"+id, nil)["result"])

	after := slices.DeleteFunc(f.snapshot(tr), func(p string) bool { return strings.HasSuffix(p, "/Go") })
	if !slices.Equal(before, after) {
		t.Errorf("the tree changed:\n%v\n%v", before, after)
	}
	// The control: the same script writes where nothing is managed.
	if b, _ := json.Marshal(click("control", false)["result"]); !strings.Contains(string(b), `"ok":true`) {
		t.Errorf("the control was refused: %s", b)
	}
}
