package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// Scripts start only with their whole worker sandbox, as databases do
// (TestDatabasesStartOnlySandboxed): on Linux the start-up check runs a
// real script worker; under a runtime that withholds a layer
// (DRIVE_SQLEXEC_EXPECT_OFF=<layer>, set by CI's sandbox job with such a
// seccomp profile) the feature stays off and says why. Elsewhere it stays
// off unless DRIVE_SCRIPTS_DEV_UNSANDBOXED=1.
func TestScriptsStartOnlySandboxed(t *testing.T) {
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	want := os.Getenv("DRIVE_SQLEXEC_EXPECT_OFF")
	cfg := config.ScriptsConfig{On: true, TempDir: t.TempDir(), Timeout: 5 * time.Second}
	sc, why := openScripts(context.Background(), cfg, log)
	switch {
	case !sqlexec.Sandboxed:
		if sc != nil || !strings.HasPrefix(why, "disabled: sandbox unavailable:") || !strings.Contains(logs.String(), "SCRIPTS DISABLED") {
			t.Fatalf("started unsandboxed without the dev switch: %q %s", why, logs.String())
		}
		cfg.DevUnsandboxed = true
		if dev, why := openScripts(context.Background(), cfg, log); dev == nil {
			t.Fatalf("dev switch: %q %s", why, logs.String())
		}
	case want != "":
		if sc != nil || !strings.HasPrefix(why, "disabled: sandbox unavailable: ") || !strings.Contains(why, want) || !strings.Contains(logs.String(), "SCRIPTS DISABLED") {
			t.Fatalf("want off for %s, got %v %q: %s", want, sc != nil, why, logs.String())
		}
		t.Logf("off: %q", why)
	case sc == nil:
		t.Fatalf("did not start: %q %s", why, logs.String())
	}
}
