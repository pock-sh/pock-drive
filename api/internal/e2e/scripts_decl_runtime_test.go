package e2e

// Review of #139, item 1: what runs can differ from what was approved.
// The declaration is rebuilt in each run's worker, and the function a run
// calls is taken from that copy. A script whose top level branches on
// chance (math.random, an address from tostring) could put one function
// under an admin-only action when it is read and another under everyone's
// action when it runs. Now the top level runs the same way every time (a
// fixed seed while declaring, tables and functions named by a counter, no
// clock), and a run whose rebuilt declaration (its functions included) is
// not the stored one is refused before anything of it runs.

import (
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// swapperSrc: the admin-only action's function and everyone's change
// places when chance says so while the script is read.
const swapperSrc = `
local secret = function(ctx) return { ran = "secret" } end
local open = function(ctx) return { ran = "open" } end
local a, b = secret, open
if SWAP then a, b = open, secret end
return drive.script {
  api = 1, title = "Swapper",
  rights = { { "drive.read", "binding" } },
  actions = {
    guarded = { label = "Guarded", who = { run = { admins = true } }, run = a },
    plain = { label = "Plain", who = { run = { min_role = "viewer" } }, run = b },
  },
}`

func TestScriptsRunsWhatWasDeclared(t *testing.T) {
	for name, swap := range map[string]string{
		"math.random": `math.random(1000) % 2 == 0`,
		"tostring":    `(function() local n = 0 for i = 1, 40 do n = n + tostring({}):byte(-1 - i % 3) end return n % 2 == 0 end)()`,
	} {
		t.Run(strings.ReplaceAll(name, ".", "_"), func(t *testing.T) {
			e := setup(t, "")
			e.scriptsOn(t)
			adm, viewer := e.as(admin), e.as(member)
			box := adm.mkdir(adm.root(), "Box")
			shareWith(adm, box, viewer, "viewer")
			_, bs := bindScript(t, adm, "swapper", strings.Replace(swapperSrc, "SWAP", swap, 1), box)
			// What the declaration says "plain" runs, as the worker read it:
			// the same function every time, so every run of it agrees.
			seen := map[string]int{}
			for i := 0; i < 12; i++ {
				r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/plain/runs", map[string]any{})
				res, _ := r["result"].(map[string]any)
				seen[r["state"].(string)+" "+toString(res["ran"])]++
			}
			if len(seen) != 1 {
				t.Fatalf("the everyone action ran different functions: %v", seen)
			}
		})
	}
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

// shapedMakerSrc: an action and a hook that makes a folder.
const shapedMakerSrc = `
return drive.script {
  api = 1, title = "Maker",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = { make = { label = "Make", who = { run = { min_role = "viewer" } }, run = function(ctx)
    return { made = true }
  end } },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    drive.folders.ensure(ctx.binding.folder_id, "Hooked")
    return {}
  end } },
}`

// A run whose worker rebuilds a declaration other than the stored one
// (here: the stored shape altered, as if the source read differently) is
// refused before the entry runs, for a click and a hook alike (the worker
// checks it whatever the entry kind: TestRunnerRefusesAnotherShape);
// the person is told only that it failed, an admin sees why.
func TestScriptsRefusesARunWhoseDeclarationChanged(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, viewer, "viewer")
	_, bs := bindScript(t, adm, "maker", shapedMakerSrc, box)
	runAutomation(t, e, false)
	if r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{}); r["state"] != "succeeded" {
		t.Fatalf("before: %v", adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)["error"])
	}
	e.exec(`UPDATE script_versions SET declaration = jsonb_set(declaration, '{shape}', '"0000"')
		WHERE id = (SELECT approved_version_id FROM scripts WHERE id = (SELECT script_id FROM script_bindings WHERE id = $1))`, bs[0])

	r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
	if r["state"] != "failed" || r["result"] != nil {
		t.Fatalf("a changed declaration ran: %v", r)
	}
	if msg := r["error"].(map[string]any)["message"]; msg != "the action failed; an admin can see why" {
		t.Errorf("the person is told: %v", msg)
	}
	got := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	if code := got["error"].(map[string]any)["code"]; code != "declaration_changed" {
		t.Errorf("an admin sees: %v", got["error"])
	}
	// A hook: its run fails the same way and makes nothing.
	adm.mkdir(box, "Drop")
	runAutomation(t, e, false)
	var hooked int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM nodes WHERE parent_id = $1 AND name = 'Hooked'`, box).Scan(&hooked)
	var code string
	_ = e.pool.QueryRow(e.ctx, `SELECT error->>'code' FROM script_runs WHERE trigger = 'event' ORDER BY queued_at DESC LIMIT 1`).Scan(&code)
	if hooked != 0 || code != "declaration_changed" {
		t.Errorf("hook: made %d, ended %q", hooked, code)
	}
}

// A version read before declarations had a shape runs nothing; the same
// source uploaded again makes a new version (with its shape) to approve,
// instead of being answered "unchanged", and that one runs.
func TestScriptsVersionWithoutShapeIsReadAgain(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, viewer, "viewer")
	_, bs := bindScript(t, adm, "maker", shapedMakerSrc, box)
	e.exec(`UPDATE script_versions SET declaration = declaration - 'shape'`)
	run := func() map[string]any {
		r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/make/runs", map[string]any{})
		return adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
	}
	if r := run(); r["state"] != "failed" || r["error"].(map[string]any)["code"] != "declaration_changed" {
		t.Fatalf("a version without a shape ran: %v %v", r["state"], r["error"])
	}
	// The same source in a new bundle of the same repository (another
	// file beside it).
	b, err := scriptdecl.BuildBundle(map[string][]byte{"scripts/maker.lua": []byte(shapedMakerSrc),
		"scripts/other.lua": []byte(`return drive.script { api = 1, title = "Other", actions = {} }`)})
	if err != nil {
		t.Fatal(err)
	}
	code, up := adm.gzipPost("POST", "/api/v1/admin/scripts/bundles?source=maker", b)
	if code != 201 || len(list(up["unchanged"])) != 0 {
		t.Fatalf("upload: %d unchanged %v", code, up["unchanged"])
	}
	for _, v := range list(up["versions"]) {
		if v["path"] != "scripts/maker.lua" {
			continue
		}
		rev := adm.ok("GET", "/api/v1/admin/script-versions/"+v["id"].(string), nil)
		adm.ok("POST", "/api/v1/admin/script-versions/"+v["id"].(string)+"/approve", map[string]any{"version_sha256": rev["sha256"], "baseline": rev["baseline"]})
	}
	if r := run(); r["state"] != "succeeded" {
		t.Fatalf("read again, it still doesn't run: %v %v", r["state"], r["error"])
	}
}
