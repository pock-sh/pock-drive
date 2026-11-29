package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// ScriptsConfig is DRIVE_SCRIPTS (docs/scripts.md): off by default; off,
// every scripts route answers 404 and the admin tab is hidden.
type ScriptsConfig struct {
	On bool
	// DevUnsandboxed (DRIVE_SCRIPTS_DEV_UNSANDBOXED=1) lets the feature run
	// outside Linux, where workers have resource limits only (local
	// development on a Mac). No effect on Linux: the sandbox is required.
	DevUnsandboxed bool
	Timeout        time.Duration // DRIVE_SCRIPTS_TIMEOUT_MS: one run's wall time (30 s)
	WorkerBytes    int64         // DRIVE_SCRIPTS_WORKER_MB: one worker's memory (32)
	Slots          int           // DRIVE_SCRIPTS_SLOTS: runs at once per replica (2)
	TempDir        string        // DRIVE_SCRIPTS_TMPDIR: where workers' empty directories are made
	RunDays        int           // DRIVE_SCRIPTS_RUN_DAYS: finished runs are kept this long (30)
	RunsPerBinding int           // DRIVE_SCRIPTS_RUNS_PER_BINDING: and at most this many per binding (1000)

	// Scripting v2 (docs/scripts-v2-spec.md §6.5).
	Automation      bool          // DRIVE_SCRIPTS_AUTOMATION: the older name for DRIVE_SCRIPTS_HOOKS + DRIVE_SCRIPTS_SCHEDULES
	AutomationSlots int           // DRIVE_SCRIPTS_AUTOMATION_SLOTS: slots automation may use per replica (1, at most Slots-1)
	HookAttempts    int           // DRIVE_SCRIPTS_HOOK_ATTEMPTS: attempts before a delivery is dead (8)
	HookMaxAge      time.Duration // DRIVE_SCRIPTS_HOOK_MAX_AGE_H: older events are not delivered (24 h)
	HookCatchUp     bool          // DRIVE_SCRIPTS_HOOK_CATCH_UP: hooks on again deliver what happened while off (0)
	ChainBudget     time.Duration // DRIVE_SCRIPTS_CHAIN_MS: a chain's time budget (120 s)

	// The release switches (external review 2026-11): each part of
	// scripting past a person's click is off unless switched on, each on
	// its own. Enforced at approval (a version that declares a part that
	// is off can't be approved), at run time and over MCP alike.
	//   - Hooks (DRIVE_SCRIPTS_HOOKS=1): hooks on events (built-in and
	//     scripts' own) run.
	//   - Schedules (DRIVE_SCRIPTS_SCHEDULES=1): schedules run.
	//   - Calls (DRIVE_SCRIPTS_CALLS=1): drive.actions.call (one action
	//     running another directly).
	// DRIVE_SCRIPTS_AUTOMATION=1 is the older name for hooks and schedules
	// together (either one set explicitly wins).
	Hooks, Schedules, Calls bool
}

// AutomationOff says why hooks and schedules don't run, or "" when they
// (or one of them) do.
func (c ScriptsConfig) AutomationOff() string {
	switch {
	case !c.Hooks && !c.Schedules:
		return "off"
	case !c.On:
		return "scripts are off"
	case c.AutomationSlots > c.Slots-1:
		return "DRIVE_SCRIPTS_AUTOMATION_SLOTS must leave a slot for people (at most DRIVE_SCRIPTS_SLOTS - 1)"
	}
	return ""
}

func loadScripts() (ScriptsConfig, []error) {
	var errs []error
	c := ScriptsConfig{On: os.Getenv("DRIVE_SCRIPTS") == "1", DevUnsandboxed: os.Getenv("DRIVE_SCRIPTS_DEV_UNSANDBOXED") == "1",
		TempDir: os.Getenv("DRIVE_SCRIPTS_TMPDIR")}
	num := func(key string, def, min, max int64) int64 {
		v := os.Getenv(key)
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < min || n > max {
			errs = append(errs, fmt.Errorf("%s must be a whole number from %d to %d", key, min, max))
			return def
		}
		return n
	}
	c.Timeout = time.Duration(num("DRIVE_SCRIPTS_TIMEOUT_MS", 30000, 1000, 120000)) * time.Millisecond
	c.WorkerBytes = num("DRIVE_SCRIPTS_WORKER_MB", 32, 16, 256) << 20
	c.Slots = int(num("DRIVE_SCRIPTS_SLOTS", 2, 1, 8))
	c.RunDays = int(num("DRIVE_SCRIPTS_RUN_DAYS", 30, 1, 3650))
	c.RunsPerBinding = int(num("DRIVE_SCRIPTS_RUNS_PER_BINDING", 1000, 10, 1000000))
	c.Automation = os.Getenv("DRIVE_SCRIPTS_AUTOMATION") == "1"
	part := func(key string) bool {
		if v := os.Getenv(key); v != "" {
			return v == "1"
		}
		return c.Automation // the older name, for hooks and schedules
	}
	c.Hooks, c.Schedules = part("DRIVE_SCRIPTS_HOOKS"), part("DRIVE_SCRIPTS_SCHEDULES")
	c.Calls = os.Getenv("DRIVE_SCRIPTS_CALLS") == "1"
	if os.Getenv("DRIVE_SCRIPTS_CLICKS_ONLY") != "" {
		errs = append(errs, errors.New("DRIVE_SCRIPTS_CLICKS_ONLY was replaced by DRIVE_SCRIPTS_HOOKS, DRIVE_SCRIPTS_SCHEDULES and DRIVE_SCRIPTS_CALLS (each off unless 1)"))
	}
	c.AutomationSlots = int(num("DRIVE_SCRIPTS_AUTOMATION_SLOTS", 1, 1, 7))
	c.HookAttempts = int(num("DRIVE_SCRIPTS_HOOK_ATTEMPTS", 8, 1, 50))
	c.HookMaxAge = time.Duration(num("DRIVE_SCRIPTS_HOOK_MAX_AGE_H", 24, 1, 24*30)) * time.Hour
	c.HookCatchUp = os.Getenv("DRIVE_SCRIPTS_HOOK_CATCH_UP") == "1"
	c.ChainBudget = time.Duration(num("DRIVE_SCRIPTS_CHAIN_MS", 120000, 1000, 600000)) * time.Millisecond
	for _, k := range []string{"DRIVE_SCRIPTS", "DRIVE_SCRIPTS_AUTOMATION", "DRIVE_SCRIPTS_HOOKS", "DRIVE_SCRIPTS_SCHEDULES", "DRIVE_SCRIPTS_CALLS", "DRIVE_SCRIPTS_HOOK_CATCH_UP"} {
		if v := os.Getenv(k); v != "" && v != "0" && v != "1" {
			errs = append(errs, errors.New(k+" must be 0 or 1"))
		}
	}
	return c, errs
}
