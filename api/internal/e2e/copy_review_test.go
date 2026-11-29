package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A re-point names its targets only to people who can read them: the
// stored event holds ids, and every way an event goes out (node and folder
// activity, the audit log, MCP, webhooks, the live stream) leaves a target
// the viewer can't read unnamed.
func TestRetargetNamesStayPrivate(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	const secretName = "Board Acquisition Plan"
	root := ch.root()
	pub := ch.mkdir(root, "Pub")
	v1 := ch.mkdir(pub, "v1")
	sc := ch.expect(201, "POST", nodes+pub+"/shortcuts", map[string]any{"target_id": v1, "name": "current"})["id"].(string)
	secret := ch.mkdir(root, secretName)
	ch.ok("PATCH", nodes+secret, map[string]any{"restricted": true})

	// A webhook on Pub, and member2 watching the live stream.
	bodies := make(chan []byte, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
	}))
	defer recv.Close()
	ch.expect(201, "POST", nodes+pub+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"shortcut.retargeted"}})
	req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+"/api/v1/stream", nil)
	resp, err := br.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", err, resp)
	}
	defer resp.Body.Close()
	lines := make(chan string, 100)
	go func() {
		s := bufio.NewScanner(resp.Body)
		for s.Scan() {
			lines <- s.Text()
		}
	}()
	time.Sleep(200 * time.Millisecond)
	go e.runner.Run(e.ctx)

	ch.ok("PUT", nodes+sc+"/target", map[string]any{"target_id": secret})

	if n := br.ok("GET", nodes+sc, nil)["node"].(map[string]any); n["target"] != nil {
		t.Fatalf("member2 sees the target: %v", n["target"])
	}
	leaks := func(where string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if bytes.Contains(b, []byte(secretName)) {
			t.Fatalf("%s names the restricted target: %s", where, b)
		}
	}
	retargeted := func(items []map[string]any) map[string]any {
		t.Helper()
		for _, ev := range items {
			if ev["type"] == "shortcut.retargeted" {
				return ev["data"].(map[string]any)
			}
		}
		t.Fatal("no shortcut.retargeted event")
		return nil
	}
	// Node and folder activity: ids, the old target's name (readable), no new name.
	for _, path := range []string{nodes + sc + "/activity", nodes + pub + "/activity"} {
		items := list(br.ok("GET", path, nil)["items"])
		leaks(path, items)
		d := retargeted(items)
		if d["to_target_id"] != secret || d["to_name"] != nil || d["from_name"] != "v1" {
			t.Fatalf("%s: %v", path, d)
		}
	}
	// The owner reads both.
	if d := retargeted(list(ch.ok("GET", nodes+sc+"/activity", nil)["items"])); d["to_name"] != secretName {
		t.Fatalf("owner's activity: %v", d)
	}
	// The audit log: an admin with no grant inside the restricted area.
	audit := list(h.ok("GET", "/api/v1/admin/events?type=shortcut.retargeted", nil)["items"])
	leaks("audit log", audit)
	// MCP recent_activity with member2's token.
	tok := br.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "reader", "read_only": true})["token"].(string)
	cl := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := cl.Connect(e.ctx, &mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "recent_activity", Arguments: map[string]any{"id": sc}})
	if err != nil || res.IsError {
		t.Fatalf("recent_activity: %v %v", err, res)
	}
	out := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(out, "shortcut.retargeted") || strings.Contains(out, secretName) {
		t.Fatalf("recent_activity: %s", out)
	}
	// The webhook payload.
	select {
	case b := <-bodies:
		if !bytes.Contains(b, []byte("shortcut.retargeted")) || bytes.Contains(b, []byte(secretName)) {
			t.Fatalf("webhook: %s", b)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("webhook never delivered")
	}
	// The live stream says what changed, never names.
	timeout := time.After(5 * time.Second)
	for seen := false; !seen; {
		select {
		case l := <-lines:
			if strings.Contains(l, secretName) {
				t.Fatalf("stream: %s", l)
			}
			seen = strings.Contains(l, `"shortcut.retargeted"`)
		case <-timeout:
			t.Fatal("no change on the stream")
		}
	}
	// And the stored event itself.
	var stored string
	if err := e.pool.QueryRow(e.ctx, `SELECT data::text FROM events WHERE type = 'shortcut.retargeted' AND node_id = $1`, sc).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, secretName) || strings.Contains(stored, `"v1"`) {
		t.Fatalf("stored event: %s", stored)
	}
}

// copyKeys is the object keys a running copy has recorded.
func copyKeys(e *env) []string {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT object_key FROM copy_objects ORDER BY object_key`)
	if err != nil {
		e.t.Fatal(err)
	}
	var keys []string
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		keys = append(keys, k)
	}
	rows.Close()
	return keys
}

func storeHas(e *env, key string) bool {
	_, err := e.svc.Blob.Size(e.ctx, key)
	return err == nil
}

// failsCleanly runs a copy that is expected to fail with want after change
// runs between copying the objects and writing the rows: nothing lands in
// dest, and every object it copied is deleted again.
func failsCleanly(t *testing.T, e *env, owner, c *client, src, dest string, want int, change, undo func()) string {
	t.Helper()
	var keys []string
	e.svc.Hooks.BeforeCopyCommit = func() {
		keys = copyKeys(e)
		change()
	}
	defer func() { e.svc.Hooks.BeforeCopyCommit = nil }()
	before := len(list(owner.ok("GET", "/api/v1/nodes/"+dest+"/children", nil)["items"]))
	code, body, _ := c.do("POST", "/api/v1/nodes/"+src+"/copy", map[string]any{"parent_id": dest, "conflict": "fail"})
	if code != want {
		t.Fatalf("copy: got %d, want %d: %s", code, want, body)
	}
	if len(keys) == 0 {
		t.Fatal("the hook saw no copied objects")
	}
	for _, k := range keys {
		if storeHas(e, k) {
			t.Fatalf("object %s survived a failed copy", k)
		}
	}
	if left := copyKeys(e); len(left) != 0 {
		t.Fatalf("copy_objects left: %v", left)
	}
	if undo != nil {
		undo()
	}
	if after := len(list(owner.ok("GET", "/api/v1/nodes/"+dest+"/children", nil)["items"])); after != before {
		t.Fatalf("dest changed: %d → %d", before, after)
	}
	return string(body)
}

func TestCopyRechecksOnCommit(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	dest := ch.mkdir(root, "Dest")
	src := ch.mkdir(root, "Src")
	sub := ch.mkdir(src, "Sub")
	ch.upload(src, "a.txt", "text/plain", []byte("aaa"))
	b := ch.upload(sub, "b.txt", "text/plain", []byte("bbb"))["id"].(string)
	elsewhere := ch.mkdir(root, "Elsewhere")
	ch.expect(201, "POST", nodes+src+"/shortcuts", map[string]any{"target_id": elsewhere, "name": "to elsewhere"})

	// A name taken while the bytes copied: 409, and the objects go.
	var taken string
	failsCleanly(t, e, ch, ch, src, dest, 409, func() { taken = ch.mkdir(dest, "Src") }, func() { ch.expect(204, "DELETE", nodes+taken, nil) })

	// Restricted while copying: member2 no longer reads Sub.
	failsCleanly(t, e, ch, br, src, dest, 403, func() { ch.ok("PATCH", nodes+sub, map[string]any{"restricted": true}) }, nil)
	ch.ok("PATCH", nodes+sub, map[string]any{"restricted": false})

	// A file purged while copying is not brought back.
	failsCleanly(t, e, ch, ch, src, dest, 403, func() {
		ch.expect(204, "DELETE", nodes+b, nil)
		ch.expect(204, "DELETE", "/api/v1/trash/"+b, nil)
	}, nil)
	ch.upload(sub, "b.txt", "text/plain", []byte("bbb"))

	// A shortcut's target restricted while copying.
	failsCleanly(t, e, ch, br, src, dest, 403, func() { ch.ok("PATCH", nodes+elsewhere, map[string]any{"restricted": true}) }, nil)
	ch.ok("PATCH", nodes+elsewhere, map[string]any{"restricted": false})

	// The destination trashed while copying.
	failsCleanly(t, e, ch, ch, src, dest, 404, func() { ch.expect(204, "DELETE", nodes+dest, nil) }, func() { ch.ok("POST", nodes+dest+"/restore", nil) })

	// Sealed while copying.
	h := e.as(admin)
	failsCleanly(t, e, ch, ch, src, dest, 403, func() { h.ok("POST", nodes+dest+"/seal", nil) }, nil)
	h.ok("DELETE", nodes+dest+"/seal", nil)

	// With nothing changed it goes through.
	ch.expect(201, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest})
	if left := copyKeys(e); len(left) != 0 {
		t.Fatalf("copy_objects after a good copy: %v", left)
	}
}

func TestCopyIdempotentAndConcurrent(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	dest := ch.mkdir(root, "Dest")
	src := ch.mkdir(root, "Src")
	ch.upload(src, "a.txt", "text/plain", []byte("aaa"))

	post := func(key string, body map[string]any) (int, map[string]any) {
		t.Helper()
		code, b, _ := ch.raw("POST", nodes+src+"/copy", mustJSON(body), map[string]string{"Content-Type": "application/json", "Idempotency-Key": key})
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return code, m
	}
	body := map[string]any{"parent_id": dest, "conflict": "rename"}
	code, first := post("k1", body)
	if code != 201 {
		t.Fatalf("first: %d %v", code, first)
	}
	code, again := post("k1", body)
	if code != 201 || again["node"].(map[string]any)["id"] != first["node"].(map[string]any)["id"] || again["files"] != first["files"] {
		t.Fatalf("repeat: %d %v vs %v", code, again, first)
	}
	if names := names(ch.ok("GET", nodes+dest+"/children", nil)); len(names) != 1 {
		t.Fatalf("a repeat made another copy: %v", names)
	}
	if code, m := post("k1", map[string]any{"parent_id": root, "conflict": "rename"}); code != 422 {
		t.Fatalf("same key, different copy: %d %v", code, m)
	}
	// A new key is a new copy.
	if code, m := post("k2", body); code != 201 || m["node"].(map[string]any)["name"] != "Src (1)" {
		t.Fatalf("second key: %d %v", code, m)
	}
	// A failed request leaves its key free to retry.
	e.svc.Hooks.BeforeCopyCommit = func() { ch.mkdir(dest, "Again") }
	code, _ = post("k3", map[string]any{"parent_id": dest, "name": "Again", "conflict": "fail"})
	e.svc.Hooks.BeforeCopyCommit = nil
	if code != 409 {
		t.Fatalf("k3 first: %d", code)
	}
	if code, m := post("k3", map[string]any{"parent_id": dest, "name": "Again", "conflict": "fail"}); code != 409 || !strings.Contains(m["message"].(string), "already exists") {
		t.Fatalf("k3 retry: %d %v", code, m)
	}

	// Two rename-mode copies of the same name at once both land, with
	// different names, after one copy of the bytes each.
	var gate sync.WaitGroup
	gate.Add(2)
	e.svc.Hooks.BeforeCopyCommit = func() {
		gate.Done()
		gate.Wait()
	}
	defer func() { e.svc.Hooks.BeforeCopyCommit = nil }()
	conc := ch.mkdir(root, "Concurrent")
	results := make(chan int, 2)
	for range 2 {
		go func() {
			code, _, _ := ch.raw("POST", nodes+src+"/copy", mustJSON(map[string]any{"parent_id": conc, "conflict": "rename"}), map[string]string{"Content-Type": "application/json"})
			results <- code
		}()
	}
	for range 2 {
		if code := <-results; code != 201 {
			t.Fatalf("concurrent copy: %d", code)
		}
	}
	if got := names(ch.ok("GET", nodes+conc+"/children", nil)); len(got) != 2 || got[0] != "Src" || got[1] != "Src (1)" {
		t.Fatalf("concurrent names: %v", got)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// The reaper deletes objects of copies that never committed, and never
// one that a version holds.
func TestCopyReaper(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	dest := ch.mkdir(root, "Dest")
	f := ch.upload(root, "a.txt", "text/plain", []byte("committed"))["id"].(string)
	copied := ch.expect(201, "POST", nodes+f+"/copy", map[string]any{"parent_id": dest})["node"].(map[string]any)["id"].(string)
	held := e.objectKey(copied)
	orphan := "objects/" + uuid.NewString()
	if err := e.svc.Blob.PutSmall(e.ctx, orphan, "text/plain", []byte("orphan")); err != nil {
		t.Fatal(err)
	}
	fresh := "objects/" + uuid.NewString()
	if err := e.svc.Blob.PutSmall(e.ctx, fresh, "text/plain", []byte("still copying")); err != nil {
		t.Fatal(err)
	}
	// Old rows for the committed key (as if a row had been left) and the
	// orphan; a new row for a copy still running.
	e.exec(`INSERT INTO copy_objects (object_key, run_id, created_at) VALUES ($1, $3, now() - interval '7 hours'), ($2, $3, now() - interval '7 hours'), ($4, $3, now())`,
		held, orphan, uuid.New(), fresh)
	n, err := e.svc.ReapCopies(e.ctx)
	if err != nil || n != 1 {
		t.Fatalf("reaped %d, %v", n, err)
	}
	if !storeHas(e, held) {
		t.Fatal("the reaper deleted an object a version holds")
	}
	if storeHas(e, orphan) {
		t.Fatal("the orphan is still there")
	}
	if !storeHas(e, fresh) {
		t.Fatal("the reaper deleted a running copy's object")
	}
	if got := copyKeys(e); len(got) != 1 || got[0] != fresh {
		t.Fatalf("copy_objects: %v", got)
	}
	// The committed copy still reads.
	if got := string(ch.fetch(nodes + copied + "/content")); got != "committed" {
		t.Fatalf("content: %s", got)
	}
}

func TestCopyRefusals(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	dest := ch.mkdir(root, "Dest")

	a := ch.mkdir(root, "A")
	ch.upload(a, "a.txt", "text/plain", []byte("a"))

	// Access that expires can't be copied.
	lent := ch.mkdir(root, "Lent")
	ch.upload(lent, "l.txt", "text/plain", []byte("l"))
	ch.ok("PATCH", nodes+lent, map[string]any{"restricted": true})
	soon := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	ch.ok("POST", nodes+lent+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer", "expires_at": soon})
	mine := br.mkdir(br.root(), "Mine")
	if msg := br.errOf(403, "forbidden", "POST", nodes+lent+"/copy", map[string]any{"parent_id": mine}); !strings.Contains(msg, "limited time") {
		t.Fatalf("expiring: %s", msg)
	}
	ch.ok("POST", nodes+lent+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer", "expires_at": nil})
	br.expect(201, "POST", nodes+lent+"/copy", map[string]any{"parent_id": mine})

	// The caps are stated.
	defer func(n int) { core.CopyNodeMax = n }(core.CopyNodeMax)
	core.CopyNodeMax = 1
	if msg := ch.errOf(422, "invalid", "POST", nodes+a+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"}); !strings.Contains(msg, "up to 1 items and 20 GiB") {
		t.Fatalf("caps: %s", msg)
	}
}

func TestCopyArchivedRefused(t *testing.T) {
	a := newArchiveEnv(t, "P")
	f := a.big(a.proj)
	a.deepOld(f)
	dest := a.h.mkdir(a.h.root(), "D")
	if msg := a.h.errOf(409, "archived", "POST", "/api/v1/nodes/"+f+"/copy", map[string]any{"parent_id": dest}); !strings.Contains(msg, "deep archive") {
		t.Fatalf("archived: %s", msg)
	}
	if left := copyKeys(a.e); len(left) != 0 {
		t.Fatalf("copy_objects: %v", left)
	}
}

// Streamed: start, progress, done; an error found on commit is the last line.
func TestCopyStream(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	dest := ch.mkdir(root, "Dest")
	src := ch.mkdir(root, "Src")
	ch.upload(src, "a.txt", "text/plain", []byte("aaa"))
	ch.upload(src, "b.txt", "text/plain", []byte("bbbb"))
	stream := func(body map[string]any) []map[string]any {
		t.Helper()
		code, b, hd := ch.raw("POST", nodes+src+"/copy", mustJSON(body), map[string]string{"Content-Type": "application/json", "Accept": "application/x-ndjson"})
		if code != 200 || !strings.Contains(hd.Get("Content-Type"), "ndjson") {
			t.Fatalf("stream: %d %s", code, b)
		}
		var out []map[string]any
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("line %q: %v", l, err)
			}
			out = append(out, m)
		}
		return out
	}
	ls := stream(map[string]any{"parent_id": dest})
	if ls[0]["type"] != "start" || ls[0]["files"] != float64(2) || ls[0]["bytes"] != float64(7) || ls[0]["items"] != float64(3) {
		t.Fatalf("start: %v", ls[0])
	}
	last := ls[len(ls)-1]
	if last["type"] != "done" || last["result"].(map[string]any)["files"] != float64(2) {
		t.Fatalf("done: %v", last)
	}
	// Refused before copying: an ordinary error, not a stream.
	code, _, _ := ch.raw("POST", nodes+src+"/copy", mustJSON(map[string]any{"parent_id": dest}), map[string]string{"Content-Type": "application/json", "Accept": "application/x-ndjson"})
	if code != 409 {
		t.Fatalf("taken name: %d", code)
	}
	// Refused on commit: the stream's last line.
	e.svc.Hooks.BeforeCopyCommit = func() { ch.mkdir(dest, "Other") }
	ls = stream(map[string]any{"parent_id": dest, "name": "Other"})
	e.svc.Hooks.BeforeCopyCommit = nil
	last = ls[len(ls)-1]
	if last["type"] != "error" || last["status"] != float64(409) || last["error"] != "name_conflict" {
		t.Fatalf("error line: %v", last)
	}
}
