package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
)

func TestServeOccupiedAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("DRIVE_LISTEN", l.Addr().String())
	t.Setenv("DRIVE_DATABASE_URL", "postgres://127.0.0.1:1/unused")
	t.Setenv("DRIVE_AUTH_MODE", "dev")
	t.Setenv("DRIVE_ENV", "local")
	t.Setenv("DRIVE_SECRET", strings.Repeat("x", 32))
	t.Setenv("DRIVE_S3_BUCKET", "unused")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := serve(ctx, slog.Default(), nil); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("wanted occupied listener, got %v", err)
	}
}

// A databases feature that can't start (here its private directory can't
// be made: DRIVE_DATABASES_TMPDIR is a file, as a read-only root makes
// /tmp) leaves the drive running without it, loudly.
func TestDatabasesThatCannotStartStayOff(t *testing.T) {
	notDir := t.TempDir() + "/file"
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	if dbs := openDatabases(config.DatabasesConfig{On: true, TempDir: notDir}, log); dbs != nil {
		dbs.Close()
		t.Fatal("databases started in a directory that can't exist")
	}
	if !strings.Contains(logs.String(), "DATABASES DISABLED") {
		t.Fatalf("not logged: %s", logs.String())
	}
}
