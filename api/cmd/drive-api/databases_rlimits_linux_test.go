package main

import (
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/pock-sh/pock-drive/api/internal/config"
)

// A runtime whose hard RLIMIT_DATA is below what a worker sets (so the
// worker can't raise it to its own) refuses the rlimits layer: the feature
// stays off and its reason names the layer, not "could not start". The
// limit is lowered in a child copy of this test binary (it can't be
// raised again).
func TestDatabasesOffReasonNamesRlimits(t *testing.T) {
	if os.Getenv("DRIVE_TEST_LOW_DATA") == "1" {
		// Below the worker's 2 x 64 MiB + 128 MiB, above this process's needs.
		lim := &unix.Rlimit{Cur: 200 << 20, Max: 200 << 20}
		if err := unix.Setrlimit(unix.RLIMIT_DATA, lim); err != nil {
			t.Fatal(err)
		}
		var logs strings.Builder
		dbs, why := openDatabasesWhy(config.DatabasesConfig{On: true, TempDir: t.TempDir()}, slog.New(slog.NewTextHandler(&logs, nil)))
		if dbs != nil {
			dbs.Close()
			t.Fatal("started with the worker's memory limits refused")
		}
		if !strings.HasPrefix(why, "disabled: sandbox unavailable: ") || !strings.Contains(why, "rlimits") {
			t.Fatalf("off-reason %q does not name the rlimits layer: %s", why, logs.String())
		}
		t.Logf("off: %q", why)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDatabasesOffReasonNamesRlimits$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), "DRIVE_TEST_LOW_DATA=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS") {
		t.Fatalf("child: %v\n%s", err, out)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "off:") {
			t.Log(strings.TrimSpace(l))
		}
	}
}
