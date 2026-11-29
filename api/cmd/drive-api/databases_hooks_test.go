//go:build linux && sqlexec_testhooks

package main

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/config"
)

// A worker missing any one layer keeps the feature off, named on the
// admin page (DRIVE_SQLEXEC_REMOVE exists only in this build).
func TestDatabasesOffWithoutSandbox(t *testing.T) {
	for _, layer := range []string{"landlock", "seccomp", "rlimits"} {
		t.Setenv("DRIVE_SQLEXEC_REMOVE", layer)
		var logs strings.Builder
		dbs, why := openDatabasesWhy(config.DatabasesConfig{On: true, TempDir: t.TempDir()}, slog.New(slog.NewTextHandler(&logs, nil)))
		if dbs != nil {
			dbs.Close()
			t.Fatalf("started without %s", layer)
		}
		if why != "disabled: sandbox unavailable: "+layer || !strings.Contains(logs.String(), "DATABASES DISABLED") {
			t.Fatalf("without %s: %q %s", layer, why, logs.String())
		}
	}
}
