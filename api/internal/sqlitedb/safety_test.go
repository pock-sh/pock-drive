package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// testHeap is the SQLite heap limit for this package's tests, set once
// before any connection opens (the worker process does the same).
const testHeap = 48 << 20

func TestMain(m *testing.M) {
	if err := SetHeapLimit(testHeap, testHeap/2); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	removeLayer() // a no-op unless built with -tags sqlexec_testhooks
	os.Exit(m.Run())
}

// without turns layers off for one test (on top of any removed for the run).
func without(t *testing.T, set func()) {
	t.Helper()
	saved := layers
	set()
	t.Cleanup(func() { layers = saved })
}

// rawDB writes a file with the plain driver: what a hostile upload can be.
func rawDB(t *testing.T, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "raw.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return path
}

// ---- one test per layer: each removes the other layers that would also
// stop the attack, so it fails when (only) its own layer is removed ----

func TestLayerAuthorizer(t *testing.T) {
	without(t, func() { layers.attach, layers.noReadOnly, layers.noQueryOnly = true, true, true })
	path := fixture(t)
	other := filepath.Join(t.TempDir(), "other.db")
	err := refused(t, path, Write, "ATTACH '"+other+"' AS other")
	if !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("ATTACH: %v", err)
	}
	d := open(t, path, Read)
	if _, err := d.Select(context.Background(), "INSERT INTO item (name) VALUES ('x')"); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("write on a read connection: %v", err)
	}
}

func TestLayerAttachLimit(t *testing.T) {
	without(t, func() { layers.noAuthorizer = true })
	path := fixture(t)
	other := filepath.Join(t.TempDir(), "other.db")
	err := refused(t, path, Write, "ATTACH '"+other+"' AS other")
	if !strings.Contains(err.Error(), "too many attached") {
		t.Fatalf("ATTACH: %v", err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatal("ATTACH created the file")
	}
}

func TestLayerReadOnlyConnection(t *testing.T) {
	without(t, func() { layers.noAuthorizer, layers.noQueryOnly = true, true })
	path := fixture(t)
	before := sum(t, path)
	d := open(t, path, Read)
	if _, err := d.Select(context.Background(), "INSERT INTO item (name) VALUES ('x')"); err == nil {
		t.Fatal("wrote through a read-only connection")
	}
	d.Close()
	if sum(t, path) != before {
		t.Fatal("the file changed")
	}
}

func TestLayerQueryOnly(t *testing.T) {
	without(t, func() { layers.noAuthorizer, layers.noReadOnly = true, true })
	path := fixture(t)
	before := sum(t, path)
	d := open(t, path, Read)
	if _, err := d.Select(context.Background(), "INSERT INTO item (name) VALUES ('x')"); err == nil {
		t.Fatal("wrote with query_only on")
	}
	d.Close()
	if sum(t, path) != before {
		t.Fatal("the file changed")
	}
}

func TestLayerDefensive(t *testing.T) {
	without(t, func() { layers.noAuthorizer = true })
	path := fixture(t)
	d := open(t, path, Manage)
	ctx := context.Background()
	if err := d.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	_, _ = d.Exec(ctx, "PRAGMA writable_schema = ON", nil)
	_, err := d.Exec(ctx, "UPDATE sqlite_schema SET sql = 'CREATE TABLE item (x)' WHERE name = 'item'", nil)
	if err == nil || !strings.Contains(err.Error(), "may not be modified") {
		t.Fatalf("catalogue write: %v", err)
	}
}

func TestLayerTrustedSchemaOff(t *testing.T) {
	// A view planted in the file uses a virtual table that isn't marked
	// innocuous (a pragma's); with trusted_schema off the file's own schema
	// can't run it.
	without(t, func() { layers.noAuthorizer = true })
	path := rawDB(t, "CREATE TABLE t (x)", "CREATE VIEW opts AS SELECT * FROM pragma_compile_options")
	r := open(t, path, Read)
	if _, err := r.Select(context.Background(), "SELECT * FROM opts"); err == nil || !strings.Contains(err.Error(), "unsafe use") {
		t.Fatalf("a view in the file ran a pragma: %v", err)
	}
}

func TestLayerTempInMemory(t *testing.T) {
	// A configuration check: temp_store=MEMORY keeps sorts and temporary
	// b-trees off disk (their memory counts against the heap limit).
	without(t, func() { layers.noAuthorizer = true })
	path := fixture(t)
	for _, mode := range []Mode{Read, Write, Manage} {
		d := open(t, path, mode)
		res, err := d.Select(context.Background(), "PRAGMA temp_store")
		if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != int64(2) {
			t.Fatalf("%s: temp_store %v %v", mode, res, err)
		}
	}
}

// ---- memory ----

func TestHeapLimitRefusesMemoryBomb(t *testing.T) {
	if HeapLimit() != testHeap {
		t.Fatalf("heap limit %d", HeapLimit())
	}
	path := fixture(t)
	lim := testLimits
	lim.MaxResultBytes = 1 << 30 // only the heap limit stands in the way
	lim.Statement = 10 * time.Second
	d, err := Open(context.Background(), path, Read, lim, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cols := make([]string, 20)
	for i := range cols {
		cols[i] = fmt.Sprintf("zeroblob(%d) AS c%d", 4<<20, i) // 80 MiB in one row
	}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	_, err = d.Query(context.Background(), "SELECT "+strings.Join(cols, ", "), nil, BlobsSize)
	runtime.ReadMemStats(&m1)
	if !errors.Is(err, ErrNoMemory) {
		t.Fatalf("want out of memory, got %v", err)
	}
	if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 2*testHeap {
		t.Fatalf("allocated %d MiB in Go before refusing", alloc>>20)
	}
	// A sort is held in memory (temp_store) and refused the same way.
	_, err = d.Query(context.Background(),
		"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c LIMIT 400) SELECT length(b) FROM (SELECT randomblob(1000000) AS b FROM c ORDER BY 1) LIMIT 1", nil, BlobsSize)
	if !errors.Is(err, ErrNoMemory) {
		t.Fatalf("sort: want out of memory, got %v", err)
	}
	if used := MemoryUsed(); used > testHeap/2 {
		t.Fatalf("SQLite still holds %d MiB", used>>20)
	}
}

func TestResultBytesCountedPerRow(t *testing.T) {
	path := fixture(t)
	lim := testLimits
	lim.MaxResultBytes = 1 << 20
	d, err := Open(context.Background(), path, Read, lim, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	// One row over the limit is refused, not returned whole.
	if _, err := d.Query(ctx, "SELECT zeroblob(900000) AS a, zeroblob(900000) AS b", nil, BlobsBase64); !errors.Is(err, ErrResultTooLarge) {
		t.Fatalf("wide row: %v", err)
	}
	// Rows stop before the limit is passed.
	res, err := d.Query(ctx, "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c LIMIT 50) SELECT zeroblob(100000) FROM c", nil, BlobsBase64)
	if err != nil || !res.Truncated || len(res.Rows) == 0 || len(res.Rows) > 8 {
		t.Fatalf("rows %d truncated %v err %v", len(res.Rows), res != nil && res.Truncated, err)
	}
}

func TestEngineLimits(t *testing.T) {
	path := fixture(t)
	d := open(t, path, Read)
	ctx := context.Background()
	deep := strings.Repeat("(", 150) + "1" + strings.Repeat(")", 150)
	plus := "1" + strings.Repeat("+1", 150)
	var compound []string
	for i := 0; i < 60; i++ {
		compound = append(compound, "SELECT 1")
	}
	var args []string
	for i := 0; i < 110; i++ {
		args = append(args, "1")
	}
	var cols []string
	for i := 0; i < 1100; i++ {
		cols = append(cols, "1")
	}
	for _, c := range []struct{ q, want string }{
		{fmt.Sprintf("SELECT zeroblob(%d)", DefaultMaxValue+1), "value size limit"},
		{"SELECT 'a' LIKE '" + strings.Repeat("%a", 600) + "'", "too complex"},
		{"SELECT " + plus, "too large"},
		{"SELECT " + deep + " + " + plus, "too large"},
		{strings.Join(compound, " UNION ALL "), "too many terms"},
		{"SELECT max(" + strings.Join(args, ",") + ")", "too many arguments"},
		{"SELECT " + strings.Join(cols, ","), "too many columns"},
	} {
		_, err := d.Query(ctx, c.q, nil, BlobsSize)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()+" "+fmt.Sprint(errors.Unwrap(err))), c.want) {
			t.Errorf("%.60s…: want %q, got %v", c.q, c.want, err)
		}
	}
}

// ---- deadlines on the drive's own statements ----

func TestQuickCheckHasADeadline(t *testing.T) {
	// A CHECK constraint planted in the schema makes quick_check slow.
	path := rawDB(t, "CREATE TABLE t (x)",
		"WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c LIMIT 2000) INSERT INTO t SELECT i FROM c",
		"PRAGMA writable_schema = ON",
		"UPDATE sqlite_master SET sql = 'CREATE TABLE t (x CHECK (length(printf(''%.*c'', 4000000 + x - x, ''y'')) > 0))' WHERE name = 't'",
		"PRAGMA writable_schema = OFF")
	lim := testLimits
	lim.MaxBytes = 64 << 20
	lim.Statement = 500 * time.Millisecond
	d, err := Open(context.Background(), path, Write, lim, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	start := time.Now()
	err = d.QuickCheck(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("want timeout, got %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("stopped only after %s", took)
	}
}

// ---- virtual tables and migrations ----

// disguisedVirtual: files whose virtual tables hide from a naive reading of
// the schema text (a comment between keywords, the schema row's name not
// the table's), written the way a hostile upload can be.
func disguisedVirtual(t *testing.T) map[string]string {
	t.Helper()
	fix := func(stmts ...string) string {
		return rawDB(t, append([]string{"CREATE VIRTUAL TABLE r USING rtree(id, a, b)", "INSERT INTO r VALUES (7, 0, 1)", "PRAGMA writable_schema = ON"},
			append(stmts, "PRAGMA writable_schema = OFF")...)...)
	}
	return map[string]string{
		"comment":  fix("UPDATE sqlite_schema SET sql = 'CREATE/**/VIRTUAL TABLE r USING rtree(id, a, b)' WHERE name = 'r'"),
		"comment2": fix("UPDATE sqlite_schema SET sql = 'CREATE VIRTUAL/*x*/TABLE r USING rtree(id, a, b)' WHERE name = 'r'"),
		"linecmt":  fix("UPDATE sqlite_schema SET sql = 'CREATE --x' || char(10) || 'VIRTUAL TABLE r USING rtree(id, a, b)' WHERE name = 'r'"),
		"quoted":   fix(`UPDATE sqlite_schema SET sql = 'CREATE VIRTUAL TABLE "r" USING rtree(id, a, b)' WHERE name = 'r'`),
		"renamed":  fix("UPDATE sqlite_schema SET name = 'zzz' WHERE name = 'r'"),
	}
}

// virtualRefused checks r (an rtree, whose reads trip no other rule) can't
// be read or written in any mode.
func virtualRefused(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	for _, mode := range []Mode{Read, Write, Manage} {
		d, err := Open(ctx, path, mode, testLimits, false)
		if err != nil {
			// SQLite refuses the whole file (a schema row it can't load):
			// as safe as refusing the table.
			continue
		}
		if !d.Virtual("r") {
			t.Errorf("mode %v: r not recognised as virtual", mode)
		}
		if mode == Read {
			if _, err := d.Query(ctx, "SELECT * FROM r", nil, BlobsSize); err == nil {
				t.Errorf("read mode: read the rtree")
			}
			d.Close()
			continue
		}
		if err := d.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if res, err := d.Exec(ctx, "SELECT * FROM r", nil); err == nil {
			t.Errorf("mode %v: read the rtree: %v", mode, res.Rows)
		}
		if _, err := d.Exec(ctx, "INSERT INTO r VALUES (8, 2, 3)", nil); err == nil {
			t.Errorf("mode %v: wrote the rtree", mode)
		}
		d.Close()
	}
}

// The authorizer's deny of virtual tables, on its own: an rtree in write
// mode trips no other rule (DRIVE_SQLITEDB_REMOVE=virtualdeny fails this).
func TestVirtualTablesListedNotRead(t *testing.T) {
	path := rawDB(t, "CREATE VIRTUAL TABLE f USING fts5(x)", "INSERT INTO f VALUES ('hello world')",
		"CREATE VIRTUAL TABLE r USING rtree(id, a, b)", "INSERT INTO r VALUES (1, 0, 1)",
		"CREATE VIRTUAL TABLE g USING geopoly(a)", "INSERT INTO g(_shape) VALUES ('[[0,0],[1,0],[1,1],[0,0]]')",
		"CREATE TABLE plain (x)", "INSERT INTO plain VALUES (1)")
	ctx := context.Background()
	r := open(t, path, Read)
	if !r.Virtual("f") || !r.Virtual("R") || !r.Virtual("g") || r.Virtual("plain") || r.Virtual("f_data") {
		t.Fatal("virtual tables not recognised")
	}
	for _, q := range []string{`SELECT count(*) FROM "f"`, `SELECT x FROM f WHERE f MATCH 'hello'`, `SELECT * FROM r`, `SELECT * FROM plain, f`, `SELECT rowid FROM g`} {
		if _, err := r.Select(ctx, q); err == nil {
			t.Errorf("%s: read a virtual table", q)
		}
		if _, err := r.Query(ctx, q, nil, BlobsSize); err == nil {
			t.Errorf("%s: read a virtual table", q)
		}
	}
	if err := r.QuickCheck(ctx); err != nil {
		t.Fatalf("quick_check: %v", err)
	}
	virtualRefused(t, path)
	for _, q := range []string{"SELECT rowid FROM g", "INSERT INTO g(_shape) VALUES ('[[0,0],[2,0],[2,2],[0,0]]')"} {
		refused(t, path, Write, q)
	}
	for _, q := range []string{"INSERT INTO f VALUES ('x')", "DELETE FROM r", "INSERT INTO f(f) VALUES ('delete-all')"} {
		refused(t, path, Write, q)
	}
	refused(t, path, Manage, "ALTER TABLE f RENAME TO g2")
	refused(t, path, Manage, "DROP TABLE f")
}

// Found from what SQLite parsed, whatever the text says
// (DRIVE_SQLITEDB_REMOVE=virtuallist fails this).
func TestVirtualFoundBySQLite(t *testing.T) {
	without(t, func() { layers.noTextVirtual = true })
	for name, path := range disguisedVirtual(t) {
		t.Run(name, func(t *testing.T) { virtualRefused(t, path) })
	}
}

// Found from the schema text with the real lexer, the second layer
// (DRIVE_SQLITEDB_REMOVE=virtualtext fails this).
func TestVirtualFoundByText(t *testing.T) {
	without(t, func() { layers.noListVirtual = true })
	for name, path := range disguisedVirtual(t) {
		t.Run(name, func(t *testing.T) { virtualRefused(t, path) })
	}
	for text, want := range map[string]bool{
		"CREATE TABLE a (x)": true, "create table if not exists \"a b\" (x)": true, "CREATE TABLE main.a(x)": true,
		"CREATE VIRTUAL TABLE a USING fts5(x)": false, "CREATE/**/VIRTUAL TABLE a USING x": false, "CREATE 'oops": false, "": false,
	} {
		if got, _ := plainCreateTable(text); got != want {
			t.Errorf("%q: plain=%v", text, got)
		}
	}
}

// poisonedFTS5 is a file whose fts5 table has a config the module rejects
// when it connects: any error naming the fts5 file format is module code
// that ran on the file's shadow data. v is a view over it, and plain's
// trigger reads it.
func poisonedFTS5(t *testing.T, extra ...string) string {
	t.Helper()
	return rawDB(t, append([]string{
		"CREATE VIRTUAL TABLE f USING fts5(x)", "INSERT INTO f VALUES ('hello')",
		"CREATE TABLE plain (x)", "CREATE TABLE log (n)", "CREATE TABLE f_notes (x)",
		"CREATE VIEW v AS SELECT * FROM f",
		"UPDATE f_config SET v = 99 WHERE k = 'version'",
	}, extra...)...)
}

// moduleRan runs q in mode on a fresh connection and reports what it said
// when that shows fts5 code ran.
func moduleRan(t *testing.T, path string, mode Mode, q string) (string, bool) {
	t.Helper()
	ctx := context.Background()
	d, err := Open(ctx, path, mode, testLimits, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var res *Result
	if mode == Read {
		res, err = d.Query(ctx, q, nil, BlobsSize)
	} else {
		if err := d.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		res, err = d.Exec(ctx, q, nil)
	}
	out := fmt.Sprint(err)
	if err == nil {
		out = fmt.Sprint(res.Rows)
	}
	return out, strings.Contains(out, "fts5 file format")
}

// No module runs on the file's shadow data: the connection has no
// virtual-table modules at all, so the info pragmas, count(*), a view, and
// a bare quick_check or integrity_check never connect the fts5 table
// (DRIVE_SQLITEDB_REMOVE=modules fails this).
func TestNoModuleCodeOnShadowData(t *testing.T) {
	path := poisonedFTS5(t)
	queries := []string{
		"PRAGMA table_info(f)", "PRAGMA table_xinfo(f)", "SELECT * FROM pragma_table_info('f')", "PRAGMA index_list(f)",
		"PRAGMA quick_check", "PRAGMA integrity_check", "PRAGMA integrity_check(f)", "SELECT * FROM pragma_quick_check",
		"SELECT count(*) FROM main.f", `SELECT * FROM "MAIN"."F"`, "SELECT * FROM v", "PRAGMA table_info(v)",
		"PRAGMA main.table_list", "SELECT x FROM f WHERE f MATCH 'hello'",
	}
	for _, mode := range []Mode{Read, Write, Manage} {
		for _, q := range queries {
			if out, ran := moduleRan(t, path, mode, q); ran {
				t.Errorf("mode %v: %s ran fts5: %s", mode, q, out)
			}
		}
		d := open(t, path, mode)
		if !d.Virtual("f") || d.Virtual("f_data") || d.Virtual("v") {
			t.Errorf("mode %v: virtual tables listed wrong", mode)
		}
		if err := d.QuickCheck(context.Background()); err != nil {
			t.Errorf("mode %v: QuickCheck: %v", mode, err)
		}
		d.Close()
	}
	for _, q := range []string{"CREATE TABLE copy AS SELECT * FROM v", "DROP TABLE f", "ALTER TABLE f RENAME TO g"} {
		if out, ran := moduleRan(t, path, Manage, q); ran || !strings.Contains(out, "no such module") && !strings.Contains(out, "not authorized") && !strings.Contains(out, "may not be altered") {
			t.Errorf("%s: %s", q, out)
		}
	}
}

// A write to a plain table whose trigger reads or writes the virtual table
// is refused before the module runs; a write that touches no virtual table
// still works and the file still checks out after it (the drive's
// integrity check after a write) (DRIVE_SQLITEDB_REMOVE=modules fails this).
func TestTriggerOnVirtualTableRefused(t *testing.T) {
	ctx := context.Background()
	for name, trig := range map[string]string{
		"reads":  "CREATE TRIGGER tr AFTER INSERT ON plain BEGIN INSERT INTO log SELECT count(*) FROM f; END",
		"writes": "CREATE TRIGGER tr AFTER INSERT ON plain BEGIN INSERT INTO f VALUES (new.x); END",
	} {
		path := poisonedFTS5(t, trig)
		for _, mode := range []Mode{Write, Manage} {
			out, ran := moduleRan(t, path, mode, "INSERT INTO plain VALUES ('z')")
			if ran || !strings.Contains(out, "no such module") && !strings.Contains(out, "not authorized") {
				t.Errorf("%s, mode %v: insert firing the trigger: %s", name, mode, out)
			}
		}
		d := open(t, path, Write)
		if err := d.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, "INSERT INTO log VALUES (1)", nil); err != nil {
			t.Fatalf("%s: a write without the trigger: %v", name, err)
		}
		if err := d.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := d.QuickCheck(ctx); err != nil {
			t.Fatalf("%s: QuickCheck after a write: %v", name, err)
		}
		d.Close()
		for _, q := range []string{"PRAGMA quick_check", "PRAGMA integrity_check"} {
			if out, ran := moduleRan(t, path, Write, q); ran || out != "[[ok]]" {
				t.Errorf("%s: %s after a write: %s", name, q, out)
			}
		}
	}
}

// Shadow tables are read but not changed: with the module gone SQLite no
// longer knows them, so the drive matches them by name.
func TestShadowTablesReadOnly(t *testing.T) {
	path := poisonedFTS5(t)
	d := open(t, path, Read)
	if _, err := d.Query(context.Background(), "SELECT * FROM f_content", nil, BlobsSize); err != nil {
		t.Errorf("reading a shadow table: %v", err)
	}
	for _, q := range []string{"INSERT INTO f_content VALUES (99, 'x')", "DELETE FROM f_data", "UPDATE f_config SET v = 4"} {
		refused(t, path, Write, q)
		refused(t, path, Manage, q)
	}
	refused(t, path, Manage, "ALTER TABLE f_content RENAME TO zz")
	refused(t, path, Manage, "DROP TABLE f_idx")
	w := open(t, path, Write)
	if err := w.Begin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(context.Background(), "INSERT INTO f_notes VALUES (1)", nil); err != nil {
		t.Errorf("f_notes is not a shadow table: %v", err)
	}
}

// Virtual-table text in a schema row of another type is a virtual table
// too: SQLite runs a row's text whatever its type says.
func TestVirtualTextInOtherRows(t *testing.T) {
	for text, want := range map[string]struct {
		virtual bool
		name    string
	}{
		"CREATE VIRTUAL TABLE hid USING rtree(id, a, b)":                   {true, "hid"},
		"CREATE/**/VIRTUAL TABLE IF NOT EXISTS main.\"h d\" USING fts5(x)": {true, "h d"},
		"CREATE VIEW v AS SELECT 1":                                        {false, ""},
		"CREATE UNIQUE INDEX i ON t (x)":                                   {false, ""},
		"CREATE TEMP TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END":     {false, ""},
		"CREATE 'oops": {true, ""},
		"":             {false, ""},
	} {
		if v, name := virtualText(text); v != want.virtual || name != want.name {
			t.Errorf("%q: virtual=%v name=%q", text, v, name)
		}
	}
	for _, typ := range []string{"view", "index", "trigger"} {
		path := rawDB(t, "CREATE TABLE plain (x)", "PRAGMA writable_schema = ON",
			"INSERT INTO sqlite_schema(type,name,tbl_name,rootpage,sql) VALUES ('"+typ+"','hid','plain',0,'CREATE VIRTUAL TABLE hid USING rtree(id,a,b)')",
			"PRAGMA writable_schema = OFF")
		for _, mode := range []Mode{Read, Write, Manage} {
			d, err := Open(context.Background(), path, mode, testLimits, false)
			if err != nil {
				continue // SQLite refuses the whole file: as safe
			}
			if !d.Virtual("hid") {
				t.Errorf("%s row, mode %v: hid not listed as virtual", typ, mode)
			}
			d.Close()
		}
	}
}

// ALTER TABLE is for migrations. In write mode three authorizer rules each
// refuse it: the ALTER rule, the engine's rename functions, and writing the
// catalogue. End to end they can't be told apart, so each rule is also
// checked on its own here (DRIVE_SQLITEDB_REMOVE=altermode fails this).
func TestMigrationsCanAlter(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []Mode{Read, Write} {
		p := &policy{mode: mode, virtual: map[string]bool{}}
		if p.authorize(sqlite.AuthAlterTable, "main", "item", "", "") != sqlite.AuthorizerDeny {
			t.Errorf("mode %v: the ALTER rule allows ALTER TABLE", mode)
		}
		if p.authorize(sqlite.AuthFunction, "", "sqlite_rename_table", "", "") != sqlite.AuthorizerDeny {
			t.Errorf("mode %v: the function rule allows sqlite_rename_table", mode)
		}
		if p.authorize(sqlite.AuthUpdate, "sqlite_master", "sql", "main", "") != sqlite.AuthorizerDeny {
			t.Errorf("mode %v: the catalogue rule allows writing sqlite_master", mode)
		}
	}
	m := &policy{mode: Manage, virtual: map[string]bool{"v": true}}
	if m.authorize(sqlite.AuthAlterTable, "main", "item", "", "") != sqlite.AuthorizerOK || m.authorize(sqlite.AuthAlterTable, "main", "v", "", "") != sqlite.AuthorizerDeny {
		t.Error("manage mode: ALTER of a table / a virtual table")
	}
	for _, q := range []string{"ALTER TABLE item RENAME TO thing", "ALTER TABLE item RENAME COLUMN name TO title", "ALTER TABLE item DROP COLUMN n", "ALTER TABLE item ADD COLUMN z TEXT"} {
		path := fixture(t)
		saved := layers.alterFunctionsAnyMode
		layers.alterFunctionsAnyMode = true
		refused(t, path, Write, q)
		layers.alterFunctionsAnyMode = saved
		d := open(t, path, Manage)
		if err := d.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if err := d.Commit(ctx); err != nil {
			t.Fatalf("%s: commit: %v", q, err)
		}
		if err := d.QuickCheck(ctx); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}
