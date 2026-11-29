package e2e

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Scripting v2, workstream F3, in the non-interference harness
// (docs/scripts-v2-spec.md §8): previews of every probe, compared across
// the two worlds for every observer; and, where the caller rule applies,
// for the clicker too.

// niReady binds the probing scripts and checks the two worlds look the same
// before anything runs (as TestScriptsNonInterference does); it returns the
// bindings: read-only, with a write right, and reading beyond the caller.
func niReady(t *testing.T, h *ni) [3]string {
	t.Helper()
	var bindings [3]string
	for i, extra := range [][]string{nil, {`{ "drive.create", "binding" }`}, {`{ "drive.read_beyond_caller", "binding" }`}} {
		_, bs := bindScript(t, h.admin, fmt.Sprint("f3probe", i), niGenScript(extra, false), h.p)
		bindings[i] = bs[0]
	}
	niMCPObserver(t, h)
	h.settle()
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	h.world(true)
	h.learn(h.snapshot(none))
	h.reset()
	ref := h.normal(h.snapshot(none))
	h.reset()
	h.world(false)
	blind := h.normal(h.snapshot(none))
	h.reset()
	h.world(true)
	if d := differences(ref, blind); len(d) > 0 {
		t.Fatalf("the two worlds differ before any run:\n  %s", strings.Join(d, "\n  "))
	}
	return bindings
}

// clickerSees is what the clicker reads of their own run.
func (h *ni) clickerSees(r niRun) map[string]string {
	return map[string]string{
		"clicker | GET /api/v1/script-runs/{run}": niDuration.ReplaceAllString(h.read(h.clicker, "GET", "/api/v1/script-runs/"+r.run), `"duration_ms":…`),
	}
}

func TestScriptsNonInterferencePreviews(t *testing.T) {
	h := newNI(t)
	bindings := niReady(t, h)

	// Every probe, previewed: no event, and no observer tells the worlds
	// apart (R1, R3 for previews).
	h.preview = true
	for i, variant := range []string{"read-only", "with a write right", "reading beyond the caller"} {
		for _, action := range niProbeNames() {
			diffs, written := h.pairDetail(bindings[i], action)
			for w, types := range written {
				if len(types) > 0 {
					t.Errorf("preview, %s %s (%s world) wrote events: %v", variant, action, []string{"sees", "blind"}[w], types)
				}
			}
			if len(diffs) > 0 {
				t.Errorf("preview, %s %s: an observer tells the worlds apart:\n  %s\n%s", variant, action, strings.Join(diffs, "\n  "), firstInFull(h.last[0], h.last[1]))
			}
		}
	}

	// The clicker, where the caller rule applies: in two worlds that differ
	// only in something the clicker can't read (what Team, hidden from
	// them, is called), their preview, and everything every observer
	// reads, must be the same. A probe that read past the clicker would
	// find "Team" in one world and not the other.
	h.world(false)
	rename := func(name string) { h.e.exec(`UPDATE nodes SET name = $2 WHERE id = $1`, h.x, name) }
	for i, variant := range []string{"read-only", "with a write right"} {
		for _, action := range niProbeNames() {
			var snaps [2]map[string]string
			for w, name := range []string{"Team", "Elsewhere"} {
				rename(name)
				r := h.click(bindings[i], action)
				s := h.snapshot(r)
				for k, v := range h.clickerSees(r) {
					s[k] = v
				}
				h.mcpSees(s, bindings[i])
				snaps[w] = h.normal(s)
				h.reset()
			}
			rename("Team")
			if d := differencesAt(snaps[0], snaps[1]); len(d) > 0 {
				t.Errorf("preview, %s %s: the clicker learns what a folder they can't read is called:\n  %s\n%s", variant, action, strings.Join(d, "\n  "), firstInFull(snaps[0], snaps[1]))
			}
		}
	}
	h.preview = false
	h.world(true)
}

// pairDetail is pair, its differences shown where they start.
func (h *ni) pairDetail(binding, action string) (diffs []string, written [2][]string) {
	var snaps [2]map[string]string
	for i, sees := range []bool{true, false} {
		h.world(sees)
		r := h.click(binding, action)
		written[i] = r.written
		s := h.snapshot(r)
		h.mcpSees(s, binding)
		snaps[i] = h.normal(s)
		h.reset()
	}
	h.world(true)
	h.last = snaps
	return differencesAt(snaps[0], snaps[1]), written
}

// The MCP observer (spec §5, "MCP tools"): the viewer's assistant, through
// script_actions and a preview of the probing script's "fine" (a preview
// leaves no event, so the read changes nothing it or anyone reads next).
var niMCP = map[*ni]*scriptsMCP{}

// niTokenUsed: a token's last use, which the MCP observer's own calls move.
var niTokenUsed = regexp.MustCompile(`"last_used_at":"[^"]*"`)

func niMCPObserver(t *testing.T, h *ni) {
	niMCP[h] = h.e.scriptsMCPAs(t, h.viewer.tokenFor("assistant", nil))
	t.Cleanup(func() { delete(niMCP, h) })
}

func (h *ni) mcpSees(s map[string]string, binding string) {
	m := niMCP[h]
	if m == nil {
		return
	}
	out, isErr, err := m.call("script_actions", map[string]any{"folder_id": h.p})
	s["mcp/viewer | script_actions {P}"] = fmt.Sprint(isErr, err, out)
	out, isErr, err = m.call("run_script_action", map[string]any{"folder_id": h.p, "binding_id": binding, "action": "fine",
		"input": map[string]any{"x": "1"}, "preview": true})
	s["mcp/viewer | run_script_action fine (preview)"] = fmt.Sprint(isErr, err, out)
}

// differencesAt is differences, each shown from a little before where the
// two first differ.
func differencesAt(a, b map[string]string) []string {
	var out []string
	for _, d := range differences(a, b) {
		k, _, _ := strings.Cut(d, "\n")
		x, y := a[k], b[k]
		i := 0
		for i < len(x) && i < len(y) && x[i] == y[i] {
			i++
		}
		from := max(0, i-120)
		out = append(out, fmt.Sprintf("%s\n      sees:  …%s\n      blind: …%s", k, clip(x[from:]), clip(y[min(from, len(y)):])))
	}
	return out
}

// drive.actions.call in the harness (spec §5 row "drive.actions.call").
// The table's coverage guard asks every built Call operation for a probe;
// a probe here needs a target bound first, which the shared probing script
// can't have (its binder check would refuse it), so its probes live in
// TestScriptsNonInterferenceCalls below.
func init() {
	niRegisterOpWhy("drive.actions.call", "probed by TestScriptsNonInterferenceCalls (scripts_ni_calls_test.go): its probes need a target "+
		"bound before the caller, which the shared probing script can't have")
}

// niTargetSrc: the targets. look follows the clicker (the caller rule);
// admins admits admins only; noop does nothing. niBeyondSrc reads past
// the clicker (names) and writes where they can't (make).
const niTargetSrc = niHeader + `
return drive.script {
  api = 1, title = "Target",
  rights = { { "drive.read", "binding" } },
  actions = {
    look = { label = "Look", who = who, run = function(ctx) return { seen = team(ctx) } end },
    admins = { label = "Admins", who = { run = { admins = true } }, run = function(ctx) return { seen = team(ctx) } end },
    noop = { label = "Noop", who = who, run = function(ctx) return {} end },
  },
}`

const niBeyondSrc = niHeader + `
return drive.script {
  api = 1, title = "Beyond",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" }, { "drive.create", "binding" }, { "drive.write_beyond_caller", "binding" } },
  actions = {
    make = { label = "Make", who = who, run = function(ctx) drive.folders.ensure(ctx.binding.folder_id, "Made by a call") return {} end },
    names = { label = "Names", who = who, run = function(ctx)
      local out = {}
      for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do out[#out + 1] = it.name end
      return { names = out, team = team(ctx) } end },
  },
}`

// The Probe/Launder pair (review 2, High 1). Two withheld targets (each
// holds read-beyond, so its run is withheld) whose success is a secret:
// niprobe's read-beyond is scoped where nothing is, so it reads Team as
// the clicker does (its secret: whether the clicker sees Team); niname's
// covers the bound folder, which crosses Team (recordReach), so it finds
// Team by name whatever the clicker sees (its secret: what Team, hidden
// from the clicker, is called). nilaunder, an untainted caller with a
// create right, writes what each call told it where every observer of the
// bound folder reads it: it must be told the same in both worlds.
const niProbeSrc = niHeader + `
return drive.script {
  api = 1, title = "Probe",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding:Nowhere/*" } },
  actions = {
    probe = { label = "Probe", who = who, run = function(ctx) if team(ctx) then return {} end std.fail("no", "no") end },
  },
}`

const niNameSrc = niHeader + `
return drive.script {
  api = 1, title = "Name probe",
  rights = { { "drive.read", "binding" }, { "drive.read_beyond_caller", "binding" } },
  actions = {
    probe = { label = "Probe", who = who, run = function(ctx) if team(ctx) then return {} end std.fail("no", "no") end },
  },
}`

const niLaunderSrc = niHeader + `
local P = "niprobe:scripts/niprobe.lua"
local N = "niname:scripts/niname.lua"
local function launder(ctx, target)
  local ok, v = pcall(drive.actions.call, target, "probe", {})
  local told
  if not ok then told = "error " .. tostring(v.code)
  elseif v.withheld then told = "withheld"
  else told = "told " .. tostring(v.result ~= nil) end
  drive.folders.ensure(ctx.binding.folder_id, "Laundered " .. told)
  return { told = told }
end
return drive.script {
  api = 1, title = "Launder",
  rights = { { "drive.read", "binding" }, { "drive.create", "binding" }, { "drive.write_beyond_caller", "binding" },
    { "actions.call", "binding", { P .. "#probe", N .. "#probe" } } },
  actions = {
    fine = act(function(ctx) return { ok = true } end),
    launder_seen = act(function(ctx) return launder(ctx, P) end),
    launder_name = act(function(ctx) return launder(ctx, N) end),
  },
}`

const niCallerSrc = niHeader + `
local T = "nitarget:scripts/nitarget.lua"
local B = "nibeyond:scripts/nibeyond.lua"
return drive.script {
  api = 1, title = "Caller",
  rights = { { "drive.read", "binding" }, { "actions.call", "binding", { T .. "#look", T .. "#admins", T .. "#noop", B .. "#make", B .. "#names" } } },
  actions = {
    fine = act(function(ctx) return { ok = true } end),
    -- Probes: the call is made in both worlds; only its answer can differ.
    call_look = act(function(ctx)
      local r = drive.actions.call(T, "look", {})
      if r.result.seen then return { ok = true } end
      error("no")
    end),
    call_beyond = act(function(ctx)
      local r = drive.actions.call(B, "names", {})
      if r.withheld then return { withheld = true } end
      return r.result
    end),
    call_admins = act(function(ctx)
      local ok, e = pcall(drive.actions.call, T, "admins", {})
      if ok then return { ok = true } end
      return { code = e.code }
    end),
    -- Controls: a call (an approved effect, like a write: its run_started
    -- is on the folder) made only where the clicker sees Team.
    call_if_team = act(function(ctx) if team(ctx) then drive.actions.call(T, "noop", {}) end return {} end),
    call_make = act(function(ctx) if team(ctx) then drive.actions.call(B, "make", {}) end return {} end),
  },
}`

func TestScriptsNonInterferenceCalls(t *testing.T) {
	h := newNI(t)
	// The observer's own attempt is a preview: a run's script.run_started
	// would land before or after the called action's by scheduling alone
	// (see ownPreview). It still holds a run slot while the chain runs.
	h.ownPreview = true
	bindScript(t, h.admin, "nitarget", niTargetSrc, h.p)
	bindScript(t, h.admin, "nibeyond", niBeyondSrc, h.p)
	bindScript(t, h.admin, "niprobe", niProbeSrc, h.p)
	bindScript(t, h.admin, "niname", niNameSrc, h.p)
	_, bs := bindScript(t, h.admin, "nicaller", niCallerSrc, h.p)
	b := bs[0]
	_, ls := bindScript(t, h.admin, "nilaunder", niLaunderSrc, h.p)
	l := ls[0]
	niMCPObserver(t, h)
	h.settle()
	none := niRun{run: uuid.NewString(), own: uuid.NewString()}
	h.world(true)
	h.learn(h.snapshot(none))
	h.reset()

	// targetEnded: how the run of a launder's target (entry probe) ended.
	targetEnded := func(script string) string {
		var state string
		if err := h.e.pool.QueryRow(h.e.ctx, `SELECT r.state FROM script_runs r JOIN scripts s ON s.id = r.script_id
			WHERE r.entry = 'probe' AND s.source = $1`, script).Scan(&state); err != nil {
			t.Fatalf("the launder's target %s: %v", script, err)
		}
		return state
	}

	// The probes branch: through the call, what the clicker sees decides
	// how call_look ends, and how the launder's withheld target ends.
	for _, sees := range []bool{true, false} {
		h.world(sees)
		r := h.click(b, "call_look")
		if run := h.admin.ok("GET", "/api/v1/script-runs/"+r.run, nil); (run["state"] == "succeeded") != sees {
			t.Fatalf("world sees=%v: call_look ended %v %v", sees, run["state"], run["error"])
		}
		h.reset()
		h.click(l, "launder_seen")
		if st := targetEnded("niprobe"); (st == "succeeded") != sees {
			t.Fatalf("world sees=%v: the launder's target ended %q", sees, st)
		}
		// And the launder wrote what it was told, where observers read it.
		var made []string
		rows, _ := h.e.pool.Query(h.e.ctx, `SELECT name FROM nodes WHERE parent_id = $1 AND name LIKE 'Laundered %'`, h.p)
		for rows.Next() {
			var n string
			_ = rows.Scan(&n)
			made = append(made, n)
		}
		rows.Close()
		if len(made) != 1 {
			t.Fatalf("world sees=%v: the launder made %v", sees, made)
		}
		h.reset()
	}
	h.drain()
	h.world(true)

	type probe struct{ binding, action string }
	probes := []probe{{b, "call_look"}, {b, "call_beyond"}, {b, "call_admins"}, {l, "launder_seen"}, {l, "launder_name"}}
	for _, preview := range []bool{false, true} {
		h.preview = preview
		mode := map[bool]string{false: "run", true: "preview"}[preview]
		for _, p := range probes {
			diffs, _ := h.pairDetail(p.binding, p.action)
			if len(diffs) > 0 {
				t.Errorf("%s %s: an observer tells the worlds apart:\n  %s\n%s", mode, p.action, strings.Join(diffs, "\n  "), firstInFull(h.last[0], h.last[1]))
			}
		}
		for _, c := range []string{"call_if_team", "call_make"} {
			diffs, written := h.pairDetail(b, c)
			switch {
			case !preview && len(diffs) == 0:
				t.Errorf("control %s: the harness can't tell apart a call made in only one world", c)
			case !preview:
				t.Logf("control %s: %d channels show the call, e.g. %s", c, len(diffs), strings.SplitN(diffs[0], "\n", 2)[0])
			case len(diffs) > 0:
				t.Errorf("preview of %s: an observer tells the worlds apart:\n  %s\n%s", c, strings.Join(diffs, "\n  "), firstInFull(h.last[0], h.last[1]))
			}
			for w, types := range written {
				if preview && len(types) > 0 {
					t.Errorf("preview of %s (%s world) wrote events: %v", c, []string{"sees", "blind"}[w], types)
				}
			}
		}
	}
	h.preview = false

	// The clicker: B (beyond) reads what A and the clicker can't. In two
	// worlds that differ only in what Team, hidden from the clicker, is
	// called, the clicker and every observer read the same, run and preview.
	h.world(false)
	rename := func(name string) { h.e.exec(`UPDATE nodes SET name = $2 WHERE id = $1`, h.x, name) }
	// The name probe's secret is real: it succeeds only where Team is
	// called Team.
	for _, name := range []string{"Team", "Elsewhere"} {
		rename(name)
		h.click(l, "launder_name")
		if st := targetEnded("niname"); (st == "succeeded") != (name == "Team") {
			t.Fatalf("Team called %s: the launder's name probe ended %q", name, st)
		}
		h.reset()
	}
	rename("Team")
	h.drain()
	for _, preview := range []bool{false, true} {
		h.preview = preview
		for _, p := range probes {
			var snaps [2]map[string]string
			for w, name := range []string{"Team", "Elsewhere"} {
				rename(name)
				r := h.click(p.binding, p.action)
				s := h.snapshot(r)
				for k, v := range h.clickerSees(r) {
					s[k] = v
				}
				h.mcpSees(s, b)
				snaps[w] = h.normal(s)
				h.reset()
			}
			rename("Team")
			if d := differencesAt(snaps[0], snaps[1]); len(d) > 0 {
				t.Errorf("%s (preview %v): the clicker learns what a folder they can't read is called:\n  %s\n%s", p.action, preview, strings.Join(d, "\n  "), firstInFull(snaps[0], snaps[1]))
			}
		}
	}
	h.preview = false
	h.world(true)
}
