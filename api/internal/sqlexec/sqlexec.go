//go:build !js

// Package sqlexec runs every SQL job the drive does on a user's SQLite file
// (validation, introspection, queries, the grid, writes) in a worker
// process: the drive-api binary started again with DRIVE_SQLEXEC_CHILD=1.
// A worker does one job and exits. It runs under a memory cap (SQLite's
// hard heap limit, the Go memory limit and, on Linux, RLIMIT_DATA) and is
// killed when its deadline passes, so no statement can outlive its time or
// take more memory than its slot, even one SQLite can't interrupt (a
// quadratic built-in function on a large value). See docs/databases.md,
// "Memory and time".
package sqlexec

import (
	"bytes"
	"context"
	"encoding/gob"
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

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// Job is one unit of work on one file.
type Job struct {
	Kind string // validate | info | query | rows | write | check
	Path string
	// Dir is the job's own directory: the only one the worker may read and
	// write (Landlock), its TMPDIR and working directory. A job that
	// writes (validate, write, check) has Path in it, and nothing else but
	// Path's journal; empty, Run uses Path's directory after checking just
	// that. A read job (info, query, rows) gets a fresh empty Dir from Run
	// and reaches Path, its one file outside, read-only.
	Dir     string
	Mode    sqlitedb.Mode
	Create  bool // write: make a new file (Manage)
	Limits  sqlitedb.Limits
	Timeout time.Duration // the whole job; the worker is killed soon after

	// query
	SQL    string
	Params map[string]Value
	Blobs  sqlitedb.Blobs

	// rows
	Grid GridIn

	// write: the steps, in one transaction. Statements holds each distinct
	// SQL once (a step names it by Stmt), so a statement run over 5000
	// param sets is sent once, not 5000 times. Plan shapes the answer.
	Steps      []Step
	Statements []string
	Plan       *ResultPlan
	// write and check: statements to compile against the result
	Check []string

	// MaxReply: the reply cap (set by Run from Config.MaxReply); the worker
	// refuses to render an answer past it (reply.go).
	MaxReply int64
}

// Step is one statement of a write: SQL (inline, or Statements[Stmt-1])
// with params, or a row edit the worker turns into SQL from the table's
// schema.
type Step struct {
	SQL    string
	Stmt   int
	Params map[string]Value
	Edit   *Edit
}

// Edit is one grid row edit.
type Edit struct {
	Op, Table   string // insert | update | delete
	Key, Values map[string]Value
}

// GridIn is a page of one table or view.
type GridIn struct {
	Table, OrderBy string
	Desc           bool
	Offset, Limit  int
}

// Reply is what the worker sends back.
type Reply struct {
	Err *Error
	// What the worker ran under (bytes; 0: not set on this platform).
	HeapLimit, GoLimit, DataLimit int64
	// What it used at most: SQLite's memory, and the process's RSS.
	PeakSQLite, PeakRSS int64

	// Out is the answer's database-derived part as final JSON made by the
	// worker (reply.go): object members for info (tables, user_version,
	// application_id), query (columns, rows, truncated) and rows (table,
	// type, columns, key_columns, keys, rows, total, truncated); for a
	// write, the statements array. The drive splices it into its response
	// without decoding it. Stored (a write) is the cut form kept for
	// replays when Store is StoreCut; Changes the write's total changes.
	Out                        json.RawMessage
	Stored                     json.RawMessage
	Store                      byte
	Changes                    int64
	UserVersion, ApplicationID int64
	// OutLen, StoredLen: on the pipe Out and Stored follow the header as
	// raw bytes of these lengths, checked against the cap before reading.
	OutLen, StoredLen int

	// Worker side only: what a job produced, rendered into Out and never
	// sent (readReply drops anything a worker puts in them).
	Tables    []Table
	Columns   []string
	Rows      json.RawMessage
	Truncated bool
	Grid      *Grid
	Steps     []StepResult

	// Sandbox lists the narrowing layers the worker ran under, LandlockABI
	// the kernel's Landlock version it used, Failed the layer it could not
	// put in place (it then did no work). The drive refuses a reply that
	// lacks a required layer (requiredLayers). Checks are the findings of
	// a sandbox check or probe job ("name=ok" or "name=OPEN: …"), never
	// database content.
	Sandbox     []string
	LandlockABI int
	Failed      string
	Checks      []string
}

// Sandbox layers, as a worker reports them.
const (
	LayerRlimits    = "rlimits"      // RLIMIT_NOFILE, _FSIZE, _CPU, _CORE (and _DATA, always)
	LayerNoNewPrivs = "no_new_privs" // PR_SET_NO_NEW_PRIVS (Landlock and seccomp need it)
	LayerLandlock   = "landlock"     // files: the job's directory, its file read-only
	LayerSeccomp    = "seccomp"      // system calls: an allow-list
	LayerDumpable   = "non_dumpable_parent"
)

// SandboxError: a worker could not be fully sandboxed, or the drive itself
// is not hardened. The feature does not start (CheckSandbox), and a job's
// reply is refused (Run).
type SandboxError struct {
	Layers []string // what is missing
	Detail string
}

func (e *SandboxError) Error() string {
	s := e.Reason()
	if e.Detail != "" {
		s += " (" + e.Detail + ")"
	}
	return s
}

// Reason is the short form for the admin page: "sandbox unavailable: landlock".
func (e *SandboxError) Reason() string {
	return "sandbox unavailable: " + strings.Join(e.Layers, ", ")
}

// missingLayers is what a reply lacks of requiredLayers (and of the
// minimum Landlock ABI).
func missingLayers(r *Reply) []string {
	var out []string
	for _, l := range requiredLayers {
		if !slices.Contains(r.Sandbox, l) {
			out = append(out, l)
		} else if l == LayerLandlock && r.LandlockABI < minLandlockABI {
			out = append(out, fmt.Sprintf("landlock (ABI %d below %d)", r.LandlockABI, minLandlockABI))
		}
	}
	return out
}

// StepResult is one write step's outcome.
type StepResult struct {
	Columns         []string
	Rows            json.RawMessage // JSON array, as Reply.Rows
	Truncated       bool
	Changes         int64
	LastInsertRowID int64
}

// Grid is a page of rows; values are cut for display.
type Grid struct {
	Table      string
	Type       string
	Columns    []string
	KeyColumns []string
	Keys       json.RawMessage // JSON arrays, as Reply.Rows
	Rows       json.RawMessage
	Total      int64
	Truncated  bool
}

// Error codes.
const (
	CodeSQL      = "sql"
	CodeTimeout  = "timeout"
	CodeFull     = "full"
	CodeNotDB    = "notadb"
	CodeNoMemory = "nomem"
	CodeTooBig   = "toobig"
	CodeResult   = "result_too_large"
	CodeInvalid  = "invalid"
	CodeStale    = "stale"
	CodeNotFound = "not_found"
	CodeInternal = "internal"
	CodeSandbox  = "sandbox" // the worker could not narrow itself (Reply.Failed)
)

// Error is a job's failure; Index is the step or check it happened in (-1:
// none in particular).
type Error struct {
	Code  string
	Msg   string
	Index int
}

func (e *Error) Error() string { return e.Msg }

// errorOf turns an engine error into an Error.
func errorOf(err error, index int) *Error {
	var se *sqlitedb.SQLError
	var own *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &own):
		return own
	case errors.As(err, &se):
		return &Error{CodeSQL, se.Msg, index}
	case errors.Is(err, sqlitedb.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return &Error{CodeTimeout, "ran out of time", index}
	case errors.Is(err, sqlitedb.ErrFull):
		return &Error{CodeFull, "the database would grow past its size limit", index}
	case errors.Is(err, sqlitedb.ErrNotDatabase):
		return &Error{CodeNotDB, err.Error(), index}
	case errors.Is(err, sqlitedb.ErrNoMemory):
		return &Error{CodeNoMemory, err.Error(), index}
	case errors.Is(err, sqlitedb.ErrTooBig):
		return &Error{CodeTooBig, err.Error(), index}
	case errors.Is(err, sqlitedb.ErrResultTooLarge):
		return &Error{CodeResult, err.Error(), index}
	}
	return &Error{CodeInternal, err.Error(), index}
}

// Config is how the drive starts workers.
type Config struct {
	Exe         string        // default: this executable
	Dir         string        // the worker's TMPDIR (the private directory)
	WorkerBytes int64         // memory cap per worker
	Grace       time.Duration // after Job.Timeout, before the kill
	MaxReply    int64         // bytes the drive reads back from one worker
}

// Default worker size: see docs/databases.md, "Memory and time".
const DefaultWorkerBytes = 64 << 20

// Runner starts workers.
type Runner struct{ cfg Config }

// New makes a Runner.
func New(cfg Config) (*Runner, error) {
	if cfg.Exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("sqlexec: %w", err)
		}
		cfg.Exe = exe
	}
	if cfg.WorkerBytes <= 0 {
		cfg.WorkerBytes = DefaultWorkerBytes
	}
	if cfg.Grace <= 0 {
		cfg.Grace = time.Second
	}
	if cfg.MaxReply <= 0 {
		cfg.MaxReply = 32 << 20
	}
	return &Runner{cfg: cfg}, nil
}

// WorkerBytes is the memory cap of one worker.
func (r *Runner) WorkerBytes() int64 { return r.cfg.WorkerBytes }

const (
	childEnv  = "DRIVE_SQLEXEC_CHILD"
	bytesEnv  = "DRIVE_SQLEXEC_BYTES"
	removeEnv = "DRIVE_SQLEXEC_REMOVE" // tests (-tags sqlexec_testhooks only): sandbox layers to leave out
)

// readKind: jobs that open their file read-only (immutable: no journal,
// no lock), so it may sit outside the job's directory.
func readKind(kind string) bool {
	switch kind {
	case "validate", "write", "check":
		return false
	}
	return true
}

func inDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../") && rel != "."
}

// jobDir gives job its own directory (see Job.Dir), and a cleanup.
func (r *Runner) jobDir(job *Job) (*Job, func(), error) {
	j := *job
	done := func() {}
	switch {
	case j.Dir == "" && (readKind(j.Kind) || j.Path == ""):
		d, err := os.MkdirTemp(r.cfg.Dir, "job-")
		if err != nil {
			return nil, nil, fmt.Errorf("sqlexec: job directory: %w", err)
		}
		j.Dir, done = d, func() { _ = os.RemoveAll(d) }
	case j.Dir == "":
		j.Dir = filepath.Dir(j.Path)
	}
	j.Dir = filepath.Clean(j.Dir)
	if r.cfg.Dir != "" && j.Dir == filepath.Clean(r.cfg.Dir) {
		done()
		return nil, nil, errors.New("sqlexec: a job's directory can't be the shared private directory")
	}
	if j.Path != "" && !inDir(j.Dir, j.Path) && !readKind(j.Kind) {
		done()
		return nil, nil, fmt.Errorf("sqlexec: a %s job's file must be in its own directory", j.Kind)
	}
	if j.Path != "" && inDir(j.Dir, j.Path) {
		// The worker may read and write all of Dir: nothing may be there
		// but this job's file and its journal (never a cache of others).
		ents, err := os.ReadDir(j.Dir)
		if err != nil {
			done()
			return nil, nil, err
		}
		base := filepath.Base(j.Path)
		for _, e := range ents {
			switch e.Name() {
			case base, base + "-journal", base + "-wal", base + "-shm":
			default:
				done()
				return nil, nil, fmt.Errorf("sqlexec: the job's directory %s holds %q besides its file", j.Dir, e.Name())
			}
		}
	}
	return &j, done, nil
}

// Run does job in a new worker and waits for it. The worker is killed when
// ctx ends or job.Timeout (plus the grace) passes; that is a timeout error.
// A worker that does not report every layer of the sandbox (missingLayers)
// has its reply refused with a *SandboxError.
func (r *Runner) Run(ctx context.Context, job *Job) (*Reply, error) {
	if job.Timeout <= 0 {
		return nil, errors.New("sqlexec: a job needs a timeout")
	}
	job, cleanup, err := r.jobDir(job)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	wctx, cancel := context.WithTimeout(ctx, job.Timeout+r.cfg.Grace)
	defer cancel()
	cmd := exec.CommandContext(wctx, r.cfg.Exe)
	// Nothing of the drive's environment (credentials) reaches a worker.
	cmd.Env = []string{childEnv + "=1", bytesEnv + "=" + strconv.FormatInt(r.cfg.WorkerBytes, 10), "GOMAXPROCS=2", "TMPDIR=" + job.Dir}
	cmd.Env = append(cmd.Env, hookEnv()...)
	cmd.Dir = job.Dir
	cmd.SysProcAttr = childAttr()
	// The worker leads its own process group: the kill reaches all of it.
	cmd.Cancel = func() error { return killChild(cmd.Process) }
	cmd.WaitDelay = time.Second
	// The job's size by arithmetic, before encoding it (callers check the
	// expanded size before they build one: this is the backstop).
	if b := job.Bytes(); b > MaxJobBytes {
		return nil, &Error{CodeInvalid, fmt.Sprintf("the job is %d bytes, over the %d-byte limit", b, MaxJobBytes), -1}
	}
	job.MaxReply = r.cfg.MaxReply
	var in bytes.Buffer
	if err := gob.NewEncoder(&in).Encode(job); err != nil {
		return nil, err
	}
	cmd.Stdin = &in
	stderr := &tail{max: 4 << 10}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// fd 3: the worker's status (statusMemory, statusSandbox). Only the
	// pipes and this reach the worker; every other descriptor of the
	// drive is close-on-exec.
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer statusR.Close()
	cmd.ExtraFiles = []*os.File{statusW}
	err = cmd.Start()
	statusW.Close()
	if err != nil {
		return nil, fmt.Errorf("sqlexec: start worker: %w", err)
	}
	status := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(statusR, 16))
		status <- b
	}()
	var reply Reply
	// Framed (reply.go): every length is checked against the cap before
	// anything is allocated for it, and the reader never goes past the cap.
	derr := readReply(&io.LimitedReader{R: out, N: r.cfg.MaxReply}, r.cfg.MaxReply, &reply)
	overCap := errors.Is(derr, errOverCap)
	if derr != nil {
		// Past the cap, or not speaking the protocol: stop the worker now
		// rather than read on (the kill, not the context: a timeout stays
		// told apart).
		_ = cmd.Cancel()
	}
	werr := cmd.Wait()
	var st []byte
	select {
	case st = <-status:
	case <-time.After(time.Second):
	}
	if derr == nil {
		// Never use what a worker that is not fully sandboxed sent.
		if reply.Err != nil && reply.Err.Code == CodeSandbox {
			return nil, &SandboxError{Layers: []string{reply.Failed}, Detail: reply.Err.Msg}
		}
		if m := missingLayers(&reply); len(m) > 0 && !hookAcceptDegraded() {
			return nil, &SandboxError{Layers: m, Detail: fmt.Sprintf("the worker ran under %v", reply.Sandbox)}
		}
	}
	switch {
	case derr == nil && werr == nil:
		if testDecode != nil {
			testDecode(job, &reply)
		}
		if reply.Err != nil {
			return &reply, reply.Err
		}
		return &reply, nil
	case bytes.IndexByte(st, statusMemory) >= 0:
		return nil, &Error{CodeNoMemory, "the statement needed more memory than allowed", -1}
	case wctx.Err() != nil && ctx.Err() == nil:
		return nil, &Error{CodeTimeout, "ran out of time", -1}
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case overCap:
		return nil, &Error{CodeReply, fmt.Sprintf("the answer is over the reply size limit (%d bytes)", r.cfg.MaxReply), -1}
	case bytes.IndexByte(st, statusSandbox) >= 0:
		return nil, &SandboxError{Layers: []string{"unknown"}, Detail: strings.TrimSpace(stderr.String())}
	}
	return nil, fmt.Errorf("sqlexec: worker failed (%v, %v): %s", werr, derr, strings.TrimSpace(stderr.String()))
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.b) }

// ---- values ----

// Value is one SQL value crossing the pipe.
type Value struct {
	T byte // 0 null, 'i', 'f', 's', 'b' blob, 'z' blob size, 'c' cut text, 'x' text "Infinity"-like
	I int64
	F float64
	S string
	B []byte
}

// ValueOf converts a param or result value.
func ValueOf(v any) Value {
	switch x := v.(type) {
	case nil:
		return Value{}
	case int64:
		return Value{T: 'i', I: x}
	case int:
		return Value{T: 'i', I: int64(x)}
	case float64:
		return Value{T: 'f', F: x}
	case string:
		return Value{T: 's', S: x}
	case []byte:
		return Value{T: 'b', B: x}
	case sqlitedb.Blob:
		return Value{T: 'b', B: x}
	case sqlitedb.BlobSize:
		return Value{T: 'z', I: int64(x.Size)}
	case Cut:
		return Value{T: 'c', S: x.Text, I: int64(x.Length)}
	}
	return Value{T: 's', S: fmt.Sprint(v)}
}

// Cut is a text value cut for display, with its full length in bytes.
type Cut struct {
	Text   string
	Length int
}

// Param is v as a statement parameter.
func (v Value) Param() any {
	switch v.T {
	case 'i':
		return v.I
	case 'f':
		return v.F
	case 's':
		return v.S
	case 'b':
		if v.B == nil {
			return []byte{}
		}
		return v.B
	}
	return nil
}

// JSON is v as the API returns it: {"$blob": base64}, {"$blob_size": n},
// {"$text": …, "$length": n} for cut text.
func (v Value) JSON() any {
	switch v.T {
	case 'b':
		return sqlitedb.Blob(v.B)
	case 'z':
		return sqlitedb.BlobSize{Size: int(v.I)}
	case 'c':
		return map[string]any{"$text": v.S, "$length": v.I}
	}
	return v.Param()
}

// Values converts params.
func Values(m map[string]any) map[string]Value {
	out := make(map[string]Value, len(m))
	for k, v := range m {
		out[k] = ValueOf(v)
	}
	return out
}

func params(m map[string]Value) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v.Param()
	}
	return out
}
