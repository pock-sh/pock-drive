package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// scratch creates a throwaway database for one test.
func scratch(t *testing.T) *Pool {
	t.Helper()
	base := os.Getenv("DRIVE_TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("DRIVE_TEST_REQUIRE") == "1" {
			t.Fatal("DRIVE_TEST_DATABASE_URL is required")
		}
		t.Skip("set DRIVE_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck
	name := "drive_test_migrate_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		c, err := pgx.Connect(context.Background(), base)
		if err == nil {
			c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") //nolint:errcheck
			c.Close(context.Background())
		}
	})
	return WrapPG(pool)
}

// A migration that cannot take its lock within its lock_timeout is retried
// with back-off, succeeds once the blocker commits, and gives up with a
// clear error when it never does.
func TestMigrateRetriesLockTimeout(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	saved := LockRetryDelays
	defer func() { LockRetryDelays = saved }()
	LockRetryDelays = []time.Duration{200 * time.Millisecond, 200 * time.Millisecond, 200 * time.Millisecond}
	if _, err := pool.Exec(ctx, "CREATE TABLE busy (id int)"); err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{"0001_alter.sql": {Data: []byte("SET LOCAL lock_timeout = '100ms';\nALTER TABLE busy ADD COLUMN extra int;")}}

	hold := func() pgx.Tx {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "LOCK TABLE busy IN ACCESS SHARE MODE"); err != nil {
			t.Fatal(err)
		}
		return tx
	}

	// Never released: gives up, naming the migration and the cause.
	blocker := hold()
	err := Migrate(ctx, pool, fsys)
	if err == nil || !strings.Contains(err.Error(), "0001_alter.sql") || !strings.Contains(err.Error(), "4 attempts") || !isLockTimeout(err) {
		t.Fatalf("expected a lock-timeout error after 4 attempts, got %v", err)
	}
	blocker.Rollback(ctx) //nolint:errcheck

	// Released after the first attempt: the retry applies it.
	blocker = hold()
	go func() { time.Sleep(250 * time.Millisecond); blocker.Rollback(ctx) }() //nolint:errcheck
	if err := Migrate(ctx, pool, fsys); err != nil {
		t.Fatal(err)
	}
	var applied bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT FROM schema_migrations WHERE name='0001_alter.sql')").Scan(&applied); err != nil || !applied {
		t.Fatal(applied, err)
	}
}

func applied(t *testing.T, pool *Pool, name string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(context.Background(), "SELECT EXISTS(SELECT FROM schema_migrations WHERE name=$1)", name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// indexState is "" (no such index), "valid" or "invalid".
func indexState(t *testing.T, pool *Pool, name string) string {
	t.Helper()
	var valid *bool
	err := pool.QueryRow(context.Background(), `SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
		WHERE c.relname = $1`, name).Scan(&valid)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ""
	case err != nil:
		t.Fatal(err)
	case *valid:
		return "valid"
	}
	return "invalid"
}

// A file starting "-- migrate: no-transaction" runs outside a transaction
// (CREATE INDEX CONCURRENTLY can't run inside one), is recorded only once it
// succeeded, and is re-run after a failure: an INVALID index a failed build
// left is dropped and built again. Files without the directive still run in
// a transaction.
func TestMigrateNoTransaction(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	const idx = "-- migrate: no-transaction\n-- why: a comment line\nCREATE INDEX CONCURRENTLY IF NOT EXISTS t_name ON t (name);\n"
	fsys := fstest.MapFS{
		"0001_t.sql":   {Data: []byte("CREATE TABLE t (id int, name text);\nINSERT INTO t SELECT g, 'n' || (g % 3) FROM generate_series(1, 30) g;")},
		"0002_idx.sql": {Data: []byte(idx)},
	}
	if err := Migrate(ctx, pool, fsys); err != nil {
		t.Fatal(err)
	}
	if !applied(t, pool, "0002_idx.sql") || indexState(t, pool, "t_name") != "valid" {
		t.Fatal("the concurrent index was not built and recorded")
	}
	// Applied once: a second start doesn't run it again.
	if _, err := pool.Exec(ctx, "DROP INDEX t_name"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool, fsys); err != nil || indexState(t, pool, "t_name") != "" {
		t.Fatalf("a recorded file ran again: %v", err)
	}

	// A build that fails (duplicates under a unique index) leaves an INVALID
	// index and is not recorded; once the cause is gone the next start
	// replaces the leftover and records the file.
	fsys["0003_uniq.sql"] = &fstest.MapFile{Data: []byte("-- migrate: no-transaction\nCREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS t_uniq ON t (name);")}
	if err := Migrate(ctx, pool, fsys); err == nil || !strings.Contains(err.Error(), "0003_uniq.sql") {
		t.Fatalf("want the failed build reported, got %v", err)
	}
	if applied(t, pool, "0003_uniq.sql") || indexState(t, pool, "t_uniq") != "invalid" {
		t.Fatalf("after a failed build: applied=%v index=%q", applied(t, pool, "0003_uniq.sql"), indexState(t, pool, "t_uniq"))
	}
	if _, err := pool.Exec(ctx, "DELETE FROM t WHERE id > 3"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool, fsys); err != nil {
		t.Fatal(err)
	}
	if !applied(t, pool, "0003_uniq.sql") || indexState(t, pool, "t_uniq") != "valid" {
		t.Fatalf("re-run: applied=%v index=%q", applied(t, pool, "0003_uniq.sql"), indexState(t, pool, "t_uniq"))
	}

	// Without the directive a file is one transaction: a failure leaves nothing.
	fsys["0004_tx.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE u (id int);\nSELECT 1/0;")}
	if err := Migrate(ctx, pool, fsys); err == nil {
		t.Fatal("want the failing file reported")
	}
	var u *string
	if err := pool.QueryRow(ctx, "SELECT to_regclass('u')::text").Scan(&u); err != nil || u != nil {
		t.Fatalf("a file without the directive was not one transaction: %v %v", u, err)
	}
	// Only re-runnable statements are allowed without a transaction.
	bad := fstest.MapFS{"0001_bad.sql": {Data: []byte("-- migrate: no-transaction\nCREATE INDEX CONCURRENTLY t_bad ON t (id);")}}
	if err := Migrate(ctx, pool, bad); err == nil || !strings.Contains(err.Error(), "IF NOT EXISTS") {
		t.Fatalf("want a non-re-runnable statement refused, got %v", err)
	}
}

// Two replicas start at once while one builds an index concurrently. The
// build waits for every transaction holding an older snapshot, so a second
// starter blocked inside pg_advisory_lock (holding its statement's snapshot)
// and waiting for the first would deadlock with it. Starters poll for the
// lock instead; both finish.
func TestMigrateConcurrentStartersDuringIndexBuild(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	fsys := fstest.MapFS{
		"0001_t.sql":   {Data: []byte("CREATE TABLE t (id int, name text); INSERT INTO t SELECT g, 'n' || g FROM generate_series(1, 1000) g;\nSELECT pg_sleep(1.5);")},
		"0002_idx.sql": {Data: []byte("-- migrate: no-transaction\nCREATE INDEX CONCURRENTLY IF NOT EXISTS t_name ON t (name);")},
	}
	errs := make(chan error, 2)
	go func() { errs <- Migrate(ctx, pool, fsys) }()
	time.Sleep(300 * time.Millisecond) // the first holds the lock, sleeping in 0001
	go func() { errs <- Migrate(ctx, pool, fsys) }()
	for range 2 {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("a starter failed: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the starters did not finish")
		}
	}
	if !applied(t, pool, "0002_idx.sql") || indexState(t, pool, "t_name") != "valid" {
		t.Fatal("index not built")
	}
}
