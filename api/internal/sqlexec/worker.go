//go:build !js

package sqlexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// Main makes this process a worker if it was started as one (it then never
// returns). Call it first thing in main, and in TestMain of any test
// binary that runs SQL jobs.
func Main() {
	if os.Getenv(childEnv) != "1" {
		return
	}
	os.Exit(work(os.Stdin, os.Stdout))
}

// shares splits a worker's memory budget (WorkerBytes, resident memory,
// which the watchdog holds it to): SQLite's hard heap limit (3/8; an
// allocation past it is SQLITE_NOMEM), its soft limit (1/4; past it SQLite
// first gives back cache), and the Go runtime's limit (1/2: Go's own heap,
// the decoded job and the reply; SQLite's memory is outside it). data is
// RLIMIT_DATA on Linux, a backstop on writable virtual memory far enough
// above the budget that the watchdog always acts first: the Go runtime and
// the SQLite allocator map about 70 MiB before doing anything (measured on
// linux/arm64), most of it never resident.
func shares(total int64) (hard, soft, golimit, data int64) {
	return total * 3 / 8, total / 4, total / 2, DataLimit(total)
}

// DataLimit is a SQL worker's RLIMIT_DATA (Linux) for a budget: its hard
// memory cap (256 MiB at the default 64 MiB budget).
func DataLimit(budget int64) int64 { return 2*budget + 128<<20 }

// Status bytes a worker writes on fd 3 (ExtraFiles[0]): the drive reads
// them instead of guessing from stderr.
const (
	statusMemory  = 'M' // over its memory budget: it stops itself
	statusSandbox = 'S' // could not narrow itself: it stops
)

func work(in io.Reader, out io.Writer) int {
	status := os.NewFile(3, "status")
	total, _ := strconv.ParseInt(os.Getenv(bytesEnv), 10, 64)
	if total <= 0 {
		total = DefaultWorkerBytes
	}
	hard, soft, golimit, data := shares(total)
	_ = PreferOOMKill() // best effort; CI's sandbox job checks it holds
	reply := &Reply{}
	data, limErr := limitData(data)
	if limErr == nil {
		limErr = sqlitedb.SetHeapLimit(hard, soft)
	}
	if limErr == nil {
		debug.SetMemoryLimit(golimit)
		reply.HeapLimit, reply.GoLimit, reply.DataLimit = sqlitedb.HeapLimit(), golimit, data
		if !hookRemoved("watchdog") {
			go watchdog(total, status)
		}
	}
	var job Job
	if err := gob.NewDecoder(io.LimitReader(in, 64<<20)).Decode(&job); err != nil {
		fmt.Fprintln(os.Stderr, "sqlexec: job:", err)
		return 2
	}
	// Memory limits are part of the sandbox (the rlimits layer): refused,
	// the worker says so like any other layer, so the drive's off-reason
	// names it.
	if limErr != nil {
		fmt.Fprintln(os.Stderr, "sqlexec: limits:", limErr)
		writeStatus(status, statusSandbox)
		reply.Err = &Error{CodeSandbox, LayerRlimits + ": " + limErr.Error(), -1}
		reply.Failed = LayerRlimits
		_ = sendReply(out, reply)
		return 2
	}
	// All of the sandbox or no work: a layer that can't be put in place
	// is reported (Reply.Failed) and the job is not run.
	on, abi, err := sandbox(&job)
	reply.Sandbox, reply.LandlockABI = on, abi
	if err != nil {
		fmt.Fprintln(os.Stderr, "sqlexec: sandbox:", err)
		writeStatus(status, statusSandbox)
		reply.Err = &Error{CodeSandbox, err.Error(), -1}
		if le, ok := err.(*layerError); ok {
			reply.Failed = le.layer
		}
		_ = sendReply(out, reply)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), job.Timeout)
	defer cancel()
	if e := do(ctx, &job, reply); e != nil {
		*reply = Reply{Err: e, HeapLimit: reply.HeapLimit, GoLimit: reply.GoLimit, DataLimit: reply.DataLimit, Sandbox: on, LandlockABI: abi}
	}
	if job.Kind == kindFlood {
		flood(out, reply, job.Grid)
		return 0
	}
	// The answer as final JSON bytes under the reply cap (reply.go).
	if reply.Err == nil {
		if e := render(&job, reply); e != nil {
			*reply = Reply{Err: e, HeapLimit: reply.HeapLimit, GoLimit: reply.GoLimit, DataLimit: reply.DataLimit, Sandbox: on, LandlockABI: abi}
		}
	}
	reply.PeakSQLite, reply.PeakRSS = sqlitedb.MemoryHighwater(), peakRSS()
	if err := sendReply(out, reply); err != nil {
		fmt.Fprintln(os.Stderr, "sqlexec: reply:", err)
		return 2
	}
	return 0
}

var statusOnce sync.Once

func writeStatus(f *os.File, b byte) {
	statusOnce.Do(func() { _, _ = f.Write([]byte{b}) })
}

// watchdog holds the worker to its budget of resident memory: past it the
// worker says so on the status pipe and exits. Every allocation that could
// get there fast is bounded on its own (SQLite's heap limit, the result
// limit, the job size), so growth past the budget is caught in steps of a
// few MiB, long before RLIMIT_DATA (twice the budget) would make the Go
// runtime fail an allocation and crash.
func watchdog(total int64, status *os.File) {
	t := time.NewTicker(5 * time.Millisecond)
	for range t.C {
		if r := rss(); r > total {
			writeStatus(status, statusMemory)
			fmt.Fprintf(os.Stderr, "sqlexec: resident memory %d over the budget %d\n", r, total)
			os.Exit(3)
		}
	}
}

// Test hooks: a job that hangs outside SQLite (the kill test), and one
// that reports the worker's environment (nothing of the drive's leaks).
const (
	kindSleep = "test-sleep"
	kindEnv   = "test-env"
	kindProbe = "test-probe" // what a hostile worker could reach (Checks: findings)
	kindGrow  = "test-grow"  // Go memory grows past the budget (the watchdog)
	// kindFlood: a worker that breaks the reply protocol, claiming an
	// answer of Grid.Offset bytes (and a header of Grid.Limit, if set) and
	// streaming bytes until it is stopped (the reply cap).
	kindFlood = "test-flood"
)

func flood(out io.Writer, r *Reply, g GridIn) {
	r.OutLen = g.Offset
	var meta bytes.Buffer
	_ = gob.NewEncoder(&meta).Encode(r)
	n := uint32(meta.Len())
	if g.Limit > 0 {
		n = uint32(g.Limit)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], n)
	_, _ = out.Write(hdr[:])
	_, _ = out.Write(meta.Bytes())
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for {
		if _, err := out.Write(chunk); err != nil {
			return
		}
	}
}

func do(ctx context.Context, job *Job, r *Reply) *Error {
	switch job.Kind {
	case kindSleep:
		time.Sleep(time.Hour)
	case kindEnv:
		r.Checks = os.Environ()
	case kindProbe:
		r.Checks = probe(job)
	case kindCheck:
		r.Checks = sandboxChecks(job)
	case kindGrow:
		var keep [][]byte
		for i := 0; i < 1<<12; i++ {
			b := make([]byte, 1<<20)
			for j := range b {
				b[j] = byte(j)
			}
			keep = append(keep, b)
		}
		r.UserVersion = int64(len(keep))
	case "validate":
		return validate(ctx, job)
	case "info":
		db, e := open(ctx, job, sqlitedb.Read, false)
		if e != nil {
			return e
		}
		defer db.Close()
		var err error
		if r.Tables, err = introspect(ctx, db, true); err != nil {
			return errorOf(err, -1)
		}
		v, err := db.Select(ctx, "SELECT * FROM pragma_user_version, pragma_application_id")
		if err != nil {
			return errorOf(err, -1)
		}
		if len(v.Rows) == 1 {
			r.UserVersion, _ = v.Rows[0][0].(int64)
			r.ApplicationID, _ = v.Rows[0][1].(int64)
		}
	case "query":
		db, e := open(ctx, job, sqlitedb.Read, false)
		if e != nil {
			return e
		}
		defer db.Close()
		db.SetJSONRows(true)
		res, err := db.Query(ctx, job.SQL, params(job.Params), job.Blobs)
		if err != nil {
			return errorOf(err, -1)
		}
		r.Columns, r.Rows, r.Truncated = res.Columns, res.JSON, res.Truncated
	case "rows":
		db, e := open(ctx, job, sqlitedb.Read, false)
		if e != nil {
			return e
		}
		defer db.Close()
		g, err := grid(ctx, db, job.Grid)
		if err != nil {
			return errorOf(err, -1)
		}
		r.Grid = g
	case "write":
		steps, e := write(ctx, job)
		if e != nil {
			return e
		}
		r.Steps = steps
		return check(ctx, job)
	case "check":
		return check(ctx, job)
	default:
		return &Error{CodeInternal, "unknown job " + job.Kind, -1}
	}
	return nil
}

func open(ctx context.Context, job *Job, mode sqlitedb.Mode, create bool) (*sqlitedb.DB, *Error) {
	db, err := sqlitedb.Open(ctx, job.Path, mode, job.Limits, create)
	if err != nil {
		return nil, errorOf(err, -1)
	}
	return db, nil
}

// validate normalises a downloaded version once (a WAL-mode file becomes a
// rollback-journal one; only this copy) and wants quick_check to pass.
func validate(ctx context.Context, job *Job) *Error {
	db, e := open(ctx, job, sqlitedb.Write, false)
	if e != nil {
		return e
	}
	err := db.QuickCheck(ctx)
	db.Close()
	_ = os.Remove(job.Path + "-journal")
	return errorOf(err, -1)
}

// write runs the steps in one transaction, commits and checks the result.
func write(ctx context.Context, job *Job) ([]StepResult, *Error) {
	db, e := open(ctx, job, job.Mode, job.Create)
	if e != nil {
		return nil, e
	}
	defer db.Close()
	if job.Create {
		if err := db.Init(ctx); err != nil {
			return nil, errorOf(err, -1)
		}
	}
	if err := db.Begin(ctx); err != nil {
		return nil, errorOf(err, -1)
	}
	db.SetJSONRows(true)
	var tables []Table
	budget := job.Limits.MaxResultBytes
	out := make([]StepResult, 0, len(job.Steps))
	for i, st := range job.Steps {
		q, args := st.SQL, params(st.Params)
		if st.Stmt > 0 && st.Stmt <= len(job.Statements) {
			q = job.Statements[st.Stmt-1]
		}
		if st.Edit != nil {
			if tables == nil {
				var err error
				if tables, err = introspect(ctx, db, false); err != nil {
					return nil, errorOf(err, -1)
				}
			}
			var err error
			q, args, err = EditSQL(tables, st.Edit.Op, st.Edit.Table, params(st.Edit.Key), params(st.Edit.Values))
			if err != nil {
				return nil, &Error{CodeInvalid, err.Error(), i}
			}
		}
		if job.Limits.MaxResultBytes > 0 {
			db.SetMaxResultBytes(max(budget, 1))
		}
		res, err := db.Exec(ctx, q, args)
		if err != nil {
			return nil, errorOf(err, i)
		}
		budget -= res.Bytes
		if st.Edit != nil && st.Edit.Op != "insert" && res.Count != 1 {
			return nil, &Error{CodeStale, "that row is no longer there; reload", i}
		}
		var rows json.RawMessage
		if res.Count > 0 {
			rows = res.JSON
		}
		out = append(out, StepResult{Columns: res.Columns, Rows: rows, Truncated: res.Truncated,
			Changes: res.Changes, LastInsertRowID: res.LastInsertRowID})
	}
	if err := db.Commit(ctx); err != nil {
		// Deferred foreign keys are checked here.
		return nil, errorOf(err, -1)
	}
	if err := db.QuickCheck(ctx); err != nil {
		return nil, errorOf(err, -1)
	}
	if err := db.Close(); err != nil {
		return nil, errorOf(err, -1)
	}
	if !sqlitedb.IsSQLite(job.Path) {
		return nil, &Error{CodeNotDB, "the result isn't a valid SQLite database", -1}
	}
	return out, nil
}

// check compiles statements against the file as a write would run them
// (the authorizer included), without running them.
func check(ctx context.Context, job *Job) *Error {
	if len(job.Check) == 0 {
		return nil
	}
	db, e := open(ctx, job, sqlitedb.Write, false)
	if e != nil {
		return e
	}
	defer db.Close()
	if err := db.Begin(ctx); err != nil {
		return errorOf(err, -1)
	}
	for i, q := range job.Check {
		if err := db.Check(ctx, q); err != nil {
			return errorOf(err, i)
		}
	}
	return nil
}
