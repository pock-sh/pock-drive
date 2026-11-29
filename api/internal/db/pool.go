package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Pool is a unified database handle supporting SQLite (default, pure Go),
// libSQL (Turso/remote libsql://), and PostgreSQL (pgxpool).
type Pool struct {
	driver string // "sqlite" | "libsql" | "postgres"
	pg     *pgxpool.Pool
	sqlDB  *sql.DB
}

// WrapPG wraps an existing *pgxpool.Pool (used by Postgres-specific tests).
func WrapPG(pg *pgxpool.Pool) *Pool {
	return &Pool{driver: "postgres", pg: pg}
}

// Open connects to sqlite, libsql, or postgres based on driver (or DSN prefix).
func Open(ctx context.Context, driver, dsn string) (*Pool, error) {
	driver = strings.ToLower(strings.TrimSpace(driver))
	if driver == "" {
		switch {
		case strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://"):
			driver = "postgres"
		case strings.HasPrefix(dsn, "libsql://") || strings.HasPrefix(dsn, "https://"):
			driver = "libsql"
		default:
			driver = "sqlite"
		}
	}
	switch driver {
	case "postgres":
		pg, err := connectPG(ctx, dsn)
		if err != nil {
			return nil, err
		}
		return &Pool{driver: "postgres", pg: pg}, nil

	case "libsql":
		sqldb, err := sql.Open("libsql", dsn)
		if err != nil {
			return nil, fmt.Errorf("open libsql: %w", err)
		}
		if err := sqldb.PingContext(ctx); err != nil {
			_ = sqldb.Close()
			return nil, fmt.Errorf("ping libsql: %w", err)
		}
		return &Pool{driver: "libsql", sqlDB: sqldb}, nil

	case "sqlite":
		registerSQLiteFunctions()
		dsn = normalizeSQLiteDSN(dsn)
		sqldb, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		// SQLite single-writer pool avoids SQLITE_BUSY under concurrent writes.
		sqldb.SetMaxOpenConns(1)
		if err := sqldb.PingContext(ctx); err != nil {
			_ = sqldb.Close()
			return nil, fmt.Errorf("ping sqlite: %w", err)
		}
		for _, pragma := range []string{
			"PRAGMA journal_mode = WAL;",
			"PRAGMA synchronous = NORMAL;",
			"PRAGMA foreign_keys = ON;",
			"PRAGMA busy_timeout = 5000;",
		} {
			if _, err := sqldb.ExecContext(ctx, pragma); err != nil {
				_ = sqldb.Close()
				return nil, fmt.Errorf("sqlite pragma %q: %w", pragma, err)
			}
		}
		return &Pool{driver: "sqlite", sqlDB: sqldb}, nil

	default:
		return nil, fmt.Errorf("unsupported database driver %q (sqlite | libsql | postgres)", driver)
	}
}

func normalizeSQLiteDSN(dsn string) string {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		dsn = "file:./data/pock-drive.db"
	}
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file::memory:") {
		return dsn
	}
	pathPart := strings.TrimPrefix(dsn, "file:")
	if idx := strings.IndexByte(pathPart, '?'); idx >= 0 {
		pathPart = pathPart[:idx]
	}
	if dir := filepath.Dir(pathPart); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	return dsn
}

func (p *Pool) Driver() string    { return p.driver }
func (p *Pool) IsSQLite() bool    { return p.driver == "sqlite" || p.driver == "libsql" }
func (p *Pool) PG() *pgxpool.Pool { return p.pg }

func (p *Pool) Close() {
	if p.pg != nil {
		p.pg.Close()
	}
	if p.sqlDB != nil {
		_ = p.sqlDB.Close()
	}
}

func (p *Pool) Ping(ctx context.Context) error {
	if p.pg != nil {
		return p.pg.Ping(ctx)
	}
	return p.sqlDB.PingContext(ctx)
}

func (p *Pool) Exec(ctx context.Context, q string, args ...any) (pgconn.CommandTag, error) {
	if p.pg != nil {
		return p.pg.Exec(ctx, q, args...)
	}
	tq := translateSQLite(q)
	res, err := p.sqlDB.ExecContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return pgconn.CommandTag{}, mapSQLiteErr(err)
	}
	n, _ := res.RowsAffected()
	return pgconn.NewCommandTag(fmt.Sprintf("OK %d", n)), nil
}

func (p *Pool) Query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	if p.pg != nil {
		return p.pg.Query(ctx, q, args...)
	}
	tq := translateSQLite(q)
	rows, err := p.sqlDB.QueryContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return nil, mapSQLiteErr(err)
	}
	return newSQLRows(rows), nil
}

func (p *Pool) QueryRow(ctx context.Context, q string, args ...any) pgx.Row {
	if p.pg != nil {
		return p.pg.QueryRow(ctx, q, args...)
	}
	tq := translateSQLite(q)
	rows, err := p.sqlDB.QueryContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return &sqlRow{err: mapSQLiteErr(err)}
	}
	return &sqlRow{rows: newSQLRows(rows)}
}

func (p *Pool) Begin(ctx context.Context) (pgx.Tx, error) {
	if p.pg != nil {
		return p.pg.Begin(ctx)
	}
	tx, err := p.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapSQLiteErr(err)
	}
	return &sqlTx{tx: tx, db: p.sqlDB}, nil
}

func (p *Pool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	if p.pg != nil {
		return p.pg.BeginTx(ctx, opts)
	}
	sqlOpts := &sql.TxOptions{ReadOnly: opts.AccessMode == pgx.ReadOnly}
	tx, err := p.sqlDB.BeginTx(ctx, sqlOpts)
	if err != nil {
		return nil, mapSQLiteErr(err)
	}
	return &sqlTx{tx: tx, db: p.sqlDB}, nil
}

// TryAdvisoryLock takes a session-level advisory lock across replicas (Postgres)
// or in-process (SQLite/libSQL). Returns (unlock, acquired, err).
func (p *Pool) TryAdvisoryLock(ctx context.Context, key int64) (func(), bool, error) {
	if p.pg == nil {
		if !globalLocks.TryLock(key) {
			return nil, false, nil
		}
		return func() { globalLocks.Unlock(key) }, true, nil
	}
	conn, err := p.pg.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&got); err != nil || !got {
		if err != nil {
			_ = conn.Hijack().Close(context.WithoutCancel(ctx))
		} else {
			conn.Release()
		}
		return nil, false, err
	}
	return func() {
		bg := context.WithoutCancel(ctx)
		var released bool
		if err := conn.QueryRow(bg, `SELECT pg_advisory_unlock($1)`, key).Scan(&released); err != nil || !released {
			_ = conn.Hijack().Close(bg)
			return
		}
		conn.Release()
	}, true, nil
}

// Listen subscribes to Postgres LISTEN channels or in-process SQLite/libSQL notifications.
func (p *Pool) Listen(ctx context.Context, channels ...string) (<-chan Notification, func(), error) {
	if p.pg == nil {
		ch, cancel := globalHub.Subscribe(channels...)
		return ch, cancel, nil
	}
	conn, err := p.pg.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	var stmts []string
	for _, c := range channels {
		stmts = append(stmts, "LISTEN "+c)
	}
	if _, err := conn.Exec(ctx, strings.Join(stmts, "; ")); err != nil {
		conn.Release()
		return nil, nil, err
	}
	out := make(chan Notification, 64)
	lctx, lcancel := context.WithCancel(ctx)
	go func() {
		defer close(out)
		defer conn.Release()
		defer conn.Conn().Close(context.Background())
		for {
			n, err := conn.Conn().WaitForNotification(lctx)
			if err != nil {
				return
			}
			select {
			case out <- Notification{Channel: n.Channel, Payload: n.Payload}:
			case <-lctx.Done():
				return
			}
		}
	}()
	return out, lcancel, nil
}

func migrateSQLite(ctx context.Context, p *Pool, fsys fs.FS) error {
	schemaBytes, err := fs.ReadFile(fsys, "sqlite/schema.sql")
	if err != nil {
		return fmt.Errorf("read sqlite schema: %w", err)
	}
	schemaSQL := string(schemaBytes)
	if runtime.GOOS == "js" {
		// sql.js is compiled without FTS5; search uses the Go ts_match/ts_rank scalar functions.
		var kept []string
		for _, line := range strings.Split(schemaSQL, "\n") {
			if strings.Contains(strings.ToLower(line), "using fts5") {
				continue
			}
			kept = append(kept, line)
		}
		schemaSQL = strings.Join(kept, "\n")
	}
	if _, err := p.sqlDB.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply sqlite schema: %w", err)
	}
	if _, err := p.sqlDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at text NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')))`); err != nil {
		return err
	}
	// Idempotent incremental column upgrades for existing SQLite databases.
	for _, stmt := range []string{
		`ALTER TABLE share_links ADD COLUMN custom_host text`,
		`ALTER TABLE share_links ADD COLUMN theme_json text`,
		`ALTER TABLE share_links ADD COLUMN host_rel text`,
	} {
		_, _ = p.sqlDB.ExecContext(ctx, stmt)
	}
	_, err = p.sqlDB.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (name) VALUES ('sqlite_baseline_0113')`)
	return err
}

// Ensure SQLite / PG pool errors preserve expected sentinel checks.
var ErrUnsupported = errors.New("unsupported on current database driver")
