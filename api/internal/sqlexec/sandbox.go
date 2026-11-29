//go:build !js

package sqlexec

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// kindCheck is the start-up check's job (CheckSandbox): the worker reports
// its layers and tries, from inside them, what each layer must stop.
const kindCheck = "sandbox-check"

// SandboxState is what CheckSandbox found in force.
type SandboxState struct {
	Layers      []string
	LandlockABI int
}

// CheckSandbox is the feature's start-up check (docs/databases.md, "The
// worker sandbox"): it checks the drive's own hardening (non-dumpable, on
// Linux), then launches a real worker that reports its layers and tries,
// from inside them, to read a file next to its job (Landlock), make a
// socket and signal the drive (seccomp), hold more descriptors than its
// limit (rlimits), and reads its own NoNewPrivs and Seccomp state. Anything
// missing is a *SandboxError naming the layers: the feature must then stay
// off. Call it after HardenParent.
func (r *Runner) CheckSandbox(ctx context.Context) (*SandboxState, error) {
	if err := parentHardened(); err != nil {
		return nil, &SandboxError{Layers: []string{LayerDumpable}, Detail: err.Error()}
	}
	canaryDir, err := os.MkdirTemp(r.cfg.Dir, "check-canary-")
	if err != nil {
		return nil, fmt.Errorf("sqlexec: sandbox check: %w", err)
	}
	defer os.RemoveAll(canaryDir)
	canary := filepath.Join(canaryDir, "other.sqlite")
	if err := os.WriteFile(canary, []byte("SQLite format 3\x00 another database"), 0o600); err != nil {
		return nil, fmt.Errorf("sqlexec: sandbox check: %w", err)
	}
	rep, err := r.Run(ctx, &Job{Kind: kindCheck, SQL: canary, Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	if len(rep.Checks) == 0 {
		return nil, &SandboxError{Layers: []string{"unknown"}, Detail: "the check worker reported nothing"}
	}
	var missing, bad []string
	for _, f := range rep.Checks {
		name, val, _ := strings.Cut(f, "=")
		if val == "ok" {
			continue
		}
		layer, _, _ := strings.Cut(name, ":")
		if !slices.Contains(missing, layer) {
			missing = append(missing, layer)
		}
		bad = append(bad, f)
	}
	if len(missing) > 0 {
		return nil, &SandboxError{Layers: missing, Detail: strings.Join(bad, "; ")}
	}
	return &SandboxState{Layers: rep.Sandbox, LandlockABI: rep.LandlockABI}, nil
}
