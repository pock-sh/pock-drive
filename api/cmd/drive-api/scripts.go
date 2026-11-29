package main

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// openScripts starts the scripts feature, or returns nil and why it stays
// off. As with databases, the worker sandbox is all or nothing: on Linux a
// real worker must show every layer before the feature starts; elsewhere
// (never production) it runs only with DRIVE_SCRIPTS_DEV_UNSANDBOXED=1.
func openScripts(ctx context.Context, c config.ScriptsConfig, log *slog.Logger) (*core.Scripts, string) {
	if !c.On {
		return nil, ""
	}
	if !sqlexec.Sandboxed && !c.DevUnsandboxed {
		why := "sandbox unavailable: no Landlock or seccomp on " + runtime.GOOS
		log.Error("SCRIPTS DISABLED: " + why + "; DRIVE_SCRIPTS_DEV_UNSANDBOXED=1 runs them unsandboxed for local development")
		return nil, "disabled: " + why
	}
	r, err := scriptexec.New(scriptexec.Config{Dir: c.TempDir, WorkerBytes: c.WorkerBytes})
	if err != nil {
		log.Error("SCRIPTS DISABLED: the runner could not start", "err", err)
		return nil, "disabled: could not start (see the API log)"
	}
	if sqlexec.Sandboxed {
		// The drive's own process must be non-dumpable before any worker
		// starts (the databases feature does this too, but scripts may be
		// on without it).
		if err := sqlexec.HardenParent(); err != nil {
			log.Error("SCRIPTS DISABLED: could not harden the drive's process", "err", err)
			return nil, "disabled: sandbox unavailable: " + sqlexec.LayerDumpable
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, err := r.CheckSandbox(cctx); err != nil {
			why := "could not start (see the API log)"
			var se *scriptexec.SandboxError
			if errors.As(err, &se) {
				why = se.Reason()
			}
			log.Error("SCRIPTS DISABLED: the worker sandbox check failed", "reason", why, "err", err)
			return nil, "disabled: " + why
		}
	} else {
		log.Warn("SCRIPTS UNSANDBOXED: workers run with resource limits only (DRIVE_SCRIPTS_DEV_UNSANDBOXED=1, local development)", "os", runtime.GOOS)
	}
	lim := scriptexec.DefaultLimits()
	lim.Timeout = c.Timeout
	return core.NewScripts(core.ScriptsConfig{Runner: r, Limits: lim, Slots: c.Slots,
		RunRetention: time.Duration(c.RunDays) * 24 * time.Hour, RunsPerBinding: c.RunsPerBinding,
		Parts: core.ScriptParts{Hooks: c.Hooks, Schedules: c.Schedules, Calls: c.Calls},
		Automation: core.AutomationConfig{On: c.AutomationOff() == "", Off: c.AutomationOff(), Slots: c.AutomationSlots,
			HookAttempts: c.HookAttempts, HookMaxAge: c.HookMaxAge, HookCatchUp: c.HookCatchUp, ChainBudget: c.ChainBudget}}), ""
}
