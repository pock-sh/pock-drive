package e2e

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// niCrossSrc: bound at Projects (outer) and at Team (inner, restricted).
// Its outer binding's runs, hooks and clicks, look for Plans in Team by id
// and write into Open only if they find it. The inner binding gives the
// script's identity a grant on Team; the outer one, bound by an admin who
// holds no grant in Team and without the override, doesn't cross Team
// (recordReach). Review 2 (High 2) says no run of the outer binding
// reaches through the inner binding's grant, so the worlds (Plans in Team
// or not) must look the same. The control looks in Open instead, which
// the outer binding does reach, and must be told apart.
const niCrossSrc = `
local function probe(ctx)
  if ctx.binding.folder_id ~= "PROJECTS" then return {} end
  local ok, n = pcall(drive.nodes.find, "WHERE", "Plans")
  if ok and n then drive.folders.ensure("OPEN", "Made") end
  return {}
end
return drive.script {
  api = 1, title = "Cross",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.write_beyond_caller", "binding" } },
  actions = { probe = { label = "Probe", who = { run = { min_role = "viewer" } }, form = { { name = "x", type = "text", label = "x", max_length = 100 } },
    run = function(ctx) return probe(ctx) end } },
  on = { ["folder.created"] = { run = function(ctx)
    if ctx.event.node.name ~= "Drop" then return {} end
    return probe(ctx)
  end } },
}`

func niCross(h *ni, where string) string {
	return strings.NewReplacer("PROJECTS", h.p, "WHERE", where, "OPEN", h.open).Replace(niCrossSrc)
}

func TestScriptsNonInterferenceCrossBinding(t *testing.T) {
	h := newNI(t)
	automationOn(h.e)
	h.world(true) // the clicker sees Team: only the binding's reach stops the script
	plans := h.admin.mkdir(h.x, "Plans")
	ctlPlans := h.admin.mkdir(h.open, "Plans")
	// The admin manages Projects (no override needed there), not Team.
	shareWith(h.admin, h.p, h.admin, "manager")
	sid, _ := bindScript(t, h.admin, "cross", niCross(h, h.x), h.x)
	cid, _ := bindScript(t, h.admin, "cross-control", niCross(h, h.open), h.x)
	bs := []string{bindPlain(t, h.admin, sid, h.p)}
	cs := []string{bindPlain(t, h.admin, cid, h.p)}
	runAutomation(t, h.e, true)
	h.settle()
	h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
	h.hookReset()

	for _, c := range []struct {
		kind string
		fire func(binding string) func()
	}{
		{"hook", func(string) func() { return func() { h.admin.mkdir(h.p, "Drop") } }},
		{"click", func(b string) func() { return func() { h.click(b, "probe") } }},
	} {
		// Both scripts run every time; each pair renames one item only.
		// The control (Plans in Open, which the outer binding reaches) is
		// told apart; the probe (Plans in Team) must not be.
		if diffs, _ := h.triggerPair(ctlPlans, c.fire(cs[0])); len(diffs) == 0 {
			t.Fatalf("%s control: the harness can't tell apart a write made where Open holds Plans", c.kind)
		}
		if diffs, _ := h.triggerPair(plans, c.fire(bs[0])); len(diffs) > 0 {
			t.Errorf("%s: the outer binding reached into Team through the inner binding's grant:\n  %s", c.kind, strings.Join(diffs, "\n  "))
		}
	}
}
