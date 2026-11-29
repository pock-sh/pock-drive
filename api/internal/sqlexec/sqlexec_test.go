package sqlexec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

func TestMain(m *testing.M) {
	Main() // this test binary is also the worker
	os.Exit(m.Run())
}

var lim = sqlitedb.Limits{MaxBytes: 64 << 20, Statement: time.Second, MaxRows: 100, MaxResultBytes: 1 << 20}

func runner(t *testing.T) *Runner {
	t.Helper()
	r, err := New(Config{Dir: t.TempDir(), Grace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func file(t *testing.T, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, s := range append([]string{"CREATE TABLE t (id INTEGER PRIMARY KEY, x)"}, stmts...) {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return path
}

// within fails the test if fn has not returned after d: what a deadline
// that doesn't really interrupt looks like.
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("still running after %s", d)
	}
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestWorkerRunsUnderItsLimits(t *testing.T) {
	r := runner(t)
	rep, err := r.Run(context.Background(), &Job{Kind: "info", Path: file(t), Limits: lim, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	hard, _, golimit, data := shares(DefaultWorkerBytes)
	if rep.HeapLimit != hard || rep.GoLimit != golimit {
		t.Fatalf("heap %d go %d", rep.HeapLimit, rep.GoLimit)
	}
	if runtime.GOOS == "linux" && rep.DataLimit != data {
		t.Fatalf("RLIMIT_DATA %d", rep.DataLimit)
	}
	if len(rep.Tables) != 1 || rep.Tables[0].Rows == nil {
		t.Fatalf("tables %+v", rep.Tables)
	}
}

func TestWorkerGetsNoEnvironment(t *testing.T) {
	t.Setenv("DRIVE_S3_SECRET_KEY", "not-for-workers")
	rep, err := runner(t).Run(context.Background(), &Job{Kind: kindEnv, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rep.Checks, childEnv+"=1") {
		t.Fatalf("no environment came back: %q", rep.Checks)
	}
	for _, kv := range rep.Checks {
		if strings.HasPrefix(kv, "DRIVE_S3") || strings.Contains(kv, "not-for-workers") {
			t.Fatalf("worker environment has %q", kv)
		}
	}
}

func TestWorkerKilledAtDeadline(t *testing.T) {
	r := runner(t)
	within(t, 5*time.Second, func() {
		start := time.Now()
		_, err := r.Run(context.Background(), &Job{Kind: kindSleep, Timeout: 500 * time.Millisecond})
		if code(err) != CodeTimeout {
			t.Errorf("want timeout, got %v", err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("killed only after %s", took)
		}
	})
}

// instr() on two long strings is quadratic and runs inside one SQLite
// opcode, so sqlite3_interrupt can't stop it; only killing the worker does.
func TestUninterruptibleFunctionStopped(t *testing.T) {
	path := file(t, "INSERT INTO t (x) VALUES (printf('%.*c', 2000000, 'a'))")
	q := "SELECT instr(x, printf('%.*c', 500000, 'a') || 'b') FROM t"
	within(t, 8*time.Second, func() {
		start := time.Now()
		_, err := runner(t).Run(context.Background(), &Job{Kind: "query", Path: path, SQL: q, Limits: lim, Timeout: time.Second})
		if code(err) != CodeTimeout {
			t.Errorf("want timeout, got %v", err)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("stopped only after %s", took)
		}
	})
}

func TestMemoryBombRefusedInWorker(t *testing.T) {
	path := file(t)
	big := lim
	big.MaxResultBytes = 1 << 30
	var cols []string
	for i := 0; i < 20; i++ {
		cols = append(cols, "zeroblob(4000000)")
	}
	_, err := runner(t).Run(context.Background(), &Job{Kind: "query", Path: path, SQL: "SELECT " + strings.Join(cols, ","),
		Blobs: sqlitedb.BlobsSize, Limits: big, Timeout: 10 * time.Second})
	if code(err) != CodeNoMemory {
		t.Fatalf("want out of memory, got %v", err)
	}
}

func TestGridCutsValues(t *testing.T) {
	path := file(t, "INSERT INTO t (x) VALUES (zeroblob(5000))", "INSERT INTO t (x) VALUES (printf('%.*c', 3000, 'é'))", "INSERT INTO t (x) VALUES ('short')")
	rep, err := runner(t).Run(context.Background(), &Job{Kind: "rows", Path: path, Limits: lim, Timeout: 5 * time.Second,
		Grid: GridIn{Table: "t", Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	g := rep.Grid
	var rows, keys []json.RawMessage
	if json.Unmarshal(g.Rows, &rows) != nil || json.Unmarshal(g.Keys, &keys) != nil || g.Total != 3 || len(rows) != 3 || len(keys) != 3 {
		t.Fatalf("grid %+v", g)
	}
	var cells [3][]any
	for i := range cells {
		if err := json.Unmarshal(rows[i], &cells[i]); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := cells[0][1].(map[string]any); v["$blob_size"] != 5000.0 {
		t.Fatalf("blob %+v", cells[0][1])
	}
	if v, _ := cells[1][1].(map[string]any); v["$length"] != 6000.0 || len(v["$text"].(string)) > TextCut || !strings.HasPrefix(v["$text"].(string), "éé") {
		t.Fatalf("text %+v", cells[1][1])
	}
	if cells[2][1] != "short" {
		t.Fatalf("short %+v", cells[2][1])
	}
}

func TestVirtualTableNotPreviewable(t *testing.T) {
	path := file(t, "CREATE VIRTUAL TABLE f USING fts5(body)", "INSERT INTO f VALUES ('secret words')")
	r := runner(t)
	rep, err := r.Run(context.Background(), &Job{Kind: "info", Path: path, Limits: lim, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	f := FindTable(rep.Tables, "f")
	if f == nil || !f.Virtual || f.Rows != nil || len(f.Columns) != 0 {
		t.Fatalf("virtual table listed as %+v", f)
	}
	if FindTable(rep.Tables, "f_data") == nil {
		t.Fatal("shadow tables are ordinary tables and listed")
	}
	_, err = r.Run(context.Background(), &Job{Kind: "rows", Path: path, Limits: lim, Timeout: 5 * time.Second, Grid: GridIn{Table: "f", Limit: 10}})
	if code(err) != CodeInvalid {
		t.Fatalf("grid on a virtual table: %v", err)
	}
}

func TestWriteSteps(t *testing.T) {
	path := file(t, "INSERT INTO t (x) VALUES ('a')")
	r := runner(t)
	rep, err := r.Run(context.Background(), &Job{Kind: "write", Path: path, Mode: sqlitedb.Write, Limits: lim, Timeout: 5 * time.Second,
		Steps: []Step{
			{SQL: "INSERT INTO t (x) VALUES (:v) RETURNING id", Params: Values(map[string]any{"v": []byte{1, 2}})},
			{Edit: &Edit{Op: "update", Table: "t", Key: Values(map[string]any{"id": int64(1)}), Values: Values(map[string]any{"x": "b"})}},
		}, Check: []string{"SELECT x FROM t"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 2 || string(rep.Steps[0].Rows) != "[[2]]" || rep.Steps[1].Changes != 1 {
		t.Fatalf("steps %+v", rep.Steps)
	}
	_, err = r.Run(context.Background(), &Job{Kind: "write", Path: path, Mode: sqlitedb.Write, Limits: lim, Timeout: 5 * time.Second,
		Steps: []Step{{Edit: &Edit{Op: "delete", Table: "t", Key: Values(map[string]any{"id": int64(99)})}}}})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeStale || e.Index != 0 {
		t.Fatalf("stale edit: %v", err)
	}
}

// A worker over its memory budget says so on its status pipe and the
// drive reports statement_memory, whatever its stderr says
// (DRIVE_SQLEXEC_REMOVE=watchdog fails this).
func TestWorkerMemoryStatus(t *testing.T) {
	r, err := New(Config{Dir: t.TempDir(), WorkerBytes: 48 << 20})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Run(context.Background(), &Job{Kind: kindGrow, Timeout: 10 * time.Second})
	if code(err) != CodeNoMemory {
		t.Fatalf("want statement memory, got %v", err)
	}
}

// The reply's rows are the worker's JSON, counted at their real size: a
// thousand NULL columns cost the drive the bytes of the reply, not a
// decoded value per cell.
func TestWideResultBoundedInDrive(t *testing.T) {
	path := file(t)
	var cols []string
	for i := 0; i < 1000; i++ {
		cols = append(cols, fmt.Sprintf("NULL AS c%d", i))
	}
	q := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000) SELECT " + strings.Join(cols, ",") + " FROM n"
	wide := lim
	wide.MaxRows, wide.MaxResultBytes = 1000, 4<<20
	// The drive's own reading only: this test binary's decoding of Out
	// (export_test.go) is done after measuring.
	saved := testDecode
	testDecode = nil
	defer func() { testDecode = saved }()
	job := &Job{Kind: "query", Path: path, SQL: q, Limits: wide, Timeout: 10 * time.Second}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rep, err := runner(t).Run(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	grew := after.TotalAlloc - before.TotalAlloc
	t.Logf("reply %d bytes; drive allocated %d bytes reading it", len(rep.Out), grew)
	if grew > 2*uint64(len(rep.Out))+1<<20 {
		t.Fatalf("reading a %d byte reply allocated %d", len(rep.Out), grew)
	}
	decodeOut(job, rep)
	if len(rep.Rows) > wide.MaxResultBytes || !rep.Truncated {
		t.Fatalf("rows %d bytes, truncated %v", len(rep.Rows), rep.Truncated)
	}
}

// TestWorkerSandbox and the sandbox's other tests: sandbox_test.go.
