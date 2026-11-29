package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// allocated is what this process allocated while fn ran (the drive runs in
// it): a bound on what the API built for one request.
func allocated(fn func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// mcpRaw sends one tools/call as a raw JSON-RPC POST and returns the
// response body as sent, and the text of its one content.
func mcpRaw(t *testing.T, e *env, token, tool string, args map[string]any) ([]byte, string, bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	req, _ := http.NewRequestWithContext(e.ctx, "POST", e.ts.URL+"/mcp", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := e.anon().http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	msg := raw
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		// An event stream: the message is its data line.
		for _, line := range bytes.Split(raw, []byte("\n")) {
			if d, ok := bytes.CutPrefix(line, []byte("data: ")); ok {
				msg = d
			}
		}
	}
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(msg, &out); err != nil || len(out.Result.Content) != 1 {
		t.Fatalf("mcp %s: %d %.300s", tool, resp.StatusCode, raw)
	}
	return raw, out.Result.Content[0].Text, out.Result.IsError
}

// P1: a database's content (tables, rows, grid cells, statement results)
// is passed on as the worker made it: a "<" stays one byte over HTTP and
// in MCP's text (where only JSON string escapes apply, at most two bytes a
// byte), and the API builds nothing of the size of the answer beyond the
// one copy it reads from the worker.
func TestDatabaseHostileResultsPassThrough(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	lt := func(n int) string { return strings.Repeat("<", n) }
	var cols []string
	// (The request's own JSON escapes each "<" to six bytes: 1000 x 120
	// stays under the 1 MiB body limit.)
	for i := 0; i < 1000; i++ {
		cols = append(cols, fmt.Sprintf(`"%s%d" TEXT`, lt(120), i))
	}
	schema := "CREATE TABLE wide (" + strings.Join(cols, ", ") + ");\nCREATE TABLE note (id INTEGER PRIMARY KEY, body TEXT);"
	id := ch.expect(201, "POST", "/api/v1/nodes/"+ch.mkdir(ch.root(), "Hostile")+"/databases", map[string]any{"name": "h.sqlite", "schema_sql": schema,
		"statements": []map[string]any{{"name": "fill", "sql": "WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM s WHERE i < :rows) INSERT INTO note (body) SELECT replace(hex(zeroblob(:n)), '00', '<') FROM s RETURNING body"}}})["node_id"].(string)
	base := "/api/v1/nodes/" + id + "/database"

	check := func(what string, raw []byte, run string, grew uint64) {
		t.Helper()
		if !bytes.Contains(raw, []byte(run)) || bytes.Contains(raw, []byte("\\u003c")) {
			i := max(0, bytes.Index(raw, []byte(`"rows"`)))
			t.Fatalf("%s: not passed on as is (%d bytes): %.300s", what, len(raw), raw[i:])
		}
		// The client's read of the body (doubling buffers) and one copy
		// in the API, and a little.
		if limit := 4*uint64(len(raw)) + 6<<20; grew > limit {
			t.Fatalf("%s: %d bytes answered, %d allocated (limit %d)", what, len(raw), grew, limit)
		}
		t.Logf("%s: %d bytes, %d allocated", what, len(raw), grew)
	}

	// Statement results (a write's RETURNING rows).
	var raw []byte
	grew := allocated(func() {
		var code int
		code, raw, _ = ch.do("POST", base+"/transactions", map[string]any{"operation_id": "fill-1",
			"statements": []any{map[string]any{"name": "fill", "params": map[string]any{"n": 900, "rows": 3000}}}})
		if code != 200 {
			t.Fatalf("fill: %d %.300s", code, raw)
		}
	})
	check("transaction", raw, lt(900), grew)
	// Replayed: the stored bytes, as stored (cut to counts: over 64 KiB).
	code, again, _ := ch.do("POST", base+"/transactions", map[string]any{"operation_id": "fill-1",
		"statements": []any{map[string]any{"name": "fill", "params": map[string]any{"n": 900, "rows": 3000}}}})
	if code != 200 || !bytes.Contains(again, []byte(`"replayed":true`)) || !bytes.Contains(again, []byte(`"result_truncated":true`)) {
		t.Fatalf("replay: %d %.300s", code, again)
	}

	// A query.
	grew = allocated(func() {
		code, raw, _ = ch.do("POST", base+"/query", map[string]any{"sql": "SELECT body FROM note"})
		if code != 200 {
			t.Fatalf("query: %d %.300s", code, raw)
		}
	})
	check("query", raw, lt(900), grew)

	// The grid.
	grew = allocated(func() {
		code, raw, _ = ch.do("POST", base+"/rows", map[string]any{"table": "note", "limit": 500})
		if code != 200 {
			t.Fatalf("rows: %d %.300s", code, raw)
		}
	})
	check("rows", raw, lt(900), grew)

	// Describe: 1000 columns named with 120 "<" each.
	grew = allocated(func() {
		code, raw, _ = ch.do("GET", base, nil)
		if code != 200 {
			t.Fatalf("describe: %d %.300s", code, raw)
		}
	})
	check("describe", raw, lt(120), grew)

	// MCP: the same answers, escaped once as they stream.
	for _, c := range []struct {
		tool string
		args map[string]any
		run  string
	}{
		{"database_describe", map[string]any{"id": id}, lt(120)},
		{"database_query", map[string]any{"id": id, "sql": "SELECT body FROM note"}, lt(900)},
		{"database_run", map[string]any{"id": id, "operation_id": "fill-2", "statements": []any{map[string]any{"name": "fill", "params": map[string]any{"n": 900, "rows": 3000}}}}, lt(900)},
	} {
		var text string
		var isErr bool
		grew := allocated(func() { raw, text, isErr = mcpRaw(t, e, tok, c.tool, c.args) })
		if isErr {
			t.Fatalf("%s: %.300s", c.tool, text)
		}
		check("mcp "+c.tool, raw, c.run, grew)
		if !strings.Contains(text, c.run) || len(raw) > 2*len(text)+1<<10 {
			t.Fatalf("mcp %s: %d bytes sent for %d of text", c.tool, len(raw), len(text))
		}
		if strings.Contains(text, "\n ") {
			t.Fatalf("mcp %s: indented", c.tool)
		}
	}
}

// P2 (and the each-step defect): an each step's statement that falls back
// to a large operation-level param would copy it into every execution
// (5000 x 180 KiB). The expansion is counted by arithmetic and refused
// before any of it is built: the API allocates little.
func TestDatabaseEachExpansionRefusedBeforeBuilding(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := ch.expect(201, "POST", "/api/v1/nodes/"+ch.mkdir(ch.root(), "Amp")+"/databases", map[string]any{"name": "a.sqlite",
		"schema_sql": "CREATE TABLE f (id TEXT, note TEXT);", "statements": []map[string]any{
			{"name": "put", "sql": "INSERT INTO f (id, note) VALUES (:id, :note)", "internal": true}}})["node_id"].(string)
	base := "/api/v1/nodes/" + id + "/database"
	ch.ok("PUT", base+"/statements", map[string]any{
		"statements": []map[string]any{{"name": "put", "sql": "INSERT INTO f (id, note) VALUES (:id, :note)", "internal": true}},
		"operations": []map[string]any{{"name": "put_all", "params": []string{"note", "items"}, "steps": []map[string]any{{"statement": "put", "each": "items"}}}}})
	items := make([]map[string]any, 5000)
	for i := range items {
		items[i] = map[string]any{"id": "x"}
	}
	note := strings.Repeat("n", 180<<10)
	var code int
	var b []byte
	grew := allocated(func() {
		code, b, _ = ch.do("POST", base+"/transactions", map[string]any{"operation_id": "amp-1",
			"statements": []any{map[string]any{"operation": "put_all", "params": map[string]any{"note": note, "items": items}}}})
	})
	if code != 422 || !strings.Contains(string(b), "expands to over") {
		t.Fatalf("amplified call: %d %.300s", code, b)
	}
	if grew > 32<<20 {
		t.Fatalf("refusing it allocated %d bytes", grew)
	}
	t.Logf("refused: %d bytes allocated; %.200s", grew, b)
	// The same shape that fits runs (a small shared note).
	ch.ok("POST", base+"/transactions", map[string]any{"operation_id": "amp-2",
		"statements": []any{map[string]any{"operation": "put_all", "params": map[string]any{"note": "ok", "items": items[:100]}}}})
}

// Registration refuses array params where a value goes; a refusal that
// names a step says which (step_index).
func TestDatabaseOperationParamChecks(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := ch.expect(201, "POST", "/api/v1/nodes/"+ch.mkdir(ch.root(), "Chk")+"/databases", map[string]any{"name": "c.sqlite",
		"schema_sql": "CREATE TABLE f (id TEXT NOT NULL, b TEXT);"})["node_id"].(string)
	base := "/api/v1/nodes/" + id + "/database"
	sts := []map[string]any{
		{"name": "put", "sql": "INSERT INTO f (id, b) VALUES (:id, :b)"},
		{"name": "put_items", "sql": "INSERT INTO f (id) VALUES (:items)"},
	}
	// An each step whose statement takes the array itself.
	code, b, _ := ch.do("PUT", base+"/statements", map[string]any{"statements": sts,
		"operations": []map[string]any{{"name": "o", "params": []string{"items"}, "steps": []map[string]any{{"statement": "put_items", "each": "items"}}}}})
	if code != 422 || !strings.Contains(string(b), "array param") {
		t.Fatalf("each step taking its array: %d %.300s", code, b)
	}
	// Another step taking an each param.
	code, b, _ = ch.do("PUT", base+"/statements", map[string]any{"statements": sts,
		"operations": []map[string]any{{"name": "o", "params": []string{"items", "b"}, "steps": []map[string]any{
			{"statement": "put", "each": "items"}, {"statement": "put_items"}}}}})
	if code != 422 || !strings.Contains(string(b), "array param") {
		t.Fatalf("plain step taking an array: %d %.300s", code, b)
	}
	ch.ok("PUT", base+"/statements", map[string]any{"statements": sts,
		"operations": []map[string]any{{"name": "o", "params": []string{"items", "b"}, "steps": []map[string]any{{"statement": "put", "each": "items"}}}}})
	// The third item lacks :id and the operation has none to fall back on:
	// the refusal names the step (the call's third execution).
	code, b, _ = ch.do("POST", base+"/transactions", map[string]any{"operation_id": "chk-1", "statements": []any{
		map[string]any{"name": "put", "params": map[string]any{"id": "a", "b": "x"}},
		map[string]any{"operation": "o", "params": map[string]any{"b": "y", "items": []any{map[string]any{"id": "1"}, map[string]any{"id": "2"}, map[string]any{"b": "z"}}}}}})
	var eb map[string]any
	_ = json.Unmarshal(b, &eb)
	if code != 422 || eb["statement_index"] != float64(1) || eb["step_index"] != float64(3) {
		t.Fatalf("missing param: %d %.300s", code, b)
	}
}

// A replay is the same caller's: another caller sending an operation_id
// already used on the database gets a conflict, not the first caller's
// stored answer.
func TestDatabaseReplayIsTheCallers(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Shared")
	share(ch, dir, "user", br.user["id"], "editor")
	id := createDB(ch, dir, "r.sqlite")["node_id"].(string)
	add := call("add", map[string]any{"title": "secret"})
	if code, _ := txn(ch, id, "same-id", nil, add); code != 200 {
		t.Fatalf("first: %d", code)
	}
	if code, b := txn(ch, id, "same-id", nil, add); code != 200 || b["replayed"] != true {
		t.Fatalf("own replay: %d %v", code, b)
	}
	code, b := txn(br, id, "same-id", nil, add)
	if code != 409 || b["error"] != "operation_id_reused" {
		t.Fatalf("another caller's replay: %d %v", code, b)
	}
}

// Limits above the most are capped at it, not reset to the default; while
// the feature is off every database route is a 404, the admin monitor's
// for non-admins too (the switch is checked first).
func TestDatabaseLimitsCapAndOffOrder(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	for _, p := range []string{"/api/v1/admin/databases", "/api/v1/admin/databases/inflight", "/api/v1/admin/databases/operations"} {
		ch.expect(404, "GET", p, nil)
	}
	lim := core.DatabaseLimits{TempDir: t.TempDir()}
	d, err := core.NewDatabases(lim)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Databases = d
	t.Cleanup(func() { e.svc.Databases = nil; d.Close() })
	ch.expect(403, "GET", "/api/v1/admin/databases", nil)

	id := createDB(ch, ch.mkdir(ch.root(), "Lim"), "l.sqlite")["node_id"].(string)
	base := "/api/v1/nodes/" + id + "/database"
	for i := 0; i < 120; i++ {
		txn(ch, id, fmt.Sprintf("c-%d", i), nil, call("add", map[string]any{"title": fmt.Sprintf("t%d", i)}))
	}
	if page := ch.ok("POST", base+"/rows", map[string]any{"table": "todo", "limit": 100000}); page["limit"] != float64(500) || len(page["rows"].([]any)) != 120 {
		t.Fatalf("rows limit: %v, %d rows", page["limit"], len(page["rows"].([]any)))
	}
	if log := ch.ok("GET", base+"/changes?limit=100000", nil); len(log["items"].([]any)) < 120 {
		t.Fatalf("changes: %d items for a limit past the most", len(log["items"].([]any)))
	}
	h := e.as(admin)
	if ops := h.ok("GET", "/api/v1/admin/databases/operations?limit=100000", nil); len(ops["items"].([]any)) < 120 {
		t.Fatalf("operations: %d items for a limit past the most", len(ops["items"].([]any)))
	}
}
