package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// Hooks and schedules run inside scripts: without the worker sandbox
// scripts don't start, and nor does automation (workstream F2). Run in
// CI's sandbox job with the scripts' own start-up test.
func TestScriptsAutomationStartsOnlySandboxed(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	// The pilot's switches: clicks and hooks; schedules and calls off. (The
	// older DRIVE_SCRIPTS_AUTOMATION name is translated by the loader into
	// Hooks and Schedules; on its own in the struct it switches nothing on.)
	cfg := config.ScriptsConfig{On: true, TempDir: t.TempDir(), Timeout: 5 * time.Second, Slots: 2,
		Automation: true, AutomationSlots: 1, HookAttempts: 8, HookMaxAge: 24 * time.Hour}
	if cfg.AutomationOff() != "off" {
		t.Fatalf("automation on with neither hooks nor schedules switched on: %q", cfg.AutomationOff())
	}
	cfg.Hooks = true
	if off := cfg.AutomationOff(); off != "" {
		t.Fatalf("config: %q", off)
	}
	sc, why := openScripts(context.Background(), cfg, log)
	svc := &core.Service{Scripts: sc}
	switch {
	case !sqlexec.Sandboxed, os.Getenv("DRIVE_SQLEXEC_EXPECT_OFF") != "":
		if sc != nil || svc.AutomationOn() {
			t.Fatalf("automation without the sandbox: %q", why)
		}
		svc.StartScriptAutomation(context.Background()) // nothing to start
	default:
		if sc == nil || !svc.AutomationOn() {
			t.Fatalf("sandboxed, but automation is off: %q", why)
		}
		if p := svc.ScriptPartsOn(); !p["clicks"] || !p["hooks"] || p["schedules"] || p["calls"] {
			t.Fatalf("parts on: %v, want clicks and hooks only", p)
		}
	}
	// Leaving no slot for people keeps it off, sandbox or not.
	cfg.AutomationSlots = 2
	if cfg.AutomationOff() == "" {
		t.Fatal("automation may take every slot")
	}
}
