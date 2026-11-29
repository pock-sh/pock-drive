package scriptexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// TestMain: this test binary is also the script worker.
func TestMain(m *testing.M) {
	Main()
	os.Exit(m.Run())
}

func testRunner(t *testing.T) *Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Exe: exe, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func onLinux() bool { return runtime.GOOS == "linux" }

// requireEnv is set where the sandbox must hold (CI's sandbox job, in the
// API pod's security context): there no test may skip for want of it.
const requireEnv = "DRIVE_SCRIPTEXEC_REQUIRE_SANDBOX"

func sandboxRequired() bool { return os.Getenv(requireEnv) == "1" }

// noWorker ends a test whose worker could not run. It skips only where
// that is expected: the sandbox is unavailable (a *SandboxError) outside
// Linux, and the sandbox is not required here. Anything else fails.
func noWorker(t *testing.T, err error) {
	t.Helper()
	var sb *SandboxError
	if sandboxRequired() || onLinux() || !errors.As(err, &sb) {
		t.Fatal(err)
	}
	t.Skipf("no sandbox here: %v", err)
}

func TestSandboxRequiredOnLinux(t *testing.T) {
	if sandboxRequired() && !onLinux() {
		t.Fatalf("%s=1 but this is %s: the sandbox exists only on Linux", requireEnv, runtime.GOOS)
	}
}

// countingHost answers every call with a node and checks calls never
// overlap.
type countingHost struct {
	inside, calls atomic.Int32
	block         chan struct{}
}

func (h *countingHost) Call(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, *HostError) {
	if h.inside.Add(1) != 1 {
		panic("host calls overlap")
	}
	defer h.inside.Add(-1)
	h.calls.Add(1)
	if h.block != nil {
		select {
		case <-h.block:
		case <-ctx.Done():
			return nil, &HostError{Code: CodeUnavailable, Message: "timed out"}
		}
	}
	return json.RawMessage(`[{"id":"n1","name":"A"}, true]`), nil
}

func runIn(t *testing.T, r *Runner, body string, lim Limits, host Host) *Result {
	t.Helper()
	if host == nil {
		host = &countingHost{}
	}
	res, err := r.Run(context.Background(), shaped(r, RunJob{Source: wrap(body), Chunk: "@test.lua", Entry: "go", Ctx: json.RawMessage(`{}`), Limits: lim}), host)
	if err != nil {
		noWorker(t, err)
	}
	return res
}

func TestRunnerRunsAndAnswersCalls(t *testing.T) {
	r := testRunner(t)
	h := &countingHost{}
	res := runIn(t, r, `local n, created = drive.folders.ensure("p", "A") log.info("made", { id = n.id }) print("hi", 1) return { id = n.id, created = created }`, Limits{}, h)
	if res.Err != nil || string(res.Value) != `{"created":true,"id":"n1"}` || len(res.Layers) == 0 || res.Duration == 0 {
		t.Fatalf("%+v %s %v", res.Err, res.Value, res.Layers)
	}
	if h.calls.Load() != 1 || len(res.Calls) != 1 || res.Calls[0].Method != "drive.folders.ensure" || res.Writes != 1 {
		t.Fatalf("calls %+v", res.Calls)
	}
	if len(res.Log) != 2 || res.Log[0].Msg != "made" || res.Log[1].Msg != "hi\t1" {
		t.Fatalf("log %+v", res.Log)
	}
}

// TestRunnerTimeIsFixed: in a real worker, time.now is the run's start
// however long the run takes and however many host calls it makes
// (spec S-23; a required test of CI's sandbox job).
func TestRunnerTimeIsFixed(t *testing.T) {
	r := testRunner(t)
	res, err := r.Run(context.Background(), shaped(r, RunJob{Source: wrap(`
		local a = time.now()
		for i = 1, 20 do drive.nodes.get("x") end
		local x = 0 for i = 1, 3e6 do x = x + i end
		return { a = a, b = time.now() }`), Chunk: "@test.lua", Entry: "go",
		Ctx: json.RawMessage(`{"run":{"started_at":"2026-11-24T08:00:00Z"}}`)}), &countingHost{})
	if err != nil {
		noWorker(t, err)
	}
	if res.Err != nil || string(res.Value) != `{"a":"2026-11-24T08:00:00Z","b":"2026-11-24T08:00:00Z"}` {
		t.Fatalf("%+v %s", res.Err, res.Value)
	}
}

func TestRunnerDeclare(t *testing.T) {
	r := testRunner(t)
	res, err := r.Declare(context.Background(), wrap(`return 1`), "@t.lua", Limits{})
	if err != nil {
		noWorker(t, err)
	}
	if res.Err != nil || !strings.Contains(string(res.Value), `"run":{"$fn":true}`) {
		t.Fatalf("%+v %s", res.Err, res.Value)
	}
	// A declaration that tries to loop forever is stopped at the deadline.
	res, err = r.Declare(context.Background(), `while true do end`, "@t.lua", Limits{Timeout: 300 * time.Millisecond})
	if err != nil || res.Err == nil || res.Err.Code != CodeTimeout {
		t.Fatalf("%v %+v", err, res)
	}
}

// Each of these must end the run quickly with a failure and leave the
// drive's process (this test process) untouched.
func TestRunnerContainsHostileScripts(t *testing.T) {
	r := testRunner(t)
	lim := Limits{Timeout: 2 * time.Second}
	cases := []struct {
		name, body string
		codes      []string
	}{
		{"infinite loop", `while true do end`, []string{CodeTimeout}},
		{"pcall loop", `while true do pcall(function() while true do end end) end`, []string{CodeTimeout}},
		{"memory bomb", `local t = {} local i = 0 while true do i = i + 1 t[i] = string.rep("x", 1048576) .. i end`, []string{CodeMemory}},
		{"doubling string", `local s = "x" while true do s = s .. s end`, []string{CodeMemory, CodeTimeout, CodeLua}},
		{"table growth", `local t = {} local i = 0 while true do i = i + 1 t[i] = { i, i, i } end`, []string{CodeMemory, CodeTimeout}},
		{"deep recursion", `local function f(n) return 1 + f(n + 1) end return f(1)`, []string{CodeLua}},
		{"huge string.rep", `return { s = string.rep("abc", 2^31) }`, []string{CodeLua}},
		{"pattern bomb", `return { r = string.find(string.rep("a", 60000), "^(a-)*b") }`, []string{"", CodeLua, CodeTimeout}},
		{"pattern bomb 2", `return { r = string.match(string.rep("a", 100000), ".-.-.-.-.-.-.-.-b") }`, []string{"", CodeLua, CodeTimeout}},
		// Review L4: one library call that runs for minutes in Go, where the
		// interpreter's per-instruction deadline check never runs. Nothing
		// in gopher-lua bounds a pattern's work: what ends these is the
		// drive killing the worker at the deadline plus the grace.
		{"gsub quadratic", `local s = string.rep("a", 400000) return { n = select(2, string.gsub(s, ".-b", "")) }`, []string{CodeTimeout}},
		{"gsub quadratic caught", `local s = string.rep("a", 400000) for i = 1, 100 do pcall(string.gsub, s, ".-.-b", "") end return {}`, []string{CodeTimeout}},
		{"unpack huge", `return { n = select("#", unpack({}, 1, 2^30)) }`, []string{CodeLua, CodeMemory, CodeTimeout}},
		{"unpack huge caught", `for i = 1, 1e6 do pcall(unpack, {}, 1, 2^24) end return {}`, []string{CodeLua, CodeMemory, CodeTimeout}},
		// Coroutines are capped in the interpreter (MaxCoroutines), so these
		// fail the same way everywhere. Before the cap, on Linux each one's
		// untouched 256 KiB value stack hit RLIMIT_DATA before the RSS
		// watchdog noticed, and the worker's runtime died ("crashed").
		{"coroutine flood", `local t = {} for i = 1, 1e7 do t[i] = coroutine.create(function() end) end`, []string{CodeQuota}},
		{"coroutine flood caught", `for i = 1, 1e7 do pcall(coroutine.wrap, function() end) end return {}`, []string{CodeQuota}},
		{"coroutine resume chain", `local function f(n) local co = coroutine.create(f) return coroutine.resume(co, n + 1) end return { f(1) }`, []string{CodeQuota}},
		{"result too large", `local t = {} for i = 1, 20000 do t[i] = "xxxxxxxxxx" end return t`, []string{CodeInvalid}},
		{"call flood", `for i = 1, 1000 do drive.nodes.get("x") end`, []string{CodeQuota}},
		{"write flood", `for i = 1, 200 do drive.folders.ensure("p", "A" .. i) end`, []string{CodeQuota}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			res := runIn(t, r, c.body, lim, nil)
			code := ""
			if res.Err != nil {
				code = res.Err.Code
			}
			if !contains(c.codes, code) {
				t.Fatalf("got %+v, want one of %v; worker stderr: %.1500s", res.Err, c.codes, res.stderr)
			}
			if d := time.Since(start); d > lim.Timeout+3*time.Second {
				t.Fatalf("took %v", d)
			}
			assertWorkerGone(t, res)
		})
	}
	// The drive's process is unharmed: the next run works.
	if res := runIn(t, r, `return { ok = true }`, lim, nil); res.Err != nil || string(res.Value) != `{"ok":true}` {
		t.Fatalf("after the hostile scripts: %+v %s", res.Err, res.Value)
	}
}

// assertWorkerGone: nothing of the run's worker is left (its process
// group is empty once Run returns).
func assertWorkerGone(t *testing.T, res *Result) {
	t.Helper()
	if res.pid <= 0 {
		t.Fatal("no worker pid")
	}
	if err := syscall.Kill(-res.pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the worker's process group %d is still there: %v", res.pid, err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// A host call the drive never answers is bounded by the run's deadline:
// the worker is killed and the run fails.
func TestRunnerHostCallBlocked(t *testing.T) {
	r := testRunner(t)
	h := &countingHost{block: make(chan struct{})}
	start := time.Now()
	res := runIn(t, r, `drive.nodes.get("x")`, Limits{Timeout: time.Second, CallTimeout: 30 * time.Second}, h)
	if res.Err == nil || res.Err.Code != CodeTimeout {
		t.Fatalf("%+v", res.Err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("not bounded")
	}
}

// Cancelling the run (stop, revoke) kills the worker at once.
func TestRunnerCancel(t *testing.T) {
	r := testRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	res, err := r.Run(ctx, shaped(r, RunJob{Source: wrap(`while true do end`), Chunk: "@t.lua", Entry: "go", Limits: Limits{Timeout: 20 * time.Second}}), &countingHost{})
	if err != nil {
		noWorker(t, err)
	}
	if res.Err == nil || res.Err.Code != CodeStopped || time.Since(start) > 5*time.Second {
		t.Fatalf("%+v after %v", res.Err, time.Since(start))
	}
	assertWorkerGone(t, res)
}

func TestRunnerWorkerEnvironment(t *testing.T) {
	t.Setenv("DRIVE_SECRET_SHOULD_NOT_LEAK", "x")
	r := testRunner(t)
	names, err := r.envNames(context.Background())
	if err != nil {
		noWorker(t, err)
	}
	if len(names) == 0 {
		t.Fatal("the worker reported no environment at all")
	}
	for _, n := range names {
		switch n {
		case childEnv, bytesEnv, "GOMAXPROCS", "TMPDIR", "DRIVE_SQLEXEC_REMOVE", "__CF_USER_TEXT_ENCODING":
		default:
			t.Errorf("the worker's environment has %s", n)
		}
	}
}

// On Linux the start-up check must find every layer in force (CI's
// sandbox job); elsewhere it reports what is missing.
func TestRunnerSandboxCheck(t *testing.T) {
	r := testRunner(t)
	if onLinux() {
		if err := sqlexec.HardenParent(); err != nil {
			t.Fatal(err)
		}
	}
	layers, err := r.CheckSandbox(context.Background())
	if !onLinux() && !sandboxRequired() {
		// Outside Linux there is no Landlock or seccomp: the check sees
		// only the rlimits, and the feature starts only with
		// DRIVE_SCRIPTS_DEV_UNSANDBOXED=1 (sqlexec.Sandboxed is false).
		t.Skipf("not Linux: layers %v, %v", layers, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{sqlexec.LayerRlimits, sqlexec.LayerNoNewPrivs, sqlexec.LayerLandlock, sqlexec.LayerSeccomp} {
		if !contains(layers, l) {
			t.Errorf("missing %s in %v", l, layers)
		}
	}
}

// ---- the protocol against a hostile worker (serve, in-process) ----

func frame(v any) []byte {
	b, _ := json.Marshal(v)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	return append(hdr[:], b...)
}

func rawFrame(b []byte) []byte {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	return append(hdr[:], b...)
}

func goodHello() fromWorker {
	l := []string{sqlexec.LayerRlimits}
	abi := 0
	if onLinux() {
		l, abi = []string{sqlexec.LayerRlimits, sqlexec.LayerNoNewPrivs, sqlexec.LayerLandlock, sqlexec.LayerSeccomp}, 1
	}
	return fromWorker{T: "hello", Layers: l, ABI: abi}
}

func serveBytes(t *testing.T, worker []byte, lim Limits, host Host) (*Result, error) {
	t.Helper()
	res := &Result{}
	err := serve(context.Background(), bytes.NewReader(worker), io.Discard, lim, host, res)
	return res, err
}

func TestServeRefusesHostileWorkers(t *testing.T) {
	hello := frame(goodHello())
	call := func(id int, m string) []byte {
		return frame(fromWorker{T: "call", ID: id, M: m, A: json.RawMessage(`["x"]`)})
	}
	done := frame(fromWorker{T: "done", V: json.RawMessage(`{}`)})
	huge := make([]byte, 4)
	binary.BigEndian.PutUint32(huge, 1<<31)
	cases := []struct {
		name   string
		stream []byte
	}{
		{"garbage", []byte("not a frame at all, just bytes")},
		{"no hello", cat(call(1, "drive.nodes.get"), done)},
		{"length past the cap", cat(hello, huge)},
		{"undecodable", cat(hello, rawFrame([]byte("{nope")))},
		{"unknown field", cat(hello, rawFrame([]byte(`{"t":"log","level":"info","msg":"x","evil":1}`)))},
		{"wrong call id", cat(hello, call(2, "drive.nodes.get"))},
		{"repeated call id", cat(hello, call(1, "drive.nodes.get"), call(1, "drive.nodes.get"))},
		{"unknown method", cat(hello, call(1, "os.execute"))},
		{"unknown frame", cat(hello, frame(fromWorker{T: "exec"}))},
		{"bad log level", cat(hello, frame(fromWorker{T: "log", Level: "panic", Msg: "x"}))},
		{"frame after done", cat(hello, done, frame(fromWorker{T: "log", Level: "info", Msg: "late"}))},
		{"ends mid-call", cat(hello, call(1, "drive.nodes.get")[:6])},
		{"missing layer", cat(frame(fromWorker{T: "hello", Layers: []string{}}), done)},
		{"failed layer", cat(frame(fromWorker{T: "hello", Failed: "seccomp"}), done)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := serveBytes(t, c.stream, Limits{}, &countingHost{})
			if err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// Declaring: a host call is a protocol error, the host never asked.
	if _, err := serveBytes(t, cat(hello, call(1, "drive.nodes.get")), Limits{}, nil); !errors.Is(err, errProtocol) {
		t.Fatalf("call while declaring: %v", err)
	}
}

func TestServeCapsLogAndTraffic(t *testing.T) {
	var s []byte
	s = append(s, frame(goodHello())...)
	for i := 0; i < 1000; i++ {
		s = append(s, frame(fromWorker{T: "log", Level: "info", Msg: strings.Repeat("x", 100)})...)
	}
	s = append(s, frame(fromWorker{T: "done"})...)
	res, err := serveBytes(t, s, Limits{MaxLogLines: 50}, &countingHost{})
	if err != nil || len(res.Log) != 50 || res.LogDropped != 950 {
		t.Fatalf("%v %d %d", err, len(res.Log), res.LogDropped)
	}
	// Past the traffic budget the worker is cut off.
	if _, err := serveBytes(t, s, Limits{MaxTraffic: 20 << 10}, &countingHost{}); !errors.Is(err, errProtocol) {
		t.Fatalf("traffic: %v", err)
	}
}

// A compromised worker is held to the documented caps by the drive, not
// by its own honesty (review L3), and can't claim the drive's own codes
// (L2).
func TestServeHoldsTheWorkersDoneToItsCaps(t *testing.T) {
	hello := frame(goodHello())
	done := func(f fromWorker) []byte { f.T = "done"; return frame(f) }
	result := func(n int) json.RawMessage { return json.RawMessage(`"` + strings.Repeat("x", n-2) + `"`) }
	fields := func(n, valueLen int) map[string]any {
		m := map[string]any{"code": "x"}
		for i := 0; len(m) < n; i++ {
			m["field:"+strings.Repeat("k", 30)+strconv.Itoa(i)] = strings.Repeat("v", valueLen)
		}
		return m
	}
	lim := Limits{}
	// Within the caps: accepted.
	for name, f := range map[string]fromWorker{
		"result at 64 KiB": {V: result(64 << 10)},
		"std.fail fields":  {Err: &ScriptError{Code: CodeFail, Message: "m", Fields: fields(41, 200)}},
	} {
		if _, err := serveBytes(t, cat(hello, done(f)), lim, &countingHost{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Over them: the worker broke the protocol.
	for name, f := range map[string]fromWorker{
		"result over 64 KiB":    {V: result(64<<10 + 1)},
		"result of 128 KiB":     {V: result(128 << 10)},
		"too many fields":       {Err: &ScriptError{Code: CodeFail, Message: "m", Fields: fields(1000, 10)}},
		"a field value too big": {Err: &ScriptError{Code: CodeFail, Message: "m", Fields: fields(2, 900<<10)}},
		"fields not from fail":  {Err: &ScriptError{Code: CodeLua, Message: "m", Fields: fields(2, 1)}},
		"a field not text":      {Err: &ScriptError{Code: CodeFail, Fields: map[string]any{"code": 1}}},
	} {
		if _, err := serveBytes(t, cat(hello, done(f)), Limits{MaxFrame: 2 << 20}, &countingHost{}); !errors.Is(err, errProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Declaring, the value is the declaration (64 KiB), not a result.
	if _, err := serveBytes(t, cat(hello, done(fromWorker{V: result(MaxDeclarationBytes + 1)})), lim, nil); !errors.Is(err, errProtocol) {
		t.Errorf("declaration over its cap: %v", err)
	}
	// The drive's codes are the drive's.
	for _, code := range []string{CodeStopped, CodeMemory, CodeProtocol, CodeCrashed, "lost", "anything"} {
		res, err := serveBytes(t, cat(hello, done(fromWorker{Err: &ScriptError{Code: code, Message: "m"}})), lim, &countingHost{})
		if err != nil || res.Err.Code != CodeLua {
			t.Errorf("%s: %v %+v", code, err, res.Err)
		}
	}
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// stoppingHost answers every call CodeStopped, as the drive does when a
// run's writes can't be recorded.
type stoppingHost struct{ calls atomic.Int32 }

func (h *stoppingHost) Call(context.Context, string, json.RawMessage) (json.RawMessage, *HostError) {
	h.calls.Add(1)
	return nil, &HostError{Code: CodeStopped, Message: "this run's changes could not be recorded, so it was stopped"}
}

// Third review L (M7b): CodeStopped ends the run at the drive's side,
// whatever the worker does next (a script that pcalls past it and calls
// again, or finishes), without the run's context being cancelled.
func TestServeEndsTheRunOnStopped(t *testing.T) {
	hello := frame(goodHello())
	call := func(id int) []byte {
		return frame(fromWorker{T: "call", ID: id, M: "drive.nodes.get", A: json.RawMessage(`["x"]`)})
	}
	done := frame(fromWorker{T: "done", V: json.RawMessage(`{"after":true}`)})
	for name, worker := range map[string][]byte{"calls again": cat(hello, call(1), call(2), done), "finishes": cat(hello, call(1), done)} {
		h := &stoppingHost{}
		res, err := serveBytes(t, worker, Limits{}, h)
		if !errors.Is(err, errStopped) || h.calls.Load() != 1 || res.Value != nil {
			t.Errorf("%s: err %v, %d calls, value %s", name, err, h.calls.Load(), res.Value)
		}
	}
}

// shaped gives a run the shape of its source's declaration, as the drive
// does from the version it stored (an unreadable source gets none: its
// run fails reading it anyway).
func shaped(r *Runner, j RunJob) RunJob {
	if res, err := r.Declare(context.Background(), j.Source, j.Chunk, j.Limits.withDefaults()); err == nil && res.Err == nil {
		j.Shape = res.Shape
	}
	return j
}
