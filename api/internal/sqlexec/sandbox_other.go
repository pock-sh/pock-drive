//go:build !linux && !js && !windows

package sqlexec

import (
	"os"
	"runtime"
	"syscall"
)

// Sandboxed is false outside Linux: no Landlock or seccomp, only resource
// limits. The drive is only deployed on Linux; cmd/drive-api starts the
// feature elsewhere only with DRIVE_DATABASES_DEV_UNSANDBOXED=1 (local
// development), and says so (docs/databases.md, "The worker sandbox").
const Sandboxed = false

var requiredLayers = []string{LayerRlimits}

const minLandlockABI = 0

// childAttr: the worker gets its own session and process group.
// (No parent-death signal outside Linux: the stdin pipe closing ends a
// worker that is still reading its job; one past that ends at its CPU
// limit or deadline.)
func childAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// HardenParent is Linux only.
func HardenParent() error { return nil }

func parentHardened() error { return nil }

// PreferOOMKill is Linux only.
func PreferOOMKill() error { return nil }

// limitData is Linux only (macOS does not enforce RLIMIT_DATA); elsewhere
// the SQLite heap limit, the Go memory limit and the watchdog still apply.
func limitData(int64) (int64, error) { return 0, nil }

type layerError struct {
	layer string
	err   error
}

func (e *layerError) Error() string { return e.layer + ": " + e.err.Error() }

// sandbox: resource limits only outside Linux (no seccomp or Landlock).
func sandbox(job *Job) ([]string, int, error) {
	if hookRemoved(LayerRlimits) {
		return nil, 0, nil
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: 32, Max: 32}); err != nil {
		return nil, 0, &layerError{LayerRlimits, err}
	}
	cpu := uint64(job.Timeout.Seconds())*2 + 3
	if err := syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: cpu, Max: cpu}); err != nil {
		return nil, 0, &layerError{LayerRlimits, err}
	}
	return []string{LayerRlimits}, 0, nil
}

// sandboxChecks: only the descriptor limit can be checked here.
func sandboxChecks(job *Job) []string {
	var held []int
	var err error
	for len(held) < 64 && err == nil {
		var f int
		if f, err = syscall.Open(job.Dir, syscall.O_RDONLY, 0); err == nil {
			held = append(held, f)
		}
	}
	for _, f := range held {
		syscall.Close(f)
	}
	if err == syscall.EMFILE {
		return []string{LayerRlimits + ":nofile=ok"}
	}
	return []string{LayerRlimits + ":nofile=OPEN: no descriptor limit"}
}

// rss: the peak stands in for the current resident set (macOS resets it
// at exec; it only grows, which is what the watchdog needs).
func rss() int64 { return peakRSS() }

func peakRSS() int64 {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss) // bytes on macOS
	}
	return int64(ru.Maxrss) << 10
}

func killChild(p *os.Process) error { return syscall.Kill(-p.Pid, syscall.SIGKILL) }
