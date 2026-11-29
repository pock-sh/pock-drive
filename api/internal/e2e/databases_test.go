package e2e

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// dbSetup is setup with DRIVE_DATABASES on (limits zero take the defaults).
func dbSetup(t *testing.T, lim core.DatabaseLimits) *env {
	t.Helper()
	e := setup(t, "")
	lim.TempDir = t.TempDir()
	d, err := core.NewDatabases(lim)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Databases = d
	t.Cleanup(func() { e.svc.Databases = nil; d.Close() })
	return e
}

const todoSchema = `-- a toy schema
BEGIN;
CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT NOT NULL, done INTEGER NOT NULL DEFAULT 0);
CREATE TABLE counter (name TEXT PRIMARY KEY, n INTEGER NOT NULL) STRICT;
CREATE TABLE note (body TEXT);
CREATE VIEW open_todo AS SELECT id, title FROM todo WHERE done = 0;
COMMIT;`

var todoStatements = []map[string]any{
	{"name": "add", "sql": "INSERT INTO todo (title) VALUES (:title) RETURNING id", "description": "Add a todo"},
	{"name": "bump", "sql": "INSERT INTO counter (name, n) VALUES (:name, 1) ON CONFLICT (name) DO UPDATE SET n = n + 1 RETURNING n"},
	{"name": "finish", "sql": "UPDATE todo SET done = 1 WHERE id = :id"},
	{"name": "slow", "sql": "INSERT INTO note (body) SELECT :body"},
}

func createDB(c *client, folder, name string) map[string]any {
	c.e.t.Helper()
	return c.expect(201, "POST", "/api/v1/nodes/"+folder+"/databases", map[string]any{"name": name, "schema_sql": todoSchema, "statements": todoStatements})
}

func call(name string, params map[string]any) map[string]any {
	return map[string]any{"name": name, "params": params}
}

// txn runs a named-statement transaction and returns status and body.
func txn(c *client, id, op string, base any, calls ...map[string]any) (int, map[string]any) {
	c.e.t.Helper()
	body := map[string]any{"operation_id": op, "statements": calls}
	if base != nil {
		body["base_version_id"] = base
	}
	code, b, _ := c.do("POST", "/api/v1/nodes/"+id+"/database/transactions", body)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return code, out
}

func dbQuery(c *client, id, sql string, params map[string]any) []any {
	c.e.t.Helper()
	res := c.ok("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": sql, "params": params})
	rows, _ := res["rows"].([]any)
	return rows
}

func scalar(c *client, id, sql string) any {
	c.e.t.Helper()
	rows := dbQuery(c, id, sql, nil)
	if len(rows) != 1 {
		c.e.t.Fatalf("%s: %d rows", sql, len(rows))
	}
	return rows[0].([]any)[0]
}

func TestDatabasesOffByDefault(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	file := ch.upload(root, "plain.sqlite", "application/vnd.sqlite3", []byte("not really"))["id"].(string)
	for _, r := range []struct{ method, path string }{
		{"POST", "/api/v1/nodes/" + root + "/databases"},
		{"GET", "/api/v1/nodes/" + file + "/database"},
		{"POST", "/api/v1/nodes/" + file + "/database/query"},
		{"POST", "/api/v1/nodes/" + file + "/database/rows"},
		{"POST", "/api/v1/nodes/" + file + "/database/transactions"},
		{"POST", "/api/v1/nodes/" + file + "/database/edits"},
		{"POST", "/api/v1/nodes/" + file + "/database/migrate"},
		{"PUT", "/api/v1/nodes/" + file + "/database/statements"},
		{"PATCH", "/api/v1/nodes/" + file + "/database/settings"},
		{"GET", "/api/v1/nodes/" + file + "/database/changes"},
	} {
		code, b, _ := ch.do(r.method, r.path, map[string]any{})
		if code != 404 || !bytes.Contains(b, []byte("databases are not enabled")) {
			t.Fatalf("%s %s with the switch off: %d %s", r.method, r.path, code, b)
		}
	}
	h := e.as(admin)
	for _, p := range []string{"/api/v1/admin/databases", "/api/v1/admin/databases/inflight", "/api/v1/admin/databases/operations"} {
		h.expect(404, "GET", p, nil)
	}
	if _, ok := ch.ok("GET", "/api/v1/config", nil)["databases"]; ok {
		t.Fatal("config advertises databases while off")
	}
	// The file is still an ordinary file.
	ch.ok("GET", "/api/v1/nodes/"+file, nil)
}

func TestDatabaseLifecycle(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	root := ch.root()
	info := createDB(ch, ch.mkdir(root, "Lists"), "todo.sqlite")
	id := info["node_id"].(string)
	v1 := info["version_id"].(string)
	if info["seq"] != float64(1) || len(list(info["tables"])) != 4 || len(list(info["statements"])) != 4 {
		t.Fatalf("created: %v", info)
	}
	can := info["can"].(map[string]any)
	if can["write"] != true || can["manage"] != true || can["edit_rows"] != true {
		t.Fatalf("owner can: %v", can)
	}
	for _, tb := range list(info["tables"]) {
		if tb["name"] == "todo" && (tb["rows"] != float64(0) || fmt.Sprint(tb["key_columns"]) != "[id]") {
			t.Fatalf("todo table: %v", tb)
		}
		if tb["name"] == "note" && fmt.Sprint(tb["key_columns"]) != "[rowid]" {
			t.Fatalf("rowid key: %v", tb)
		}
	}

	code, res := txn(ch, id, "op-1", v1, call("add", map[string]any{"title": "milk"}), call("bump", map[string]any{"name": "adds"}))
	if code != 200 || res["seq"] != float64(2) || res["replayed"] != false || res["base_version_id"] != v1 {
		t.Fatalf("commit: %d %v", code, res)
	}
	v2 := res["version_id"].(string)
	sts := list(res["statements"])
	if sts[0]["rows"].([]any)[0].([]any)[0] != float64(1) || sts[1]["changes"] != float64(1) {
		t.Fatalf("results: %v", sts)
	}
	// A retry of the committed operation gets the same result and runs nothing.
	code, again := txn(ch, id, "op-1", v1, call("add", map[string]any{"title": "milk"}), call("bump", map[string]any{"name": "adds"}))
	if code != 200 || again["version_id"] != v2 || again["replayed"] != true {
		t.Fatalf("retry: %d %v", code, again)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo"); n != float64(1) {
		t.Fatalf("retry ran twice: %v todos", n)
	}
	// The same id for a different change is refused.
	if code, b := txn(ch, id, "op-1", nil, call("add", map[string]any{"title": "eggs"})); code != 409 || b["error"] != "operation_id_reused" {
		t.Fatalf("reused id: %d %v", code, b)
	}
	// Every commit is a real, downloadable version.
	vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
	if len(vs) != 2 || vs[0]["id"] != v2 {
		t.Fatalf("versions: %v", vs)
	}
	body := download(ch, id)
	if !bytes.HasPrefix(body, sqlitedb.Magic) {
		t.Fatal("the version isn't a SQLite file")
	}
	// Reads of a pinned older version.
	old := ch.ok("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": "SELECT count(*) FROM todo", "version_id": v1})
	if old["rows"].([]any)[0].([]any)[0] != float64(0) || old["version_id"] != v1 {
		t.Fatalf("pinned read: %v", old)
	}
	pinned := ch.ok("GET", "/api/v1/nodes/"+id+"/database?version_id="+v1, nil)
	if pinned["is_head"] != false || pinned["can"].(map[string]any)["edit_rows"] != false {
		t.Fatalf("pinned info: %v", pinned)
	}
	// Parameters: unknown, missing and positional are refused before running.
	if code, b := txn(ch, id, "op-2", nil, call("add", map[string]any{"title": "x", "extra": 1})); code != 422 || b["statement"] != "add" {
		t.Fatalf("unknown param: %d %v", code, b)
	}
	if code, _ := txn(ch, id, "op-2", nil, call("add", nil)); code != 422 {
		t.Fatalf("missing param: %d", code)
	}
	if code, _ := txn(ch, id, "op-2", nil, call("nope", nil)); code != 422 {
		t.Fatalf("unregistered: %d", code)
	}
	// A failing statement publishes nothing.
	if code, b := txn(ch, id, "op-3", nil, call("add", map[string]any{"title": "ok"}), call("add", map[string]any{"title": nil})); code != 422 ||
		b["error"] != "sql_error" || b["statement_index"] != float64(1) {
		t.Fatalf("failing statement: %d %v", code, b)
	}
	if n := len(list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])); n != 2 {
		t.Fatalf("a failed transaction published (%d versions)", n)
	}
	// Integers stay integers (STRICT), blobs round-trip.
	q := ch.ok("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": "SELECT :big + 1, typeof(:b), length(:b), :b",
		"params": map[string]any{"big": 9007199254740993, "b": map[string]any{"$blob": "AAEC"}}})
	row := q["rows"].([]any)[0].([]any)
	if fmt.Sprint(row[1]) != "blob" || row[2] != float64(3) || row[3].(map[string]any)["$blob"] != "AAEC" {
		t.Fatalf("values: %v", row)
	}
	// Changes since a cursor.
	ch2 := ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes?after=1", nil)
	items := list(ch2["items"])
	if len(items) != 1 || items[0]["seq"] != float64(2) || items[0]["operation_id"] != "op-1" || ch2["head_committed"] != true || ch2["next_cursor"] != float64(2) {
		t.Fatalf("changes: %v", ch2)
	}
	// Grid rows page server-side with keys.
	for i := 0; i < 5; i++ {
		txn(ch, id, fmt.Sprintf("fill-%d", i), nil, call("add", map[string]any{"title": fmt.Sprintf("t%d", i)}))
	}
	page := ch.ok("POST", "/api/v1/nodes/"+id+"/database/rows", map[string]any{"table": "todo", "order_by": "title", "desc": true, "limit": 2, "offset": 1})
	if page["total"] != float64(6) || len(list(page["keys"])) != 0 && len(page["rows"].([]any)) != 2 || fmt.Sprint(page["key_columns"]) != "[id]" {
		t.Fatalf("rows: %v", page)
	}
	if r := page["rows"].([]any)[0].([]any); r[1] != "t3" {
		t.Fatalf("sorted page: %v", page["rows"])
	}
	ch.expect(422, "POST", "/api/v1/nodes/"+id+"/database/rows", map[string]any{"table": "todo", "order_by": "title; DROP TABLE todo"})
	ch.expect(404, "POST", "/api/v1/nodes/"+id+"/database/rows", map[string]any{"table": "missing"})
	// Unsafe SQL through the API.
	for _, sql := range []string{"ATTACH 'x.db' AS x", "VACUUM INTO 'x.db'", "SELECT load_extension('x')", "DELETE FROM todo", "PRAGMA journal_mode = WAL"} {
		ch.expect(422, "POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": sql})
	}
	// Not a database.
	plain := ch.upload(root, "notes.txt", "text/plain", []byte("hello"))["id"].(string)
	if ch.errOf(422, "not_a_database", "GET", "/api/v1/nodes/"+plain+"/database", nil) == "" {
		t.Fatal("no message")
	}
	fake := ch.upload(root, "fake.db", "application/octet-stream", []byte("definitely not sqlite, just some bytes here"))["id"].(string)
	ch.errOf(422, "not_a_database", "GET", "/api/v1/nodes/"+fake+"/database", nil)
}

func TestDatabaseMigrateEditsAndSettings(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	dir := ch.mkdir(root, "Shared")
	id := createDB(ch, dir, "app.db")["node_id"].(string)
	share(ch, dir, "user", br.user["id"], "editor")

	head := func() string { return ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["version_id"].(string) }
	// Migrations: the manage right only.
	mig := map[string]any{"operation_id": "m1", "sql": "BEGIN; ALTER TABLE todo ADD COLUMN due TEXT; PRAGMA user_version = 2; COMMIT;"}
	br.expect(403, "POST", "/api/v1/nodes/"+id+"/database/migrate", mig)
	res := ch.ok("POST", "/api/v1/nodes/"+id+"/database/migrate", mig)
	if res["statements"].([]any)[0].(map[string]any)["name"] != "migrate" {
		t.Fatalf("migrate: %v", res)
	}
	if info := ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil); info["user_version"] != float64(2) {
		t.Fatalf("user_version: %v", info["user_version"])
	}
	ch.expect(422, "POST", "/api/v1/nodes/"+id+"/database/migrate", map[string]any{"operation_id": "m2", "sql": "ATTACH 'x' AS y"})
	ch.expect(422, "POST", "/api/v1/nodes/"+id+"/database/migrate", map[string]any{"operation_id": "m3", "sql": "PRAGMA journal_mode = WAL"})

	// Statements: the manage right only; compiled against the schema.
	put := map[string]any{"statements": append(append([]map[string]any{}, todoStatements...),
		map[string]any{"name": "due", "sql": "UPDATE todo SET due = :due WHERE id = :id"})}
	br.expect(403, "PUT", "/api/v1/nodes/"+id+"/database/statements", put)
	if got := list(ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", put)["items"]); len(got) != 5 {
		t.Fatalf("statements: %v", got)
	}
	ch.expect(422, "PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": []map[string]any{{"name": "ddl", "sql": "DROP TABLE todo"}}})
	ch.expect(422, "PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": []map[string]any{{"name": "two", "sql": "SELECT 1; SELECT 2"}}})
	ch.expect(422, "PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": []map[string]any{{"name": "missing", "sql": "UPDATE nope SET x = 1"}}})

	// Direct edits: the manage right, or editors once a manager allows it.
	edits := func(c *client, op string, base any, es ...map[string]any) (int, map[string]any) {
		code, b, _ := c.do("POST", "/api/v1/nodes/"+id+"/database/edits", map[string]any{"operation_id": op, "base_version_id": base, "edits": es})
		out := map[string]any{}
		_ = json.Unmarshal(b, &out)
		return code, out
	}
	ins := map[string]any{"op": "insert", "table": "todo", "values": map[string]any{"title": "from the grid"}}
	if code, _ := edits(br, "e1", head(), ins); code != 403 {
		t.Fatalf("editor edited rows without the setting: %d", code)
	}
	if info := br.ok("GET", "/api/v1/nodes/"+id+"/database", nil); info["can"].(map[string]any)["edit_rows"] != false {
		t.Fatal("editor told it may edit rows")
	}
	br.expect(403, "PATCH", "/api/v1/nodes/"+id+"/database/settings", map[string]any{"editors_edit_rows": true})
	ch.ok("PATCH", "/api/v1/nodes/"+id+"/database/settings", map[string]any{"editors_edit_rows": true})
	base := head()
	code, out := edits(br, "e1", base, ins)
	if code != 200 {
		t.Fatalf("editor edit: %d %v", code, out)
	}
	newID := out["statements"].([]any)[0].(map[string]any)["rows"].([]any)[0].([]any)[0]
	code, out = edits(br, "e2", out["version_id"], map[string]any{"op": "update", "table": "todo", "key": map[string]any{"id": newID}, "values": map[string]any{"done": 1, "title": "done in grid"}},
		map[string]any{"op": "insert", "table": "note", "values": map[string]any{"body": "keyless insert"}})
	if code != 200 || fmt.Sprint(out["statements"].([]any)[0].(map[string]any)["name"]) != "direct:update:todo" {
		t.Fatalf("update: %d %v", code, out)
	}
	// A grid on a stale version gets a conflict, not an overwrite.
	if code, b := edits(br, "e3", base, map[string]any{"op": "delete", "table": "todo", "key": map[string]any{"id": newID}}); code != 409 || b["error"] != "version_conflict" {
		t.Fatalf("stale grid: %d %v", code, b)
	}
	// Identifiers come from the schema.
	for _, bad := range []map[string]any{
		{"op": "update", "table": "todo", "key": map[string]any{"id": newID}, "values": map[string]any{"title\" = 'x' --": "y"}},
		{"op": "insert", "table": "open_todo", "values": map[string]any{"title": "a view"}},
		{"op": "delete", "table": "todo; DROP TABLE todo", "key": map[string]any{"id": 1}},
		{"op": "update", "table": "todo", "key": map[string]any{"title": "x"}, "values": map[string]any{"done": 0}},
	} {
		if code, b := edits(ch, "bad-"+fmt.Sprint(bad["table"]), head(), bad); code != 422 {
			t.Fatalf("bad edit %v: %d %v", bad, code, b)
		}
	}
	if code, b := edits(ch, "e4", head(), map[string]any{"op": "delete", "table": "todo", "key": map[string]any{"id": 999}}); code != 409 {
		t.Fatalf("missing row: %d %v", code, b)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo WHERE title = 'done in grid' AND done = 1"); n != float64(1) {
		t.Fatalf("edit result: %v", n)
	}
}

func TestDatabasePermissionsAndTokens(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	h := e.as(admin)
	root := ch.root()
	dirA := ch.mkdir(root, "A")
	dirB := ch.mkdir(root, "B")
	idA := createDB(ch, dirA, "a.sqlite")["node_id"].(string)
	idB := createDB(ch, dirB, "b.sqlite")["node_id"].(string)

	// A viewer reads, never writes.
	share(ch, dirA, "user", br.user["id"], "viewer")
	dbQuery(br, idA, "SELECT count(*) FROM todo", nil)
	if code, _ := txn(br, idA, "v1", nil, call("add", map[string]any{"title": "x"})); code != 403 {
		t.Fatalf("viewer wrote: %d", code)
	}
	if info := br.ok("GET", "/api/v1/nodes/"+idA+"/database", nil); info["can"].(map[string]any)["write"] != false {
		t.Fatal("viewer told it can write")
	}
	// An editor writes but doesn't register statements or migrate.
	share(ch, dirA, "user", br.user["id"], "editor")
	if code, b := txn(br, idA, "ed1", nil, call("add", map[string]any{"title": "x"})); code != 200 {
		t.Fatalf("editor: %d %v", code, b)
	}
	br.expect(403, "PUT", "/api/v1/nodes/"+idA+"/database/statements", map[string]any{"statements": todoStatements})
	br.expect(403, "POST", "/api/v1/nodes/"+idA+"/database/migrate", map[string]any{"operation_id": "x", "sql": "CREATE TABLE t (x)"})

	// A read-only token reads (POST query included) but never writes.
	ro := ch.withToken(ch.tokenFor("reader", map[string]any{"read_only": true}))
	dbQuery(ro, idA, "SELECT 1", nil)
	ro.ok("POST", "/api/v1/nodes/"+idA+"/database/rows", map[string]any{"table": "todo"})
	if code, _ := txn(ro, idA, "ro1", nil, call("add", map[string]any{"title": "x"})); code != 403 {
		t.Fatalf("read-only token wrote: %d", code)
	}
	// A folder-limited token reaches only its folder.
	scoped := ch.withToken(ch.tokenFor("folder A", map[string]any{"root_node_id": dirA}))
	if code, _ := txn(scoped, idA, "sc1", nil, call("add", map[string]any{"title": "x"})); code != 200 {
		t.Fatalf("scoped token in its folder: %d", code)
	}
	scoped.expect(404, "GET", "/api/v1/nodes/"+idB+"/database", nil)
	if code, _ := txn(scoped, idB, "sc2", nil, call("add", map[string]any{"title": "x"})); code != 404 {
		t.Fatalf("scoped token outside its folder: %d", code)
	}

	// A service: write with an editor grant; the manage right needs
	// manage_databases as well (services are never managers).
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "render farm", "capabilities": map[string]any{"api_access": true}})["id"].(string)
	share(ch, dirA, "user", sid, "editor")
	svc := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "farm"})["token"].(string))
	if code, _ := txn(svc, idA, "svc1", nil, call("add", map[string]any{"title": "render"})); code != 200 {
		t.Fatalf("service write: %d", code)
	}
	svc.expect(403, "PUT", "/api/v1/nodes/"+idA+"/database/statements", map[string]any{"statements": todoStatements})
	h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"api_access": true, "manage_databases": true}})
	svc.ok("PUT", "/api/v1/nodes/"+idA+"/database/statements", map[string]any{"statements": todoStatements})
	// The capability is for services only.
	h.expect(422, "PATCH", "/api/v1/admin/users/"+br.user["id"].(string), map[string]any{"capabilities": map[string]any{"manage_databases": true}})
}

func TestDatabasesCommitInParallel(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{Retries: 8})
	ch := e.as(member)
	root := ch.root()
	ids := []string{createDB(ch, root, "one.sqlite")["node_id"].(string), createDB(ch, root, "two.sqlite")["node_id"].(string)}
	const writers = 4
	var wg sync.WaitGroup
	var failed atomic.Int32
	for d, id := range ids {
		for w := 0; w < writers; w++ {
			wg.Go(func() {
				// One caller has one write slot and one place in the queue:
				// its other calls are told to retry (429), as a client would.
				code, b := txn(ch, id, fmt.Sprintf("db%d-w%d", d, w), nil, call("bump", map[string]any{"name": "hits"}))
				for deadline := time.Now().Add(30 * time.Second); code == 429 && time.Now().Before(deadline); {
					time.Sleep(20 * time.Millisecond)
					code, b = txn(ch, id, fmt.Sprintf("db%d-w%d", d, w), nil, call("bump", map[string]any{"name": "hits"}))
				}
				if code != 200 {
					failed.Add(1)
					t.Errorf("db %d writer %d: %d %v", d, w, code, b)
				}
			})
		}
	}
	wg.Wait()
	if failed.Load() > 0 {
		return
	}
	for _, id := range ids {
		if n := scalar(ch, id, "SELECT n FROM counter WHERE name = 'hits'"); n != float64(writers) {
			t.Fatalf("counter %v, want %d: an update was lost", n, writers)
		}
		changes := list(ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes", nil)["items"])
		for i, c := range changes {
			if c["seq"] != float64(i+1) {
				t.Fatalf("seq not contiguous: %v", changes)
			}
		}
		if len(changes) != writers+1 {
			t.Fatalf("%d commits", len(changes))
		}
	}
}

// pauseFirst holds the first attempt of the commit on node until release
// is closed, so another writer can commit in between.
func pauseFirst(e *env, node string) (paused chan struct{}, release chan struct{}) {
	paused, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.svc.Databases.BeforePublish = func(id uuid.UUID, attempt int) {
		if id.String() == node && attempt == 1 {
			done := false
			once.Do(func() { done = true })
			if done {
				close(paused)
				<-release
			}
		}
	}
	return paused, release
}

// twoWriters: two people who can both write a folder. Concurrent writers
// are different callers: one caller's own writes queue behind each other
// (its share of the write slots).
func twoWriters(e *env) (*client, *client, string) {
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Shared")
	share(ch, dir, "user", br.user["id"], "editor")
	return ch, br, dir
}

func TestDatabaseOneFileTwoWriters(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br, root := twoWriters(e)
	info := createDB(ch, root, "shared.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)

	// Pinned: the slower writer loses with a conflict.
	paused, release := pauseFirst(e, id)
	type result struct {
		code int
		body map[string]any
	}
	slow := make(chan result, 1)
	go func() {
		c, b := txn(ch, id, "slow", v1, call("add", map[string]any{"title": "slow"}))
		slow <- result{c, b}
	}()
	<-paused
	if code, b := txn(br, id, "fast", v1, call("add", map[string]any{"title": "fast"})); code != 200 {
		close(release)
		t.Fatalf("fast: %d %v", code, b)
	}
	close(release)
	if r := <-slow; r.code != 409 || r.body["error"] != "version_conflict" {
		t.Fatalf("pinned loser: %d %v", r.code, r.body)
	}

	// Unpinned: the slower writer is re-run on the new head.
	paused, release = pauseFirst(e, id)
	go func() {
		c, b := txn(ch, id, "slow2", nil, call("add", map[string]any{"title": "slow2"}))
		slow <- result{c, b}
	}()
	<-paused
	if code, _ := txn(br, id, "fast2", nil, call("add", map[string]any{"title": "fast2"})); code != 200 {
		close(release)
		t.Fatal("fast2")
	}
	close(release)
	r := <-slow
	if r.code != 200 || r.body["attempts"] != float64(2) {
		t.Fatalf("unpinned loser: %d %v", r.code, r.body)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo WHERE title IN ('fast', 'fast2', 'slow2')"); n != float64(3) {
		t.Fatalf("rows: %v", n)
	}
	e.svc.Databases.BeforePublish = nil
}

// The manifest case: a render integration's insert lands while a designer
// is saving the same database.
func TestDatabaseRenderInsertDuringDesignerSave(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, render, root := twoWriters(e)
	info := createDB(ch, root, "project.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)

	paused, release := pauseFirst(e, id)
	designer := make(chan [2]any, 1)
	go func() {
		// The designer's save is based on what the editor showed (v1).
		c, b := txn(ch, id, "designer-save", v1, call("add", map[string]any{"title": "floor 3 renamed"}), call("bump", map[string]any{"name": "revision"}))
		designer <- [2]any{c, b}
	}()
	<-paused
	// The render lands meanwhile, unpinned (it doesn't care about the head).
	code, rb := txn(render, id, "render-job-7/output-1", nil, call("add", map[string]any{"title": "media_version 7/1"}), call("bump", map[string]any{"name": "revision"}))
	if code != 200 {
		close(release)
		t.Fatalf("render: %d %v", code, rb)
	}
	close(release)
	d := <-designer
	if d[0] != 409 {
		t.Fatalf("designer save over a moved head: %v", d)
	}
	// The designer reloads and saves on the new head; nothing is lost.
	e.svc.Databases.BeforePublish = nil
	if code, b := txn(ch, id, "designer-save-2", rb["version_id"], call("add", map[string]any{"title": "floor 3 renamed"}), call("bump", map[string]any{"name": "revision"})); code != 200 {
		t.Fatalf("designer retry: %d %v", code, b)
	}
	if n := scalar(ch, id, "SELECT n FROM counter WHERE name = 'revision'"); n != float64(2) {
		t.Fatalf("revision %v", n)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo"); n != float64(2) {
		t.Fatalf("rows %v", n)
	}
}

func TestDatabaseRacesPlainReplace(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	// Their own folder: the database is protected (it has statements), so
	// only someone who manages it replaces it the ordinary way.
	root := ch.mkdir(ch.root(), "Raced")
	info := createDB(ch, root, "raced.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)
	original := download(ch, id)

	for _, pinned := range []bool{false, true} {
		paused, release := pauseFirst(e, id)
		var base any
		if pinned {
			base = ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["version_id"]
		}
		out := make(chan [2]any, 1)
		go func() {
			c, b := txn(ch, id, fmt.Sprintf("race-%v", pinned), base, call("add", map[string]any{"title": "x"}))
			out <- [2]any{c, b}
		}()
		<-paused
		// Someone replaces the file the ordinary way (the original bytes).
		ch.uploadOver(root, "raced.sqlite", "application/vnd.sqlite3", original)
		close(release)
		r := <-out
		if pinned && r[0] != 409 {
			t.Fatalf("pinned commit over a replaced file: %v", r)
		}
		if !pinned && (r[0] != 200 || r[1].(map[string]any)["attempts"] != float64(2)) {
			t.Fatalf("unpinned commit over a replaced file: %v", r)
		}
	}
	e.svc.Databases.BeforePublish = nil
	// The replaces moved the head outside a commit: each is in the change
	// log as kind replaced, so the log still ends at the head.
	c := ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes", nil)
	replaced := 0
	for _, it := range list(c["items"]) {
		if it["kind"] == "replaced" && it["how"] == "upload" {
			replaced++
		}
	}
	if c["head_committed"] != true || replaced != 2 {
		t.Fatalf("changes after a plain replace: %v", c)
	}
	_ = v1
}

func TestDatabaseEventSurvivesCrashBeforeDelivery(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	root := ch.root()
	dir := ch.mkdir(root, "Projects")
	got := make(chan []byte, 10)
	sigs := make(chan string, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Drive-Event") == "database.committed" {
			sigs <- r.Header.Get("X-Drive-Signature")
			got <- b
		}
	}))
	defer recv.Close()
	wh := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"database.committed"}})
	id := createDB(ch, dir, "p.sqlite")["node_id"].(string)
	code, res := txn(ch, id, "op-crash", nil, call("add", map[string]any{"title": "x"}))
	if code != 200 {
		t.Fatal(code)
	}
	// "Crash": nothing has dispatched or delivered yet (no runner ran), but
	// the event is already in the outbox with the version it published.
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'database.committed' AND node_id = $1 AND data->>'version_id' = $2`,
		id, res["version_id"]).Scan(&n); err != nil || n != 1 {
		t.Fatalf("event in outbox: %d %v", n, err)
	}
	// A fresh process's runner delivers both commits (create, then op-crash).
	runner := &core.JobRunner{S: e.svc, Webhooks: e.srv.Webhooks, Worker: "after-restart"}
	go runner.Run(e.ctx)
	secret := wh["secret"].(string)
	seen := map[float64]map[string]any{}
	deadline := time.After(20 * time.Second)
	for len(seen) < 2 {
		select {
		case b := <-got:
			sig := <-sigs
			m := hmac.New(sha256.New, []byte(secret))
			m.Write(b)
			if sig != "sha256="+hex.EncodeToString(m.Sum(nil)) {
				t.Fatal("bad signature")
			}
			var p map[string]any
			_ = json.Unmarshal(b, &p)
			data := p["data"].(map[string]any)
			seen[data["seq"].(float64)] = data
		case <-deadline:
			t.Fatalf("delivered %d of 2", len(seen))
		}
	}
	if d := seen[2]; d["operation_id"] != "op-crash" || d["version_id"] != res["version_id"] || fmt.Sprint(d["statements"]) != "[add]" {
		t.Fatalf("payload: %v", d)
	}
}

func TestDatabaseQueueFull(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{Copies: 1, Queue: -1, QueueWait: 200 * time.Millisecond})
	ch := e.as(member)
	root := ch.root()
	id := createDB(ch, root, "busy.sqlite")["node_id"].(string)
	paused, release := pauseFirst(e, id)
	done := make(chan int, 1)
	go func() { c, _ := txn(ch, id, "holder", nil, call("add", map[string]any{"title": "x"})); done <- c }()
	<-paused
	code, b, hdr := ch.do("POST", "/api/v1/nodes/"+id+"/database/transactions", map[string]any{"operation_id": "second", "statements": []any{call("add", map[string]any{"title": "y"})}})
	if code != 429 || hdr.Get("Retry-After") == "" {
		t.Fatalf("queue full: %d %s", code, b)
	}
	close(release)
	if c := <-done; c != 200 {
		t.Fatalf("holder: %d", c)
	}
	e.svc.Databases.BeforePublish = nil
}

func TestDatabaseAdminMonitor(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	h := e.as(admin)
	root := ch.root()
	id := createDB(ch, root, "watched.sqlite")["node_id"].(string)
	v := ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["version_id"]
	txn(ch, id, "a1", nil, call("add", map[string]any{"title": "x"}))
	txn(ch, id, "a2", v, call("add", map[string]any{"title": "stale"})) // conflict
	txn(ch, id, "a3", nil, call("add", map[string]any{"title": nil}))   // error
	dbQuery(ch, id, "SELECT * FROM todo", nil)

	ch.expect(403, "GET", "/api/v1/admin/databases", nil)
	ch.expect(403, "GET", "/api/v1/admin/databases/operations", nil)
	ch.expect(403, "GET", "/api/v1/admin/databases/inflight", nil)
	ch.expect(403, "GET", "/api/v1/admin/databases/"+id, nil)

	rows := list(h.ok("GET", "/api/v1/admin/databases?q=watched", nil)["items"])
	if len(rows) != 1 || rows[0]["commits_day"] != float64(2) || rows[0]["conflicts_day"] != float64(1) || rows[0]["errors_day"] != float64(1) ||
		rows[0]["reads_day"].(float64) < 1 || rows[0]["path"] != "/watched.sqlite" {
		t.Fatalf("admin list: %v", rows)
	}
	ops := list(h.ok("GET", "/api/v1/admin/databases/operations?node_id="+id+"&outcome=conflict", nil)["items"])
	if len(ops) != 1 || ops[0]["operation_id"] != "a2" || ops[0]["kind"] != "transaction" || ops[0]["channel"] != "web" {
		t.Fatalf("conflicts: %v", ops)
	}
	if ops := list(h.ok("GET", "/api/v1/admin/databases/operations?kind=create", nil)["items"]); len(ops) != 1 {
		t.Fatalf("creates: %v", ops)
	}
	h.expect(422, "GET", "/api/v1/admin/databases/operations?node_id=nope", nil)
	detail := h.ok("GET", "/api/v1/admin/databases/"+id, nil)
	if len(list(detail["changes"])) != 2 || len(list(detail["statements"])) != 4 || len(list(detail["operations"])) < 4 {
		t.Fatalf("detail: %v", detail)
	}

	// In flight: a live row shows, a stale one (its replica died) doesn't
	// and is reaped.
	e.exec(`INSERT INTO database_inflight (id, node_id, kind, state, channel, replica, heartbeat_at) VALUES ($1, $2, 'transaction', 'running', 'api', 'gone/1', now() - interval '5 minutes')`,
		uuid.New(), id)
	paused, release := pauseFirst(e, id)
	finished := make(chan struct{})
	go func() { defer close(finished); txn(ch, id, "live", nil, call("add", map[string]any{"title": "live"})) }()
	defer func() { <-finished }()
	<-paused
	live := h.ok("GET", "/api/v1/admin/databases/inflight", nil)
	items := list(live["items"])
	if len(items) != 1 || items[0]["state"] != "running" || live["copies_per_replica"] != float64(2) {
		t.Fatalf("in flight: %v", live)
	}
	close(release)
	e.svc.Databases.BeforePublish = nil
	if _, err := e.svc.ReapDatabases(e.ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	var stale int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM database_inflight WHERE replica = 'gone/1'`).Scan(&stale)
	if stale != 0 {
		t.Fatal("stale in-flight row not reaped")
	}
}

// download returns a file's bytes (served directly or through a signed URL).
func download(c *client, id string) []byte {
	c.e.t.Helper()
	code, b, h := c.do("GET", "/api/v1/nodes/"+id+"/download", nil)
	if code == http.StatusFound {
		return c.fetch("/api/v1/nodes/" + id + "/download")
	}
	if code != 200 {
		c.e.t.Fatalf("download: %d %s", code, b)
	}
	_ = h
	return b
}

// mcpSession connects to /mcp with a token.
func mcpSession(e *env, token string) *mcp.ClientSession {
	e.t.Helper()
	cl := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	httpc := &http.Client{Transport: &bearer{tok: token, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := cl.Connect(e.ctx, &mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		e.t.Fatalf("mcp connect: %v", err)
	}
	e.t.Cleanup(func() { sess.Close() })
	return sess
}

func dbToolNames(e *env, sess *mcp.ClientSession) []string {
	e.t.Helper()
	tools, err := sess.ListTools(e.ctx, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, tl := range tools.Tools {
		if strings.HasPrefix(tl.Name, "database_") {
			out = append(out, tl.Name)
		}
	}
	return out
}

func TestDatabaseMCP(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	dirA, dirB := ch.mkdir(root, "A"), ch.mkdir(root, "B")
	full := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)

	// Off: not listed, not callable.
	off := mcpSession(e, full)
	if names := dbToolNames(e, off); len(names) != 0 {
		t.Fatalf("database tools listed while off: %v", names)
	}
	if res, err := off.CallTool(e.ctx, &mcp.CallToolParams{Name: "database_describe", Arguments: map[string]any{"id": root}}); err == nil && !res.IsError {
		t.Fatal("database tool callable while off")
	}

	lim := core.DatabaseLimits{TempDir: t.TempDir()}
	d, err := core.NewDatabases(lim)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Databases = d
	t.Cleanup(func() { e.svc.Databases = nil; d.Close() })

	sess := mcpSession(e, full)
	if names := dbToolNames(e, sess); len(names) != 7 {
		t.Fatalf("database tools: %v", names)
	}
	call := func(s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := s.CallTool(e.ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	out, isErr := call(sess, "database_create", map[string]any{"folder_id": dirA, "name": "agent.sqlite", "schema_sql": todoSchema,
		"statements": todoStatements})
	if isErr {
		t.Fatalf("create: %s", out)
	}
	var info map[string]any
	_ = json.Unmarshal([]byte(out), &info)
	id := info["node_id"].(string)
	idB := createDB(ch, dirB, "other.sqlite")["node_id"].(string)

	if out, isErr := call(sess, "database_run", map[string]any{"id": id, "operation_id": "mcp-1",
		"statements": []any{map[string]any{"name": "add", "params": map[string]any{"title": "from a model"}}}}); isErr || !strings.Contains(out, `"seq":2`) {
		t.Fatalf("run: %s", out)
	}
	if out, isErr := call(sess, "database_query", map[string]any{"id": id, "sql": "SELECT title FROM todo WHERE id = :id", "params": map[string]any{"id": 1}}); isErr || !strings.Contains(out, "from a model") {
		t.Fatalf("query: %s", out)
	}
	if out, _ := call(sess, "database_query", map[string]any{"id": id, "sql": "SELECT value FROM generate_series(1, 500)"}); !strings.Contains(out, `"truncated":true`) {
		// generate_series may be absent; fall back to a recursive CTE.
		out, _ = call(sess, "database_query", map[string]any{"id": id, "sql": "WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 500) SELECT x FROM n"})
		if !strings.Contains(out, `"truncated":true`) {
			t.Fatalf("no truncated signal: %.300s", out)
		}
	}
	if out, isErr := call(sess, "database_query", map[string]any{"id": id, "sql": "DELETE FROM todo"}); !isErr {
		t.Fatalf("write through query: %s", out)
	}
	if out, isErr := call(sess, "database_changes", map[string]any{"id": id, "after": 1}); isErr || !strings.Contains(out, "mcp-1") {
		t.Fatalf("changes: %s", out)
	}
	if out, isErr := call(sess, "database_describe", map[string]any{"id": id}); isErr || !strings.Contains(out, `"manage":true`) {
		t.Fatalf("describe: %s", out)
	}

	// A read-only token reads but cannot write or manage.
	roTok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "reader", "read_only": true})["token"].(string)
	ro := mcpSession(e, roTok)
	if _, isErr := call(ro, "database_query", map[string]any{"id": id, "sql": "SELECT count(*) FROM todo"}); isErr {
		t.Fatal("read-only token cannot query")
	}
	for name, args := range map[string]map[string]any{
		"database_run":            {"id": id, "operation_id": "ro-1", "statements": []any{map[string]any{"name": "add", "params": map[string]any{"title": "x"}}}},
		"database_migrate":        {"id": id, "operation_id": "ro-2", "sql": "CREATE TABLE t (x)"},
		"database_set_statements": {"id": id, "statements": []any{}},
		"database_create":         {"folder_id": dirA, "name": "ro.sqlite"},
	} {
		if out, isErr := call(ro, name, args); !isErr {
			t.Fatalf("read-only token %s: %s", name, out)
		}
	}
	// A folder-limited token reaches only its folder.
	scTok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "folder A", "root_node_id": dirA})["token"].(string)
	sc := mcpSession(e, scTok)
	if _, isErr := call(sc, "database_describe", map[string]any{"id": id}); isErr {
		t.Fatal("scoped token cannot see its own folder")
	}
	if out, isErr := call(sc, "database_describe", map[string]any{"id": idB}); !isErr {
		t.Fatalf("scoped token outside its folder: %s", out)
	}
	if out, isErr := call(sc, "database_run", map[string]any{"id": idB, "operation_id": "sc-1",
		"statements": []any{map[string]any{"name": "add", "params": map[string]any{"title": "x"}}}}); !isErr {
		t.Fatalf("scoped token wrote outside its folder: %s", out)
	}
	// Audited: the operations log and the event log say mcp.
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM database_operations WHERE node_id = $1 AND channel = 'mcp' AND operation_id = 'mcp-1' AND outcome = 'committed'`, id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("operations log: %d %v", n, err)
	}
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE node_id = $1 AND type = 'database.committed' AND channel = 'mcp'`, id).Scan(&n); err != nil || n != 2 {
		t.Fatalf("events via mcp: %d %v", n, err)
	}
}
