package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
)

// dbPages GETs path, then path with param set to each cursor next finds,
// until none; every response is at most most bytes. It returns each item's
// key, in order, and the pages it took.
func dbPages(c *client, path, param string, most int, items func(map[string]any) []map[string]any,
	next func(map[string]any) string, key func(map[string]any) string) ([]string, int) {
	t := c.e.t
	t.Helper()
	var keys []string
	cursor, pages := "", 0
	for {
		p := path
		if cursor != "" {
			p += "&" + param + "=" + url.QueryEscape(cursor)
		}
		code, b, _ := c.do("GET", p, nil)
		if code != 200 {
			t.Fatalf("GET %s: %d %.300s", p, code, b)
		}
		if len(b) > most {
			t.Fatalf("GET %s: %d bytes, over the %d the page may take", p, len(b), most)
		}
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatal(err)
		}
		pages++
		for _, it := range items(body) {
			keys = append(keys, key(it))
		}
		if cursor = next(body); cursor == "" || pages > 1000 {
			return keys, pages
		}
	}
}

func dbUnique(t *testing.T, what string, keys []string, want int) {
	t.Helper()
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Fatalf("%s: %s twice across pages", what, k)
		}
		seen[k] = true
	}
	if len(keys) != want {
		t.Fatalf("%s: %d items across pages, want %d", what, len(keys), want)
	}
}

func strOr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprint(int64(x))
	}
	return ""
}

// TestDatabaseListsBounded: every list the feature serves (the routes
// httpapi.DatabaseLists finds in the router) has a row cap and a byte cap,
// stops at the byte cap with a cursor, and the cursor continues it to the
// end without gaps or repeats. A list route without a driver here fails.
func TestDatabaseListsBounded(t *testing.T) {
	const pageBytes = 8 << 10
	lim := core.DatabaseLimits{ListBytes: pageBytes}
	e := dbSetup(t, lim)
	ch, ad := e.as(member), e.as(admin)
	dir := ch.mkdir(ch.root(), "Lists")
	id := createDB(ch, dir, "lists.sqlite")["node_id"].(string)

	// Enough of every list for several pages of 8 KiB.
	sts := append([]map[string]any{}, todoStatements...)
	for i := range 20 {
		sts = append(sts, map[string]any{"name": fmt.Sprintf("pad_%02d", i), "sql": "SELECT :x", "description": strings.Repeat("d", 300)})
	}
	ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": sts})
	for i := range 30 {
		if code, b := txn(ch, id, fmt.Sprintf("l-%d", i), nil, call("add", map[string]any{"title": "x"})); code != 200 {
			t.Fatalf("commit %d: %d %v", i, code, b)
		}
	}
	for i := range 15 {
		createDB(ch, dir, fmt.Sprintf("more-%02d.sqlite", i))
	}
	wh := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": "http://127.0.0.1:9/", "event_types": []string{"database.committed"}})
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event_id, status, attempts, last_error)
		SELECT gen_random_uuid(), $2, e.id, 'failed', 1, repeat('é', 600) FROM events e WHERE e.node_id = $1 AND e.type = 'database.committed'`, id, wh["id"]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO database_inflight (id, node_id, kind, state, channel, statements, replica)
		SELECT gen_random_uuid(), $1, 'transaction', 'queued', 'api', ARRAY[repeat('s', 60)], 'test/' || g FROM generate_series(1, 40) g`, id); err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		var n int
		if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	commits := count(`SELECT count(*) FROM database_commits WHERE node_id = $1`, id)
	ops := count(`SELECT count(*) FROM database_operations WHERE node_id = $1`, id)
	deliveries := count(`SELECT count(*) FROM webhook_deliveries d JOIN events e ON e.id = d.event_id WHERE e.node_id = $1`, id)

	listOf := func(k string) func(map[string]any) []map[string]any {
		return func(b map[string]any) []map[string]any { return list(b[k]) }
	}
	nextCursor := func(b map[string]any) string { return strOr(b["next_cursor"]) }
	byID := func(it map[string]any) string { return strOr(it["id"]) }
	// Drives each list past its byte cap and back with its cursor.
	drivers := map[string]func(){
		core.DBListChanges: func() {
			next := func(b map[string]any) string {
				if b["more"] != true {
					return ""
				}
				return strOr(b["next_cursor"])
			}
			path := "/api/v1/nodes/" + id + "/database/changes?limit=100000"
			keys, pages := dbPages(ch, path, "after", pageBytes+1<<10, listOf("items"), next, func(it map[string]any) string { return strOr(it["seq"]) })
			dbUnique(t, "changes", keys, commits)
			if pages < 2 {
				t.Fatalf("changes: one page of %d entries", len(keys))
			}
			// The row cap pages too.
			if b := ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes?limit=2", nil); len(list(b["items"])) != 2 || b["more"] != true {
				t.Fatalf("changes limit=2: %v", b)
			}
		},
		core.DBListAdminDatabases: func() {
			keys, pages := dbPages(ad, "/api/v1/admin/databases?sort=name&limit=500", "cursor", pageBytes+1<<10, listOf("items"), nextCursor,
				func(it map[string]any) string { return strOr(it["node_id"]) })
			dbUnique(t, "admin databases", keys, 16)
			if b := ad.ok("GET", "/api/v1/admin/databases?sort=name&limit=2", nil); pages < 2 || len(list(b["items"])) != 2 || b["next_cursor"] == nil {
				t.Fatalf("admin databases: %d pages; limit=2: %v", pages, b["next_cursor"])
			}
		},
		core.DBListAdminInflight: func() {
			keys, pages := dbPages(ad, "/api/v1/admin/databases/inflight?limit=500", "cursor", pageBytes+1<<10, listOf("items"), nextCursor, byID)
			dbUnique(t, "open now", keys, 40)
			if b := ad.ok("GET", "/api/v1/admin/databases/inflight?limit=2", nil); pages < 2 || len(list(b["items"])) != 2 || b["next_cursor"] == nil {
				t.Fatalf("open now: %d pages; limit=2: %v", pages, b["next_cursor"])
			}
		},
		core.DBListAdminOperations: func() {
			keys, pages := dbPages(ad, "/api/v1/admin/databases/operations?limit=500&node_id="+id, "cursor", pageBytes+1<<10, listOf("items"), nextCursor, byID)
			dbUnique(t, "operations log", keys, ops)
			if b := ad.ok("GET", "/api/v1/admin/databases/operations?limit=2&node_id="+id, nil); pages < 2 || len(list(b["items"])) != 2 || b["next_cursor"] == nil {
				t.Fatalf("operations log: %d pages; limit=2: %v", pages, b["next_cursor"])
			}
		},
		core.DBListAdminDatabase: func() {
			sections := []struct {
				name string
				key  func(map[string]any) string
				want int
			}{
				{"operations", byID, ops},
				{"changes", func(it map[string]any) string { return strOr(it["seq"]) }, commits},
				{"statements", func(it map[string]any) string { return strOr(it["name"]) }, len(sts)},
				{"deliveries", byID, deliveries},
			}
			for _, s := range sections {
				next := func(b map[string]any) string { n, _ := b["next"].(map[string]any); return strOr(n[s.name]) }
				keys, pages := dbPages(ad, "/api/v1/admin/databases/"+id+"?x=1", s.name+"_cursor", pageBytes+2<<10, listOf(s.name), next, s.key)
				dbUnique(t, "drill-down "+s.name, keys, s.want)
				if pages < 2 {
					t.Fatalf("drill-down %s: one page of %d", s.name, len(keys))
				}
			}
		},
	}

	lists, err := httpapi.DatabaseLists(e.ts.Config.Handler)
	if err != nil {
		t.Fatal(err)
	}
	if len(lists) != len(drivers) {
		t.Errorf("%d list routes, %d driven here: %v", len(lists), len(drivers), lists)
	}
	for route, name := range lists {
		caps, ok := core.DBListCapsOf(lim, name)
		if !ok || caps.Rows <= 0 || caps.Bytes != pageBytes {
			t.Errorf("%s (%s): caps %+v", route, name, caps)
		}
		drive := drivers[name]
		if drive == nil {
			t.Errorf("%s (%s): no driver in TestDatabaseListsBounded", route, name)
			continue
		}
		drive()
		t.Logf("%s (%s): rows ≤ %d, bytes ≤ %d, paged with a cursor", route, name, caps.Rows, caps.Bytes)
	}
}

// TestDatabaseLogBounded: what a write logs is bounded where it is
// written. 100 calls of a 100-step operation (each over an empty array)
// log one statement and one operation, with counts; a write whose log
// entry would pass the caps is refused when planned; describe states the
// caps.
func TestDatabaseLogBounded(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, _, dir := twoWriters(e)
	ad := e.as(admin)
	id := createDB(ch, dir, "names.sqlite")["node_id"].(string)
	long, opName := "s"+strings.Repeat("x", 63), "o"+strings.Repeat("y", 63)
	var steps []map[string]any
	for range 100 {
		steps = append(steps, map[string]any{"statement": long, "each": "items"})
	}
	ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{
		"statements": append(append([]map[string]any{}, todoStatements...),
			map[string]any{"name": long, "sql": "INSERT INTO note (body) VALUES (:x)", "internal": true}),
		"operations": []map[string]any{{"name": opName, "params": []string{"items"}, "steps": steps}},
	})
	var calls []map[string]any
	for range 100 {
		calls = append(calls, map[string]any{"operation": opName, "params": map[string]any{"items": []any{}}})
	}
	const commits = 100
	for i := range commits {
		code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/transactions", map[string]any{"operation_id": fmt.Sprintf("n%d", i), "statements": calls})
		if code != 200 {
			t.Fatalf("commit %d: %d %.300s", i, code, b)
		}
	}
	size := func(c *client, path string) int {
		code, b, _ := c.do("GET", path, nil)
		if code != 200 {
			t.Fatalf("GET %s: %d %.300s", path, code, b)
		}
		return len(b)
	}
	b := ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes?after=1&limit=1", nil)
	c := list(b["items"])[0]
	if fmt.Sprint(c["statements"]) != "["+long+" ×10000]" || fmt.Sprint(c["operations"]) != "["+opName+" ×100]" {
		t.Fatalf("logged: %v %v", c["statements"], c["operations"])
	}
	changes, changesMax := size(ch, "/api/v1/nodes/"+id+"/database/changes"), size(ch, "/api/v1/nodes/"+id+"/database/changes?limit=1000")
	opsLog, detail := size(ad, "/api/v1/admin/databases/operations?limit=500"), size(ad, "/api/v1/admin/databases/"+id)
	t.Logf("%d commits of 100×100 steps: changes %d B, changes?limit=1000 %d B, admin operations?limit=500 %d B, drill-down %d B",
		commits, changes, changesMax, opsLog, detail)
	if changesMax > 1<<20 || opsLog > 1<<20 || detail > 1<<20 {
		t.Fatal("a list is over its byte cap")
	}

	info := ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
	l, _ := info["limits"].(map[string]any)
	if l["max_log_names"] != float64(512) || l["max_log_bytes"] != float64(32<<10) || l["max_list_bytes"] != float64(1<<20) {
		t.Fatalf("describe limits: %v", l)
	}

	// Grid edits of 40 tables with 1000-character names: a 40 KB log
	// entry, refused before any worker runs.
	var schema strings.Builder
	var edits []map[string]any
	schema.WriteString("BEGIN;\n")
	for i := range 40 {
		name := fmt.Sprintf("t%02d_%s", i, strings.Repeat("w", 996))
		fmt.Fprintf(&schema, "CREATE TABLE %s (id INTEGER PRIMARY KEY, v TEXT);\n", name)
		edits = append(edits, map[string]any{"op": "insert", "table": name, "values": map[string]any{"v": "x"}})
	}
	schema.WriteString("COMMIT;")
	wide := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "wide.sqlite", "schema_sql": schema.String()})
	wid := wide["node_id"].(string)
	before := ch.ok("GET", "/api/v1/nodes/"+wid+"/database/changes", nil)["seq"]
	code, body, _ := ch.do("POST", "/api/v1/nodes/"+wid+"/database/edits", map[string]any{"operation_id": "wide-1", "base_version_id": wide["version_id"], "edits": edits})
	if code != 422 || !strings.Contains(string(body), "max_log_bytes") {
		t.Fatalf("edits over the log cap: %d %.400s", code, body)
	}
	if after := ch.ok("GET", "/api/v1/nodes/"+wid+"/database/changes", nil)["seq"]; after != before {
		t.Fatalf("refused edits committed: seq %v → %v", before, after)
	}
	// Under the cap they commit, logged once per table.
	if code, body, _ := ch.do("POST", "/api/v1/nodes/"+wid+"/database/edits", map[string]any{"operation_id": "wide-2", "base_version_id": wide["version_id"], "edits": edits[:20]}); code != 200 {
		t.Fatalf("edits under the cap: %d %.300s", code, body)
	}
}

// TestDatabaseLogUTF8: a failed read whose SQL and error are multi-byte
// text past the cut points is still logged (cut on a character boundary:
// text split inside a UTF-8 sequence fails the insert).
func TestDatabaseLogUTF8(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	ad := e.as(admin)
	id := createDB(ch, ch.mkdir(ch.root(), "U"), "utf8.sqlite")["node_id"].(string)
	queries := 0
	for _, ch2 := range []string{"é", "😀"} {
		for pad := range 4 {
			sql := `SELECT 1 FROM "` + strings.Repeat("x", pad) + strings.Repeat(ch2, 300) + `"`
			if code, b, _ := ch.do("POST", "/api/v1/nodes/"+id+"/database/query", map[string]any{"sql": sql}); code != 422 {
				t.Fatalf("query: %d %.200s", code, b)
			}
			queries++
		}
	}
	res := ad.ok("GET", "/api/v1/admin/databases/operations?kind=query&node_id="+id, nil)
	items := list(res["items"])
	if len(items) != queries {
		t.Fatalf("%d of %d failed reads logged", len(items), queries)
	}
	for _, it := range items {
		sql, _ := it["sql_excerpt"].(string)
		reason, _ := it["reason"].(string)
		if it["outcome"] != "error" || sql == "" || len(sql) > 500 || !utf8.ValidString(sql) || !utf8.ValidString(reason) {
			t.Fatalf("logged read: %v", it)
		}
	}
}
