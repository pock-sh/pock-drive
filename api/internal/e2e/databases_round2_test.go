package e2e

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// A create retried while the first try is still in its transaction: the
// retry waits on the operation id the first claimed and answers with its
// database, never a name conflict.
func TestDatabaseConcurrentCreateRetry(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "Creates")
	claimed, goOn := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.svc.Databases.BeforeCreate = func(string) {
		once.Do(func() { close(claimed); <-goOn })
	}
	body := map[string]any{"name": "same.sqlite", "schema_sql": todoSchema, "operation_id": "create-1"}
	type res struct {
		code int
		body map[string]any
	}
	first := make(chan res, 1)
	go func() {
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+dir+"/databases", body)
		first <- res{code, errBody(t, b)}
	}()
	<-claimed
	second := make(chan res, 1)
	go func() {
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+dir+"/databases", body)
		second <- res{code, errBody(t, b)}
	}()
	time.Sleep(300 * time.Millisecond) // the retry is now waiting on the claim
	close(goOn)
	a, b := <-first, <-second
	if a.code != 201 || b.code != 200 || b.body["replayed"] != true || a.body["node_id"] != b.body["node_id"] {
		t.Fatalf("first %d %v; retry %d %v", a.code, a.body, b.code, b.body)
	}
}

// Read audit folds per distinct query (keyed on the SQL's hash), and past
// the cap of distinct queries the rest of the window folds into one event.
func TestDatabaseQueryAuditPerSQL(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	e.svc.DatabaseReadAuditEvery = time.Hour
	ch := e.as(member)
	id := createDB(ch, ch.mkdir(ch.root(), "Audit"), "q.sqlite")["node_id"].(string)
	type ev struct {
		sql, sum string
		over     bool
		reads    int
	}
	events := func() []ev {
		rows, err := e.pool.Query(e.ctx, `SELECT coalesce(data->>'sql', ''), coalesce(data->>'sql_sha256', ''), coalesce((data->>'distinct_over_cap')::bool, false),
			coalesce((data->>'reads')::int, 0) FROM events WHERE type = 'file.previewed' AND node_id = $1 AND data->>'database' = 'query' ORDER BY seq`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []ev
		for rows.Next() {
			var x ev
			if err := rows.Scan(&x.sql, &x.sum, &x.over, &x.reads); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}
	dbQuery(ch, id, "SELECT count(*) FROM todo", nil)
	dbQuery(ch, id, "SELECT title FROM todo", nil)
	dbQuery(ch, id, "SELECT count(*) FROM todo", nil) // a repeat folds
	got := events()
	if len(got) != 2 || got[0].sql != "SELECT count(*) FROM todo" || got[1].sql != "SELECT title FROM todo" || got[0].sum == "" || got[0].sum == got[1].sum {
		t.Fatalf("two distinct queries: %+v", got)
	}
	// Up to the cap (50 distinct per reader, database and version), then one
	// folded event for the rest.
	for i := 2; i < 55; i++ {
		dbQuery(ch, id, fmt.Sprintf("SELECT %d", i), nil)
	}
	got = events()
	if len(got) != 51 || !got[50].over || got[50].sql != "" || got[49].over {
		t.Fatalf("past the cap: %d events, last %+v", len(got), got[len(got)-1])
	}
}

// What a write was checked against before its SQL ran is checked again
// where it publishes: protection switched on, or the registry changed,
// while it ran.
func TestDatabaseChecksRepeatedAtPublish(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Race")
	share(ch, dir, "user", br.user["id"], "editor")
	plain := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "p.sqlite", "schema_sql": "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT);"})
	pid := plain["node_id"].(string)
	nid := uuid.MustParse(pid)
	var flip sync.Once
	e.svc.Databases.BeforePublish = func(n uuid.UUID, _ int) {
		if n == nid {
			flip.Do(func() { ch.ok("PATCH", "/api/v1/nodes/"+pid+"/database/settings", map[string]any{"protected": true}) })
		}
	}
	ins := map[string]any{"op": "insert", "table": "todo", "values": map[string]any{"title": "grid"}}
	code, b, _ := br.do("POST", "/api/v1/nodes/"+pid+"/database/edits", map[string]any{"operation_id": "race-1", "base_version_id": plain["version_id"], "edits": []any{ins}})
	if code != 403 {
		t.Fatalf("an edit published after its database was protected: %d %s", code, b)
	}
	e.svc.Databases.BeforePublish = nil

	id := createDB(ch, dir, "r.sqlite")["node_id"].(string)
	rid := uuid.MustParse(id)
	var swap sync.Once
	e.svc.Databases.BeforePublish = func(n uuid.UUID, _ int) {
		if n == rid {
			swap.Do(func() {
				ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": []map[string]any{
					{"name": "add", "sql": "INSERT INTO todo (title) VALUES ('changed: ' || :title) RETURNING id"}}})
			})
		}
	}
	if code, b := txn(br, id, "race-2", nil, call("add", map[string]any{"title": "x"})); code != 409 || b["error"] != "version_conflict" || !strings.Contains(fmt.Sprint(b["message"]), "statements or operations changed") {
		t.Fatalf("a transaction published across a registry change: %d %v", code, b)
	}
	e.svc.Databases.BeforePublish = nil
}

// Renaming, moving or trashing a protected database needs the manage
// right (an editor could otherwise set it aside and upload a plain file
// under its name); a plain one is the editor's to rename. Protection
// follows the node.
func TestDatabaseProtectedNodeGuards(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Guarded")
	other := ch.mkdir(ch.root(), "Elsewhere")
	share(ch, dir, "user", br.user["id"], "editor")
	share(ch, other, "user", br.user["id"], "editor")
	id := createDB(ch, dir, "g.sqlite")["node_id"].(string)
	inner := ch.mkdir(dir, "Inner")
	createDB(ch, inner, "deep.sqlite")
	refused := func(what string, code int, b []byte) {
		t.Helper()
		if code != 403 || errBody(t, b)["protected"] != true {
			t.Fatalf("%s: %d %s", what, code, b)
		}
	}
	code, b, _ := br.do("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "aside.sqlite"})
	refused("editor's rename", code, b)
	code, b, _ = br.do("PATCH", "/api/v1/nodes/"+id, map[string]any{"parent_id": other})
	refused("editor's move", code, b)
	code, b, _ = br.do("DELETE", "/api/v1/nodes/"+id, nil)
	refused("editor's trash", code, b)
	code, b, _ = br.do("DELETE", "/api/v1/nodes/"+inner, nil)
	refused("editor's trash of a folder holding one", code, b)

	plain := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "plain.sqlite", "schema_sql": "CREATE TABLE t (x);"})
	br.ok("PATCH", "/api/v1/nodes/"+plain["node_id"].(string), map[string]any{"name": "plain2.sqlite"})

	// The manager may; the database stays protected under its new name.
	ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "renamed.sqlite"})
	if info := br.ok("GET", "/api/v1/nodes/"+id+"/database", nil); info["protected"] != true {
		t.Fatalf("protection did not follow the node: %v", info)
	}
	// A new file under the old name is a new, plain file.
	fresh := br.upload(dir, "g.sqlite", "application/vnd.sqlite3", rawSQLite(t, "CREATE TABLE t (x)"))
	if info := br.ok("GET", "/api/v1/nodes/"+fresh["id"].(string)+"/database", nil); info["protected"] != false {
		t.Fatalf("a new file is protected: %v", info)
	}
}

// Reads run under the statement limit, not the transaction one.
func TestDatabaseReadsUseTheStatementLimit(t *testing.T) {
	lim := core.DatabaseLimits{Statement: time.Second, Transaction: 8 * time.Second}
	e := dbSetup(t, lim)
	ch := e.as(member)
	id := ch.expect(201, "POST", "/api/v1/nodes/"+ch.mkdir(ch.root(), "Slow")+"/databases",
		map[string]any{"name": "s.sqlite", "schema_sql": "CREATE TABLE t (x);"})["node_id"].(string)
	start := time.Now()
	code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{
		"sql": "SELECT instr(printf('%.*c', 3000000, 'a'), printf('%.*c', 600000, 'a') || 'b')"})
	took := time.Since(start)
	if code != 422 || errBody(t, b)["error"] != "statement_timeout" {
		t.Fatalf("instr bomb: %d %.200s", code, b)
	}
	if took > lim.Statement+3*time.Second {
		t.Fatalf("a read stopped only after %s (statement limit %s, transaction %s)", took, lim.Statement, lim.Transaction)
	}
}

const floorSchema = `PRAGMA foreign_keys = ON;
BEGIN;
CREATE TABLE building (id TEXT PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 0);
CREATE TABLE floor (id TEXT PRIMARY KEY, building_id TEXT NOT NULL REFERENCES building(id), name TEXT NOT NULL);
COMMIT;`

var floorStatements = []map[string]any{
	{"name": "add_building", "sql": "INSERT INTO building (id) VALUES (:building) ON CONFLICT DO NOTHING"},
	{"name": "upsert_floor", "sql": "INSERT INTO floor (id, building_id, name) VALUES (:floor, :building, :name) ON CONFLICT (id) DO UPDATE SET name = excluded.name", "internal": true},
	{"name": "bump", "sql": "UPDATE building SET revision = revision + 1 WHERE id = :building RETURNING revision", "internal": true},
	{"name": "add_floor_direct", "sql": "INSERT INTO floor (id, building_id, name) VALUES (:floor, :building, :name)"},
}

// Registered operations: run only as a whole, internal statements refused
// on their own, grants by role and by principal, set-based steps, and the
// operation names in the commit, its event and the change log.
func TestDatabaseRegisteredOperations(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Ops")
	share(ch, dir, "user", br.user["id"], "editor")
	id := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "ops.sqlite", "schema_sql": floorSchema, "statements": floorStatements})["node_id"].(string)
	ops := []map[string]any{
		{"name": "set_floor", "params": []string{"building", "floor", "name"}, "steps": []map[string]any{{"statement": "upsert_floor"}, {"statement": "bump"}}},
		{"name": "set_floors", "params": []string{"building", "floors"}, "steps": []map[string]any{{"statement": "upsert_floor", "each": "floors"}, {"statement": "bump"}}},
		{"name": "managers_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "bump"}}, "min_role": "manager"},
		{"name": "named_only", "params": []string{"building"}, "steps": []map[string]any{{"statement": "bump"}}, "principals": []map[string]any{{"type": "user", "id": ch.user["id"]}}},
	}
	reg := ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": floorStatements, "operations": ops})
	if len(list(reg["operations"])) != 4 || len(list(reg["items"])) != 4 {
		t.Fatalf("registry: %v", reg)
	}
	// An operation that names a statement it doesn't have, or a param it
	// doesn't declare, is refused at registration.
	ch.expect(422, "PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": floorStatements,
		"operations": []map[string]any{{"name": "bad", "params": []string{"building"}, "steps": []map[string]any{{"statement": "upsert_floor"}}}}})

	if code, b := txn(br, id, "b", nil, call("add_building", map[string]any{"building": "B1"})); code != 200 {
		t.Fatalf("add_building: %d %v", code, b)
	}
	op := func(name string, params map[string]any) map[string]any {
		return map[string]any{"operation": name, "params": params}
	}
	code, b := txn(br, id, "o1", nil, op("set_floor", map[string]any{"building": "B1", "floor": "L1", "name": "Level 1"}))
	if code != 200 {
		t.Fatalf("set_floor: %d %v", code, b)
	}
	st := list(b["statements"])
	if len(st) != 1 || st[0]["name"] != "set_floor" || len(list(st[0]["steps"])) != 2 || st[0]["changes"].(float64) != 2 {
		t.Fatalf("operation result: %v", b)
	}
	// The invariant: the internal statement can't be called on its own.
	if code, b := txn(br, id, "o2", nil, call("upsert_floor", map[string]any{"building": "B1", "floor": "L2", "name": "x"})); code != 403 {
		t.Fatalf("internal statement called directly: %d %v", code, b)
	}
	// A direct, non-internal statement still works.
	if code, b := txn(br, id, "o3", nil, call("add_floor_direct", map[string]any{"building": "B1", "floor": "L9", "name": "direct"})); code != 200 {
		t.Fatalf("direct statement: %d %v", code, b)
	}
	// Grants.
	if code, b := txn(br, id, "o4", nil, op("managers_only", map[string]any{"building": "B1"})); code != 403 {
		t.Fatalf("an editor ran a manager operation: %d %v", code, b)
	}
	if code, b := txn(br, id, "o5", nil, op("named_only", map[string]any{"building": "B1"})); code != 403 {
		t.Fatalf("an editor not named ran a named operation: %d %v", code, b)
	}
	if code, b := txn(ch, id, "o6", nil, op("named_only", map[string]any{"building": "B1"})); code != 200 {
		t.Fatalf("the named person: %d %v", code, b)
	}
	// Set-based: one call, many floors, one revision bump.
	floors := []map[string]any{}
	for i := range 96 {
		floors = append(floors, map[string]any{"floor": fmt.Sprintf("F%02d", i), "name": fmt.Sprintf("Floor %d", i)})
	}
	code, b = txn(br, id, "o7", nil, op("set_floors", map[string]any{"building": "B1", "floors": floors}))
	if code != 200 || list(b["statements"])[0]["changes"].(float64) != 97 {
		t.Fatalf("set_floors: %d %v", code, b)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM floor"); n != 98.0 {
		t.Fatalf("floors: %v", n)
	}
	// Operation names in the change log and the event.
	changes := list(ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes", nil)["items"])
	last := changes[len(changes)-1]
	if ops := last["operations"].([]any); len(ops) != 1 || ops[0] != "set_floors" || last["kind"] != "commit" {
		t.Fatalf("change log entry: %v", last)
	}
	var evOps []string
	if err := e.pool.QueryRow(e.ctx, `SELECT array(SELECT jsonb_array_elements_text(data->'operations')) FROM events WHERE type = 'database.committed' AND node_id = $1 ORDER BY seq DESC LIMIT 1`, id).Scan(&evOps); err != nil {
		t.Fatal(err)
	}
	if len(evOps) != 1 || evOps[0] != "set_floors" {
		t.Fatalf("event operations: %v", evOps)
	}
	// MCP: the same operation through the transaction tool.
	sess := mcpSession(e, ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string))
	res, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "database_run", Arguments: map[string]any{"id": id, "operation_id": "mcp-1",
		"statements": []any{map[string]any{"operation": "set_floor", "params": map[string]any{"building": "B1", "floor": "L3", "name": "Level 3"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if out := res.Content[0].(*mcp.TextContent).Text; res.IsError || !strings.Contains(out, "set_floor") {
		t.Fatalf("MCP operation: %s", out)
	}
}

// A retry of a committed transaction is answered from its commit before
// its calls are checked against today's registry; the same id with a
// different body is a clear conflict.
func TestDatabaseReplayBeforeRegistry(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := createDB(ch, ch.mkdir(ch.root(), "Replay"), "r.sqlite")["node_id"].(string)
	code, first := txn(ch, id, "keep-1", nil, call("add", map[string]any{"title": "once"}))
	if code != 200 {
		t.Fatalf("first: %d %v", code, first)
	}
	// "add" is renamed away.
	ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": []map[string]any{
		{"name": "add_todo", "sql": "INSERT INTO todo (title) VALUES (:title) RETURNING id"}}})
	code, again := txn(ch, id, "keep-1", nil, call("add", map[string]any{"title": "once"}))
	if code != 200 || again["replayed"] != true || again["version_id"] != first["version_id"] {
		t.Fatalf("retry after the registry changed: %d %v", code, again)
	}
	code, other := txn(ch, id, "keep-1", nil, call("add", map[string]any{"title": "different"}))
	if code != 409 || other["error"] != "operation_id_reused" {
		t.Fatalf("same id, different body: %d %v", code, other)
	}
}

// A head moved outside the transaction path (an upload, a restore) is in
// the change log with its own kind and one database.replaced event, so a
// cursor never misses it.
func TestDatabaseReplacedInChangeLog(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "Replaced")
	info := createDB(ch, dir, "c.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)
	if code, b := txn(ch, id, "c1", nil, call("add", map[string]any{"title": "a"})); code != 200 {
		t.Fatalf("commit: %d %v", code, b)
	}
	cursor := ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes", nil)["next_cursor"].(float64)
	// A manager's upload over the protected database, then a restore.
	ch.uploadOver(dir, "c.sqlite", "application/vnd.sqlite3", rawSQLite(t, "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT NOT NULL, done INTEGER NOT NULL DEFAULT 0)"))
	ch.ok("POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
	ch2 := ch.ok("GET", fmt.Sprintf("/api/v1/nodes/%s/database/changes?after=%d", id, int64(cursor)), nil)
	items := list(ch2["items"])
	if len(items) != 2 || items[0]["kind"] != "replaced" || items[0]["how"] != "upload" || items[1]["kind"] != "replaced" || items[1]["how"] != "restore" {
		t.Fatalf("replacements in the log: %v", items)
	}
	if ch2["head_committed"] != true || ch2["head_version_id"] != items[1]["version_id"] {
		t.Fatalf("head: %v", ch2)
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'database.replaced' AND node_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("database.replaced events: %d", n)
	}
}

// A statement over parameter sets: one call, many rows, inside the bulk
// budget; past it, refused before anything runs.
func TestDatabaseParamSets(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{MaxBulk: 300})
	ch := e.as(member)
	id := createDB(ch, ch.mkdir(ch.root(), "Bulk"), "b.sqlite")["node_id"].(string)
	sets := func(n int) []map[string]any {
		out := []map[string]any{}
		for i := range n {
			out = append(out, map[string]any{"title": fmt.Sprintf("t%d", i)})
		}
		return out
	}
	code, b := txn(ch, id, "bulk-1", nil, map[string]any{"name": "add", "param_sets": sets(250)})
	if code != 200 {
		t.Fatalf("param sets: %d %v", code, b)
	}
	st := list(b["statements"])
	if len(st) != 1 || st[0]["changes"].(float64) != 250 || len(st[0]["rows"].([]any)) != 250 {
		t.Fatalf("one result for the call: %v", st)
	}
	if code, b := txn(ch, id, "bulk-2", nil, map[string]any{"name": "add", "param_sets": sets(301)}); code != 422 || !strings.Contains(fmt.Sprint(b["message"]), "at most 300") {
		t.Fatalf("past the bulk budget: %d %v", code, b)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo"); n != 250.0 {
		t.Fatalf("rows: %v", n)
	}
}

// The create script form a project's schema file uses (PRAGMA
// foreign_keys=ON; BEGIN; … COMMIT;) is accepted, and foreign keys are
// enforced on every write: a transaction, a row edit, a migration.
func TestDatabaseCreateScriptAndForeignKeys(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "FK")
	info := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "fk.sqlite", "schema_sql": floorSchema, "statements": floorStatements})
	id := info["node_id"].(string)
	if code, b := txn(ch, id, "fk-1", nil, call("add_floor_direct", map[string]any{"building": "nowhere", "floor": "L1", "name": "orphan"})); code != 422 || !strings.Contains(fmt.Sprint(b["message"]), "FOREIGN KEY") {
		t.Fatalf("transaction with a dangling foreign key: %d %v", code, b)
	}
	ch.ok("PATCH", "/api/v1/nodes/"+id+"/database/settings", map[string]any{"editors_edit_rows": true})
	head := ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["version_id"]
	ins := map[string]any{"op": "insert", "table": "floor", "values": map[string]any{"id": "L1", "building_id": "nowhere", "name": "orphan"}}
	if code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/edits", map[string]any{"operation_id": "fk-2", "base_version_id": head, "edits": []any{ins}}); code != 422 || !strings.Contains(string(b), "FOREIGN KEY") {
		t.Fatalf("row edit with a dangling foreign key: %d %s", code, b)
	}
	if code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/migrate", map[string]any{"operation_id": "fk-3", "sql": "INSERT INTO floor VALUES ('L1', 'nowhere', 'orphan');"}); code != 422 || !strings.Contains(string(b), "FOREIGN KEY") {
		t.Fatalf("migration with a dangling foreign key: %d %s", code, b)
	}
}
