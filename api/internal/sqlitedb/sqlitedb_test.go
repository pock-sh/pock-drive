package sqlitedb

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testLimits = Limits{MaxBytes: 1 << 20, Statement: 2 * time.Second, MaxRows: 100, MaxResultBytes: 1 << 20}

// fixture makes a small database with a table, a trigger and a row.
func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db.sqlite")
	d, err := Open(context.Background(), path, Manage, testLimits, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	if err := d.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE item (id INTEGER PRIMARY KEY, name TEXT NOT NULL, n INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE log (id INTEGER PRIMARY KEY, what TEXT)`,
		`CREATE TRIGGER item_log AFTER INSERT ON item BEGIN INSERT INTO log (what) VALUES (NEW.name); END`,
		`INSERT INTO item (name) VALUES ('first')`,
	} {
		if _, err := d.Exec(ctx, s, nil); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := d.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, path string, mode Mode) *DB {
	t.Helper()
	d, err := Open(context.Background(), path, mode, testLimits, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func sum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// refused runs stmt in a transaction on a mode connection and wants an error.
func refused(t *testing.T, path string, mode Mode, stmt string) error {
	t.Helper()
	ctx := context.Background()
	d, err := Open(ctx, path, mode, testLimits, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if mode == Read {
		_, err = d.Query(ctx, stmt, nil, BlobsBase64)
	} else {
		if err := d.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = d.Exec(ctx, stmt, nil)
	}
	if err == nil {
		t.Fatalf("%s mode ran %q", mode, stmt)
	}
	return err
}

func TestAttachAndDetachDenied(t *testing.T) {
	path := fixture(t)
	other := filepath.Join(t.TempDir(), "other.db")
	for _, mode := range []Mode{Read, Write, Manage} {
		refused(t, path, mode, "ATTACH '"+other+"' AS other")
		refused(t, path, mode, "DETACH main")
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatalf("ATTACH created %s", other)
	}
}

func TestLoadExtensionDenied(t *testing.T) {
	path := fixture(t)
	for _, mode := range []Mode{Read, Write, Manage} {
		err := refused(t, path, mode, "SELECT load_extension('/usr/lib/libz.dylib')")
		if !strings.Contains(err.Error(), "not authorized") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	// Not through a trigger either: the trigger is compiled into the
	// statement that fires it, under the same authorizer.
	ctx := context.Background()
	d := open(t, path, Manage)
	_ = d.Begin(ctx)
	if _, err := d.Exec(ctx, "CREATE TRIGGER sneaky AFTER INSERT ON item BEGIN SELECT load_extension('x'); END", nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	d.Close()
	err := refused(t, path, Write, "INSERT INTO item (name) VALUES ('fires the trigger')")
	if !strings.Contains(err.Error(), "not authorized") && !strings.Contains(err.Error(), "unsafe use") {
		t.Fatalf("trigger: %v", err)
	}
}

func TestVacuumIntoDenied(t *testing.T) {
	path := fixture(t)
	target := filepath.Join(t.TempDir(), "copy.db")
	for _, mode := range []Mode{Read, Write, Manage} {
		refused(t, path, mode, "VACUUM INTO '"+target+"'")
		refused(t, path, mode, "VACUUM")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("VACUUM INTO wrote %s", target)
	}
}

func TestLocationAndJournalPragmasDenied(t *testing.T) {
	path := fixture(t)
	dir := t.TempDir()
	for _, mode := range []Mode{Read, Write, Manage} {
		for _, p := range []string{
			"PRAGMA journal_mode = WAL", "PRAGMA journal_mode = OFF", "PRAGMA locking_mode = NORMAL",
			"PRAGMA writable_schema = ON", "PRAGMA max_page_count = 100000000", "PRAGMA schema_version = 99",
			"PRAGMA temp_store_directory = '" + dir + "'", "PRAGMA temp_store = FILE", "PRAGMA mmap_size = 1000000",
			"PRAGMA query_only = OFF", "PRAGMA trusted_schema = ON", "PRAGMA synchronous = OFF", "PRAGMA cell_size_check = OFF",
		} {
			if mode == Read && !strings.HasPrefix(p, "PRAGMA") {
				continue
			}
			refused(t, path, mode, p)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		t.Fatalf("files appeared in %s", dir)
	}
	// Reading settings and table info is fine.
	d := open(t, path, Read)
	for _, q := range []string{"PRAGMA user_version", "PRAGMA table_info(item)", "SELECT * FROM pragma_table_info('item')"} {
		if _, err := d.Query(context.Background(), q, nil, BlobsBase64); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestOtherFilesUnreachable(t *testing.T) {
	path := fixture(t)
	for _, mode := range []Mode{Read, Write, Manage} {
		refused(t, path, mode, "SELECT readfile('/etc/passwd')")
		refused(t, path, mode, "SELECT * FROM sqlite_dbpage")
	}
	refused(t, path, Manage, "CREATE VIRTUAL TABLE f USING fts5(body)")
	refused(t, path, Manage, "CREATE TEMP TABLE scratch (x)")
	refused(t, path, Write, "INSERT INTO sqlite_dbpage (pgno, data) VALUES (1, zeroblob(4096))")
}

func TestReadsAreReadOnly(t *testing.T) {
	path := fixture(t)
	before := sum(t, path)
	for _, q := range []string{
		"INSERT INTO item (name) VALUES ('x')",
		"WITH x AS (SELECT 1) INSERT INTO item (name) SELECT 'x' FROM x",
		"DELETE FROM item",
		"UPDATE item SET n = 1",
		"CREATE TABLE t (x)",
		"DROP TABLE item",
		"SELECT 1; DELETE FROM item",
		"REINDEX",
		"ANALYZE",
		"PRAGMA user_version = 5",
	} {
		refused(t, path, Read, q)
	}
	if sum(t, path) != before {
		t.Fatal("a read changed the file")
	}
	d := open(t, path, Read)
	res, err := d.Query(context.Background(), "SELECT name FROM item WHERE id = :id", map[string]any{"id": int64(1)}, BlobsBase64)
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != "first" {
		t.Fatalf("read: %+v %v", res, err)
	}
}

func TestWritesCannotChangeSchemaOrTransaction(t *testing.T) {
	path := fixture(t)
	for _, q := range []string{"CREATE TABLE t (x)", "DROP TABLE log", "ALTER TABLE item ADD COLUMN y", "COMMIT", "ROLLBACK", "SAVEPOINT s", "PRAGMA user_version = 3"} {
		refused(t, path, Write, q)
	}
	refused(t, path, Manage, "COMMIT")
	refused(t, path, Manage, "ROLLBACK")
	// The trigger the schema owns still fires from a write.
	ctx := context.Background()
	d := open(t, path, Write)
	if err := d.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := d.Exec(ctx, "INSERT INTO item (name) VALUES (:name) RETURNING id", map[string]any{"name": "second"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changes != 2 || res.LastInsertRowID != 2 || len(res.Rows) != 1 || res.Rows[0][0] != int64(2) {
		t.Fatalf("insert result: %+v", res)
	}
	if err := d.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.QuickCheck(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRunawayQueryInterrupted(t *testing.T) {
	path := fixture(t)
	lim := testLimits
	lim.Statement = 200 * time.Millisecond
	for _, mode := range []Mode{Read, Write} {
		d, err := Open(context.Background(), path, mode, lim, false)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		q := "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT count(*) FROM c"
		if mode == Read {
			_, err = d.Query(context.Background(), q, nil, BlobsBase64)
		} else {
			_ = d.Begin(context.Background())
			_, err = d.Exec(context.Background(), q, nil)
		}
		d.Close()
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("%s: want timeout, got %v", mode, err)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("%s: interrupted only after %s", mode, took)
		}
	}
}

func TestSizeLimit(t *testing.T) {
	path := fixture(t)
	lim := testLimits
	lim.MaxBytes = 64 << 10
	d, err := Open(context.Background(), path, Write, lim, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	_ = d.Begin(ctx)
	_, err = d.Exec(ctx, "INSERT INTO item (name) VALUES (hex(randomblob(200000)))", nil)
	if !errors.Is(err, ErrFull) {
		t.Fatalf("want full, got %v", err)
	}
}

func TestRowLimitTruncates(t *testing.T) {
	path := fixture(t)
	lim := testLimits
	lim.MaxRows = 5
	d, err := Open(context.Background(), path, Read, lim, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	res, err := d.Query(context.Background(), "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c LIMIT 50) SELECT x FROM c", nil, BlobsBase64)
	if err != nil || len(res.Rows) != 5 || !res.Truncated {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sqlite")
	_ = os.WriteFile(path, []byte("hello, this is not a database at all, not even close"), 0o600)
	if _, err := Open(context.Background(), path, Read, testLimits, false); !errors.Is(err, ErrNotDatabase) {
		t.Fatalf("want not a database, got %v", err)
	}
}

func TestSplitScript(t *testing.T) {
	got, err := SplitScript(`-- header
PRAGMA foreign_keys = ON;
BEGIN;
CREATE TABLE a (x TEXT DEFAULT ';');
CREATE TRIGGER t AFTER INSERT ON a BEGIN UPDATE a SET x = 'y;z'; END;
/* trailing */ COMMIT;
;`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || !IsTransactionControl(got[1]) || !IsTransactionControl(got[4]) || IsTransactionControl(got[3]) {
		t.Fatalf("%d: %q", len(got), got)
	}
	if !strings.Contains(got[3], "END;") {
		t.Fatalf("trigger body cut: %q", got[3])
	}
	if _, err := SplitScript("SELECT 'open"); err == nil {
		t.Fatal("an unterminated string passed")
	}
}

func TestParamNames(t *testing.T) {
	got, err := ParamNames(`UPDATE t SET a = :a, b = @b -- :not
		WHERE c = $c AND d = ':nope' AND "e:x" = :a`)
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ParamNames("SELECT ?"); err == nil {
		t.Fatal("positional parameter accepted")
	}
}
