// Package db wraps the Postgres pool, migrations and transactions.
package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	pgxvec "github.com/pgvector/pgvector-go/pgx"
)

// minPoolConns is the smallest pool Connect opens by default.
const minPoolConns = 10

// Connect opens a pool and registers the pgvector types on each connection.
func Connect(ctx context.Context, url string) (*Pool, error) {
	return Open(ctx, "", url)
}

func connectPG(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	// pgx sizes the pool at max(4, CPUs). On a 2-CPU node that is 4, and the
	// event hub and the job runner each keep one for LISTEN, which leaves two
	// for every request: a seal waiting on a lock, or a handler that needs a
	// second connection inside its transaction, can then starve the rest. Keep
	// a floor unless the URL sets pool_max_conns itself.
	if !strings.Contains(url, "pool_max_conns") && cfg.MaxConns < minPoolConns {
		cfg.MaxConns = minPoolConns
	}
	// The vector type must exist before pooled connections register it, so
	// create the extension on a one-off connection first (migration 0001
	// repeats this harmlessly).
	boot, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	_, err = boot.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector`)
	boot.Close(ctx)
	if err != nil {
		return nil, fmt.Errorf("create vector extension: %w", err)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		return pgxvec.RegisterTypes(ctx, c)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// Migrate applies every *.sql file in fsys not yet recorded, in name order,
// each in its own transaction. An advisory lock serialises concurrent starts.
func Migrate(ctx context.Context, pool *Pool, fsys fs.FS) error {
	if pool.IsSQLite() {
		return migrateSQLite(ctx, pool, fsys)
	}
	pgPool := pool.PG()
	conn, err := pgPool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if err := migrateLock(ctx, conn.Conn()); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7420001)`) //nolint:errcheck

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = $1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		for attempt := 0; ; attempt++ {
			err = applyMigration(ctx, conn.Conn(), name, string(body))
			if !isLockTimeout(err) {
				break
			}
			if attempt == len(LockRetryDelays) {
				return fmt.Errorf("migration %s: gave up after %d attempts: a long transaction holds a lock it needs "+
					"(see pg_locks/pg_stat_activity; the next start retries): %w", name, attempt+1, err)
			}
			slog.Warn("migration waiting for a lock; retrying", "migration", name, "attempt", attempt+1,
				"retry_in", LockRetryDelays[attempt].String(), "err", err)
			t := time.NewTimer(LockRetryDelays[attempt])
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// migrateLockPoll is how often a starter asks for the migration lock.
var migrateLockPoll = 250 * time.Millisecond

// migrateLock takes the migrator's session advisory lock, polling rather
// than waiting inside pg_advisory_lock: a starter blocked in that statement
// holds its snapshot, and CREATE INDEX CONCURRENTLY (a no-transaction file
// another starter is running while it holds the lock) waits for every older
// snapshot to go: the two would deadlock.
func migrateLock(ctx context.Context, conn *pgx.Conn) error {
	for {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(7420001)`).Scan(&got); err != nil {
			return err
		}
		if got {
			return nil
		}
		t := time.NewTimer(migrateLockPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// LockRetryDelays are the waits before retrying a migration that gave up
// on a lock (its SET LOCAL lock_timeout): a long transaction elsewhere
// usually finishes within a minute.
var LockRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second}

func applyMigration(ctx context.Context, conn *pgx.Conn, name, body string) error {
	if noTransaction(body) {
		return applyNoTx(ctx, conn, name, body)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, body); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		return fmt.Errorf("migration %s: %w", name, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		return err
	}
	return tx.Commit(ctx)
}

// NoTxDirective, as a file's first line, runs that migration outside a
// transaction: for CREATE INDEX CONCURRENTLY, which can't run inside one and
// builds an index without blocking writes to its table. Such a file may hold
// only re-runnable index statements (CREATE [UNIQUE] INDEX CONCURRENTLY IF
// NOT EXISTS, DROP INDEX CONCURRENTLY IF EXISTS), each run on its own. It is
// recorded as applied only after all of them succeeded, so a failure (an
// error, a timeout, the process killed) is retried on the next start; a
// concurrent build that failed leaves an INVALID index behind, which is
// dropped before building it again (IF NOT EXISTS would keep it). It runs
// on the migrator's connection, so it holds the same cross-replica advisory
// lock as every other file.
const NoTxDirective = "-- migrate: no-transaction"

// Session limits for a no-transaction file: an index build over a big table
// takes minutes, not 5 s; lock_timeout bounds the build's waits for older
// transactions (a timeout is retried like any lock timeout).
const (
	noTxStatementTimeout = "1h"
	noTxLockTimeout      = "5min"
)

func noTransaction(body string) bool {
	first, _, _ := strings.Cut(body, "\n")
	return strings.TrimSpace(first) == NoTxDirective
}

var (
	createIndexConcurrently = regexp.MustCompile(`(?i)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\s+([a-z_][a-z0-9_]*)\s+ON\s`)
	dropIndexConcurrently   = regexp.MustCompile(`(?i)^DROP\s+INDEX\s+CONCURRENTLY\s+IF\s+EXISTS\s+[a-z_][a-z0-9_]*\s*$`)
)

// noTxStatements splits a no-transaction file into its statements (comment
// lines dropped) and refuses anything but the re-runnable index statements.
func noTxStatements(body string) ([]string, error) {
	var b strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	var out []string
	for _, st := range strings.Split(b.String(), ";") {
		st = strings.TrimSpace(st)
		if st == "" {
			continue
		}
		if !createIndexConcurrently.MatchString(st) && !dropIndexConcurrently.MatchString(st) {
			return nil, fmt.Errorf("a no-transaction migration may hold only CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS "+
				"and DROP INDEX CONCURRENTLY IF EXISTS statements (re-runnable), not %q", firstWords(st))
		}
		out = append(out, st)
	}
	if len(out) == 0 {
		return nil, errors.New("a no-transaction migration holds no statement")
	}
	return out, nil
}

func firstWords(s string) string {
	f := strings.Fields(s)
	if len(f) > 6 {
		f = f[:6]
	}
	return strings.Join(f, " ")
}

// applyNoTx runs a no-transaction file (see NoTxDirective).
func applyNoTx(ctx context.Context, conn *pgx.Conn, name, body string) (err error) {
	stmts, err := noTxStatements(body)
	if err != nil {
		return fmt.Errorf("migration %s: %w", name, err)
	}
	if _, err := conn.Exec(ctx, `SET statement_timeout = '`+noTxStatementTimeout+`'; SET lock_timeout = '`+noTxLockTimeout+`'`); err != nil {
		return err
	}
	// The connection goes back to the pool: leave its settings as found.
	defer func() {
		if _, rerr := conn.Exec(context.WithoutCancel(ctx), `RESET statement_timeout; RESET lock_timeout`); rerr != nil && err == nil {
			err = rerr
		}
	}()
	for _, st := range stmts {
		if m := createIndexConcurrently.FindStringSubmatch(st); m != nil {
			// A build that failed before left the index INVALID; IF NOT
			// EXISTS would keep it. Nothing else builds it meanwhile: the
			// migrator's advisory lock is held.
			var invalid bool
			if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
				WHERE c.relname = $1 AND c.relnamespace = current_schema()::regnamespace AND NOT i.indisvalid)`, strings.ToLower(m[1])).Scan(&invalid); err != nil {
				return fmt.Errorf("migration %s: %w", name, err)
			}
			if invalid {
				slog.Warn("migration: dropping an invalid index a failed build left", "migration", name, "index", m[1])
				if _, err := conn.Exec(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+pgx.Identifier{strings.ToLower(m[1])}.Sanitize()); err != nil {
					return fmt.Errorf("migration %s: drop invalid index %s: %w", name, m[1], err)
				}
			}
		}
		if _, err := conn.Exec(ctx, st); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	_, err = conn.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING`, name)
	return err
}

// isLockTimeout: lock_not_available, what lock_timeout raises.
func isLockTimeout(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "55P03"
}

// WithTx runs fn in a transaction, committing on nil error.
func WithTx(ctx context.Context, pool *Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		return err
	}
	return tx.Commit(ctx)
}
