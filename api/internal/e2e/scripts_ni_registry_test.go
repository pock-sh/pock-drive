package e2e

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// The non-interference harness's registries (scripting v2, spec §8 F0).
// Each workstream adds its operations' probes, write controls and routes
// from its own file (scripts_ni_f1_test.go …) in an init, so no team edits
// another's lines:
//
//   - niRegisterProbe: a read-only action that turns "can the clicker see
//     Team" into something an observer might see. Every built Read (and
//     Call) operation needs one, or a reason (niRegisterOpWhy).
//   - niRegisterControl: an action that writes only in the world where the
//     clicker sees Team. The harness must tell those worlds apart (else it
//     is blind to that write), and a preview of it must leave nothing an
//     observer can tell apart. Every built Write operation needs one, or a
//     reason.
//   - niRegisterRoute / niRegisterEventType: as niRoutes and niEventTypes.
//
// The probing script is generated from the probes; an operation of
// scriptapi.Ops that is built and neither probed, controlled nor
// explained fails TestScriptsNonInterferenceCoversEveryOperation.

// niProbe is one probing action: the operations it exercises, the rights
// it needs, and its Lua (an act(function(ctx) … end) expression; team(ctx)
// says whether the clicker sees Team).
type niProbe struct {
	ops    []string
	rights []string // Lua right entries, e.g. `{ "drive.read", "binding" }`
	lua    string
}

var (
	niProbes   = map[string]niProbe{}
	niControls = map[string]niProbe{}
	niOpWhy    = map[string]string{}
)

func niRegisterProbe(name string, ops, rights []string, lua string) {
	if _, dup := niProbes[name]; dup {
		panic("niRegisterProbe: " + name + " twice")
	}
	niProbes[name] = niProbe{ops, rights, lua}
}

func niRegisterControl(name string, ops, rights []string, lua string) {
	if _, dup := niControls[name]; dup {
		panic("niRegisterControl: " + name + " twice")
	}
	niControls[name] = niProbe{ops, rights, lua}
}

// niRegisterOpWhy says why an operation needs neither a probe nor a control.
func niRegisterOpWhy(op, why string) { niOpWhy[op] = why }

func niRegisterRoute(key string, r niRoute) {
	if _, dup := niRoutes[key]; dup {
		panic("niRegisterRoute: " + key + " twice")
	}
	niRoutes[key] = r
}

func niRegisterEventType(typ, where string) { niEventTypes[typ] = where }

// niControlDecls are extra declaration fields (Lua, e.g. an events table)
// the probing script carries when it has the controls (F2).
var niControlDecls []string

func niRegisterControlDecl(lua string) { niControlDecls = append(niControlDecls, lua) }

const niHeader = `
local function team(ctx) return drive.nodes.find(ctx.binding.folder_id, "Team") ~= nil end
local who = { run = { min_role = "viewer" } }
local form = { { name = "x", type = "text", label = "x", max_length = 100 } }
local function act(f) return { label = "Probe", who = who, form = form, run = f } end
`

// niBaseRights: every probing script holds these.
var niBaseRights = []string{`{ "drive.read", "binding" }`, `{ "db.read", "binding" }`}

// niProbeNames are the probes, sorted.
func niProbeNames() []string {
	var out []string
	for n := range niProbes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func niControlNames() []string {
	var out []string
	for n := range niControls {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// niGenScript is the probing script: every probe, "fine" (R4's own run),
// and, with controls, every control. extra adds rights.
func niGenScript(extra []string, controls bool) string {
	rights := append([]string{}, niBaseRights...)
	seen := map[string]bool{}
	for _, r := range rights {
		seen[r] = true
	}
	add := func(rs []string) {
		for _, r := range rs {
			if !seen[r] {
				seen[r] = true
				rights = append(rights, r)
			}
		}
	}
	var b strings.Builder
	b.WriteString(niHeader)
	b.WriteString("return drive.script {\n  api = 1, title = \"Probe\",\n  actions = {\n")
	b.WriteString("    fine = act(function(ctx) return { ok = true } end),\n")
	for _, n := range niProbeNames() {
		add(niProbes[n].rights)
		fmt.Fprintf(&b, "    %s = %s,\n", n, niProbes[n].lua)
	}
	if controls {
		for _, n := range niControlNames() {
			add(niControls[n].rights)
			fmt.Fprintf(&b, "    %s = %s,\n", n, niControls[n].lua)
		}
	}
	add(extra)
	b.WriteString("  },\n")
	if controls {
		for _, d := range niControlDecls {
			fmt.Fprintf(&b, "  %s,\n", d)
		}
	}
	fmt.Fprintf(&b, "  rights = { %s },\n}", strings.Join(rights, ", "))
	return b.String()
}

// F0's probes, controls and reasons.
func init() {
	read := func(name, op, lua string) { niRegisterProbe(name, []string{op}, nil, lua) }
	sandbox := func(name, lua string) { niRegisterProbe(name, nil, nil, lua) }
	read("outcome", "drive.nodes.find", `act(function(ctx) if team(ctx) then return { ok = true } end error("no") end)`)
	read("by_children", "drive.nodes.list", `act(function(ctx)
      for _, it in ipairs(drive.nodes.list(ctx.binding.folder_id).items) do
        if it.name == "Team" then return { ok = true } end
      end
      error("no")
    end)`)
	read("by_node", "drive.nodes.get", `act(function(ctx) if pcall(drive.nodes.get, ctx.input.x) then return { ok = true } end error("no") end)`)
	read("by_caller_can", "run.caller_can", `act(function(ctx)
      local ok, can = pcall(run.caller_can, ctx.input.x, "read")
      if ok and can then return { ok = true } end
      error("no")
    end)`)
	sandbox("error_table", `act(function(ctx) if team(ctx) then error({ code = "a", n = 1 }) end error({ code = "b" }) end)`)
	niRegisterProbe("fail", []string{"std.fail"}, nil, `act(function(ctx) if team(ctx) then std.fail("seen", "it is there") end return {} end)`)
	// run.refuse with a name the probe doesn't declare: a plain failure,
	// told to no one. Declared refusals are compared on the clicker's side
	// in TestScriptsNonInterferenceRefusals.
	niRegisterProbe("refuse", []string{"run.refuse"}, nil, `act(function(ctx) if team(ctx) then run.refuse("seen") end return {} end)`)
	sandbox("quota", `act(function(ctx) if team(ctx) then while true do drive.nodes.get(ctx.binding.folder_id) end end return {} end)`)
	sandbox("timeout", `act(function(ctx) if team(ctx) then while true do end end return {} end)`)
	sandbox("memory", `act(function(ctx)
      if team(ctx) then local t = {} for i = 1, 1e8 do t[i] = string.rep("x", 1000) .. i end end
      return {}
    end)`)
	sandbox("long", `act(function(ctx) if team(ctx) then local x = 0 for i = 1, 3e7 do x = x + i end end return {} end)`)
	sandbox("calls", `act(function(ctx) if team(ctx) then for i = 1, 50 do drive.nodes.get(ctx.binding.folder_id) end end return {} end)`)
	read("db_read", "drive.db.describe", `act(function(ctx)
      if team(ctx) then drive.db.describe(drive.nodes.find(ctx.binding.folder_id, "Open/todo.sqlite").id) end
      return {}
    end)`)
	read("reveal", "run.reveal", `act(function(ctx) if team(ctx) then pcall(run.reveal, ctx.binding.folder_id) end return {} end)`)
	sandbox("big", `act(function(ctx) if team(ctx) then return { s = string.rep("x", 60000) } end return { s = "x" } end)`)
	niRegisterProbe("log", []string{"print", "log.info", "log.warn", "log.error"}, nil,
		`act(function(ctx) if team(ctx) then for i = 1, 40 do print("line " .. i); log.info("i"); log.warn("w"); log.error("e") end end return {} end)`)
	sandbox("coroutines", `act(function(ctx)
      if team(ctx) then for i = 1, 400 do coroutine.create(function() end) end end
      return {}
    end)`)
	niRegisterProbe("clock", []string{"time.now", "time.add", "time.format", "time.parse"}, nil, `act(function(ctx)
      if team(ctx) then return { t = time.format(time.add(time.parse(time.now()), { hours = 1 }), "%Y", "UTC") } end
      return { t = time.now() }
    end)`)

	// Write controls: each writes only where the clicker sees Team.
	create := []string{`{ "drive.create", "binding" }`, `{ "drive.write_beyond_caller", "binding" }`}
	niRegisterControl("write", []string{"drive.folders.ensure"}, create,
		`act(function(ctx) if team(ctx) then drive.folders.ensure(ctx.binding.folder_id, "Made") end return {} end)`)
	niRegisterControl("write_create", []string{"drive.folders.create"}, create,
		`act(function(ctx) if team(ctx) then drive.folders.create(ctx.binding.folder_id, "Made2") end return {} end)`)
	niRegisterControl("write_path", []string{"drive.folders.ensure_path"}, create,
		`act(function(ctx) if team(ctx) then drive.folders.ensure_path(ctx.binding.folder_id, { "Made3", "Inner" }) end return {} end)`)

	niRegisterOpWhy("drive.db.run", "a database commit: the harness's reset can't put a database's bytes back; "+
		"R1 for db.run is the caller rule, proved by TestScriptsDatabaseRun (refused before anything runs where the clicker can't write)")
}

// Guard: every operation of the table is probed, controlled, explained, or
// not built yet (a stub answers one uniform "not built yet" and reads
// nothing). A team that builds an operation must add its probe or control.
func TestScriptsNonInterferenceCoversEveryOperation(t *testing.T) {
	probed, controlled := map[string]bool{}, map[string]bool{}
	for n, p := range niProbes {
		for _, op := range p.ops {
			if _, ok := scriptapi.Find(op); !ok {
				t.Errorf("probe %s: %s is not an operation", n, op)
			}
			probed[op] = true
		}
	}
	for n, p := range niControls {
		for _, op := range p.ops {
			o, ok := scriptapi.Find(op)
			if !ok || o.Class != scriptapi.Write {
				t.Errorf("control %s: %s is not a write operation", n, op)
			}
			controlled[op] = true
		}
	}
	for op, why := range niOpWhy {
		if _, ok := scriptapi.Find(op); !ok || why == "" {
			t.Errorf("niOpWhy %s: not an operation, or no reason", op)
		}
	}
	for _, op := range scriptapi.Ops {
		if niOpWhy[op.Name] != "" {
			continue
		}
		if op.Host() && !core.ScriptOpBuilt(op.Name) {
			continue // a stub: "not built yet", whatever the clicker sees
		}
		switch op.Class {
		case scriptapi.Write:
			if !controlled[op.Name] {
				t.Errorf("%s (%s): a built write with no control (niRegisterControl) and no reason (niRegisterOpWhy)", op.Name, op.Team)
			}
		default:
			if !probed[op.Name] {
				t.Errorf("%s (%s): built, but no probe exercises it (niRegisterProbe) and no reason (niRegisterOpWhy)", op.Name, op.Team)
			}
		}
	}
}
