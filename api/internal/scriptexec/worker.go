//go:build !js

package scriptexec

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

const (
	childEnv = "DRIVE_SCRIPTEXEC_CHILD"
	bytesEnv = "DRIVE_SCRIPTEXEC_BYTES"
)

// DefaultWorkerBytes is one script worker's memory budget (overview R24:
// 32 MiB, scripts' own two slots).
const DefaultWorkerBytes = 32 << 20

// DataLimit is a worker's RLIMIT_DATA (Linux) for a budget: its hard
// memory cap (192 MiB by default), set far enough above the budget that
// the watchdog, which holds resident memory to the budget every 5 ms,
// acts first. budget + 64 MiB was tried (review L5) and is too tight: the
// Go runtime then hits the limit inside its garbage collector and dies of
// a segmentation fault instead of the watchdog stopping it cleanly.
func DataLimit(budget int64) int64 { return 2*budget + 128<<20 }

// maxJobBytes caps the job frame: the source, its ctx, and the rest.
const maxJobBytes = MaxSourceBytes + 2<<20

// Main makes this process a script worker if it was started as one (it
// then never returns). Call it first thing in main, and in TestMain of any
// test binary that runs scripts.
func Main() {
	if os.Getenv(childEnv) != "1" {
		return
	}
	os.Exit(work(os.Stdin, os.Stdout))
}

// exitWorker ends the worker at once (the drive closed the pipe, or sent
// something a worker can't use).
var exitWorker = func(code int) { os.Exit(code) }

func work(in io.Reader, out io.Writer) int {
	status := os.NewFile(3, "status")
	total, _ := strconv.ParseInt(os.Getenv(bytesEnv), 10, 64)
	if total <= 0 {
		total = DefaultWorkerBytes
	}
	// Go's heap gets half the budget (it collects harder near it), the
	// watchdog stops the worker past the budget of resident memory, and the
	// data segment (Linux) is the hard cap (DataLimit). See
	// docs/scripts.md, "Memory".
	_ = sqlexec.PreferOOMKill() // best effort; TestWorkerPrefersOOMKill
	_, limErr := sqlexec.LimitData(DataLimit(total))
	if limErr == nil {
		debug.SetMemoryLimit(total / 2)
		if !sqlexec.HookRemoved("watchdog") {
			go sqlexec.Watchdog(total, status)
		}
	}
	budget := int64(maxJobBytes + 4)
	b, err := readFrame(in, maxJobBytes, &budget)
	if err != nil {
		fmt.Fprintln(os.Stderr, "scriptexec: job:", err)
		return 2
	}
	var j job
	if err := json.Unmarshal(b, &j); err != nil {
		fmt.Fprintln(os.Stderr, "scriptexec: job:", err)
		return 2
	}
	lim := j.Limits.withDefaults()
	hello := fromWorker{T: "hello"}
	if limErr != nil {
		sqlexec.WriteStatus(status, sqlexec.StatusSandbox)
		hello.Failed = sqlexec.LayerRlimits
		_ = writeFrame(out, hello, lim.MaxFrame)
		return 2
	}
	// All of the sandbox or nothing: the worker's directory is empty and
	// its own (the drive made it); nothing of the job is run before this.
	dir, _ := os.Getwd()
	layers, abi, failed, err := sqlexec.Narrow(sqlexec.NarrowProfile{Dir: dir, Timeout: j.Timeout, FileBytes: 1 << 20})
	hello.Layers, hello.ABI, hello.Failed = layers, abi, failed
	if err != nil {
		fmt.Fprintln(os.Stderr, "scriptexec: sandbox:", err)
		sqlexec.WriteStatus(status, sqlexec.StatusSandbox)
		if hello.Failed == "" {
			hello.Failed = "unknown"
		}
		_ = writeFrame(out, hello, lim.MaxFrame)
		return 2
	}
	if err := writeFrame(out, hello, lim.MaxFrame); err != nil {
		return 2
	}
	done := fromWorker{T: "done"}
	switch j.Kind {
	case KindCheck:
		done.Checks = sqlexec.NarrowChecks(dir, j.Canary)
	case kindEnv:
		var names []string
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			names = append(names, k)
		}
		sort.Strings(names)
		done.Checks = names
	case KindDeclare, KindRun:
		ctx, cancel := context.WithTimeout(context.Background(), j.Timeout)
		defer cancel()
		var conn hostConn
		if j.Kind == KindRun {
			conn = &pipeConn{in: in, out: out, max: lim.MaxFrame}
		}
		v := newVM(ctx, j.Seed, conn)
		if se := v.load(j.Source, j.Chunk); se != nil {
			done.Err = se
		} else if shape, err := v.shape(); err != nil {
			done.Err = &ScriptError{Code: CodeInvalid, Message: "declaration: " + err.Error()}
		} else if j.Kind == KindDeclare {
			done.V, done.Err = v.declaration()
			done.Shape = shape
		} else if shape != j.Shape {
			// What would run is not what was approved (review of #139,
			// item 1): nothing of it runs.
			done.Err = &ScriptError{Code: CodeDeclChanged, Message: "the script read differently in this run than when its version was read: nothing of it ran"}
		} else {
			done.V, done.Err = v.call(j.EntryKind, j.Entry, j.Ctx, lim.MaxResult)
		}
		v.L.Close()
	default:
		done.Err = &ScriptError{Code: CodeInvalid, Message: "unknown job kind"}
	}
	done.PeakRSS = sqlexec.PeakRSS()
	if err := writeFrame(out, done, lim.MaxFrame); err != nil {
		// Too large to send: say so in a frame that fits.
		_ = writeFrame(out, fromWorker{T: "done", Err: &ScriptError{Code: CodeInvalid, Message: "the answer is too large"}}, lim.MaxFrame)
	}
	return 0
}

// kindEnv: a job that reports the names in the worker's environment (the
// test that nothing of the drive's reaches a worker).
const kindEnv = "test-env"

// pipeConn is the worker side of host calls.
type pipeConn struct {
	in     io.Reader
	out    io.Writer
	max    int
	nextID int
}

func (p *pipeConn) call(method string, args json.RawMessage) (json.RawMessage, *HostError, error) {
	p.nextID++
	if err := writeFrame(p.out, fromWorker{T: "call", ID: p.nextID, M: method, A: args}, p.max); err != nil {
		return nil, nil, err
	}
	budget := int64(p.max + 4)
	b, err := readFrame(p.in, p.max, &budget)
	if err != nil {
		return nil, nil, err
	}
	var r toWorker
	if err := json.Unmarshal(b, &r); err != nil || r.ID != p.nextID {
		return nil, nil, protocolf("bad answer")
	}
	if r.Err != nil {
		return nil, r.Err, nil
	}
	return r.V, nil, nil
}

func (p *pipeConn) log(level, msg string, fields json.RawMessage) {
	if err := writeFrame(p.out, fromWorker{T: "log", Level: level, Msg: msg, F: fields}, p.max); err != nil {
		exitWorker(4)
	}
}
