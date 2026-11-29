package e2e

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Composition by events (external review 2026-11; the owner's pilot is
// clicks and hooks): a person's click emits an event and another script's
// hook runs on it, as that script's own identity with no person. In two
// worlds that differ only in whether the clicker can see Team, nothing an
// observer can read may differ: the hook acts on what IT reads, never on
// what the clicker could see, and the event carries nothing of the
// clicker's view (the emitter emits the same in both). The control (an
// emitter that emits only when the clicker sees Team) must be told apart,
// so the harness does see what the chain does. And no observer's read,
// in either world, carries the chain's lineage (scripts_lineage.go).

const niChainEmitter = `
local who = { run = { min_role = "viewer" } }
local form = { { name = "x", type = "text", label = "x", max_length = 100 } }
return drive.script {
  api = 1, title = "Pinger",
  rights = { { "drive.read", "binding" }, { "events.emit", "binding", { "pinged" } }, { "drive.write_beyond_caller", "binding" } },
  events = { namespace = "nichain", emits = { pinged = { about = "someone pinged" } } },
  actions = {
    ping = { label = "Ping", who = who, form = form, run = function(ctx)
      local function team() return drive.nodes.find(ctx.binding.folder_id, "Team") ~= nil end
      if COND then drive.events.emit("pinged", ctx.binding.folder_id, { n = 1 }) end
      return {}
    end },
    fine = { label = "Fine", who = who, form = form, run = function(ctx) return { ok = true } end },
  },
}`

// The hook writes, where every observer reads, what it was given: its
// chain view and the event's data.
const niChainHook = `
return drive.script {
  api = 1, title = "Ping listener",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" } },
  actions = {},
  on = { ["script.nichain.pinged"] = { run = function(ctx)
    local out = drive.nodes.find(ctx.binding.folder_id, "Open").id
    local c = ctx.chain
    drive.folders.ensure(out, "Heard d" .. c.depth .. " h" .. c.hop .. " " .. c.root .. " n" .. tostring(ctx.event.data.payload.n))
    return { chain = c }
  end } },
}`

func TestScriptsNonInterferenceClickEventHook(t *testing.T) {
	h := newNI(t)
	automationOn(h.e)
	h.e.svc.Scripts.Parts.Calls = false // composition by events only
	// The emitter writes its event mid-run in both worlds: the observer's
	// own attempt is a preview, or its run_started lands before or after
	// that event by scheduling alone (see ownPreview). It still holds a
	// run slot while the clicker's run runs.
	h.ownPreview = true
	_, bh := bindScript(t, h.admin, "ping-listener", niChainHook, h.p)
	_ = bh
	run := func(cond string) (diffs []string, full string) {
		_, be := bindScript(t, h.admin, "pinger", strings.Replace(niChainEmitter, "COND", cond, 1), h.p) // one source: it owns the namespace
		runAutomation(t, h.e, true)                                                                      // the follower starts at the log's end
		h.settle()
		h.learn(h.snapshot(niRun{run: uuid.NewString(), own: uuid.NewString()}))
		h.hookReset()
		var snaps, raws [2]map[string]string
		for i, sees := range []bool{true, false} {
			h.world(sees)
			r := h.click(be[0], "ping")
			runAutomation(t, h.e, true)
			var heard int
			_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM script_runs WHERE trigger = 'event' AND state = 'succeeded'`).Scan(&heard)
			if cond == "true" && heard != 1 {
				t.Fatalf("%s: the hook ran %d times after the click", cond, heard)
			}
			var carried int
			_ = h.e.pool.QueryRow(h.e.ctx, `SELECT count(*) FROM nodes WHERE parent_id = $1 AND name LIKE 'Heard % n1'`, h.open).Scan(&carried)
			if cond == "true" && carried != 1 {
				t.Fatalf("%s: the hook did not write what the event carried (%d)", cond, carried)
			}
			raw := h.snapshot(r)
			for ch, v := range raw {
				for _, mark := range []string{`"lineage"`, `"hop":`, `"ancestry"`} {
					if strings.Contains(v, mark) {
						t.Errorf("%s: %s carries the chain's lineage (%s): %s", cond, ch, mark, clip(v))
					}
				}
			}
			snaps[i], raws[i] = h.normal(raw), raw
			h.hookReset()
			h.e.exec(`DELETE FROM script_runs WHERE trigger = 'event'`)
		}
		h.world(true)
		h.admin.expect(204, "DELETE", "/api/v1/admin/script-bindings/"+be[0], nil)
		if f := firstInFull(snaps[0], snaps[1]); f != "" {
			k, _, _ := strings.Cut(strings.SplitN(f, "first, in full: ", 2)[1], "\n")
			full = f + "\n  before normalising:\n      sees:  " + raws[0][k] + "\n      blind: " + raws[1][k]
		}
		return differences(snaps[0], snaps[1]), full
	}
	if d, full := run("true"); len(d) > 0 {
		t.Errorf("click → event → hook: an observer tells the worlds apart:\n  %s\n%s", strings.Join(d, "\n  "), full)
	}
	if d, _ := run("team()"); len(d) == 0 {
		t.Error("control: the harness can't tell apart a chain set off in only one world")
	}
}
