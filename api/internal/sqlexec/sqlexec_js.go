//go:build js

package sqlexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

const (
	kindCheck = "sandbox-check"
	kindEnv   = "env-names"
	kindProbe = "sandbox-probe"
)

const (
	LayerRlimits    = "rlimits"
	LayerNoNewPrivs = "no_new_privs"
	LayerLandlock   = "landlock"
	LayerSeccomp    = "seccomp"
	LayerDumpable   = "non_dumpable_parent"
)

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
	CodeSandbox  = "sandbox"
)

const (
	DefaultWorkerBytes = 64 << 20
	StatusMemory  byte = 1
	StatusSandbox byte = 2
)

type Job struct {
	Kind       string
	Path       string
	Dir        string
	Mode       sqlitedb.Mode
	Create     bool
	Limits     sqlitedb.Limits
	Timeout    time.Duration
	SQL        string
	Params     map[string]Value
	Blobs      sqlitedb.Blobs
	Grid       GridIn
	Steps      []Step
	Statements []string
	Plan       *ResultPlan
	Check      []string
	MaxReply   int64
}

type Step struct {
	SQL    string
	Stmt   int
	Params map[string]Value
	Edit   *Edit
}

type Edit struct {
	Op, Table   string
	Key, Values map[string]Value
}

type GridIn struct {
	Table, OrderBy string
	Desc           bool
	Offset, Limit  int
}

type StepResult struct {
	Columns         []string
	Rows            json.RawMessage
	Truncated       bool
	Changes         int64
	LastInsertRowID int64
}

type Grid struct {
	Table      string
	Type       string
	Columns    []string
	KeyColumns []string
	Keys       json.RawMessage
	Rows       json.RawMessage
	Total      int64
	Truncated  bool
}

type Reply struct {
	Err                           *Error
	HeapLimit, GoLimit, DataLimit int64
	PeakSQLite, PeakRSS           int64
	Out                           json.RawMessage
	Stored                        json.RawMessage
	Store                         byte
	Changes                       int64
	UserVersion, ApplicationID    int64
	OutLen, StoredLen             int
	Tables                        []Table
	Columns                       []string
	Rows                          json.RawMessage
	Truncated                     bool
	Grid                          *Grid
	Steps                         []StepResult
	Sandbox                       []string
	LandlockABI                   int
	Failed                        string
	Checks                        []string
}

type SandboxState struct {
	Layers      []string
	LandlockABI int
}

type SandboxError struct {
	Layers []string
	Detail string
}

func (e *SandboxError) Error() string  { return e.Reason() }
func (e *SandboxError) Reason() string { return "sandbox unavailable: " + strings.Join(e.Layers, ", ") }

type Error struct {
	Code  string
	Msg   string
	Index int
}

func (e *Error) Error() string { return e.Msg }

type Config struct {
	Exe         string
	Dir         string
	WorkerBytes int64
	Grace       time.Duration
	MaxReply    int64
}

type Runner struct{ cfg Config }

type Value struct {
	T byte
	I int64
	F float64
	S string
	B []byte
}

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

type Cut struct {
	Text   string
	Length int
}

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

func Values(m map[string]any) map[string]Value {
	out := make(map[string]Value, len(m))
	for k, v := range m {
		out[k] = ValueOf(v)
	}
	return out
}

type NarrowProfile struct {
	Dir         string
	ReadFile    string
	MemoryBytes int64
	CPUSeconds  int64
}

func Main() {}
func New(cfg Config) (*Runner, error) {
	return &Runner{cfg: cfg}, nil
}
func (r *Runner) WorkerBytes() int64 { return r.cfg.WorkerBytes }
func (r *Runner) Run(_ context.Context, _ *Job) (*Reply, error) {
	return nil, errors.New("sqlexec unavailable in browser wasm")
}
func (r *Runner) CheckSandbox(_ context.Context) (*SandboxState, error) {
	return nil, &SandboxError{Layers: []string{"browser-wasm"}}
}
func HardenParent() error                                   { return nil }
func ParentHardened() error                                 { return nil }
func PreferOOMKill()                                        {}
func PeakRSS() int64                                        { return 0 }
func LimitData(n int64) (int64, error)                      { return n, nil }
func Watchdog(_ int64, _ *os.File)                          {}
func WriteStatus(_ *os.File, _ byte)                        {}
func MissingLayers(_ []string, _ int) []string              { return nil }
func HookEnv() []string                                     { return nil }
func HookRemoved(_ string) bool                             { return false }
func HookAcceptDegraded() bool                              { return false }
func Narrow(_ NarrowProfile) ([]string, int, string, error) { return nil, 0, "browser-wasm", nil }
func NarrowChecks(_, _ string) []string                     { return nil }
