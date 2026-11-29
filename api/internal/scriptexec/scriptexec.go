// Package scriptexec runs the drive's Lua scripts (docs/scripts.md). A
// script never runs in the drive's own process: every declaration read and
// every run happens in a worker process, the drive-api binary started again
// with DRIVE_SCRIPTEXEC_CHILD=1, narrowed by the same all-or-nothing sandbox
// as the SQL worker (internal/sqlexec: rlimits, no_new_privs, Landlock with
// an empty directory and no network, a seccomp allow-list) and held to a
// memory budget, a CPU limit and a wall deadline after which the drive kills
// its whole process group. Inside, the Lua state has no file, network, os,
// io, debug, package or chunk-loading functions at all.
//
// The worker reaches the drive only through host calls: it sends a framed
// request on its stdout and blocks until the drive answers on its stdin.
// The drive checks each call (Host) against the script's approved rights,
// counts and bounds it, and performs it in Go as the script's own service
// account. A worker that breaks the protocol in any way is killed and its
// run failed.
package scriptexec

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	// The zone database is in the binary: time.format's zones resolve in
	// a worker that can read no files.
	_ "time/tzdata"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
)

// API is the host API generation this drive serves (a declaration's
// `api`). Changes within it are additive.
const API = 1

// Method is one host call of API 1. The worker exposes exactly these names
// as Lua functions, in nested read-only tables by their dotted names
// (drive.nodes.get); the drive refuses any other name.
type Method struct {
	Name string
	// Write: it may change the drive (counted against MaxWrites).
	Write bool
	// Doc is the one-line description in the public guide.
	Doc string
}

// Methods is the host API, version 1: every operation of the table
// (internal/scriptapi) that the drive answers. A new operation is a row
// there and a handler in core; nothing here changes for the worker to
// expose it.
var Methods = func() []Method {
	var out []Method
	for _, o := range scriptapi.HostOps() {
		out = append(out, Method{Name: o.Name, Write: o.Class == scriptapi.Write, Doc: o.Doc})
	}
	return out
}()

// MethodByName finds a host method.
func MethodByName(name string) (Method, bool) {
	for _, m := range Methods {
		if m.Name == name {
			return m, true
		}
	}
	return Method{}, false
}

// Limits bound one run (or declaration read). Zero values take the
// defaults (DefaultLimits).
type Limits struct {
	// Timeout is the run's wall time; the worker is killed at Timeout +
	// the runner's grace. RLIMIT_CPU is 2 × Timeout + 2 s.
	Timeout time.Duration
	// CallTimeout bounds the drive's work on one host call.
	CallTimeout time.Duration
	// MaxCalls and MaxWrites: host calls in the run (all, and those that
	// may change the drive). Past either, the run fails (quota).
	MaxCalls, MaxWrites int
	// MaxLogLines and MaxLogBytes: log lines kept; the rest are counted.
	MaxLogLines, MaxLogBytes int
	// MaxFrame: the largest frame either side sends (a call's arguments,
	// a result). MaxTraffic: all the bytes the worker may send in a run.
	MaxFrame   int
	MaxTraffic int64
	// MaxResult: the run's return value, encoded.
	MaxResult int
}

// DefaultLimits are docs/scripts.md's "Limits".
func DefaultLimits() Limits {
	return Limits{Timeout: 30 * time.Second, CallTimeout: 10 * time.Second, MaxCalls: 500, MaxWrites: 100,
		MaxLogLines: 200, MaxLogBytes: 64 << 10, MaxFrame: 1 << 20, MaxTraffic: 8 << 20, MaxResult: 64 << 10}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.Timeout <= 0 {
		l.Timeout = d.Timeout
	}
	if l.CallTimeout <= 0 {
		l.CallTimeout = d.CallTimeout
	}
	if l.MaxCalls <= 0 {
		l.MaxCalls = d.MaxCalls
	}
	if l.MaxWrites <= 0 {
		l.MaxWrites = d.MaxWrites
	}
	if l.MaxLogLines <= 0 {
		l.MaxLogLines = d.MaxLogLines
	}
	if l.MaxLogBytes <= 0 {
		l.MaxLogBytes = d.MaxLogBytes
	}
	if l.MaxFrame <= 0 {
		l.MaxFrame = d.MaxFrame
	}
	if l.MaxTraffic <= 0 {
		l.MaxTraffic = d.MaxTraffic
	}
	if l.MaxResult <= 0 {
		l.MaxResult = d.MaxResult
	}
	return l
}

// Script limits enforced inside the Lua state (the process is the
// backstop for everything).
const (
	MaxSourceBytes      = 256 << 10 // one script file
	MaxDeclarationBytes = 64 << 10  // its declaration, as JSON
	MaxCallArgsBytes    = 256 << 10 // one host call's arguments, as JSON
	MaxValueDepth       = 32        // nesting of any value crossing the pipe
	MaxStringRep        = 1 << 20   // string.rep's result
	CallStackSize       = 200       // Lua call frames
	// RegistrySize: Lua value stack slots at start, of the main state and
	// of every coroutine (each has its own: 16 bytes a slot, allocated at
	// once). Small, so a coroutine costs ~16 KiB, not 256 KiB of memory
	// that counts against RLIMIT_DATA before it is ever touched (and so
	// before the resident-memory watchdog can see it).
	RegistrySize    = 1 << 10
	RegistryMaxSize = 256 << 10 // … and at most (it grows as needed)
	// MaxCoroutines: coroutines one run may create. Past it the run fails
	// with quota, even if the script catches the error.
	MaxCoroutines = 256
	MaxLogMessage = 1000 // characters of one log message
)

// Error codes of a failed run (ScriptError.Code) and of a refused host
// call (HostError.Code).
const (
	CodeLua         = "script_error"  // the script raised an error
	CodeFail        = "script_failed" // the script called std.fail
	CodeTimeout     = "timeout"
	CodeMemory      = "memory"
	CodeQuota       = "quota"
	CodeProtocol    = "protocol"
	CodeCrashed     = "crashed"
	CodeInvalid     = "invalid"
	CodeForbidden   = "forbidden"
	CodeNotFound    = "not_found"
	CodeConflict    = "conflict"
	CodeUnavailable = "unavailable"
	CodeStopped     = "stopped"
	// CodeDeclChanged: the run's reading of the declaration is not the
	// stored one (decl_shape.go): nothing of the script ran.
	CodeDeclChanged = "declaration_changed"
)

// ScriptError is how a run (or a declaration read) failed. Message and
// Trace come from the script and may name what the script's identity can
// read: they are shown to admins and the binding's managers, never to the
// person who clicked (they get Code and the run id).
type ScriptError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Line    int            `json:"line,omitempty"`
	Trace   string         `json:"trace,omitempty"`
	Fields  map[string]any `json:"fields,omitempty"` // std.fail's field problems
}

func (e *ScriptError) Error() string { return e.Code + ": " + e.Message }

// HostError is a refused or failed host call, raised in Lua as the table
// {code = …, message = …}.
type HostError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *HostError) Error() string { return e.Code + ": " + e.Message }

// SandboxError: a worker could not be fully sandboxed. Nothing it sent is
// used, and the feature must stay off (CheckSandbox).
type SandboxError struct {
	Layers []string
	Detail string
}

func (e *SandboxError) Error() string {
	s := "sandbox unavailable: " + strings.Join(e.Layers, ", ")
	if e.Detail != "" {
		s += " (" + e.Detail + ")"
	}
	return s
}

// Reason is the short form for the admin page.
func (e *SandboxError) Reason() string { return "sandbox unavailable: " + strings.Join(e.Layers, ", ") }

// LogLine is one line a script logged.
type LogLine struct {
	Level  string          `json:"level"`
	Msg    string          `json:"msg"`
	Fields json.RawMessage `json:"fields,omitempty"`
}

// Call is one host call as recorded on the run (never its argument values
// beyond the target).
type Call struct {
	Seq     int    `json:"seq"`
	Method  string `json:"method"`
	Target  string `json:"target,omitempty"`
	Outcome string `json:"outcome"` // ok | an error code
	MS      int64  `json:"ms"`
}

// cut shortens s to at most n bytes on a rune boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

var errProtocol = errors.New("protocol")

func protocolf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errProtocol}, args...)...)
}
