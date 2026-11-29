//go:build !js

package sqlexec

import (
	"os"
	"syscall"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// This file lends the SQL worker's sandbox to the drive's other sandboxed
// worker, the Lua script worker (internal/scriptexec). It adds no layer and
// changes none: every function here calls the reviewed code above
// unchanged, with a job that has no file of its own, so the script worker
// runs under exactly the SQL profile with an empty job directory
// (docs/scripts.md, "Where scripts run"). It is the minimum of the sandbox
// refactor (overview §7 item 13) the script runtime needs; moving the
// sandbox into its own package with profiles (PR A/B) is still to come.

// NarrowProfile is what a worker without a database file is narrowed to:
// Dir is its own (empty) directory, the only one Landlock lets it reach;
// Timeout sets RLIMIT_CPU (2 × Timeout + 2 s) as for a SQL job; FileBytes
// caps RLIMIT_FSIZE (0: the SQL default).
type NarrowProfile struct {
	Dir       string
	Timeout   time.Duration
	FileBytes int64
}

// Narrow puts every sandbox layer of this platform in place on the calling
// worker process, or none and an error naming the layer (as a SQL worker
// would: all or nothing). It returns the layers in force and the Landlock
// ABI used. Call it in the worker, after reading the job and before running
// anything from it.
func Narrow(p NarrowProfile) (layers []string, abi int, failed string, err error) {
	on, abi, err := sandbox(&Job{Dir: p.Dir, Timeout: p.Timeout, Limits: limitsOf(p.FileBytes)})
	if le, ok := err.(*layerError); ok {
		failed = le.layer
	}
	return on, abi, failed, err
}

// LimitData sets RLIMIT_DATA (Linux; elsewhere a no-op returning 0).
func LimitData(n int64) (int64, error) { return limitData(n) }

// Watchdog holds the calling worker to total bytes of resident memory: past
// it, it writes the memory status byte on status and exits (3).
func Watchdog(total int64, status *os.File) { watchdog(total, status) }

// WriteStatus writes a worker status byte once: 'M' (memory) or 'S'
// (sandbox).
func WriteStatus(f *os.File, b byte) { writeStatus(f, b) }

// Status bytes (see worker.go).
const (
	StatusMemory  = statusMemory
	StatusSandbox = statusSandbox
)

// PeakRSS is the calling worker's peak resident set in bytes (0: unknown).
func PeakRSS() int64 { return peakRSS() }

// RSS is the calling worker's resident set now (the peak outside Linux).
func RSS() int64 { return rss() }

// MissingLayers is what a worker that reported layers and abi lacks of this
// platform's required layers (and minimum Landlock ABI); empty when fully
// sandboxed.
func MissingLayers(layers []string, abi int) []string {
	return missingLayers(&Reply{Sandbox: layers, LandlockABI: abi})
}

// ChildAttr is the process attributes every worker starts with (own
// session and process group; on Linux, killed when the drive dies).
func ChildAttr() *syscall.SysProcAttr { return childAttr() }

// HookEnv is what a worker's environment carries for the test hooks
// (nothing in a release build).
func HookEnv() []string { return hookEnv() }

// HookRemoved reports whether a test took layer away (never in a release
// build).
func HookRemoved(layer string) bool { return hookRemoved(layer) }

// HookAcceptDegraded reports whether a test reads a degraded worker's
// answer (never in a release build).
func HookAcceptDegraded() bool { return hookAcceptDegraded() }

// ParentHardened checks HardenParent held (Linux; nil elsewhere).
func ParentHardened() error { return parentHardened() }

// NarrowChecks runs the start-up checks of the sandbox from inside a
// narrowed worker: canary is a file beside dir the worker must not read.
// Each finding is "layer:what=ok" or "layer:what=OPEN: …".
func NarrowChecks(dir, canary string) []string {
	return sandboxChecks(&Job{Dir: dir, SQL: canary})
}

func limitsOf(fileBytes int64) (l sqlitedb.Limits) {
	l.MaxBytes = fileBytes
	return l
}
