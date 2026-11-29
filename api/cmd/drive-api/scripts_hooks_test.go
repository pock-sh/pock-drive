//go:build linux && sqlexec_testhooks

package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
)

// A script worker missing Landlock or seccomp keeps the feature off, with
// the reason the config endpoint shows (DRIVE_SQLEXEC_REMOVE exists only
// in this build).
func TestScriptsOffWithoutSandbox(t *testing.T) {
	for _, layer := range []string{"landlock", "seccomp"} {
		t.Setenv("DRIVE_SQLEXEC_REMOVE", layer)
		var logs strings.Builder
		sc, why := openScripts(context.Background(), config.ScriptsConfig{On: true, TempDir: t.TempDir(), Timeout: 5 * time.Second},
			slog.New(slog.NewTextHandler(&logs, nil)))
		if sc != nil {
			t.Fatalf("started without %s", layer)
		}
		if why != "disabled: sandbox unavailable: "+layer || !strings.Contains(logs.String(), "SCRIPTS DISABLED") {
			t.Fatalf("without %s: %q %s", layer, why, logs.String())
		}
	}
}
