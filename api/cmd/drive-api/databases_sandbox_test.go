package main

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// TestMain: this test binary is also the database and script worker the
// features' start-up checks launch.
func TestMain(m *testing.M) {
	sqlexec.Main()
	scriptexec.Main()
	os.Exit(m.Run())
}

// The databases feature starts only with its whole worker sandbox. On
// Linux the start-up check runs a real worker; under a runtime that
// withholds a layer (DRIVE_SQLEXEC_EXPECT_OFF=<layer>, set by the run that
// uses such a seccomp profile) the feature stays off and says why.
// Elsewhere it stays off unless DRIVE_DATABASES_DEV_UNSANDBOXED=1.
func TestDatabasesStartOnlySandboxed(t *testing.T) {
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	want := os.Getenv("DRIVE_SQLEXEC_EXPECT_OFF")
	dbs, why := openDatabasesWhy(config.DatabasesConfig{On: true, TempDir: t.TempDir()}, log)
	if dbs != nil {
		defer dbs.Close()
	}
	switch {
	case !sqlexec.Sandboxed:
		if dbs != nil || !strings.HasPrefix(why, "disabled: sandbox unavailable:") || !strings.Contains(logs.String(), "DATABASES DISABLED") {
			t.Fatalf("started unsandboxed without the dev switch: %q %s", why, logs.String())
		}
		dev, why := openDatabasesWhy(config.DatabasesConfig{On: true, TempDir: t.TempDir(), DevUnsandboxed: true}, log)
		if dev == nil {
			t.Fatalf("dev switch: %q %s", why, logs.String())
		}
		dev.Close()
	case want != "":
		if dbs != nil || !strings.HasPrefix(why, "disabled: sandbox unavailable: ") || !strings.Contains(why, want) || !strings.Contains(logs.String(), "DATABASES DISABLED") {
			t.Fatalf("want off for %s, got %v %q: %s", want, dbs != nil, why, logs.String())
		}
		t.Logf("off: %q", why)
	case dbs == nil:
		t.Fatalf("did not start: %q %s", why, logs.String())
	}
}
