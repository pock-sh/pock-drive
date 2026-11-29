package e2e

// Workstream F1: non-interference for drive.store (spec S-18, §4.3). A
// store write leaves nothing on any channel the general harness reads (no
// event, no node); what it leaves is read by later runs of the binding. So
// this test adds that channel: after the clicker's run, another person's
// run of the same binding reads the store ("peek"), and what it gets is
// compared across the worlds with everything the general snapshot reads.
// The probe (a viewer clicking, store right only) must leave the worlds
// alike; the control (drive.write_beyond_caller) must be told apart, and
// its preview not.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func init() {
	niRegisterProbe("f1_store_read", []string{"drive.store.get", "drive.store.list"}, []string{`{ "store", "binding" }`},
		`act(function(ctx)
      local v = drive.store.get("f1")
      return { v = v, n = #drive.store.list({}) }
    end)`)
	why := "observed only by later runs of the binding: TestScriptsNonInterferenceStore reads that channel (a peek run by another person) with its probe and control"
	niRegisterOpWhy("drive.store.set", why)
	niRegisterOpWhy("drive.store.delete", why)
}

const niStoreSrc = niHeader + `
return drive.script {
  api = 1, title = "Store probe",
  rights = { { "drive.read", "binding" }, { "store", "binding" } RIGHTS },
  actions = {
    fine = act(function(ctx) return { ok = true } end),
    probe = act(function(ctx)
      local s = team(ctx) and "seen" or "blind"
      pcall(drive.store.set, "k", s)
      pcall(drive.store.set, s, 1)
      if team(ctx) then pcall(drive.store.delete, "d") end
      return {}
    end),
    control = act(function(ctx)
      if team(ctx) then drive.store.set("k", "seen") end
      return {}
    end),
    peek = act(function(ctx)
      local keys = {}
      for _, e in ipairs(drive.store.list({})) do keys[#keys + 1] = e.key .. "=" .. e.size end
      return { k = drive.store.get("k"), d = drive.store.get("d"), keys = table.concat(keys, ",") }
    end),
  },
}`

func TestScriptsNonInterferenceStore(t *testing.T) {
	h := newNI(t)
	var bindings [2]string
	for i, extra := range []string{"", `, { "drive.write_beyond_caller", "binding" }`} {
		_, bs := bindScript(t, h.admin, fmt.Sprint("store", i), strings.Replace(niStoreSrc, "RIGHTS", extra, 1), h.p)
		bindings[i] = bs[0]
	}
	h.settle()
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	h.learn(h.snapshot(none))
	h.reset()

	pair := func(binding, action string) []string {
		var snaps [2]map[string]string
		for i, sees := range []bool{true, false} {
			h.world(sees)
			h.e.exec(`DELETE FROM script_store`)
			h.e.exec(`INSERT INTO script_store (binding_id, key, value, size) VALUES ($1, 'd', '1', 1)`, binding)
			r := h.click(binding, action)
			s := h.snapshot(r)
			// The channel a store write reaches: another person's later run.
			peek := h.viewer.ok("POST", "/api/v1/nodes/"+h.p+"/actions/"+binding+"/peek/runs", map[string]any{"input": map[string]any{"x": "1"}})
			// What that run learned is the channel (read as an admin: a run of
			// a script that may go beyond its person shows its result to
			// admins only, but what it learned still steers what it does).
			got := h.admin.ok("GET", "/api/v1/script-runs/"+peek["id"].(string), nil)
			s["peek/viewer"] = fmt.Sprint(got["state"], " ", got["result"])
			snaps[i] = h.normal(s)
			h.reset()
		}
		h.e.exec(`DELETE FROM script_store`)
		h.world(true)
		return differences(snaps[0], snaps[1])
	}

	if d := pair(bindings[0], "probe"); len(d) > 0 {
		t.Errorf("store probe: an observer tells the worlds apart:\n  %s", strings.Join(d, "\n  "))
	}
	d := pair(bindings[1], "control")
	if len(d) == 0 {
		t.Errorf("store control: the harness can't tell apart a store write made in only one world")
	} else {
		t.Logf("store control: %d channels show the write, e.g. %s", len(d), strings.SplitN(d[0], "\n", 2)[0])
	}
	h.preview = true
	d = pair(bindings[1], "control")
	h.preview = false
	if len(d) > 0 {
		t.Errorf("preview of the store control: an observer tells the worlds apart:\n  %s", strings.Join(d, "\n  "))
	}
}
