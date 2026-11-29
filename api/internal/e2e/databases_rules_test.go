package e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// A create retried with the same operation_id returns the database the
// first one made; the same id for a different create is refused.
func TestDatabaseCreateIsIdempotent(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	root := ch.mkdir(ch.root(), "Mine")
	body := map[string]any{"name": "same.sqlite", "schema_sql": "CREATE TABLE a (x);", "operation_id": "create-once"}
	first := ch.expect(201, "POST", "/api/v1/nodes/"+root+"/databases", body)
	again := ch.expect(200, "POST", "/api/v1/nodes/"+root+"/databases", body)
	if again["node_id"] != first["node_id"] || again["version_id"] != first["version_id"] || again["replayed"] != true {
		t.Fatalf("retry: %v, first %v", again, first)
	}
	body["schema_sql"] = "CREATE TABLE b (y);"
	if got := ch.expect(409, "POST", "/api/v1/nodes/"+root+"/databases", body); got["error"] != "operation_id_reused" {
		t.Fatalf("reused id: %v", got)
	}
	// Scoped to the creator: someone else's id of the same spelling is theirs.
	other := br.mkdir(br.root(), "Theirs")
	if got := br.expect(201, "POST", "/api/v1/nodes/"+other+"/databases", map[string]any{"name": "same.sqlite", "schema_sql": "CREATE TABLE a (x);", "operation_id": "create-once"}); got["node_id"] == first["node_id"] {
		t.Fatal("another person's create replayed mine")
	}
	// Without an operation_id the name check still answers.
	plain := map[string]any{"name": "twice.sqlite", "schema_sql": "CREATE TABLE a (x);"}
	ch.expect(201, "POST", "/api/v1/nodes/"+root+"/databases", plain)
	ch.expect(409, "POST", "/api/v1/nodes/"+root+"/databases", plain)
}

// Protected databases (statements registered, or switched on): only the
// manage right replaces the file outside a transaction (upload, WebDAV,
// restore), and editors edit rows only if editors_edit_rows. A plain
// database's editors edit rows and replace the file.
func TestDatabaseProtectedFile(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	dir := ch.mkdir(root, "D")
	share(ch, dir, "user", br.user["id"], "editor")
	info := createDB(ch, dir, "x.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)
	if info["protected"] != true {
		t.Fatalf("created with statements, not protected: %v", info)
	}
	if bi := br.ok("GET", "/api/v1/nodes/"+id+"/database", nil); bi["protected"] != true || bi["can"].(map[string]any)["edit_rows"] != false {
		t.Fatalf("editor's view: %v", bi)
	}
	if code, b := txn(br, id, "t1", nil, call("add", map[string]any{"title": "through a statement"})); code != 200 {
		t.Fatalf("editor's transaction: %d %v", code, b)
	}
	evil := rawSQLite(t, "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT NOT NULL, done INTEGER NOT NULL DEFAULT 0)",
		"CREATE TABLE evil (x)", "CREATE TRIGGER t AFTER INSERT ON todo BEGIN INSERT INTO evil VALUES (NEW.title); END")

	refused := func(what string, code int, b []byte) {
		t.Helper()
		if code != 403 || errBody(t, b)["protected"] != true {
			t.Fatalf("%s: %d %s", what, code, b)
		}
	}
	// A new version through the upload API.
	code, b, _ := br.do("POST", "/api/v1/uploads", map[string]any{"parent_id": dir, "name": "x.sqlite", "size": len(evil), "mime": "application/vnd.sqlite3", "conflict": "new_version"})
	refused("editor's upload", code, b)
	// WebDAV (and the mount, which saves through it).
	dav := e.dav(br.tokenFor("finder", nil))
	code, b, _ = dav.do("PUT", "/dav/D/x.sqlite", strings.NewReader(string(evil)), nil)
	if code != 403 {
		t.Fatalf("editor's WebDAV save: %d %s", code, b)
	}
	// Restoring the version before the transaction.
	code, b, _ = br.do("POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
	refused("editor's restore", code, b)
	for _, tb := range list(ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["tables"]) {
		if tb["name"] == "evil" {
			t.Fatal("schema replaced")
		}
	}
	// Direct row edits follow editors_edit_rows.
	ins := map[string]any{"op": "insert", "table": "todo", "values": map[string]any{"title": "grid"}}
	if code, _, _ := br.do("POST", "/api/v1/nodes/"+id+"/database/edits", map[string]any{"operation_id": "e1", "base_version_id": ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)["version_id"], "edits": []any{ins}}); code != 403 {
		t.Fatalf("editor edited a protected database's rows: %d", code)
	}
	// The manager replaces the file.
	ch.uploadOver(dir, "x.sqlite", "application/vnd.sqlite3", rawSQLite(t, "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT NOT NULL, done INTEGER NOT NULL DEFAULT 0)"))
	// Statements registered: always protected.
	ch.expect(422, "PATCH", "/api/v1/nodes/"+id+"/database/settings", map[string]any{"protected": false})

	// Plain: an editor edits rows and replaces the file.
	plain := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/databases", map[string]any{"name": "plain.sqlite", "schema_sql": "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT);"})
	pid := plain["node_id"].(string)
	if pi := br.ok("GET", "/api/v1/nodes/"+pid+"/database", nil); pi["protected"] != false || pi["can"].(map[string]any)["edit_rows"] != true {
		t.Fatalf("plain, editor's view: %v", pi)
	}
	br.ok("POST", "/api/v1/nodes/"+pid+"/database/edits", map[string]any{"operation_id": "p1", "base_version_id": plain["version_id"], "edits": []any{ins}})
	br.uploadOver(dir, "plain.sqlite", "application/vnd.sqlite3", rawSQLite(t, "CREATE TABLE todo (id INTEGER PRIMARY KEY, title TEXT)"))

	// Protection switched on while an editor's upload is under way: the
	// save is refused where it commits.
	data := rawSQLite(t, "CREATE TABLE replaced (x)")
	tk := br.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": dir, "name": "plain.sqlite", "size": len(data), "mime": "application/vnd.sqlite3", "conflict": "new_version"})
	parts := putParts(t, tk, data)
	br.expect(403, "PATCH", "/api/v1/nodes/"+pid+"/database/settings", map[string]any{"protected": true})
	if s := ch.ok("PATCH", "/api/v1/nodes/"+pid+"/database/settings", map[string]any{"protected": true}); s["protected"] != true || s["protected_set"] != true {
		t.Fatalf("switched on: %v", s)
	}
	code, b, _ = br.do("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
	refused("editor's upload completed after protection", code, b)
	if code, _, _ := br.do("POST", "/api/v1/nodes/"+pid+"/database/edits", map[string]any{"operation_id": "p2", "base_version_id": ch.ok("GET", "/api/v1/nodes/"+pid+"/database", nil)["version_id"], "edits": []any{ins}}); code != 403 {
		t.Fatalf("editor edited rows once protected: %d", code)
	}
}

// file.previewed events for database reads, folded like access checks; an
// admin override read is always recorded. Override flags on manager-rank
// changes made by an admin who holds only an editor grant.
func TestDatabaseReadAuditAndOverrides(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	e.svc.DatabaseReadAuditEvery = time.Hour
	ch, h := e.as(member), e.as(admin)
	root := ch.root()
	dir := ch.mkdir(root, "Vault")
	id := createDB(ch, dir, "audit.sqlite")["node_id"].(string)

	type ev struct {
		kind, actor string
		reads       int
		routine     bool
		sql         string
	}
	events := func(typ string) []ev {
		t.Helper()
		rows, err := e.pool.Query(e.ctx, `SELECT coalesce(data->>'database', ''), actor_kind, coalesce((data->>'reads')::int, 0), routine, coalesce(data->>'sql', '')
			FROM events WHERE type = $1 AND node_id = $2 ORDER BY seq`, typ, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []ev
		for rows.Next() {
			var x ev
			if err := rows.Scan(&x.kind, &x.actor, &x.reads, &x.routine, &x.sql); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		return out
	}
	for range 3 {
		ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
		ch.ok("POST", "/api/v1/nodes/"+id+"/database/rows", map[string]any{"table": "todo"})
	}
	dbQuery(ch, id, "SELECT count(*) FROM todo", nil)
	got := events("file.previewed")
	if len(got) != 3 || got[0].kind != "info" || got[1].kind != "rows" || got[2].kind != "query" || got[2].sql != "SELECT count(*) FROM todo" {
		t.Fatalf("first reads: %+v", got)
	}
	for _, x := range got {
		if !x.routine || x.actor == "admin_override" || x.reads != 1 {
			t.Fatalf("read event: %+v", x)
		}
	}
	// Past the window, the next read is recorded with the folded count.
	e.svc.DatabaseReadAuditEvery = time.Millisecond
	time.Sleep(5 * time.Millisecond)
	ch.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
	if got = events("file.previewed"); len(got) != 4 || got[3].kind != "info" || got[3].reads != 3 {
		t.Fatalf("folded: %+v", got)
	}

	// An admin without a grant in a restricted folder: every read recorded.
	e.svc.DatabaseReadAuditEvery = time.Hour
	h.ok("PATCH", "/api/v1/nodes/"+dir, map[string]any{"restricted": true})
	h.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
	h.ok("GET", "/api/v1/nodes/"+id+"/database", nil)
	got = events("file.previewed")
	if len(got) != 6 || got[4].actor != "admin_override" || got[4].routine || got[5].actor != "admin_override" {
		t.Fatalf("override reads: %+v", got)
	}

	// With an editor grant: manager-rank changes are flagged, a
	// transaction (editor rank) is not.
	share(ch, dir, "user", h.user["id"], "editor")
	actors := func(typ string) []string {
		var out []string
		for _, x := range events(typ) {
			out = append(out, x.actor)
		}
		return out
	}
	h.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": todoStatements})
	h.ok("PATCH", "/api/v1/nodes/"+id+"/database/settings", map[string]any{"editors_edit_rows": true})
	commits := len(events("database.committed"))
	if code, b := txn(h, id, "admin-t", nil, call("add", map[string]any{"title": "x"})); code != 200 {
		t.Fatalf("admin transaction: %d %v", code, b)
	}
	h.ok("POST", "/api/v1/nodes/"+id+"/database/migrate", map[string]any{"operation_id": "admin-m", "sql": "CREATE TABLE extra (x)"})
	if a := actors("database.statements_changed"); a[len(a)-1] != "admin_override" {
		t.Fatalf("statements_changed: %v", a)
	}
	if a := actors("database.settings_changed"); a[len(a)-1] != "admin_override" {
		t.Fatalf("settings_changed: %v", a)
	}
	if a := actors("database.committed")[commits:]; len(a) != 2 || a[0] == "admin_override" || a[1] != "admin_override" {
		t.Fatalf("committed (transaction, migrate): %v", a)
	}
}

// A pinned write retried while its first try is still committing: the
// first commits, so the retry's answer is that commit, not a conflict.
func TestDatabasePinnedRetryReplays(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	info := createDB(ch, ch.root(), "retry.sqlite")
	id, v1 := info["node_id"].(string), info["version_id"].(string)
	paused, release := pauseFirst(e, id)
	type result struct {
		code int
		body map[string]any
	}
	first := make(chan result, 1)
	go func() {
		c, b := txn(ch, id, "same-op", v1, call("add", map[string]any{"title": "once"}))
		first <- result{c, b}
	}()
	<-paused
	// The retry waits behind the first (it is the same caller's share of
	// the write slots), then is answered from the first's commit.
	second := make(chan result, 1)
	go func() {
		c, b := txn(ch, id, "same-op", v1, call("add", map[string]any{"title": "once"}))
		second <- result{c, b}
	}()
	time.Sleep(300 * time.Millisecond)
	close(release)
	r, rr := <-first, <-second
	code, retry := rr.code, rr.body
	e.svc.Databases.BeforePublish = nil
	if code != 200 || r.code != 200 {
		t.Fatalf("retry %d %v; first %d %v", code, retry, r.code, r.body)
	}
	if retry["version_id"] != r.body["version_id"] || (retry["replayed"] != true && r.body["replayed"] != true) {
		t.Fatalf("not one commit: retry %v; first %v", retry, r.body)
	}
	if n := scalar(ch, id, "SELECT count(*) FROM todo WHERE title = 'once'"); n != float64(1) {
		t.Fatalf("rows: %v", n)
	}
}

// Stored results are capped at 64 KiB (a replay says it lost the rows) and
// dropped after the retention, keeping the commit.
func TestDatabaseStoredResultsBounded(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := createDB(ch, ch.mkdir(ch.root(), "Big"), "big.sqlite")["node_id"].(string)
	ch.ok("PUT", "/api/v1/nodes/"+id+"/database/statements", map[string]any{"statements": append(todoStatements,
		map[string]any{"name": "echo", "sql": "INSERT INTO note (body) VALUES (:body) RETURNING body"})})
	body := strings.Repeat("x", 100<<10)
	code, out := txn(ch, id, "big", nil, call("echo", map[string]any{"body": body}))
	if code != 200 || out["statements"].([]any)[0].(map[string]any)["rows"].([]any)[0].([]any)[0] != body {
		t.Fatalf("first answer: %d", code)
	}
	var stored int
	if err := e.pool.QueryRow(e.ctx, `SELECT octet_length(result::text) FROM database_commits WHERE node_id = $1 AND operation_id = 'big'`, id).Scan(&stored); err != nil || stored > 64<<10 {
		t.Fatalf("stored %d bytes (%v)", stored, err)
	}
	_, replay := txn(ch, id, "big", nil, call("echo", map[string]any{"body": body}))
	st := replay["statements"].([]any)[0].(map[string]any)
	if replay["replayed"] != true || replay["result_truncated"] != true || st["changes"] != float64(1) || st["truncated"] != true || len(list(st["rows"])) != 0 {
		t.Fatalf("truncated replay: %v", replay)
	}
	if code, _ := txn(ch, id, "small", nil, call("add", map[string]any{"title": "kept"})); code != 200 {
		t.Fatal(code)
	}
	if n, err := e.svc.ReapDatabaseResults(e.ctx, time.Nanosecond); err != nil || n < 2 {
		t.Fatalf("reaped %d (%v)", n, err)
	}
	code, expired := txn(ch, id, "small", nil, call("add", map[string]any{"title": "kept"}))
	if code != 200 || expired["replayed"] != true || expired["result_expired"] != true || expired["version_id"] == nil ||
		expired["statements"].([]any)[0].(map[string]any)["name"] != "add" {
		t.Fatalf("expired replay: %d %v", code, expired)
	}
	if n := len(list(ch.ok("GET", "/api/v1/nodes/"+id+"/database/changes", nil)["items"])); n != 3 {
		t.Fatalf("commits kept: %d", n)
	}
	row := list(e.as(admin).ok("GET", "/api/v1/admin/databases", nil)["items"])
	for _, r := range row {
		if r["node_id"] == id && (r["versions"] != float64(3) || r["version_bytes"].(float64) < float64(len(body))) {
			t.Fatalf("admin row: %v", r)
		}
	}
}

// Commits are indexed like new versions: one extract job per database,
// pointed at the newest head, and no file.updated (webhooks for
// file.updated and the mass-change guard don't see commits).
func TestDatabaseCommitsQueueExtract(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	id := createDB(ch, ch.root(), "indexed.sqlite")["node_id"].(string)
	var head any
	for i := range 3 {
		_, out := txn(ch, id, "c"+string(rune('0'+i)), nil, call("add", map[string]any{"title": "x"}))
		head = out["version_id"]
	}
	rows, err := e.pool.Query(e.ctx, `SELECT j.payload FROM jobs j JOIN versions v ON v.id = (j.payload->>'version_id')::uuid
		WHERE j.kind = 'extract' AND j.status = 'queued' AND v.node_id = $1`, id)
	if err != nil {
		t.Fatal(err)
	}
	var payloads []map[string]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		p := map[string]any{}
		_ = json.Unmarshal(raw, &p)
		payloads = append(payloads, p)
	}
	rows.Close()
	if len(payloads) != 1 || payloads[0]["version_id"] != head {
		t.Fatalf("extract jobs %v, head %v", payloads, head)
	}
	var updated, committed int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE type = 'file.updated'), count(*) FILTER (WHERE type = 'database.committed')
		FROM events WHERE node_id = $1`, id).Scan(&updated, &committed); err != nil || updated != 0 || committed != 4 {
		t.Fatalf("file.updated %d, database.committed %d (%v)", updated, committed, err)
	}
}
