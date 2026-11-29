package sqlexec

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// A file with an fts5 table whose config the module would reject, a view
// over it and a trigger reading it: describe lists the virtual table (no
// columns, no count) and the view (no columns: they would need the module),
// validate and writes that touch no virtual table work, and nothing says
// the module ran (docs/databases.md, "Virtual tables").
func TestVirtualTableFileWithoutModuleCode(t *testing.T) {
	path := file(t, "CREATE VIRTUAL TABLE f USING fts5(body)", "INSERT INTO f VALUES ('secret words')",
		"CREATE VIEW v AS SELECT * FROM f", "CREATE TABLE log (n)",
		"CREATE TRIGGER tr AFTER INSERT ON log BEGIN INSERT INTO t (x) SELECT count(*) FROM f; END",
		"UPDATE f_config SET v = 99 WHERE k = 'version'")
	r := runner(t)
	ctx := context.Background()
	ran := func(err error) bool { return err != nil && strings.Contains(err.Error(), "fts5 file format") }

	rep, err := r.Run(ctx, &Job{Kind: "info", Path: path, Limits: lim, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if f := FindTable(rep.Tables, "f"); f == nil || !f.Virtual || f.Rows != nil || len(f.Columns) != 0 {
		t.Fatalf("virtual table listed as %+v", f)
	}
	if v := FindTable(rep.Tables, "v"); v == nil || len(v.Columns) != 0 {
		t.Fatalf("view over a virtual table listed as %+v", v)
	}
	if FindTable(rep.Tables, "f_data") == nil {
		t.Fatal("shadow tables are listed")
	}
	if _, err := r.Run(ctx, &Job{Kind: "validate", Path: path, Limits: lim, Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if _, err := r.Run(ctx, &Job{Kind: "rows", Path: path, Limits: lim, Timeout: 5 * time.Second, Grid: GridIn{Table: "v", Limit: 10}}); err == nil || ran(err) {
		t.Fatalf("grid on a view over a virtual table: %v", err)
	}
	if _, err := r.Run(ctx, &Job{Kind: "write", Path: path, Mode: sqlitedb.Write, Limits: lim, Timeout: 5 * time.Second, Steps: []Step{{SQL: "INSERT INTO t (x) VALUES ('a')"}}}); err != nil {
		t.Fatalf("a write that touches no virtual table: %v", err)
	}
	if _, err := r.Run(ctx, &Job{Kind: "write", Path: path, Mode: sqlitedb.Write, Limits: lim, Timeout: 5 * time.Second, Steps: []Step{{SQL: "INSERT INTO log VALUES (1)"}}}); err == nil || ran(err) {
		t.Fatalf("a write whose trigger reads the virtual table: %v", err)
	}
}
