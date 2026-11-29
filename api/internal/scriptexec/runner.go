//go:build !js

package scriptexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// Config is how the drive starts script workers.
type Config struct {
	Exe         string        // default: this executable
	Dir         string        // where each worker's empty directory is made
	WorkerBytes int64         // memory budget of one worker (DefaultWorkerBytes)
	Grace       time.Duration // after the deadline, before the kill (1 s)
}

// Runner starts script workers. It holds no state between runs: every run
// is a new process.
type Runner struct{ cfg Config }

// New makes a Runner.
func New(cfg Config) (*Runner, error) {
	if cfg.Exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("scriptexec: %w", err)
		}
		cfg.Exe = exe
	}
	if cfg.WorkerBytes <= 0 {
		cfg.WorkerBytes = DefaultWorkerBytes
	}
	if cfg.Grace <= 0 {
		cfg.Grace = time.Second
	}
	return &Runner{cfg: cfg}, nil
}

// Host performs host calls for one run. Call gets the method's name (one
// of Methods; the runner refuses others before calling) and its arguments
// as a JSON array, and returns the call's return values as a JSON array.
// It is called from one goroutine, one call at a time.
type Host interface {
	Call(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, *HostError)
}

// Result is how a run (or a declaration read) went.
type Result struct {
	Value      json.RawMessage // the entry's return value, or the declaration
	Err        *ScriptError    // the script failed (nil: it succeeded)
	Log        []LogLine
	LogDropped int
	Calls      []Call
	Writes     int
	PeakRSS    int64
	Duration   time.Duration
	Layers     []string
	Checks     []string
	Shape      string // a declaration read: its shape (decl_shape.go)
	pid        int    // the worker's (its process group's) id, for tests
	stderr     string // the worker's stderr (head and tail), for tests' failure messages
}

// RunJob is one entry point call.
type RunJob struct {
	Source string
	Chunk  string // e.g. "@scripts/tower.lua@1a2b3c4"
	Entry  string
	// EntryKind: EntryAction (the default), EntryOn or EntryEvery.
	EntryKind string
	Ctx       json.RawMessage
	Seed      int64
	Limits    Limits
	// Shape: the stored declaration's (Result.Shape when it was read); a
	// worker whose reading differs runs nothing (CodeDeclChanged).
	Shape string
}

// Declare reads a script's declaration in a worker. The script's main
// chunk runs with no host calls at all; what it returns from
// drive.script{…} comes back as JSON with functions as {"$fn": true}.
func (r *Runner) Declare(ctx context.Context, source, chunk string, lim Limits) (*Result, error) {
	if len(source) > MaxSourceBytes {
		return &Result{Err: &ScriptError{Code: CodeInvalid, Message: fmt.Sprintf("the script is over %d bytes", MaxSourceBytes)}}, nil
	}
	lim = lim.withDefaults()
	return r.start(ctx, job{Kind: KindDeclare, Source: source, Chunk: chunk, Timeout: lim.Timeout, Limits: lim}, nil)
}

// Run calls one entry point in a worker, answering its host calls through
// host.
func (r *Runner) Run(ctx context.Context, j RunJob, host Host) (*Result, error) {
	if len(j.Source) > MaxSourceBytes {
		return &Result{Err: &ScriptError{Code: CodeInvalid, Message: "the script is too large"}}, nil
	}
	lim := j.Limits.withDefaults()
	return r.start(ctx, job{Kind: KindRun, Source: j.Source, Chunk: j.Chunk, Entry: j.Entry, EntryKind: j.EntryKind, Ctx: j.Ctx, Seed: j.Seed,
		Timeout: lim.Timeout, Limits: lim, Shape: j.Shape}, host)
}

// CheckSandbox is the feature's start-up check: a real worker reports its
// layers and tries, from inside them, what each must stop (as
// sqlexec.CheckSandbox). Anything missing is a *SandboxError: the feature
// must stay off.
func (r *Runner) CheckSandbox(ctx context.Context) ([]string, error) {
	if err := sqlexec.ParentHardened(); err != nil {
		return nil, &SandboxError{Layers: []string{sqlexec.LayerDumpable}, Detail: err.Error()}
	}
	dir, err := os.MkdirTemp(r.cfg.Dir, "script-canary-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	canary := filepath.Join(dir, "other")
	if err := os.WriteFile(canary, []byte("canary"), 0o600); err != nil {
		return nil, err
	}
	res, err := r.start(ctx, job{Kind: KindCheck, Canary: canary, Timeout: 10 * time.Second, Limits: DefaultLimits()}, nil)
	if err != nil {
		return nil, err
	}
	var missing, bad []string
	for _, f := range res.Checks {
		name, val, _ := strings.Cut(f, "=")
		if val == "ok" {
			continue
		}
		layer, _, _ := strings.Cut(name, ":")
		missing, bad = append(missing, layer), append(bad, f)
	}
	if len(res.Checks) == 0 {
		missing = append(missing, "unknown")
	}
	if len(missing) > 0 {
		return nil, &SandboxError{Layers: missing, Detail: strings.Join(bad, "; ")}
	}
	return res.Layers, nil
}

// envNames runs the test job that lists a worker's environment.
func (r *Runner) envNames(ctx context.Context) ([]string, error) {
	res, err := r.start(ctx, job{Kind: kindEnv, Timeout: 5 * time.Second, Limits: DefaultLimits()}, nil)
	if err != nil {
		return nil, err
	}
	return res.Checks, nil
}

func (r *Runner) start(ctx context.Context, j job, host Host) (*Result, error) {
	began := time.Now()
	dir, err := os.MkdirTemp(r.cfg.Dir, "script-")
	if err != nil {
		return nil, fmt.Errorf("scriptexec: job directory: %w", err)
	}
	defer os.RemoveAll(dir)
	wctx, cancel := context.WithTimeout(ctx, j.Timeout+r.cfg.Grace)
	defer cancel()
	cmd := exec.CommandContext(wctx, r.cfg.Exe)
	// Nothing of the drive's environment (credentials) reaches a worker.
	cmd.Env = append([]string{childEnv + "=1", bytesEnv + "=" + strconv.FormatInt(r.cfg.WorkerBytes, 10), "GOMAXPROCS=2", "TMPDIR=" + dir},
		sqlexec.HookEnv()...)
	cmd.Dir = dir
	cmd.SysProcAttr = sqlexec.ChildAttr()
	cmd.Cancel = func() error { return killChild(cmd.Process) }
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &tail{max: 4 << 10}
	cmd.Stderr = stderr
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer statusR.Close()
	cmd.ExtraFiles = []*os.File{statusW}
	err = cmd.Start()
	statusW.Close()
	if err != nil {
		return nil, fmt.Errorf("scriptexec: start worker: %w", err)
	}
	status := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(statusR, 16))
		status <- b
	}()
	res := &Result{pid: cmd.Process.Pid}
	serr := func() error {
		if err := writeFrame(stdin, j, maxJobBytes); err != nil {
			return fmt.Errorf("scriptexec: send job: %w", err)
		}
		return serve(wctx, stdout, stdin, j.Limits, host, res)
	}()
	if serr != nil {
		// Whatever went wrong, the worker is done: kill its group now.
		_ = cmd.Cancel()
	}
	_ = stdin.Close()
	werr := cmd.Wait()
	var st []byte
	select {
	case st = <-status:
	case <-time.After(time.Second):
	}
	res.Duration = time.Since(began)
	res.stderr = stderr.String()
	var sbx *SandboxError
	switch {
	case errors.As(serr, &sbx):
		return nil, sbx
	case serr == nil && werr == nil:
		return res, nil
	case bytes.IndexByte(st, sqlexec.StatusMemory) >= 0, serr != nil && goOutOfMemory(stderr.String()):
		// The watchdog's status byte, or (Linux) the Go runtime of the
		// worker dying on RLIMIT_DATA before the watchdog saw the memory
		// resident. stderr is the worker's and so untrusted: believing it
		// can only turn one failure into another, never into success.
		res.Err = &ScriptError{Code: CodeMemory, Message: "the script needed more memory than allowed"}
	case wctx.Err() != nil && ctx.Err() == nil:
		res.Err = &ScriptError{Code: CodeTimeout, Message: "the script ran out of time"}
	case ctx.Err() != nil, errors.Is(serr, errStopped):
		res.Err = &ScriptError{Code: CodeStopped, Message: "the run was stopped"}
	case errors.Is(serr, errQuota):
		res.Err = &ScriptError{Code: CodeQuota, Message: strings.TrimPrefix(serr.Error(), errQuota.Error()+": ")}
	case errors.Is(serr, errProtocol), errors.Is(serr, errOverCap):
		res.Err = &ScriptError{Code: CodeProtocol, Message: "the script worker broke the protocol"}
	case bytes.IndexByte(st, sqlexec.StatusSandbox) >= 0:
		return nil, &SandboxError{Layers: []string{"unknown"}, Detail: strings.TrimSpace(stderr.String())}
	case serr == nil:
		// It answered, then failed to exit cleanly: keep the answer.
		return res, nil
	default:
		res.Err = &ScriptError{Code: CodeCrashed, Message: "the script worker stopped unexpectedly"}
	}
	res.Value = nil
	return res, nil
}

// goOutOfMemory: the Go runtime's own fatal error when the heap can't
// grow ("fatal error: runtime: out of memory").
func goOutOfMemory(stderr string) bool {
	for _, s := range []string{"runtime: out of memory", "fatal error: out of memory", "runtime: cannot allocate memory"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

var (
	errQuota   = errors.New("quota")
	errStopped = errors.New("stopped")
)

// serve is the drive's side of one worker's protocol, from its hello to
// its done. Every frame is size-checked before it is read; the first frame
// must be a hello that lists every required sandbox layer before anything
// else is accepted; host calls are answered one at a time, in order.
func serve(ctx context.Context, from io.Reader, to io.Writer, lim Limits, host Host, res *Result) error {
	lim = lim.withDefaults()
	budget := lim.MaxTraffic
	logBytes := 0
	writes := 0
	b, err := readFrame(from, lim.MaxFrame, &budget)
	if err != nil {
		return frameErr(err, "hello")
	}
	var hello fromWorker
	if err := json.Unmarshal(b, &hello); err != nil || hello.T != "hello" {
		return protocolf("the first frame is not hello")
	}
	res.Layers = hello.Layers
	if hello.Failed != "" {
		return &SandboxError{Layers: []string{hello.Failed}}
	}
	if m := sqlexec.MissingLayers(hello.Layers, hello.ABI); len(m) > 0 && !sqlexec.HookAcceptDegraded() {
		return &SandboxError{Layers: m, Detail: fmt.Sprintf("the worker ran under %v", hello.Layers)}
	}
	for {
		b, err := readFrame(from, lim.MaxFrame, &budget)
		if err != nil {
			return frameErr(err, "frame")
		}
		var f fromWorker
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return protocolf("undecodable frame")
		}
		switch f.T {
		case "log":
			if len(res.Log) >= lim.MaxLogLines || logBytes+len(f.Msg)+len(f.F) > lim.MaxLogBytes {
				res.LogDropped++
				continue
			}
			if f.Level != "info" && f.Level != "warn" && f.Level != "error" {
				return protocolf("log level %q", cut(f.Level, 20))
			}
			logBytes += len(f.Msg) + len(f.F)
			res.Log = append(res.Log, LogLine{Level: f.Level, Msg: cut(f.Msg, MaxLogMessage), Fields: f.F})
		case "call":
			if host == nil {
				return protocolf("a host call while declaring")
			}
			if f.ID != len(res.Calls)+1 {
				return protocolf("call id %d, expected %d", f.ID, len(res.Calls)+1)
			}
			m, ok := MethodByName(f.M)
			if !ok {
				return protocolf("unknown host call")
			}
			if len(res.Calls) >= lim.MaxCalls {
				return fmt.Errorf("%w: more than %d host calls", errQuota, lim.MaxCalls)
			}
			if m.Write {
				if writes >= lim.MaxWrites {
					return fmt.Errorf("%w: more than %d writing host calls", errQuota, lim.MaxWrites)
				}
				writes++
			}
			if len(f.A) > MaxCallArgsBytes || !json.Valid(f.A) {
				return protocolf("call arguments")
			}
			start := time.Now()
			cctx, cancel := context.WithTimeout(ctx, lim.CallTimeout)
			v, herr := host.Call(cctx, m.Name, f.A)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			call := Call{Seq: f.ID, Method: m.Name, Target: targetOf(f.A), Outcome: "ok", MS: time.Since(start).Milliseconds()}
			if herr != nil {
				call.Outcome = herr.Code
				if herr.Code == CodeStopped {
					res.Calls = append(res.Calls, call)
					return errStopped
				}
			}
			res.Calls = append(res.Calls, call)
			if err := writeFrame(to, toWorker{ID: f.ID, V: v, Err: herr}, lim.MaxFrame); err != nil {
				if errors.Is(err, errOverCap) {
					// The drive's own answer is too large: tell the script.
					err = writeFrame(to, toWorker{ID: f.ID, Err: &HostError{Code: CodeQuota, Message: "the answer is too large"}}, lim.MaxFrame)
				}
				if err != nil {
					return err
				}
			}
		case "done":
			res.Writes = writes
			res.Value, res.Err, res.PeakRSS, res.Checks, res.Shape = f.V, f.Err, f.PeakRSS, f.Checks, f.Shape
			// The worker's own caps, enforced again here: a compromised
			// worker gets no further than an honest one.
			maxValue := lim.MaxResult
			if host == nil {
				maxValue = MaxDeclarationBytes // declaring: the value is the declaration
			}
			if len(res.Value) > maxValue {
				return protocolf("the result is over its limit")
			}
			if len(res.Checks) > 64 {
				return protocolf("too many checks")
			}
			if e := res.Err; e != nil {
				if err := checkWorkerError(e); err != nil {
					return err
				}
			}
			// Nothing may follow done.
			var one [1]byte
			if n, _ := from.Read(one[:]); n > 0 {
				return protocolf("a frame after done")
			}
			return nil
		default:
			return protocolf("unknown frame %q", cut(f.T, 20))
		}
	}
}

// targetOf is what a call is about, for its record: its first argument
// when that is text (a node id, a path, a database), cut to 200 bytes.
func targetOf(args json.RawMessage) string {
	var a []json.RawMessage
	var s string
	if json.Unmarshal(args, &a) != nil || len(a) == 0 || json.Unmarshal(a[0], &s) != nil {
		return ""
	}
	return cut(s, 200)
}

// workerCodes are the codes a worker may end a run with. The others
// (memory, stopped, protocol, crashed, and "lost" on the record) are the
// drive's to give: a worker that claims one is reporting a script error.
var workerCodes = []string{CodeLua, CodeFail, CodeTimeout, CodeQuota, CodeInvalid, CodeForbidden, CodeNotFound, CodeConflict, CodeUnavailable, CodeDeclChanged}

// checkWorkerError holds a worker's error to what an honest worker sends:
// a code it may give, a message of 1000 bytes, a trace of 4 KiB, and
// std.fail's fields (a code and at most 40 short field problems).
func checkWorkerError(e *ScriptError) error {
	if !slices.Contains(workerCodes, e.Code) {
		e.Code = CodeLua
	}
	e.Message, e.Trace = cut(e.Message, 1000), cut(e.Trace, 4<<10)
	if len(e.Fields) > 41 {
		return protocolf("too many error fields")
	}
	for k, f := range e.Fields {
		s, ok := f.(string)
		if !ok || len(k) > 46 || len(s) > 200 {
			return protocolf("an error field over its limit")
		}
	}
	if e.Code != CodeFail && len(e.Fields) > 0 {
		return protocolf("error fields without std.fail")
	}
	return nil
}

func frameErr(err error, what string) error {
	if errors.Is(err, errOverCap) {
		return protocolf("%s over the size limit", what)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("the worker ended before its %s: %w", what, err)
	}
	return err
}

// tail keeps the last max bytes written to it.
// tail keeps the first 1 KiB of a worker's stderr (where the Go runtime
// writes why it died, before its goroutine dump) and the last max bytes.
type tail struct {
	max  int
	head []byte
	b    []byte
}

const tailHead = 1 << 10

func (t *tail) Write(p []byte) (int, error) {
	n := len(p)
	if room := tailHead - len(t.head); room > 0 {
		k := min(room, len(p))
		t.head = append(t.head, p[:k]...)
		p = p[k:]
	}
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return n, nil
}

func (t *tail) String() string { return string(t.head) + string(t.b) }
