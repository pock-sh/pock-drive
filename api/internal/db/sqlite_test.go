package db_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestSQLiteOpenMigrateAndFeatures(t *testing.T) {
	ctx := context.Background()
	dsn := "file:" + filepath.Join(t.TempDir(), "test.db")

	pool, err := db.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	defer pool.Close()

	if pool.Driver() != "sqlite" || !pool.IsSQLite() {
		t.Fatalf("unexpected driver: %v", pool.Driver())
	}

	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("Migrate 1: %v", err)
	}
	// Idempotent second migrate
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("Migrate 2: %v", err)
	}

	// Verify core tables were created by Migrate
	var tableCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tableCount); err != nil {
		t.Fatalf("query tables: %v", err)
	}
	if tableCount < 90 {
		t.Fatalf("expected >= 90 tables, got %d", tableCount)
	}

	// Verify cosine distance and similarity UDFs
	var dist float64
	if err := pool.QueryRow(ctx, `SELECT $1 <=> $2`, "[1,0,0]", "[1,0,0]").Scan(&dist); err != nil {
		t.Fatalf("cos_dist: %v", err)
	}
	if dist > 1e-6 {
		t.Fatalf("expected ~0 cos_dist for identical vectors, got %v", dist)
	}
	var sim float64
	if err := pool.QueryRow(ctx, `SELECT similarity('chair', 'chaire')`).Scan(&sim); err != nil {
		t.Fatalf("similarity: %v", err)
	}
	if sim <= 0.4 {
		t.Fatalf("expected similarity > 0.4, got %v", sim)
	}

	// Verify pg_notify + Listen pubsub
	ch, stop, err := pool.Listen(ctx, "drive_test_ch")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer stop()
	if _, err := pool.Exec(ctx, `SELECT pg_notify('drive_test_ch', 'hello-pubsub')`); err != nil {
		t.Fatalf("pg_notify: %v", err)
	}
	select {
	case n := <-ch:
		if n.Channel != "drive_test_ch" || n.Payload != "hello-pubsub" {
			t.Fatalf("unexpected notification %+v", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pg_notify pubsub")
	}

	// Verify TryAdvisoryLock mutual exclusion
	unlock1, ok1, err := pool.TryAdvisoryLock(ctx, 424242)
	if err != nil || !ok1 {
		t.Fatalf("TryAdvisoryLock 1: ok=%v err=%v", ok1, err)
	}
	_, ok2, err := pool.TryAdvisoryLock(ctx, 424242)
	if err != nil || ok2 {
		t.Fatalf("TryAdvisoryLock 2 should fail while held: ok=%v err=%v", ok2, err)
	}
	unlock1()
	unlock3, ok3, err := pool.TryAdvisoryLock(ctx, 424242)
	if err != nil || !ok3 {
		t.Fatalf("TryAdvisoryLock 3 after unlock: ok=%v err=%v", ok3, err)
	}
	unlock3()

	// Verify unique violation maps to pgconn.PgError 23505
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, subject, email, name, username, base_role) VALUES ('00000000-0000-0000-0000-000000000010', 'local:1', 'dup@test.local', 'Dup', 'dupuser', 'member')`)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO users (id, subject, email, name, username, base_role) VALUES ('00000000-0000-0000-0000-000000000011', 'local:2', 'dup@test.local', 'Dup2', 'dupuser2', 'member')`)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("expected PgError 23505 on unique email conflict, got %T %v", err, err)
	}
}
