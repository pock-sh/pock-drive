package scriptexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// hostConn is the worker's line to the drive.
type hostConn interface {
	// call sends one host call and waits for its answer: the JSON array of
	// the call's return values, or the drive's refusal. An error means the
	// pipe is gone (the worker then exits).
	call(method string, args json.RawMessage) (json.RawMessage, *HostError, error)
	log(level, msg string, fields json.RawMessage)
}

// vm is one script's Lua state, built with nothing a script could use to
// reach outside it (docs/scripts.md, "The Lua environment").
type vm struct {
	L    *lua.LState
	conn hostConn // nil while declaring: every host call errors
	// inEntry: an entry point is running (host calls are allowed only
	// then, never while the main chunk builds the declaration).
	inEntry bool
	decl    *lua.LTable
	main    *lua.FunctionProto // the chunk's, for the shape (decl_shape.go)
	fail    *lua.LTable        // the last std.fail error value
	failErr *ScriptError
	rng     *rand.Rand
	seed    int64 // the run's: math.random's seed once the declaration is read
	// names: tables, functions and coroutines as tostring and string.format
	// show them, numbered in the order first shown, never by address
	// (stable, so a declaration reads the same in every worker).
	names map[lua.LValue]int
	// coroutines made so far; limit is set once a cap is passed and fails
	// the run whatever the script does with the error.
	coroutines int
	limit      *ScriptError
	stop       context.CancelFunc // ends the VM at its next instruction
	// hostErrs are the refusal tables the host raised (raise): a table the
	// script makes itself never carries a host code out of the run.
	hostErrs map[*lua.LTable]*HostError
	// started is the run's start (ctx.run.started_at): time.now's one
	// answer for the whole run (spec S-23). Zero while declaring.
	started time.Time
}

// Removed from the base library: everything that loads code or reaches
// the environment of a function (dofile, loadfile, load, loadstring,
// require, module, getfenv, setfenv), userdata makers (newproxy), the
// collector (collectgarbage), and gopher-lua's debugging helpers.
// print goes to the log.
var removedBase = []string{"dofile", "loadfile", "load", "loadstring", "require", "module", "getfenv", "setfenv",
	"newproxy", "_printregs", "collectgarbage", "print", "_GOPHER_LUA_VERSION"}

func newVM(ctx context.Context, seed int64, conn hostConn) *vm {
	L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: CallStackSize, RegistrySize: RegistrySize,
		RegistryMaxSize: RegistryMaxSize, MinimizeStackMemory: true})
	ctx, stop := context.WithCancel(ctx)
	v := &vm{L: L, conn: conn, rng: rand.New(rand.NewSource(seed)), seed: seed, stop: stop, names: map[lua.LValue]int{}}
	// Only base, table, string, math and coroutine: never os, io, package,
	// debug or gopher-lua's channel.
	for _, lib := range []struct {
		name string
		open lua.LGFunction
	}{{lua.BaseLibName, lua.OpenBase}, {lua.TabLibName, lua.OpenTable}, {lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath}, {lua.CoroutineLibName, lua.OpenCoroutine}} {
		L.Push(L.NewFunction(lib.open))
		L.Push(lua.LString(lib.name))
		L.Call(1, 0)
	}
	g := L.G.Global
	for _, name := range removedBase {
		g.RawSetString(name, lua.LNil)
	}
	str := g.RawGetString("string").(*lua.LTable)
	str.RawSetString("dump", lua.LNil)
	str.RawSetString("rep", L.NewFunction(strRep))
	// No addresses (review of #139, item 1): a table, a function or a
	// coroutine is shown by a number in the order first shown.
	origToString := g.RawGetString("tostring").(*lua.LFunction).GFunction
	g.RawSetString("tostring", L.NewFunction(func(L *lua.LState) int {
		if name, ok := v.stableName(L, L.CheckAny(1)); ok {
			L.Push(lua.LString(name))
			return 1
		}
		return origToString(L)
	}))
	origFormat := str.RawGetString("format").(*lua.LFunction).GFunction
	str.RawSetString("format", L.NewFunction(func(L *lua.LState) int {
		for i := 2; i <= L.GetTop(); i++ {
			if name, ok := v.stableName(L, L.Get(i)); ok {
				L.Replace(i, lua.LString(name))
			}
		}
		return origFormat(L)
	}))
	co := g.RawGetString("coroutine").(*lua.LTable)
	for _, name := range []string{"create", "wrap"} {
		orig := co.RawGetString(name).(*lua.LFunction).GFunction
		co.RawSetString(name, L.NewFunction(func(L *lua.LState) int {
			if v.coroutines++; v.coroutines > MaxCoroutines {
				v.limit = &ScriptError{Code: CodeQuota, Message: fmt.Sprintf("the script made more than %d coroutines in this run (finished ones count too)", MaxCoroutines)}
				v.stop() // the run is over: catching the error changes nothing
				L.RaiseError("%s", v.limit.Message)
			}
			return orig(L)
		}))
	}
	math := g.RawGetString("math").(*lua.LTable)
	// Repeatable: seeded from the run, not from the clock.
	math.RawSetString("random", L.NewFunction(v.random))
	math.RawSetString("randomseed", L.NewFunction(func(L *lua.LState) int { v.rng.Seed(L.CheckInt64(1)); return 0 }))

	log := map[string]lua.LGFunction{}
	for _, level := range []string{"info", "warn", "error"} {
		log[level] = v.logFn(level)
	}
	// The globals: log, print, std, time (in the worker), and the host
	// tables built from Methods' dotted names (drive.nodes.get is the
	// function get of the table nodes of the table drive), each read-only.
	root := &space{fns: map[string]lua.LGFunction{
		"print": v.print,
	}, subs: map[string]*space{
		"log":   {fns: log},
		"std":   {fns: map[string]lua.LGFunction{"fail": v.stdFail}},
		"time":  {fns: v.timeFns()},
		"drive": {fns: map[string]lua.LGFunction{"script": v.script}, vals: map[string]lua.LValue{"null": v.null()}},
	}}
	for _, m := range Methods {
		root.add(strings.Split(m.Name, "."), v.hostFn(m.Name))
	}
	root.add([]string{"run", "refuse"}, v.runRefuse)
	for name, fn := range root.fns {
		g.RawSetString(name, L.NewFunction(fn))
	}
	for name, sub := range root.subs {
		g.RawSetString(name, v.build(sub))
	}
	L.SetContext(ctx)
	return v
}

// space is one table of the script's globals: its functions and its
// nested tables.
type space struct {
	fns  map[string]lua.LGFunction
	subs map[string]*space
	vals map[string]lua.LValue
}

func (s *space) add(path []string, fn lua.LGFunction) {
	if len(path) == 1 {
		if s.fns == nil {
			s.fns = map[string]lua.LGFunction{}
		}
		s.fns[path[0]] = fn
		return
	}
	if s.subs == nil {
		s.subs = map[string]*space{}
	}
	sub := s.subs[path[0]]
	if sub == nil {
		sub = &space{}
		s.subs[path[0]] = sub
	}
	sub.add(path[1:], fn)
}

// build makes a space's read-only table, its nested tables read-only too.
func (v *vm) build(s *space) *lua.LTable {
	vals := map[string]lua.LValue{}
	for name, val := range s.vals {
		vals[name] = val
	}
	for name, fn := range s.fns {
		vals[name] = v.L.NewFunction(fn)
	}
	for name, sub := range s.subs {
		vals[name] = v.build(sub)
	}
	return v.readOnlyValues(vals)
}

// readOnly is a proxy table: reads reach fns, writes are errors, and the
// metatable is hidden (getmetatable answers false, setmetatable refuses).
// rawset on the proxy only changes the script's own view; every host call
// is checked by the drive whatever the worker sends.
func (v *vm) readOnly(fns map[string]lua.LGFunction) *lua.LTable {
	vals := map[string]lua.LValue{}
	for name, fn := range fns {
		vals[name] = v.L.NewFunction(fn)
	}
	return v.readOnlyValues(vals)
}

func (v *vm) readOnlyValues(vals map[string]lua.LValue) *lua.LTable {
	L := v.L
	inner := L.NewTable()
	for name, val := range vals {
		inner.RawSetString(name, val)
	}
	proxy, mt := L.NewTable(), L.NewTable()
	mt.RawSetString("__index", inner)
	mt.RawSetString("__newindex", L.NewFunction(func(L *lua.LState) int {
		L.RaiseError("host tables are read-only")
		return 0
	}))
	mt.RawSetString("__metatable", lua.LFalse)
	L.SetMetatable(proxy, mt)
	return proxy
}

// null is drive.null: a value that crosses to the drive as JSON null
// (values.go). A userdata with no metatable: it compares equal only to
// itself, and the script can neither index it nor give it one.
func (v *vm) null() lua.LValue {
	ud := v.L.NewUserData()
	ud.Value = jsonNull{}
	return ud
}

func strRep(L *lua.LState) int {
	s := L.CheckString(1)
	n := L.CheckInt(2)
	if n <= 0 || s == "" {
		L.Push(lua.LString(""))
		return 1
	}
	if n > MaxStringRep/len(s) {
		L.RaiseError("string.rep: the result would be over %d bytes", MaxStringRep)
	}
	L.Push(lua.LString(strings.Repeat(s, n)))
	return 1
}

func (v *vm) random(L *lua.LState) int {
	switch L.GetTop() {
	case 0:
		L.Push(lua.LNumber(v.rng.Float64()))
	case 1:
		n := L.CheckInt(1)
		if n < 1 {
			L.ArgError(1, "interval is empty")
		}
		L.Push(lua.LNumber(v.rng.Intn(n) + 1))
	default:
		lo, hi := L.CheckInt(1), L.CheckInt(2)
		if hi < lo {
			L.ArgError(2, "interval is empty")
		}
		L.Push(lua.LNumber(v.rng.Intn(hi-lo+1) + lo))
	}
	return 1
}

// script is drive.script{…}: it marks its argument as the declaration and
// returns it (the main chunk must return what it returns).
func (v *vm) script(L *lua.LState) int {
	t := L.CheckTable(1)
	if v.decl != nil {
		L.RaiseError("drive.script may be called once")
	}
	v.decl = t
	L.Push(t)
	return 1
}

func (v *vm) logFn(level string) lua.LGFunction {
	return func(L *lua.LState) int {
		msg := cut(L.CheckString(1), MaxLogMessage)
		var fields json.RawMessage
		if L.GetTop() >= 2 && L.Get(2) != lua.LNil {
			b, err := encode(L.Get(2), false, 4<<10)
			if err != nil {
				L.ArgError(2, err.Error())
			}
			fields = b
		}
		if v.conn != nil {
			v.conn.log(level, msg, fields)
		}
		return 0
	}
}

// print is log.info of its arguments, as tostring would show them (without
// calling any __tostring of the script's).
func (v *vm) print(L *lua.LState) int {
	parts := make([]string, 0, L.GetTop())
	for i := 1; i <= L.GetTop(); i++ {
		switch x := L.Get(i).(type) {
		case lua.LString, lua.LNumber, lua.LBool, *lua.LNilType:
			parts = append(parts, x.String())
		default:
			parts = append(parts, x.Type().String())
		}
	}
	if v.conn != nil {
		v.conn.log("info", cut(strings.Join(parts, "\t"), MaxLogMessage), nil)
	}
	return 0
}

// stdFail is std.fail(code, message, fields): the script ends the run on
// purpose, with a message meant for the person who clicked.
func (v *vm) stdFail(L *lua.LState) int {
	code := cut(L.CheckString(1), 40)
	msg := cut(L.OptString(2, ""), 500)
	se := &ScriptError{Code: CodeFail, Message: msg, Fields: map[string]any{"code": code}}
	if L.GetTop() >= 3 && L.Get(3) != lua.LNil {
		g, err := toGo(L.Get(3), 1, false)
		if err != nil {
			L.ArgError(3, err.Error())
		}
		if m, ok := g.(map[string]any); ok {
			for k, f := range m {
				if s, ok := f.(string); ok && len(se.Fields) < 40 {
					se.Fields["field:"+cut(k, 40)] = cut(s, 200)
				}
			}
		}
	}
	t := L.NewTable()
	t.RawSetString("code", lua.LString(code))
	t.RawSetString("message", lua.LString(msg))
	v.fail, v.failErr = t, se
	L.Error(t, 1)
	return 0
}

// runRefuse is run.refuse(name): the script ends the run with one of the
// action's declared refusals (coordinator S1). It travels as std.fail's
// error with the field "refusal"; the drive checks the name against the
// declaration and replaces everything else with the declared words.
func (v *vm) runRefuse(L *lua.LState) int {
	name := cut(L.CheckString(1), 40)
	se := &ScriptError{Code: CodeFail, Message: "", Fields: map[string]any{"code": "refused", "refusal": name}}
	t := L.NewTable()
	t.RawSetString("code", lua.LString("refused"))
	t.RawSetString("refusal", lua.LString(name))
	v.fail, v.failErr = t, se
	L.Error(t, 1)
	return 0
}

// hostFn is one host call: its arguments go to the drive as a JSON array,
// its answer (a JSON array) comes back as the function's return values. A
// refusal is raised as the error value {code = …, message = …}.
func (v *vm) hostFn(name string) lua.LGFunction {
	return func(L *lua.LState) int {
		if v.conn == nil || !v.inEntry {
			L.RaiseError("%s: host calls are only available while an action runs", name)
		}
		args := L.CreateTable(L.GetTop(), 0)
		for i := 1; i <= L.GetTop(); i++ {
			if L.Get(i) == lua.LNil {
				L.ArgError(i, "nil is not allowed here")
			}
			args.RawSetInt(i, L.Get(i))
		}
		raw, err := encode(args, false, MaxCallArgsBytes)
		if err != nil {
			v.raise(L, &HostError{Code: CodeInvalid, Message: name + ": " + err.Error()})
		}
		res, herr, ioErr := v.conn.call(name, raw)
		if ioErr != nil {
			// The drive is gone or stopped this run: nothing more to do.
			exitWorker(4)
		}
		if herr != nil {
			v.raise(L, herr)
		}
		var rets []json.RawMessage
		if err := json.Unmarshal(res, &rets); err != nil || len(rets) > 8 {
			v.raise(L, &HostError{Code: CodeInvalid, Message: name + ": the drive's answer is not a list of values"})
		}
		for _, r := range rets {
			out, err := decode(L, r)
			if err != nil {
				v.raise(L, &HostError{Code: CodeInvalid, Message: name + ": " + err.Error()})
			}
			L.Push(out)
		}
		return len(rets)
	}
}

// raise raises a host refusal as {code, message} in L, the state that
// made the call (a coroutine's own, not the main one). The table is
// remembered: only these keep their code when they end a run (errorOf).
func (v *vm) raise(L *lua.LState, e *HostError) {
	t := L.NewTable()
	t.RawSetString("code", lua.LString(e.Code))
	t.RawSetString("message", lua.LString(cut(e.Message, 1000)))
	if v.hostErrs == nil {
		v.hostErrs = map[*lua.LTable]*HostError{}
	}
	if len(v.hostErrs) < 1024 { // bounded: a run makes at most MaxCalls of them
		v.hostErrs[t] = e
	}
	L.Error(t, 1)
}

// declSeed is math.random's seed while the main chunk runs: the same in
// every worker, so chance can't make a declaration read differently when
// a run reads it (review of #139, item 1). The run's own seed takes over
// for its entry.
const declSeed = 0

// stableName is how tostring and string.format show x: a table, a
// function, a coroutine or a userdata (without a __tostring of its own) by
// its kind and a number, in the order first shown.
func (v *vm) stableName(L *lua.LState, x lua.LValue) (string, bool) {
	switch x.(type) {
	case *lua.LTable, *lua.LFunction, *lua.LState, *lua.LUserData, lua.LChannel:
	default:
		return "", false
	}
	if L.GetMetaField(x, "__tostring") != lua.LNil {
		return "", false
	}
	n, ok := v.names[x]
	if !ok {
		n = len(v.names) + 1
		v.names[x] = n
	}
	return fmt.Sprintf("%s: %d", x.Type().String(), n), true
}

// load compiles source (text only: gopher-lua has no binary chunk loader)
// and runs its main chunk, which must return drive.script{…}'s result.
// The chunk runs with declSeed; the run's seed is set again after it.
func (v *vm) load(source, chunk string) *ScriptError {
	v.rng = rand.New(rand.NewSource(declSeed))
	defer func() { v.rng = rand.New(rand.NewSource(v.seed)) }()
	fn, err := v.L.Load(strings.NewReader(source), chunk)
	if err != nil {
		return &ScriptError{Code: CodeLua, Message: cut(err.Error(), 1000)}
	}
	v.main = fn.Proto
	v.L.Push(fn)
	if err := v.L.PCall(0, 1, nil); err != nil || v.limit != nil {
		if v.limit != nil {
			return v.limit
		}
		return v.errorOf(err)
	}
	ret := v.L.Get(-1)
	v.L.Pop(1)
	if v.decl == nil || ret != v.decl {
		return &ScriptError{Code: CodeInvalid, Message: "the script must end with: return drive.script { … }"}
	}
	return nil
}

// declaration is the declaration as JSON (functions as {"$fn": true}).
func (v *vm) declaration() (json.RawMessage, *ScriptError) {
	b, err := encode(v.decl, true, MaxDeclarationBytes)
	if err != nil {
		return nil, &ScriptError{Code: CodeInvalid, Message: "declaration: " + err.Error()}
	}
	return b, nil
}

// call runs <table>[entry].run(ctx, input), the table being the entry
// kind's (actions, on or every), and returns its result as JSON.
func (v *vm) call(kind, entry string, ctxJSON json.RawMessage, maxResult int) (json.RawMessage, *ScriptError) {
	table, ok := entryTables[kind]
	if !ok {
		return nil, &ScriptError{Code: CodeInvalid, Message: "unknown entry kind " + cut(kind, 20)}
	}
	entries, _ := v.decl.RawGetString(table).(*lua.LTable)
	var fn *lua.LFunction
	if entries != nil {
		if a, ok := entries.RawGetString(entry).(*lua.LTable); ok {
			fn, _ = a.RawGetString("run").(*lua.LFunction)
		}
	}
	if fn == nil {
		return nil, &ScriptError{Code: CodeInvalid, Message: "the script has no " + table + " entry " + entry + " with a run function"}
	}
	var meta struct {
		Run struct {
			StartedAt string `json:"started_at"`
		} `json:"run"`
	}
	if json.Unmarshal(ctxJSON, &meta) == nil && meta.Run.StartedAt != "" {
		t, err := time.Parse(time.RFC3339, meta.Run.StartedAt)
		if err != nil {
			return nil, &ScriptError{Code: CodeInvalid, Message: "ctx: run.started_at is not a time"}
		}
		v.started = t.UTC().Truncate(time.Second)
	}
	c, err := decode(v.L, ctxJSON)
	if err != nil {
		return nil, &ScriptError{Code: CodeInvalid, Message: "ctx: " + err.Error()}
	}
	var input lua.LValue = lua.LNil
	if t, ok := c.(*lua.LTable); ok {
		input = t.RawGetString("input")
	}
	v.inEntry = true
	v.L.Push(fn)
	v.L.Push(c)
	v.L.Push(input)
	perr := v.L.PCall(2, 1, nil)
	v.inEntry = false
	if v.limit != nil {
		return nil, v.limit
	}
	if perr != nil {
		return nil, v.errorOf(perr)
	}
	ret := v.L.Get(-1)
	v.L.Pop(1)
	b, eerr := encode(ret, false, maxResult)
	if eerr != nil {
		return nil, &ScriptError{Code: CodeInvalid, Message: "result: " + eerr.Error()}
	}
	return b, nil
}

// errorOf describes a Lua error without running any of the script's code
// (no __tostring): a string as it is, a table by its raw code and message.
func (v *vm) errorOf(err error) *ScriptError {
	if ctx := v.L.Context(); ctx != nil && ctx.Err() != nil {
		return &ScriptError{Code: CodeTimeout, Message: "the script ran out of time"}
	}
	var ae *lua.ApiError
	if !errors.As(err, &ae) {
		return &ScriptError{Code: CodeLua, Message: cut(err.Error(), 1000)}
	}
	se := &ScriptError{Code: CodeLua, Trace: cut(ae.StackTrace, 4<<10)}
	switch o := ae.Object.(type) {
	case lua.LString:
		se.Message = string(o)
	case *lua.LTable:
		if o == v.fail && v.failErr != nil {
			return v.failErr
		}
		msg, _ := o.RawGetString("message").(lua.LString)
		se.Message = string(msg)
		// Host codes are reserved: only a refusal the host raised (perhaps
		// caught and re-raised) ends the run with its code, and with the
		// code and message it had when raised: the table's own fields are
		// the script's to rewrite, so they are never read back as status.
		if he := v.hostErrs[o]; he != nil {
			se.Message = cut(he.Message, 1000)
			switch he.Code {
			case CodeForbidden, CodeNotFound, CodeConflict, CodeInvalid, CodeQuota, CodeUnavailable, CodeStopped:
				se.Code = he.Code
			}
		}
		if se.Message == "" {
			se.Message = "the script raised a table"
		}
	case nil:
		se.Message = cut(err.Error(), 1000)
	default:
		se.Message = "the script raised a " + o.Type().String()
	}
	se.Message = cut(se.Message, 1000)
	return se
}
