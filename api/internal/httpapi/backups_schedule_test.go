package httpapi

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
)

// The backup scheduler (main runs RunBackupScheduler) takes a snapshot when
// one is enabled and due, and only then.
func TestScheduledBackupRunsWhenDue(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	pool, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(tmp, "pock-drive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `CREATE TABLE kept (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	h := &Server{S: &core.Service{DB: pool}, Cfg: config.Config{DataDir: tmp}}

	h.runScheduledBackup()
	if n := len(h.listBackupSnapshots()); n != 0 {
		t.Fatalf("a disabled schedule took %d backups", n)
	}
	if err := h.saveBackupConfig(BackupConfig{Enabled: true, IntervalHours: 24, Retention: 5}); err != nil {
		t.Fatal(err)
	}
	h.runScheduledBackup()
	if n := len(h.listBackupSnapshots()); n != 1 {
		t.Fatalf("a due backup took %d snapshots, want 1", n)
	}
	h.runScheduledBackup()
	if n := len(h.listBackupSnapshots()); n != 1 {
		t.Fatalf("a backup not yet due ran: %d snapshots", n)
	}
	cfg := h.loadBackupConfig()
	cfg.LastRunAt = time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)
	if err := h.saveBackupConfig(cfg); err != nil {
		t.Fatal(err)
	}
	h.runScheduledBackup()
	if n := len(h.listBackupSnapshots()); n != 2 {
		t.Fatalf("a backup due again took %d snapshots, want 2", n)
	}
	if cfg := h.loadBackupConfig(); cfg.LastError != "" {
		t.Fatalf("last error: %s", cfg.LastError)
	}
}
