package scriptexec

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Review of #139, item 1: reading a declaration gives the same result in
// every worker, whatever the run's seed or what was allocated before:
// math.random is seeded the same while declaring, tables and functions
// print as a counter (tostring, string.format), and the clock isn't
// there (TestScriptTimeIsFixed).
func TestScriptDeclarationIsTheSameEveryTime(t *testing.T) {
	src := `
local t, f = {}, function() end
local words = { tostring(math.random(1000000)), tostring(t), tostring(f), string.format("%s %s %d %p", t, f, 1, t),
  tostring(coroutine.create(function() end)) }
return drive.script { api = 1, title = table.concat(words, "|"), actions = {} }`
	var first string
	for seed := int64(1); seed <= 8; seed++ {
		junk := make([][]byte, seed*100) // a different heap each time
		for i := range junk {
			junk[i] = make([]byte, 64)
		}
		v := newVM(context.Background(), seed, nil)
		if se := v.load(src, "@t.lua"); se != nil {
			t.Fatal(se)
		}
		d, se := v.declaration()
		if se != nil {
			t.Fatal(se)
		}
		shape, err := v.shape()
		if err != nil {
			t.Fatal(err)
		}
		v.L.Close()
		got := string(d) + " " + shape
		if strings.Contains(got, "0x") {
			t.Errorf("an address in the declaration: %s", d)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Fatalf("seed %d: %s, first: %s", seed, got, first)
		}
	}
}

// The shape tells apart declarations that differ in anything a run relies
// on, functions included: which function sits under an action, a hook or
// a schedule, the values a function closes over, who may run an action,
// a wizard's steps, a hook's filter, a schedule's cron.
func TestScriptShapeNamesTheFunctions(t *testing.T) {
	const src = `
local a, b = function() return 1 end, function() return 2 end
local function mk(n) return function() return n end end
local admins, viewers = { run = { admins = true } }, { run = { min_role = "viewer" } }
local s1, s2 = { title = "One", fields = { x = { type = "text" } } }, { title = "Two", fields = { y = { type = "text" } } }
local cron, under = "0 6 * * *", "Inbox"
local c1, c2 = mk(1), mk(1)
VARIANT
return drive.script { api = 1, title = "T",
  actions = { x = { run = a, who = admins }, y = { run = b, who = viewers }, w = { steps = { s1, s2 }, run = c1 } },
  on = { ["file.created"] = { where = { under = under }, run = a }, ["file.deleted"] = { run = b } },
  every = { morning = { cron = cron, run = a }, evening = { cron = "0 18 * * *", run = b } } }`
	shapeOf := func(variant string) (string, string) {
		v := newVM(context.Background(), 1, nil)
		defer v.L.Close()
		if se := v.load(strings.Replace(src, "VARIANT", variant, 1), "@t.lua"); se != nil {
			t.Fatal(se)
		}
		d, _ := v.declaration()
		s, err := v.shape()
		if err != nil {
			t.Fatal(err)
		}
		return string(d), s
	}
	base, baseShape := shapeOf("")
	if _, again := shapeOf(""); again != baseShape {
		t.Fatal("the same source read twice has two shapes")
	}
	for name, variant := range map[string]string{
		"actions' functions swapped":  "local t = a; a = b; b = t", // (gopher-lua's a, b = b, a leaves both on b)
		"a closed-over value":         "c1 = mk(2)",
		"who rules swapped":           "local t = admins; admins = viewers; viewers = t",
		"wizard steps swapped":        "local t = s1; s1 = s2; s2 = t",
		"a hook's filter":             `under = "Outbox"`,
		"a schedule's cron":           `cron = "0 7 * * *"`,
		"a schedule's function moved": "a = mk(0)",
	} {
		d, s := shapeOf(variant)
		if s == baseShape {
			t.Errorf("%s: the same shape", name)
		}
		if name == "actions' functions swapped" && d != base {
			t.Errorf("%s: the data differ, so this case doesn't show functions are named", name)
		}
	}
}

// A run whose source reads to another shape than the one it was sent with
// runs nothing, whichever table its entry is in: no host call, no result.
func TestRunnerRefusesAnotherShape(t *testing.T) {
	r := testRunner(t)
	src := `
local function go(ctx) drive.nodes.get("x") return { ran = true } end
return drive.script { api = 1, title = "T", actions = { go = { run = go } },
  on = { ["file.created"] = { run = go } }, every = { daily = { cron = "0 6 * * *", run = go } } }`
	ok := shaped(r, RunJob{Source: src, Chunk: "@t.lua"})
	if ok.Shape == "" {
		t.Fatal("no shape")
	}
	for _, e := range []struct{ kind, entry string }{{EntryAction, "go"}, {EntryOn, "file.created"}, {EntryEvery, "daily"}} {
		for _, shape := range []string{ok.Shape, strings.Repeat("0", 64), ""} {
			host := &countingHost{}
			res, err := r.Run(context.Background(), RunJob{Source: src, Chunk: "@t.lua", Entry: e.entry, EntryKind: e.kind,
				Ctx: json.RawMessage(`{}`), Shape: shape}, host)
			if err != nil {
				t.Fatal(err)
			}
			refused := res.Err != nil && res.Err.Code == CodeDeclChanged
			if want := shape != ok.Shape; refused != want || (want && (host.calls.Load() != 0 || res.Value != nil)) {
				t.Errorf("%s %s shape %.8q: %v calls %d value %s", e.kind, e.entry, shape, res.Err, host.calls.Load(), res.Value)
			}
		}
	}
}
