package e2e

// Review of #140, item 1: a hook passing hidden data to a clicker through
// drive.store. A run with no person (a hook, a schedule, a call one of
// them made) reads as the script's identity: everything its binding
// reaches, restricted folders the binder crossed included. What it stores
// is therefore marked beyond, and only runs that may know what their person
// can't (tainted runs, runs with no person) read it back.
//
// The two worlds differ in what Team, which the viewer can't see, holds
// (Plans, or Notes). A hook bound at Projects lists Team and stores the
// names; then the viewer clicks the same binding's action that returns
// store.get. What that click learned (its result as an admin reads it, and
// as the viewer does) is the channel, with everything the general snapshot
// reads. The control: the same action holding drive.read_beyond_caller is
// a tainted run, which does read the marked value, and is told apart.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const niHookStoreSrc = `
return drive.script {
  api = 1, title = "Hook store",
  rights = { { "drive.read", "binding" }, { "store", "binding" } RIGHTS },
  actions = {
    peek = { label = "Peek", who = { run = { min_role = "viewer" } }, run = function(ctx)
      local keys = {}
      for _, e in ipairs(drive.store.list({})) do keys[#keys + 1] = e.key end
      return { names = drive.store.get("names"), keys = table.concat(keys, ",") }
    end },
  },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    local team = drive.nodes.find(ctx.binding.folder_id, "Team")
    local names = {}
    for _, it in ipairs(drive.nodes.list(team.id).items) do names[#names + 1] = it.name end
    table.sort(names)
    drive.store.set("names", table.concat(names, ","))
    return {}
  end } },
}`

func TestScriptsNonInterferenceHookStore(t *testing.T) {
	h := newNI(t)
	automationOn(h.e)
	plans := h.admin.mkdir(h.x, "Plans")
	var bindings [2]string
	for i, extra := range []string{"", `, { "drive.read_beyond_caller", "binding" }`} {
		_, bs := bindScript(t, h.admin, fmt.Sprint("hook-store", i), strings.Replace(niHookStoreSrc, "RIGHTS", extra, 1), h.p)
		bindings[i] = bs[0]
	}
	h.viewer.expect(404, "GET", "/api/v1/nodes/"+h.x, nil)
	runAutomation(t, h.e, true) // starts the follower at the horizon
	h.settle()
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	h.learn(h.snapshot(none))
	h.hookReset()

	pair := func(binding string) []string {
		var snaps [2]map[string]string
		for i, there := range []bool{true, false} {
			name := "Plans"
			if !there {
				name = "Notes"
			}
			h.e.exec(`UPDATE nodes SET name = $2 WHERE id = $1`, plans, name)
			h.e.exec(`DELETE FROM script_store`)
			h.admin.mkdir(h.p, "Drop")
			runAutomation(t, h.e, true)
			var stored int
			_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM script_store WHERE binding_id = $1 AND key = 'names'`, binding).Scan(&stored)
			if stored != 1 {
				t.Fatalf("the hook stored nothing (%d)", stored)
			}
			// The viewer's click on the same binding reads the store.
			peek := h.viewer.ok("POST", "/api/v1/nodes/"+h.p+"/actions/"+binding+"/peek/runs", map[string]any{})
			s := h.snapshot(none)
			got := h.admin.ok("GET", "/api/v1/script-runs/"+peek["id"].(string), nil)
			s["peek/admin"] = fmt.Sprint(got["state"], " ", got["result"])
			mine := h.viewer.ok("GET", "/api/v1/script-runs/"+peek["id"].(string), nil)
			s["peek/viewer"] = fmt.Sprint(mine["state"], " ", mine["result"])
			snaps[i] = h.normal(s)
			h.hookReset()
		}
		h.e.exec(`DELETE FROM script_store`)
		h.e.exec(`UPDATE nodes SET name = 'Plans' WHERE id = $1`, plans)
		return differences(snaps[0], snaps[1])
	}

	if d := pair(bindings[0]); len(d) > 0 {
		t.Errorf("a hook's store read by a viewer's click: an observer tells the worlds apart:\n  %s", strings.Join(d, "\n  "))
	}
	if d := pair(bindings[1]); len(d) == 0 {
		t.Errorf("control: a tainted click reads the hook's store, and the harness can't tell the worlds apart")
	} else {
		t.Logf("control: %d channels show it, e.g. %s", len(d), strings.SplitN(d[0], "\n", 2)[0])
	}
}

// What a click run may read of the store now: values its binding's click
// runs stored (and, for a run that reads beyond its person, those of
// tainted runs too); never what a hook or schedule stored. A hook still
// reads back what earlier hook runs stored. A script that wants a person
// to see what a hook found writes it into the drive, where the drive's
// own access decides who sees it.
func TestScriptsHookStoreStaysWithRunsOnTheirOwn(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	automationOn(e)
	adm, viewer := e.as(admin), e.as(member)
	box := adm.mkdir(adm.root(), "Box")
	shareWith(adm, box, viewer, "editor") // a click's store write needs the person to edit the folder
	_, bs := bindScript(t, adm, "counter", `
return drive.script {
  api = 1, title = "Counter",
  rights = { { "drive.read", "binding" }, { "store", "binding" }, { "drive.create", "binding" } },
  actions = {
    peek = { label = "Peek", who = { run = { min_role = "viewer" } }, run = function(ctx)
      return { n = drive.store.get("n"), mine = drive.store.get("mine") }
    end },
    mark = { label = "Mark", who = { run = { min_role = "viewer" } }, run = function(ctx)
      drive.store.set("mine", "from a click")
      return {}
    end },
  },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    local n = (drive.store.get("n") or 0) + 1
    drive.store.set("n", n)
    drive.folders.ensure(ctx.binding.folder_id, "N" .. n)
    return {}
  end } },
}`, box)
	runAutomation(t, e, false)
	for i := 0; i < 2; i++ {
		d := adm.mkdir(box, "Drop")
		runAutomation(t, e, false)
		adm.expect(204, "DELETE", "/api/v1/nodes/"+d, nil)
	}
	names := map[string]bool{}
	for _, it := range list(adm.ok("GET", "/api/v1/nodes/"+box+"/children", nil)["items"]) {
		names[it["name"].(string)] = true
	}
	if !names["N1"] || !names["N2"] {
		t.Fatalf("the hook did not read back what it stored: %v", names)
	}
	// A click marks a value; a click reads that back, but not the hook's.
	if r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/mark/runs", map[string]any{}); r["state"] != "succeeded" {
		t.Fatalf("mark: %v", r)
	}
	r := viewer.ok("POST", "/api/v1/nodes/"+box+"/actions/"+bs[0]+"/peek/runs", map[string]any{})
	res, _ := r["result"].(map[string]any)
	if r["state"] != "succeeded" || res["n"] != nil || res["mine"] != "from a click" {
		t.Fatalf("a click read the hook's store, or not its own: %v %v", r["state"], res)
	}
}
