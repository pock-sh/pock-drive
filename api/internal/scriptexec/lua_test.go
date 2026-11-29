package scriptexec

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// fakeConn answers host calls in-process (the vm tests; the process tests
// use a real worker).
type fakeConn struct {
	calls []string
	logs  []string
	reply func(method string, args json.RawMessage) (json.RawMessage, *HostError)
}

func (f *fakeConn) call(method string, args json.RawMessage) (json.RawMessage, *HostError, error) {
	f.calls = append(f.calls, method+" "+string(args))
	if f.reply != nil {
		v, e := f.reply(method, args)
		return v, e, nil
	}
	return json.RawMessage(`[{"id":"n1","name":"x"}, true]`), nil, nil
}

func (f *fakeConn) log(level, msg string, _ json.RawMessage) { f.logs = append(f.logs, level+": "+msg) }

func wrap(body string) string {
	return `
local function go(ctx)
` + body + `
end
return drive.script { api = 1, title = "T", actions = { go = { label = "Go", run = go } } }`
}

func runVM(t *testing.T, src string, conn hostConn, timeout time.Duration) (json.RawMessage, *ScriptError) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	v := newVM(ctx, 1, conn)
	defer v.L.Close()
	if se := v.load(src, "@test.lua"); se != nil {
		return nil, se
	}
	return v.call("", "go", json.RawMessage(`{"input":{}}`), 64<<10)
}

func TestScriptEnvHasNoAmbientAuthority(t *testing.T) {
	for _, name := range []string{"os", "io", "debug", "package", "require", "module", "load", "loadstring", "loadfile",
		"dofile", "getfenv", "setfenv", "collectgarbage", "newproxy", "_printregs", "channel", "_GOPHER_LUA_VERSION"} {
		out, se := runVM(t, wrap(`return { v = type(`+name+`) }`), &fakeConn{}, 5*time.Second)
		if se != nil || string(out) != `{"v":"nil"}` {
			t.Errorf("%s: %s %v", name, out, se)
		}
	}
	out, se := runVM(t, wrap(`return { d = type(string.dump), g = type(_G.os), m = type(math.random) }`), &fakeConn{}, 5*time.Second)
	if se != nil || string(out) != `{"d":"nil","g":"nil","m":"function"}` {
		t.Fatalf("%s %v", out, se)
	}
}

func TestScriptHostTablesAreReadOnly(t *testing.T) {
	for _, body := range []string{
		`drive.nodes.get = function() end`,
		`drive.nodes = {}`,
		`drive.db.run = nil`,
		`run.reveal = nil`,
		`time.now = function() return "x" end`,
		`setmetatable(drive, {})`,
		`setmetatable(drive.nodes, {})`,
		`log.info = nil`,
	} {
		_, se := runVM(t, wrap(body), &fakeConn{}, 5*time.Second)
		if se == nil || se.Code != CodeLua {
			t.Errorf("%s: want a script error, got %v", body, se)
		}
	}
	out, se := runVM(t, wrap(`return { mt = tostring(getmetatable(drive)) }`), &fakeConn{}, 5*time.Second)
	if se != nil || string(out) != `{"mt":"false"}` {
		t.Fatalf("%s %v", out, se)
	}
	// rawset changes only the script's own view; the drive still checks
	// every call whatever the worker sends.
	conn := &fakeConn{}
	out, se = runVM(t, wrap(`rawset(drive.nodes, "get", function() return "mine" end) return { v = drive.nodes.get("x") }`), conn, 5*time.Second)
	if se != nil || string(out) != `{"v":"mine"}` || len(conn.calls) != 0 {
		t.Fatalf("%s %v %v", out, se, conn.calls)
	}
}

// The host tables are nested by the operations' dotted names, built from
// the table, and the groundwork's flat names are gone.
func TestScriptNamespacesFromTheTable(t *testing.T) {
	for _, m := range Methods {
		conn := &fakeConn{reply: func(string, json.RawMessage) (json.RawMessage, *HostError) { return json.RawMessage(`[1]`), nil }}
		out, se := runVM(t, wrap(`return { v = `+m.Name+`("a") }`), conn, 5*time.Second)
		if se != nil || string(out) != `{"v":1}` || len(conn.calls) != 1 || !strings.HasPrefix(conn.calls[0], m.Name+" ") {
			t.Errorf("%s: %s %v %v", m.Name, out, se, conn.calls)
		}
	}
	for _, old := range []string{"drive.node", "drive.children", "drive.find", "drive.ensure_folder", "drive.ensure_path",
		"drive.reveal", "drive.caller_can", "db"} {
		out, se := runVM(t, wrap(`return { v = type(`+old+`) }`), &fakeConn{}, 5*time.Second)
		if se != nil || string(out) != `{"v":"nil"}` {
			t.Errorf("%s still exists: %s %v", old, out, se)
		}
	}
	out, se := runVM(t, wrap(`return { a = type(drive.nodes), b = type(drive.db), c = type(drive.search), d = type(run.caller_can),
		e = type(time.now), f = type(drive.script) }`), &fakeConn{}, 5*time.Second)
	if se != nil || string(out) != `{"a":"table","b":"table","c":"function","d":"function","e":"function","f":"function"}` {
		t.Fatalf("%s %v", out, se)
	}
}

func runCtx(t *testing.T, src, kind, entry, ctxJSON string) (json.RawMessage, *ScriptError) {
	t.Helper()
	v := newVM(context.Background(), 1, &fakeConn{})
	defer v.L.Close()
	if se := v.load(src, "@test.lua"); se != nil {
		return nil, se
	}
	return v.call(kind, entry, json.RawMessage(ctxJSON), 64<<10)
}

// time.now is the run's start for the whole run (S-23); the rest is pure.
func TestScriptTimeIsFixed(t *testing.T) {
	src := wrap(`
		local a = time.now()
		local x = 0 for i = 1, 2e6 do x = x + i end
		return { a = a, b = time.now(), c = time.add(a, { days = 1, hours = 2, minutes = 3, seconds = 4 }),
			d = time.format(a, "%Y-%m-%d %H:%M:%S %a %b %j %%"), e = time.format(a, "%H:%M", "Australia/Sydney"),
			f = time.parse("2026-01-02T03:04:05+10:00"), g = time.add(a, { days = -1 }) }`)
	out, se := runCtx(t, src, "", "go", `{"run":{"started_at":"2026-11-24T08:00:00Z"},"input":{}}`)
	want := `{"a":"2026-11-24T08:00:00Z","b":"2026-11-24T08:00:00Z","c":"2026-11-25T10:03:04Z","d":"2026-11-24 08:00:00 Tue Nov 328 %",` +
		`"e":"19:00","f":"2026-01-01T17:04:05Z","g":"2026-11-23T08:00:00Z"}`
	if se != nil || string(out) != want {
		t.Fatalf("%s %v\nwant %s", out, se, want)
	}
	for _, bad := range []string{`time.add("x", {days = 1})`, `time.add(time.now(), {weeks = 1})`, `time.add(time.now(), {days = 0.5})`,
		`time.format(time.now(), "%Q")`, `time.format(time.now(), "%Y", "Mars/Olympus")`, `time.parse("yesterday")`} {
		out, se := runCtx(t, wrap(`local ok, e = pcall(function() return `+bad+` end) return { ok = ok, code = e.code }`), "", "go",
			`{"run":{"started_at":"2026-11-24T08:00:00Z"},"input":{}}`)
		if se != nil || string(out) != `{"code":"invalid","ok":false}` {
			t.Errorf("%s: %s %v", bad, out, se)
		}
	}
	// Not while the declaration is read.
	v := newVM(context.Background(), 1, nil)
	defer v.L.Close()
	if se := v.load(`local t = time.now() return drive.script { api = 1 }`, "@t.lua"); se == nil {
		t.Fatal("time.now answered while declaring")
	}
}

// An entry is looked up in the table of its kind, and gets ctx and the
// input.
func TestScriptEntryKinds(t *testing.T) {
	src := `return drive.script { api = 1, title = "T",
		actions = { go = { label = "Go", run = function(ctx, input) return { k = "action", x = input.x, y = ctx.input.x } end } },
		on = { ["file.created"] = { run = function(ctx) return { k = "on", t = ctx.event.type } end } },
		every = { daily = { cron = "@daily", run = function(ctx) return { k = "every" } end } } }`
	for _, c := range []struct{ kind, entry, ctx, want string }{
		{"", "go", `{"input":{"x":1}}`, `{"k":"action","x":1,"y":1}`},
		{EntryAction, "go", `{"input":{"x":2}}`, `{"k":"action","x":2,"y":2}`},
		{EntryOn, "file.created", `{"event":{"type":"file.created"}}`, `{"k":"on","t":"file.created"}`},
		{EntryEvery, "daily", `{}`, `{"k":"every"}`},
	} {
		out, se := runCtx(t, src, c.kind, c.entry, c.ctx)
		if se != nil || string(out) != c.want {
			t.Errorf("%s %s: %s %v", c.kind, c.entry, out, se)
		}
	}
	for _, c := range []struct{ kind, entry string }{{EntryOn, "go"}, {EntryEvery, "file.created"}, {"wizard", "go"}, {EntryAction, "daily"}} {
		if _, se := runCtx(t, src, c.kind, c.entry, `{}`); se == nil || se.Code != CodeInvalid {
			t.Errorf("%s %s: %v", c.kind, c.entry, se)
		}
	}
}

func TestScriptNoBytecode(t *testing.T) {
	ctx := context.Background()
	v := newVM(ctx, 1, nil)
	defer v.L.Close()
	se := v.load("\x1bLua\x51\x00\x01\x04\x08\x04\x08\x00", "@bin.lua")
	if se == nil || se.Code != CodeLua {
		t.Fatalf("binary chunk loaded: %v", se)
	}
}

func TestScriptHostCallsOnlyInEntry(t *testing.T) {
	conn := &fakeConn{}
	ctx := context.Background()
	v := newVM(ctx, 1, conn)
	defer v.L.Close()
	se := v.load(`drive.nodes.get("x") return drive.script { api = 1 }`, "@t.lua")
	if se == nil || !strings.Contains(se.Message, "only available while an action runs") || len(conn.calls) != 0 {
		t.Fatalf("host call while loading: %v %v", se, conn.calls)
	}
	// Declaring: no connection at all.
	v2 := newVM(ctx, 1, nil)
	defer v2.L.Close()
	if se := v2.load(wrap(`return drive.nodes.get("x")`), "@t.lua"); se != nil {
		t.Fatal(se)
	}
	if _, se := v2.call("", "go", nil, 1<<10); se == nil {
		t.Fatal("host call while declaring")
	}
}

func TestScriptMustReturnDeclaration(t *testing.T) {
	for _, src := range []string{`return { api = 1 }`, `drive.script { api = 1 } return {}`, `local a = drive.script { api = 1 }`,
		`drive.script { api = 1 } return drive.script { api = 1 }`} {
		v := newVM(context.Background(), 1, nil)
		if se := v.load(src, "@t.lua"); se == nil {
			t.Errorf("%s: accepted", src)
		}
		v.L.Close()
	}
}

func TestScriptDeclarationJSON(t *testing.T) {
	v := newVM(context.Background(), 1, nil)
	defer v.L.Close()
	if se := v.load(wrap(`return 1`), "@t.lua"); se != nil {
		t.Fatal(se)
	}
	b, se := v.declaration()
	if se != nil {
		t.Fatal(se)
	}
	want := `{"actions":{"go":{"label":"Go","run":{"$fn":true}}},"api":1,"title":"T"}`
	if string(b) != want {
		t.Fatalf("got %s", b)
	}
}

func TestScriptErrorValues(t *testing.T) {
	cases := []struct{ body, code, msg string }{
		{`error({ code = "forbidden", message = "no" })`, CodeLua, "no"}, // host codes are the host's (L2)
		{`error(setmetatable({}, { __tostring = function() while true do end end }))`, CodeLua, "the script raised a table"},
		{`error(function() end)`, CodeLua, "the script raised a function"},
		{`error("plain")`, CodeLua, "plain"},
		{`std.fail("taken", "That name is taken", { name = "pick another" })`, CodeFail, "That name is taken"},
		{`local ok = pcall(std.fail, "x", "caught") error("later")`, CodeLua, "later"},
	}
	for _, c := range cases {
		_, se := runVM(t, wrap(c.body), &fakeConn{}, 5*time.Second)
		if se == nil || se.Code != c.code || !strings.Contains(se.Message, c.msg) {
			t.Errorf("%s: got %+v", c.body, se)
		}
	}
}

func TestScriptHostRefusalIsATable(t *testing.T) {
	conn := &fakeConn{reply: func(string, json.RawMessage) (json.RawMessage, *HostError) {
		return nil, &HostError{Code: CodeForbidden, Message: "outside the script's scope"}
	}}
	out, se := runVM(t, wrap(`local ok, e = pcall(drive.nodes.get, "x") return { ok = ok, code = e.code }`), conn, 5*time.Second)
	if se != nil || string(out) != `{"code":"forbidden","ok":false}` {
		t.Fatalf("%s %v", out, se)
	}
	_, se = runVM(t, wrap(`drive.nodes.get("x")`), conn, 5*time.Second)
	if se == nil || se.Code != CodeForbidden {
		t.Fatalf("uncaught refusal: %v", se)
	}
}

func TestScriptHostCallsFromCoroutines(t *testing.T) {
	conn := &fakeConn{}
	out, se := runVM(t, wrap(`
		local co = coroutine.create(function() local n, c = drive.folders.ensure("p", "A") coroutine.yield(n.id) return c end)
		local _, id = coroutine.resume(co)
		local _, created = coroutine.resume(co)
		return { id = id, created = created }`), conn, 5*time.Second)
	if se != nil || string(out) != `{"created":true,"id":"n1"}` || len(conn.calls) != 1 {
		t.Fatalf("%s %v %v", out, se, conn.calls)
	}
}

// A host refusal raised inside a coroutine is raised in that coroutine
// (review L1): pcall there catches it, and the main state is untouched.
func TestScriptHostRefusalInsideCoroutine(t *testing.T) {
	conn := &fakeConn{reply: func(string, json.RawMessage) (json.RawMessage, *HostError) {
		return nil, &HostError{Code: CodeNotFound, Message: "no"}
	}}
	for body, want := range map[string]string{
		`local co = coroutine.wrap(function() local ok, e = pcall(drive.nodes.get, "x") return ok end) return { v = co() }`:                                                `{"v":false}`,
		`local co = coroutine.wrap(function() local ok, e = pcall(drive.nodes.get, "x") return e.code end) local a = co() local b = 1 + 1 return { v = a, b = b }`:         `{"b":2,"v":"not_found"}`,
		`local co = coroutine.create(function() drive.nodes.get("x") end) local ok, e = coroutine.resume(co) return { ok = ok, code = e.code, after = select("#", 1, 2) }`: `{"after":2,"code":"not_found","ok":false}`,
	} {
		out, se := runVM(t, wrap(body), conn, 5*time.Second)
		if se != nil || string(out) != want {
			t.Errorf("%s: %s %+v", body, out, se)
		}
	}
}

// A script can't make its own failure look like the drive's: only a
// refusal the host raised keeps its code (review L2).
func TestScriptCannotRaiseHostCodes(t *testing.T) {
	for _, code := range []string{CodeStopped, CodeMemory, CodeTimeout, CodeForbidden, CodeNotFound, CodeQuota, "lost"} {
		_, se := runVM(t, wrap(`error({ code = "`+code+`", message = "mine" })`), &fakeConn{}, 5*time.Second)
		if se == nil || se.Code != CodeLua || se.Message != "mine" {
			t.Errorf("%s: %+v", code, se)
		}
	}
	// A real refusal whose fields the script rewrote keeps the host's code
	// and message (second review L-a): status is never read back from a
	// table the script can write.
	nf := &fakeConn{reply: func(string, json.RawMessage) (json.RawMessage, *HostError) {
		return nil, &HostError{Code: CodeNotFound, Message: "no"}
	}}
	if _, se := runVM(t, wrap(`local ok, e = pcall(drive.nodes.get, "x") e.code = "stopped" e.message = "an admin has stopped all scripts" error(e)`), nf, 5*time.Second); se == nil || se.Code != CodeNotFound || se.Message != "no" {
		t.Fatalf("rewritten refusal: %+v", se)
	}
	// A real refusal, re-raised by the script, keeps its code.
	conn := &fakeConn{reply: func(string, json.RawMessage) (json.RawMessage, *HostError) {
		return nil, &HostError{Code: CodeStopped, Message: "an admin has stopped all scripts"}
	}}
	if _, se := runVM(t, wrap(`local ok, e = pcall(drive.nodes.get, "x") error(e)`), conn, 5*time.Second); se == nil || se.Code != CodeStopped {
		t.Fatalf("re-raised refusal: %+v", se)
	}
}

func TestScriptValueRules(t *testing.T) {
	conn := &fakeConn{}
	cases := []struct{ args, want string }{
		{`1e6`, `drive.nodes.get [1000000]`},
		{`2^53`, `drive.nodes.get [9007199254740992]`},
		{`0.5`, `drive.nodes.get [0.5]`},
		{`{ a = { 1, 2 }, b = true }`, `drive.nodes.get [{"a":[1,2],"b":true}]`},
		{`{}`, `drive.nodes.get [{}]`},
		// drive.null is JSON null (a nil drops the key; coordinator, G3).
		{`{ a = drive.null, b = { 1, drive.null, 3 } }`, `drive.nodes.get [{"a":null,"b":[1,null,3]}]`},
		{`drive.null`, `drive.nodes.get [null]`},
	}
	for _, c := range cases {
		conn.calls = nil
		if _, se := runVM(t, wrap(`drive.nodes.get(`+c.args+`)`), conn, 5*time.Second); se != nil || len(conn.calls) != 1 || conn.calls[0] != c.want {
			t.Errorf("%s: %v %v", c.args, se, conn.calls)
		}
	}
	for _, bad := range []string{`2^53 + 2`, `0/0`, `1/0`, `{ 1, nil, 3 }`, `{ 1, a = 2 }`, `{ [true] = 1 }`, `function() end`,
		`coroutine.create(function() end)`, `(function() local t = {} t.t = t return t end)()`} {
		conn.calls = nil
		_, se := runVM(t, wrap(`drive.nodes.get(`+bad+`)`), conn, 5*time.Second)
		if se == nil || se.Code != CodeInvalid || len(conn.calls) != 0 {
			t.Errorf("%s: sent %v (%v)", bad, conn.calls, se)
		}
	}
	// From the drive: integers beyond 2^53 are refused, not rounded.
	conn.reply = func(string, json.RawMessage) (json.RawMessage, *HostError) {
		return json.RawMessage(`[9007199254740993]`), nil
	}
	if _, se := runVM(t, wrap(`return { v = drive.nodes.get("x") }`), conn, 5*time.Second); se == nil || se.Code != CodeInvalid {
		t.Fatalf("big integer from the drive: %v", se)
	}
}

func TestScriptInVMLimits(t *testing.T) {
	cases := []struct{ name, body, code string }{
		{"recursion", `local function f(n) return 1 + f(n + 1) end return f(1)`, CodeLua},
		{"string.rep", `return { s = string.rep("x", 2^30) }`, CodeLua},
		{"string.rep method", `return { s = ("xy"):rep(1e9) }`, CodeLua},
		{"loop", `while true do end`, CodeTimeout},
		{"pcall loop", `while true do pcall(function() while true do end end) end`, CodeTimeout},
		{"coroutines", `for i = 1, 1e6 do coroutine.create(function() end) end`, CodeQuota},
		{"coroutines caught", `for i = 1, 1e6 do pcall(coroutine.wrap, function() end) end return {}`, CodeQuota},
	}
	for _, c := range cases {
		start := time.Now()
		_, se := runVM(t, wrap(c.body), &fakeConn{}, 500*time.Millisecond)
		if se == nil || se.Code != c.code {
			t.Errorf("%s: got %+v", c.name, se)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s: took %v", c.name, d)
		}
	}
}

func TestScriptRandomIsRepeatable(t *testing.T) {
	a, _ := runVM(t, wrap(`return { r = math.random(1000000) }`), &fakeConn{}, time.Second)
	b, _ := runVM(t, wrap(`return { r = math.random(1000000) }`), &fakeConn{}, time.Second)
	if string(a) != string(b) {
		t.Fatalf("%s != %s", a, b)
	}
}
