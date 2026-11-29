package config

import (
	"strings"
	"testing"
	"time"
)

func baseline(t *testing.T) {
	t.Helper()
	t.Setenv("DRIVE_DATABASE_URL", "postgres://x")
	t.Setenv("DRIVE_SECRET", strings.Repeat("s", 32))
	t.Setenv("DRIVE_S3_BUCKET", "b")
	t.Setenv("DRIVE_AUTH_MODE", "dev")
	t.Setenv("DRIVE_ARCHIVE", "")
	t.Setenv("DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS", "")
}

func TestLoadArchiveMode(t *testing.T) {
	baseline(t)
	c, err := Load()
	if err != nil || c.Archive != "off" || c.ArchiveEmulatedRestore != 30*time.Second {
		t.Fatalf("defaults: %q %v %v", c.Archive, c.ArchiveEmulatedRestore, err)
	}
	for _, m := range []string{"emulated", "s3"} {
		t.Setenv("DRIVE_ARCHIVE", m)
		if c, err := Load(); err != nil || c.Archive != m {
			t.Fatalf("%s: %q %v", m, c.Archive, err)
		}
	}
	if c.ArchiveRestoreManagers {
		t.Fatal("restore by managers only without being asked")
	}
	t.Setenv("DRIVE_ARCHIVE_RESTORE_BY", "managers")
	if c, err := Load(); err != nil || !c.ArchiveRestoreManagers {
		t.Fatalf("managers: %v %v", c.ArchiveRestoreManagers, err)
	}
	t.Setenv("DRIVE_ARCHIVE_RESTORE_BY", "everyone")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DRIVE_ARCHIVE_RESTORE_BY") {
		t.Fatalf("everyone: %v", err)
	}
	t.Setenv("DRIVE_ARCHIVE_RESTORE_BY", "")
	t.Setenv("DRIVE_ARCHIVE", "glacier")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DRIVE_ARCHIVE") {
		t.Fatalf("glacier: %v", err)
	}
	t.Setenv("DRIVE_ARCHIVE", "emulated")
	t.Setenv("DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS", "5")
	if c, err := Load(); err != nil || c.ArchiveEmulatedRestore != 5*time.Second {
		t.Fatalf("5s: %v %v", c.ArchiveEmulatedRestore, err)
	}
	for _, bad := range []string{"0", "abc"} {
		t.Setenv("DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

// Scripting v2: automation is off unless asked for, needs scripts on, and
// must leave people a slot (spec §6.5).
func TestScriptsAutomationConfig(t *testing.T) {
	for _, k := range []string{"DRIVE_SCRIPTS", "DRIVE_SCRIPTS_AUTOMATION", "DRIVE_SCRIPTS_AUTOMATION_SLOTS", "DRIVE_SCRIPTS_SLOTS",
		"DRIVE_SCRIPTS_HOOK_ATTEMPTS", "DRIVE_SCRIPTS_HOOK_MAX_AGE_H", "DRIVE_SCRIPTS_CHAIN_MS",
		"DRIVE_SCRIPTS_HOOKS", "DRIVE_SCRIPTS_SCHEDULES", "DRIVE_SCRIPTS_CALLS", "DRIVE_SCRIPTS_CLICKS_ONLY", "DRIVE_SCRIPTS_HOOK_CATCH_UP"} {
		t.Setenv(k, "")
	}
	c, errs := loadScripts()
	if len(errs) > 0 || c.Automation || c.AutomationOff() != "off" || c.AutomationSlots != 1 || c.HookAttempts != 8 ||
		c.HookMaxAge != 24*time.Hour || c.ChainBudget != 120*time.Second || c.HookCatchUp {
		t.Fatalf("defaults: %+v %v", c, errs)
	}
	// Hooks switched on again start from now unless catch-up is asked for.
	t.Setenv("DRIVE_SCRIPTS_HOOK_CATCH_UP", "1")
	if c, errs := loadScripts(); len(errs) > 0 || !c.HookCatchUp {
		t.Fatalf("catch-up: %+v %v", c, errs)
	}
	t.Setenv("DRIVE_SCRIPTS_HOOK_CATCH_UP", "yes")
	if _, errs := loadScripts(); len(errs) == 0 {
		t.Fatal("DRIVE_SCRIPTS_HOOK_CATCH_UP=yes accepted")
	}
	t.Setenv("DRIVE_SCRIPTS_HOOK_CATCH_UP", "")
	t.Setenv("DRIVE_SCRIPTS_AUTOMATION", "1")
	if c, _ := loadScripts(); c.AutomationOff() != "scripts are off" {
		t.Fatalf("without scripts: %q", c.AutomationOff())
	}
	t.Setenv("DRIVE_SCRIPTS", "1")
	if c, _ := loadScripts(); c.AutomationOff() != "" {
		t.Fatalf("on: %q", c.AutomationOff())
	}
	t.Setenv("DRIVE_SCRIPTS_AUTOMATION_SLOTS", "2")
	if c, _ := loadScripts(); c.AutomationOff() == "" {
		t.Fatal("automation took every slot")
	}
	t.Setenv("DRIVE_SCRIPTS_AUTOMATION", "yes")
	if _, errs := loadScripts(); len(errs) != 1 {
		t.Fatalf("bad switch: %v", errs)
	}
}

// The release switches (external review 2026-11): hooks, schedules and
// calls are each off unless set, each on its own; DRIVE_SCRIPTS_AUTOMATION
// is the older name for hooks and schedules; the removed clicks-only
// switch is an error, not silently ignored.
func TestScriptsReleaseSwitches(t *testing.T) {
	for _, k := range []string{"DRIVE_SCRIPTS_AUTOMATION", "DRIVE_SCRIPTS_HOOKS", "DRIVE_SCRIPTS_SCHEDULES", "DRIVE_SCRIPTS_CALLS", "DRIVE_SCRIPTS_CLICKS_ONLY"} {
		t.Setenv(k, "")
	}
	t.Setenv("DRIVE_SCRIPTS", "1")
	if c, errs := loadScripts(); len(errs) > 0 || c.Hooks || c.Schedules || c.Calls || c.AutomationOff() != "off" {
		t.Fatalf("defaults: %+v %v", c, errs)
	}
	t.Setenv("DRIVE_SCRIPTS_HOOKS", "1") // the pilot: clicks and hooks
	if c, _ := loadScripts(); !c.Hooks || c.Schedules || c.Calls || c.AutomationOff() != "" {
		t.Fatalf("hooks only: %+v", c)
	}
	t.Setenv("DRIVE_SCRIPTS_HOOKS", "")
	t.Setenv("DRIVE_SCRIPTS_CALLS", "1")
	if c, _ := loadScripts(); c.Hooks || c.Schedules || !c.Calls || c.AutomationOff() != "off" {
		t.Fatalf("calls only: %+v", c)
	}
	t.Setenv("DRIVE_SCRIPTS_CALLS", "")
	t.Setenv("DRIVE_SCRIPTS_AUTOMATION", "1")
	t.Setenv("DRIVE_SCRIPTS_SCHEDULES", "0")
	if c, _ := loadScripts(); !c.Hooks || c.Schedules || c.Calls {
		t.Fatalf("the older name, schedules switched off by name: %+v", c)
	}
	t.Setenv("DRIVE_SCRIPTS_CLICKS_ONLY", "1")
	if _, errs := loadScripts(); len(errs) != 1 {
		t.Fatalf("the removed switch: %v", errs)
	}
	t.Setenv("DRIVE_SCRIPTS_CLICKS_ONLY", "")
	t.Setenv("DRIVE_SCRIPTS_CALLS", "yes")
	if _, errs := loadScripts(); len(errs) != 1 {
		t.Fatalf("a bad switch: %v", errs)
	}
}

func TestLoadDeferredQuiet(t *testing.T) {
	baseline(t)
	for _, c := range []struct {
		env  string
		want time.Duration
		bad  bool
	}{
		{"", 15 * time.Minute, false}, {"30", 30 * time.Minute, false}, {"120", 2 * time.Hour, false},
		{"0", -1, false}, {"121", 0, true}, {"-5", 0, true}, {"soon", 0, true},
	} {
		if c.env != "" {
			t.Setenv("DRIVE_DEFERRED_QUIET_MINUTES", c.env)
		}
		got, err := Load()
		if c.bad {
			if err == nil {
				t.Fatalf("%q: accepted", c.env)
			}
			continue
		}
		if err != nil || got.DeferredQuiet != c.want {
			t.Fatalf("%q: %v %v", c.env, got.DeferredQuiet, err)
		}
	}
}
