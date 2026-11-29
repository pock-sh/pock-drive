package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// A copy of 1,000 items: how long its commit transaction holds its locks,
// and the tree it makes has the same shape as the original.
func TestCopyLockedPhase(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	unit := ch.mkdir(root, "Unit")
	for i := range 10 {
		ch.upload(unit, fmt.Sprintf("f%02d.txt", i), "text/plain", []byte(fmt.Sprint("file ", i)))
	}
	src := ch.mkdir(root, "Src")
	for range 90 {
		ch.expect(201, "POST", nodes+unit+"/copy", map[string]any{"parent_id": src, "conflict": "rename"})
	}
	for i := range 9 {
		ch.upload(src, fmt.Sprintf("g%d.txt", i), "text/plain", []byte("g"))
	}
	var items int
	var locked time.Duration
	e.svc.Hooks.CopyCommitted = func(n int, d time.Duration) { items, locked = n, d }
	defer func() { e.svc.Hooks.CopyCommitted = nil }()
	// paths counts the closure rows of everything below id, through every
	// ancestor: the same for a copy at the same depth as its original.
	paths := func(id string) (n int) {
		t.Helper()
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM node_paths p JOIN node_paths q ON q.descendant_id = p.descendant_id
			WHERE p.ancestor_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	want := paths(src)
	for i := range 3 {
		start := time.Now()
		copied := ch.expect(201, "POST", nodes+src+"/copy", map[string]any{"parent_id": root, "conflict": "rename"})["node"].(map[string]any)["id"].(string)
		t.Logf("copy %d: %d items, locked %v, whole request %v", i, items, locked.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
		if items != 1000 {
			t.Fatalf("items: %d", items)
		}
		if got := paths(copied); got != want {
			t.Fatalf("paths: %d, want %d", got, want)
		}
	}
	// A file deep inside the last copy reads.
	if n := ch.ok("GET", "/api/v1/resolve?path="+url.QueryEscape("/Src (3)/Unit (89)/f07.txt"), nil); string(ch.fetch(nodes+n["id"].(string)+"/content")) != "file 7" {
		t.Fatalf("deep file: %v", n)
	}
}

// Shortcuts back to an enclosing folder are allowed everywhere, and copying
// a folder that holds one ends: shortcuts are copied, never followed.
func TestShortcutLoopsAllowed(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	proj := ch.mkdir(root, "Proj")
	docs := ch.mkdir(proj, "Docs")
	admin := ch.mkdir(proj, "Admin")
	ch.upload(docs, "d.txt", "text/plain", []byte("doc"))
	back := ch.expect(201, "POST", nodes+docs+"/shortcuts", map[string]any{"target_id": proj, "name": "Back to project"})["id"].(string)
	// To the folder holding it, too.
	ch.expect(201, "POST", nodes+docs+"/shortcuts", map[string]any{"target_id": docs, "name": "Here"})

	// With it there, nearby creates and copies go through.
	ch.expect(201, "POST", nodes+admin+"/shortcuts", map[string]any{"target_id": docs, "name": "to Docs"})
	ch.expect(201, "POST", nodes+docs+"/copy", map[string]any{"parent_id": admin})
	ch.expect(201, "POST", nodes+docs+"/copy", map[string]any{"parent_id": proj, "conflict": "rename"})
	// The whole project, shortcut to itself inside, copies and ends; the
	// copied shortcut points where the original does.
	whole := ch.expect(201, "POST", nodes+proj+"/copy", map[string]any{"parent_id": root, "conflict": "rename"})
	if whole["node"].(map[string]any)["name"] != "Proj (1)" {
		t.Fatalf("copy: %v", whole)
	}
	child := func(parent, name string) map[string]any {
		t.Helper()
		for _, it := range list(ch.ok("GET", nodes+parent+"/children", nil)["items"]) {
			if it["name"] == name {
				return it
			}
		}
		t.Fatalf("no %q", name)
		return nil
	}
	copiedDocs := child(whole["node"].(map[string]any)["id"].(string), "Docs")["id"].(string)
	if n := child(copiedDocs, "Back to project"); targetID(n) != proj {
		t.Fatalf("copied shortcut: %v", n)
	}

	// Re-pointing to an ancestor, or the folder holding it, is fine.
	other := ch.mkdir(root, "Other")
	ch.ok("PUT", nodes+back+"/target", map[string]any{"target_id": other})
	ch.ok("PUT", nodes+back+"/target", map[string]any{"target_id": proj})
	ch.ok("PUT", nodes+back+"/target", map[string]any{"target_id": docs})
	// Itself still isn't.
	ch.expect(422, "PUT", nodes+back+"/target", map[string]any{"target_id": back})

	// A shortcut member2 can't open decides nothing for member2: B holds a
	// restricted shortcut back to Shared, C is the same without it.
	shared := ch.mkdir(root, "Shared")
	b, c := ch.mkdir(shared, "B"), ch.mkdir(shared, "C")
	secret := ch.mkdir(b, "Secret")
	ch.expect(201, "POST", nodes+secret+"/shortcuts", map[string]any{"target_id": shared, "name": "home"})
	ch.ok("PATCH", nodes+secret, map[string]any{"restricted": true})
	ch.mkdir(c, "Secret")
	a := br.mkdir(shared, "A")
	mine := br.expect(201, "POST", nodes+a+"/shortcuts", map[string]any{"target_id": a, "name": "self"})["id"].(string)
	gone := br.mkdir(a, "Gone")
	br.expect(204, "DELETE", nodes+gone, nil)
	for _, to := range []string{b, c} {
		br.expect(201, "POST", nodes+a+"/shortcuts", map[string]any{"target_id": to, "name": "to " + to})
		br.ok("PUT", nodes+mine+"/target", map[string]any{"target_id": to})
		br.expect(201, "POST", nodes+a+"/copy", map[string]any{"parent_id": to})
		// A refusal reads the same either way.
		code, body, _ := br.do("PUT", nodes+mine+"/target", map[string]any{"target_id": gone})
		if code != 422 || !strings.Contains(string(body), "in the trash") {
			t.Fatalf("refusal via %s: %d %s", to, code, body)
		}
	}
}

// A copy's transaction holds what its checks read until it commits: a
// restriction above the source, a revoke or a group removal made in the
// window before COMMIT waits for it instead of slipping past the checks.
// Made before the transaction, each refuses the copy.
func TestCopyHoldsAccessToCommit(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	grp := h.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Design"})["id"].(string)
	brID := br.user["id"].(string)

	type access struct {
		name          string
		top, src      string
		change, reset func()
	}
	setupCase := func(name string) (top, src string) {
		top = ch.mkdir(root, name)
		src = ch.mkdir(top, "Src")
		ch.upload(src, "a.txt", "text/plain", []byte("aaa"))
		return top, src
	}
	var cases []access
	{ // a restriction set on a folder above the source
		top, src := setupCase("Top")
		cases = append(cases, access{"restrict ancestor", top, src,
			func() { ch.ok("PATCH", nodes+top, map[string]any{"restricted": true}) },
			func() { ch.ok("PATCH", nodes+top, map[string]any{"restricted": false}) }})
	}
	{ // member2's own grant revoked
		top, src := setupCase("Lent")
		ch.ok("PATCH", nodes+top, map[string]any{"restricted": true})
		grant := func() {
			ch.ok("POST", nodes+top+"/grants", map[string]any{"principal_type": "user", "principal_id": brID, "role": "viewer"})
		}
		grant()
		cases = append(cases, access{"revoke grant", top, src,
			func() {
				var gid string
				if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM grants WHERE node_id = $1 AND principal_id = $2`, top, brID).Scan(&gid); err != nil {
					t.Error(err)
					return
				}
				ch.expect(204, "DELETE", "/api/v1/grants/"+gid, nil)
			}, grant})
	}
	{ // member2 taken out of the group the grant is for
		top, src := setupCase("Team")
		ch.ok("PATCH", nodes+top, map[string]any{"restricted": true})
		ch.ok("POST", nodes+top+"/grants", map[string]any{"principal_type": "group", "principal_id": grp, "role": "viewer"})
		join := func() { h.expect(204, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": brID}) }
		join()
		cases = append(cases, access{"leave group", top, src,
			func() {
				if code, b, _ := h.do("DELETE", "/api/v1/admin/groups/"+grp+"/members/"+brID, nil); code/100 != 2 {
					t.Errorf("remove member: %d %s", code, b)
				}
			}, join})
	}

	waiting := func() int {
		var n int
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n)
		return n
	}
	for i, c := range cases {
		dest := br.mkdir(br.root(), fmt.Sprint("Mine", i))
		// Before the transaction: refused, and nothing is left behind.
		failsCleanly(t, e, br, br, c.src, dest, 403, c.change, nil)
		c.reset()

		// In the window before COMMIT: the change waits for the copy.
		done := make(chan struct{})
		e.svc.Hooks.CopyCommitting = func(context.Context) error {
			go func() { defer close(done); c.change() }()
			deadline := time.Now().Add(10 * time.Second)
			for waiting() == 0 {
				if time.Now().After(deadline) {
					return fmt.Errorf("%s: nothing waited for the copy's locks", c.name)
				}
				time.Sleep(20 * time.Millisecond)
			}
			select {
			case <-done:
				return fmt.Errorf("%s: the change didn't wait for the copy", c.name)
			default:
			}
			return nil
		}
		code, body, _ := br.do("POST", nodes+c.src+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})
		e.svc.Hooks.CopyCommitting = nil
		<-done
		if code != 201 {
			t.Fatalf("%s during commit: %d %s", c.name, code, body)
		}
		// And after it, member2 can't copy any more.
		if code, _, _ := br.do("POST", nodes+c.src+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"}); code != 403 && code != 404 {
			t.Fatalf("%s after: %d", c.name, code)
		}
		c.reset()
	}
}

// Stop arriving while COMMIT is in flight: the copy commits, and its
// objects stay.
func TestCopyStopDuringCommit(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	src := ch.mkdir(root, "Src")
	ch.upload(src, "a.txt", "text/plain", []byte("first"))
	ch.upload(src, "b.txt", "text/plain", []byte("second"))
	dest := ch.mkdir(root, "Dest")

	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.svc.Hooks.CopyCommitting = func(req context.Context) error {
		cancel()
		select {
		case <-req.Done():
		case <-time.After(10 * time.Second):
			return errors.New("the request's context was never cancelled")
		}
		return nil
	}
	defer func() { e.svc.Hooks.CopyCommitting = nil }()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+nodes+src+"/copy", bytes.NewReader(mustJSON(map[string]any{"parent_id": dest})))
	req.Header.Set("X-Drive-Request", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")
	req.Header.Set("Idempotency-Key", "stop-during-commit")
	if resp, err := ch.http.Do(req); err == nil {
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	e.svc.Hooks.CopyCommitting = nil

	// What the web app asks after Stop: it was copied.
	var st map[string]any
	for range 100 {
		if st = ch.ok("GET", "/api/v1/copy-requests/stop-during-commit", nil); st["state"] != "running" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st["state"] != "done" {
		t.Fatalf("state: %v", st)
	}
	copied := st["result"].(map[string]any)["node"].(map[string]any)["id"].(string)
	for _, f := range list(ch.ok("GET", nodes+copied+"/children", nil)["items"]) {
		want := map[string]string{"a.txt": "first", "b.txt": "second"}[f["name"].(string)]
		if got := string(ch.fetch(nodes + f["id"].(string) + "/content")); got != want {
			t.Fatalf("%s: %q", f["name"], got)
		}
	}
	if left := copyKeys(e); len(left) != 0 {
		t.Fatalf("copy_objects: %v", left)
	}
}

// COMMIT's answer lost although it committed: the copy is reported made,
// and its objects stay.
func TestCopyCommitAnswerLost(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	f := ch.upload(root, "a.txt", "text/plain", []byte("kept"))["id"].(string)
	dest := ch.mkdir(root, "Dest")
	e.svc.Hooks.CopyCommitErr = func() error { return errors.New("connection reset (simulated)") }
	defer func() { e.svc.Hooks.CopyCommitErr = nil }()
	copied := ch.expect(201, "POST", nodes+f+"/copy", map[string]any{"parent_id": dest})["node"].(map[string]any)["id"].(string)
	e.svc.Hooks.CopyCommitErr = nil
	if got := string(ch.fetch(nodes + copied + "/content")); got != "kept" {
		t.Fatalf("content: %q", got)
	}
	if !storeHas(e, e.objectKey(copied)) {
		t.Fatal("the committed copy's object was deleted")
	}
}

// A deadlock or serialization failure writes the rows again; the bytes are
// not copied twice and one copy lands.
func TestCopyRetriesDeadlock(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	src := ch.mkdir(root, "Src")
	ch.upload(src, "a.txt", "text/plain", []byte("aaa"))
	dest := ch.mkdir(root, "Dest")
	calls, copies := 0, 0
	e.svc.Hooks.BeforeCopyCommit = func() { copies++ }
	e.svc.Hooks.CopyCommitting = func(context.Context) error {
		calls++
		if calls == 1 {
			return &pgconn.PgError{Code: "40P01", Message: "deadlock detected (simulated)"}
		}
		return nil
	}
	ch.expect(201, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest})
	e.svc.Hooks.BeforeCopyCommit, e.svc.Hooks.CopyCommitting = nil, nil
	if calls != 2 || copies != 1 {
		t.Fatalf("attempts %d, byte copies %d", calls, copies)
	}
	if got := names(ch.ok("GET", nodes+dest+"/children", nil)); len(got) != 1 {
		t.Fatalf("dest: %v", got)
	}
	if left := copyKeys(e); len(left) != 0 {
		t.Fatalf("copy_objects: %v", left)
	}

	// Sealing the folder that holds both sides while copies commit: each
	// copy lands or is refused as sealed, never a server error.
	for i := range 5 {
		box := ch.mkdir(root, fmt.Sprint("Box", i))
		s := ch.mkdir(box, "Src")
		for j := range 3 {
			ch.upload(s, fmt.Sprintf("f%d.txt", j), "text/plain", []byte("x"))
		}
		d := ch.mkdir(box, "Dest")
		var gate sync.WaitGroup
		gate.Add(1)
		e.svc.Hooks.BeforeCopyCommit = func() { gate.Wait() }
		got := make(chan int, 1)
		go func() {
			code, _, _ := ch.do("POST", nodes+s+"/copy", map[string]any{"parent_id": d})
			got <- code
		}()
		time.Sleep(100 * time.Millisecond)
		sealed := make(chan int, 1)
		go func() {
			code, _, _ := h.do("POST", nodes+box+"/seal", nil)
			sealed <- code
		}()
		time.Sleep(time.Duration(i*20) * time.Millisecond)
		gate.Done()
		code, sc := <-got, <-sealed
		e.svc.Hooks.BeforeCopyCommit = nil
		if (code != 201 && code != 403) || sc/100 != 2 {
			t.Fatalf("round %d: copy %d, seal %d", i, code, sc)
		}
	}
}

// A copy whose process died stops holding its idempotency key within
// copyLease: a retry starts a fresh copy, and the dead one's objects go to
// the reaper. A live one still answers 409.
func TestCopyKeyLease(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	src := ch.mkdir(root, "Src")
	ch.upload(src, "a.txt", "text/plain", []byte("aaa"))
	dest := ch.mkdir(root, "Dest")
	me := ch.user["id"].(string)
	request := src + ">" + dest + "::rename"
	post := func(key string) (int, map[string]any) {
		code, b, _ := ch.raw("POST", nodes+src+"/copy", mustJSON(map[string]any{"parent_id": dest, "conflict": "rename"}),
			map[string]string{"Content-Type": "application/json", "Idempotency-Key": key})
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return code, m
	}
	state := func(key string) string {
		return ch.ok("GET", "/api/v1/copy-requests/"+key, nil)["state"].(string)
	}

	// Died a minute ago, half way through its bytes.
	dead := uuid.New()
	left := "objects/" + uuid.NewString()
	if err := e.svc.Blob.PutSmall(e.ctx, left, "text/plain", []byte("half")); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO copy_requests (actor_id, key, request, run_id, heartbeat_at) VALUES ($1, 'crashed', $2, $3, now() - interval '1 minute')`, me, request, dead)
	e.exec(`INSERT INTO copy_objects (object_key, run_id) VALUES ($1, $2)`, left, dead)
	if s := state("crashed"); s != "none" {
		t.Fatalf("dead copy's state: %s", s)
	}
	if code, m := post("crashed"); code != 201 {
		t.Fatalf("retry after a crash: %d %v", code, m)
	}
	if s := state("crashed"); s != "done" {
		t.Fatalf("state after the retry: %s", s)
	}
	n, err := e.svc.ReapCopies(e.ctx)
	if err != nil || n != 1 || storeHas(e, left) {
		t.Fatalf("reaper: %d %v, left there: %v", n, err, storeHas(e, left))
	}

	// Still beating: running.
	e.exec(`INSERT INTO copy_requests (actor_id, key, request, run_id) VALUES ($1, 'live', $2, $3)`, me, request, uuid.New())
	if s := state("live"); s != "running" {
		t.Fatalf("live state: %s", s)
	}
	if code, m := post("live"); code != 409 || !strings.Contains(m["message"].(string), "still running") {
		t.Fatalf("live: %d %v", code, m)
	}
	if s := state("never-sent"); s != "none" {
		t.Fatalf("unknown key: %s", s)
	}
}
