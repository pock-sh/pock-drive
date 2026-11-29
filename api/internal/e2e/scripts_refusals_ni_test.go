package e2e

import (
	"fmt"
	"testing"
)

// Coordinator S1, the harness's clicker-side cases: a declared refusal is
// told to the person who ran the action even when the run is withheld, so
// which one a run chose must not depend on what is hidden from them. Two
// worlds differ only in what the clicker can't see: Team (restricted) holds
// "Plans" in one and not the other, and the bound folder holds a
// restricted "Vault" in one and not the other. The clicker's own view of
// each run (state, error, result) must be the same in both worlds:
//
//   - a script with no beyond right that refuses by what it reads: its
//     reads follow the clicker, so it never sees Plans;
//   - a script that reads beyond the clicker, refusing by what it reads
//     or by whether a create is refused: its refusals are not told.
//
// The control, a script that writes beyond the clicker and refuses by
// whether it may create "Vault" in the folder the clicker can open, must
// be told apart: that one bit (a name is taken, even by something hidden)
// is what approval states for drive.write_beyond_caller. This is why a
// write-beyond-only run's result stays withheld (the ruling, docs/scripts.md):
// its outcome is not the same in both worlds.
func TestScriptsNonInterferenceRefusals(t *testing.T) {
	const probes = `
local function seen(ctx)
  return drive.nodes.find(ctx.binding.folder_id, "Team/Plans") ~= nil
end
local function taken(ctx)
  local ok, e = pcall(drive.folders.create, ctx.folder.id, "Vault")
  return not ok and e.code == "conflict"
end
local refusals = { yes = { message = "Yes." }, no = { message = "No." } }
`
	script := func(rights, probe, clicker string) string {
		return probes + `
return drive.script {
  api = 1, title = "Prober",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }` + rights + ` },
  actions = { go = { label = "Go", where = "subtree", who = { run = { principals = { "` + clicker + `" } } }, refusals = refusals,
    run = function(ctx) if ` + probe + `(ctx) then run.refuse("yes") end run.refuse("no") end } },
}`
	}
	cases := []struct {
		name, rights, probe string
		control             bool
	}{
		{"no beyond right, reads", "", "seen", false},
		{"read-beyond, reads", `, { "drive.read_beyond_caller", "binding" }`, "seen", false},
		{"read-beyond, creates", `, { "drive.read_beyond_caller", "binding" }`, "taken", false},
		{"control: write-beyond, creates", `, { "drive.write_beyond_caller", "binding" }`, "taken", true},
	}
	// probed: what the admin reads of each run (the refusal the script
	// chose), so a case whose probe saw nothing shows up.
	world := func(hidden bool) (clicker, probed []string) {
		e := setup(t, "")
		e.scriptsOn(t)
		adm, ed := e.as(admin), e.as(member)
		// The clicker holds a role on Open only (they are named in who):
		// Team, beside it, is hidden from them and open to the script.
		tower := adm.mkdir(adm.root(), "Avengers Tower")
		adm.ok("PATCH", "/api/v1/nodes/"+tower, map[string]any{"restricted": true})
		open := adm.mkdir(tower, "Open")
		shareWith(adm, open, ed, "editor")
		team := adm.mkdir(tower, "Team")
		if hidden {
			adm.mkdir(team, "Plans")
			vault := adm.mkdir(open, "Vault")
			adm.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
		}
		for i, c := range cases {
			_, b := bindScript(t, adm, fmt.Sprintf("prober%d", i), script(c.rights, c.probe, ed.user["id"].(string)), tower)
			r := ed.ok("POST", "/api/v1/nodes/"+open+"/actions/"+b[0]+"/go/runs", map[string]any{"preview": true})
			mine := ed.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
			clicker = append(clicker, string(mustJSON(map[string]any{"state": mine["state"], "error": mine["error"], "result": mine["result"],
				"withheld": mine["result_withheld"]})))
			full := adm.ok("GET", "/api/v1/script-runs/"+r["id"].(string), nil)
			probed = append(probed, fmt.Sprint(mapOf(full["error"])["message"]))
		}
		return clicker, probed
	}
	with, sawWith := world(true)
	without, sawWithout := world(false)
	for i, c := range cases {
		t.Logf("%s: %s | %s", c.name, with[i], without[i])
		if c.rights != "" && sawWith[i] == sawWithout[i] {
			t.Errorf("%s: the probe saw the same in both worlds (%s): the case shows nothing", c.name, sawWith[i])
		}
		switch {
		case c.control && with[i] == without[i]:
			t.Errorf("%s: the control was not told apart: the harness shows nothing", c.name)
		case !c.control && with[i] != without[i]:
			t.Errorf("%s: what the clicker is told depends on what is hidden from them:\n%s\n%s", c.name, with[i], without[i])
		}
	}
}
