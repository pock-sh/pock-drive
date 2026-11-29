package e2e

// Tests from the review of the databases feature (docs/databases.md,
// "Safety", "Memory and time"): each one failed before its fix.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// rawSQLite builds a file with the plain driver: what a hostile upload can be.
func rawSQLite(t *testing.T, stmts ...string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "raw.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	raw.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func errBody(t *testing.T, b []byte) map[string]any {
	t.Helper()
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

// Validation of an uploaded version (quick_check, which evaluates CHECK
// constraints planted in the schema) ran with no deadline.
func TestDatabaseValidationHasADeadline(t *testing.T) {
	lim := core.DatabaseLimits{Statement: time.Second, Transaction: 2 * time.Second}
	e := dbSetup(t, lim)
	ch := e.as(member)
	hostile := rawSQLite(t, "CREATE TABLE t (x)",
		"WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c LIMIT 3000) INSERT INTO t SELECT i FROM c",
		"PRAGMA writable_schema = ON",
		"UPDATE sqlite_master SET sql = 'CREATE TABLE t (x CHECK (length(printf(''%.*c'', 4000000 + x - x, ''y'')) > 0))' WHERE name = 't'",
		"PRAGMA writable_schema = OFF")
	id := ch.upload(ch.root(), "evil.sqlite", "application/vnd.sqlite3", hostile)["id"].(string)
	start := time.Now()
	code, b, _ := ch.do("GET", "/api/v1/nodes/"+id+"/database", nil)
	took := time.Since(start)
	if code != 422 || errBody(t, b)["error"] != "statement_timeout" {
		t.Fatalf("GET /database on a hostile file: %d %.200s after %s", code, b, took)
	}
	if took > lim.Transaction+3*time.Second {
		t.Fatalf("stopped only after %s (transaction limit %s)", took, lim.Transaction)
	}
}

// One row of wide values was returned whole past max_result_bytes, and a
// row too big for memory was allocated.
func TestDatabaseWideRowsRefused(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{MaxResultBytes: 1 << 20})
	ch := e.as(member)
	id := createDB(ch, ch.root(), "w.sqlite")["node_id"].(string)
	q := func(cols int, size int) (int, map[string]any) {
		var sel []string
		for i := 0; i < cols; i++ {
			sel = append(sel, fmt.Sprintf("zeroblob(%d) AS c%d", size, i))
		}
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": "SELECT " + strings.Join(sel, ", ")})
		return code, errBody(t, b)
	}
	if code, b := q(3, 900_000); code != 422 || b["error"] != "result_too_large" {
		t.Fatalf("a 2.7 MB row under a 1 MiB limit: %d %v", code, b["error"])
	}
	if code, b := q(20, 4_000_000); code != 422 || b["error"] != "statement_memory" {
		t.Fatalf("an 80 MB row: %d %v", code, b["error"])
	}
	// The worker that ran out of memory is gone; the next read is fine.
	if v := scalar(ch, id, "SELECT count(*) FROM todo"); v != float64(0) {
		t.Fatalf("after: %v", v)
	}
}

// The drive's own reads (introspection, counts, the grid) bypassed the
// authorizer and ran virtual-table modules on the file's own shadow data.
func TestDatabaseVirtualTablesListedNotRead(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	file := rawSQLite(t, "CREATE TABLE plain (id INTEGER PRIMARY KEY, x)", "INSERT INTO plain (x) VALUES (1)",
		"CREATE VIRTUAL TABLE f USING fts5(body)", "INSERT INTO f VALUES ('hello world')",
		"CREATE VIRTUAL TABLE r USING rtree(id, a, b)", "INSERT INTO r VALUES (1, 0, 1)")
	id := ch.upload(ch.root(), "v.sqlite", "application/vnd.sqlite3", file)["id"].(string)
	info := ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
	seen := map[string]map[string]any{}
	for _, tb := range list(info["tables"]) {
		seen[tb["name"].(string)] = tb
	}
	for _, v := range []string{"f", "r"} {
		tb := seen[v]
		if tb == nil || tb["virtual"] != true || tb["rows"] != nil || len(list(tb["columns"])) != 0 {
			t.Fatalf("virtual table %s listed as %v", v, tb)
		}
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/rows", map[string]any{"table": v})
		if code != 422 || !strings.Contains(string(b), "previewable") {
			t.Fatalf("grid on %s: %d %.200s", v, code, b)
		}
		code, b, _ = ch.do("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": "SELECT * FROM " + v})
		if code != 422 || errBody(t, b)["error"] != "sql_error" {
			t.Fatalf("query on %s: %d %.200s", v, code, b)
		}
	}
	if p := seen["plain"]; p == nil || p["rows"] != float64(1) {
		t.Fatalf("plain table: %v", p)
	}
}

// Migrations could not rename a table or a column or drop a column.
func TestDatabaseMigrationsAlterTables(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := createDB(ch, ch.mkdir(ch.root(), "M"), "m.sqlite")["node_id"].(string)
	for i, q := range []string{
		"ALTER TABLE note RENAME TO memo",
		"ALTER TABLE memo RENAME COLUMN body TO text",
		"ALTER TABLE memo ADD COLUMN scratch TEXT",
		"ALTER TABLE memo DROP COLUMN scratch",
	} {
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/migrate", map[string]any{"operation_id": fmt.Sprintf("m%d", i), "sql": q})
		if code != 200 {
			t.Fatalf("%s: %d %.300s", q, code, b)
		}
	}
	cols := []string{}
	for _, tb := range list(ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["tables"]) {
		for _, c := range list(tb["columns"]) {
			cols = append(cols, tb["name"].(string)+"."+c["name"].(string))
		}
	}
	got := strings.Join(cols, " ")
	if !strings.Contains(got, "memo.text") || strings.Contains(got, "note.") || strings.Contains(got, "scratch") {
		t.Fatalf("after the migrations: %s", got)
	}
}
