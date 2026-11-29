package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Write-backs under load and over time: bodies in flight, the feed's
// guarantee to a cursor follower, upload tickets, claims and the reaper,
// and who sees what.

// wbDo is a request with WebDAV (Basic) or API (Bearer) auth, safe off the
// test goroutine. A map body is sent as JSON.
func wbDo(e *env, basic bool, token, method, p string, body any, hdr map[string]string) (int, []byte, http.Header) {
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case io.Reader:
		r = b
	default:
		j, _ := json.Marshal(b)
		r = bytes.NewReader(j)
		if hdr == nil {
			hdr = map[string]string{}
		}
		hdr["Content-Type"] = "application/json"
	}
	req, _ := http.NewRequestWithContext(e.ctx, method, e.ts.URL+p, r)
	if basic {
		req.SetBasicAuth("finder", token)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.anon().http.Do(req)
	if err != nil {
		return 0, []byte(err.Error()), nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

// stalled sends head, then waits for release before sending tail (or
// failing, with fail set), as a slow or vanishing client does.
type stalled struct {
	head, tail []byte
	release    chan struct{}
	fail       bool
}

func (s *stalled) Read(p []byte) (int, error) {
	if len(s.head) > 0 {
		n := copy(p, s.head)
		s.head = s.head[n:]
		return n, nil
	}
	<-s.release
	if s.fail {
		return 0, io.ErrUnexpectedEOF
	}
	if len(s.tail) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.tail)
	s.tail = s.tail[n:]
	return n, nil
}

// A body is never buffered whole, and one writer can have only so many on
// their way in at once: the next is refused before a byte is read. Bodies
// waiting are counted against the rule's quota at their declared size.
func TestWriteBackBodiesInFlight(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 1 << 20, "quota_bytes": 8 << 20})
	tok := f.writer.tokenFor("Finder", nil)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // a failed test never leaves a request hanging
	var wg sync.WaitGroup
	codes := make([]int, core.WriteBackInFlightPerActor)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _, _ = wbDo(f.env, true, tok, "PUT", fmt.Sprintf("%sslow%d.txt", wbFolder, i),
				&stalled{head: []byte("slow "), tail: []byte(fmt.Sprint(i)), release: release}, nil)
		}(i)
	}
	inFlight := `SELECT count(*) FROM transform_writeback_held WHERE object_key IS NOT NULL AND sha256 IS NULL`
	waitFor(t, "bodies in flight", func() bool { return f.count(inFlight) == core.WriteBackInFlightPerActor })
	d := f.dav(tok)
	code, body, _ := d.do("PUT", wbFolder+"one-more.txt", strings.NewReader("x"), nil)
	if code != 429 || !strings.Contains(string(body), "at once") {
		t.Fatalf("a body past the in-flight limit: %d %s", code, body)
	}
	// Someone else isn't held up by them.
	other := f.dav(f.h.tokenFor("other", nil))
	if code, body, _ := other.do("PUT", wbFolder+"other.txt", strings.NewReader("x"), nil); code != 201 {
		t.Fatalf("another writer: %d %s", code, body)
	}
	free()
	wg.Wait()
	for i, c := range codes {
		if c != 201 {
			t.Fatalf("stalled PUT %d: %d", i, c)
		}
	}
	f.events(core.WriteBackInFlightPerActor + 1)
	if n := f.count(inFlight); n != 0 {
		t.Fatalf("reservations left: %d", n)
	}
}

// The quota counts bodies still on their way in.
func TestWriteBackQuotaCountsInFlight(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 8, "quota_bytes": 16})
	tok := f.writer.tokenFor("Finder", nil)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // a failed test never leaves a request hanging
	done := make(chan int, 1)
	go func() {
		code, _, _ := wbDo(f.env, true, tok, "PUT", wbFolder+"slow.txt", &stalled{head: []byte("1234"), tail: []byte("5678"), release: release}, nil)
		done <- code
	}()
	waitFor(t, "a body in flight", func() bool {
		return f.count(`SELECT count(*) FROM transform_writeback_held WHERE size = 8 AND sha256 IS NULL`) == 1
	})
	d := f.dav(tok)
	d.expect(201, "PUT", wbFolder+"one.txt", strings.NewReader("12345678"), nil)
	if code, body, _ := d.do("PUT", wbFolder+"two.txt", strings.NewReader("1"), nil); code != 507 || !strings.Contains(string(body), "holds as many") {
		t.Fatalf("quota with 8 bytes in flight: %d %s", code, body)
	}
	free()
	if code := <-done; code != 201 {
		t.Fatalf("slow PUT: %d", code)
	}
	f.events(2)
}

// Concurrent writers never overshoot the quota: the room check and what it
// admits are one step per rule.
func TestWriteBackQuotaConcurrent(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 8, "quota_bytes": 16})
	// Widen the window between a check and its row committing.
	if _, err := f.pool.Exec(f.ctx, `CREATE FUNCTION wb_slow_held() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_sleep(0.2); RETURN NEW; END $$;
		CREATE TRIGGER wb_slow_held AFTER INSERT ON transform_writeback_held FOR EACH ROW WHEN (NEW.kind = 'upload') EXECUTE FUNCTION wb_slow_held()`); err != nil {
		t.Fatal(err)
	}
	var tokens []string
	for i := 0; i < 3; i++ {
		tokens = append(tokens, f.writer.tokenFor(fmt.Sprint("t", i), nil))
	}
	tokens = append(tokens, f.h.tokenFor("admin", nil), f.h.tokenFor("admin2", nil))
	var wg sync.WaitGroup
	codes := make([]int, len(tokens))
	for i, tok := range tokens {
		wg.Add(1)
		go func(i int, tok string) {
			defer wg.Done()
			codes[i], _, _ = wbDo(f.env, false, tok, "POST", "/api/v1/uploads",
				map[string]any{"parent_id": f.folder, "name": fmt.Sprintf("c%d.txt", i), "size": 8, "mime": "text/plain"}, nil)
		}(i, tok)
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		switch c {
		case 201:
			ok++
		case 413:
		default:
			t.Fatalf("ticket: %v", codes)
		}
	}
	if ok != 2 {
		t.Fatalf("tickets admitted %d, room for 2: %v", ok, codes)
	}
	if n := f.count(`SELECT coalesce(sum(size), 0)::int FROM transform_writeback_held`); n != 16 {
		t.Fatalf("reserved %d bytes of 16", n)
	}
}

// Upload tickets: an empty file is refused as before; a ticket's room
// lasts as long as its signed URL, goes when it is cancelled, and stops
// counting once expired; one writer holds only so many at once.
func TestWriteBackUploadTickets(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 8, "quota_bytes": 16})
	w := f.writer
	start := func(name string, size int) map[string]any {
		return map[string]any{"parent_id": f.folder, "name": name, "size": size, "mime": "text/plain"}
	}
	got := w.expect(403, "POST", "/api/v1/uploads", start("empty.txt", 0))
	if strings.Contains(fmt.Sprint(got), "write_back") {
		t.Fatalf("empty ticket: %v", got)
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("empty ticket held %d", n)
	}
	t1 := w.expect(201, "POST", "/api/v1/uploads", start("t-a.txt", 8))
	exp, err := time.Parse(time.RFC3339, t1["expires_at"].(string))
	if err != nil || exp.After(time.Now().Add(time.Hour+time.Minute)) {
		t.Fatalf("ticket outlives its URL: %v %v", t1["expires_at"], err)
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE expires_at > now() + interval '61 minutes'`); n != 0 {
		t.Fatal("held row outlives the URL")
	}
	w.expect(201, "POST", "/api/v1/uploads", start("t-b.txt", 8))
	w.expect(413, "POST", "/api/v1/uploads", start("t-c.txt", 8))
	// Cancelling gives the room back.
	w.expect(204, "DELETE", "/api/v1/uploads/"+t1["upload_id"].(string), nil)
	w.expect(201, "POST", "/api/v1/uploads", start("t-c.txt", 8))
	// Expired tickets no longer count, before the reaper runs.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	t4 := w.expect(201, "POST", "/api/v1/uploads", start("t-d.txt", 8))
	// An expired ticket can't complete.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	putParts(t, t4, []byte("12345678"))
	w.expect(410, "POST", "/api/v1/uploads/"+t4["upload_id"].(string)+"/complete", map[string]any{})
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	// One writer's open tickets are bounded.
	f.rule["write_back"] = map[string]any{"mode": "capture", "max_bytes": 8, "quota_bytes": 1 << 20}
	f.setRule()
	for i := 0; i < core.WriteBackInFlightPerActor; i++ {
		w.expect(201, "POST", "/api/v1/uploads", start(fmt.Sprintf("t%d.txt", i), 8))
	}
	if got := w.expect(429, "POST", "/api/v1/uploads", start("more.txt", 8)); !strings.Contains(fmt.Sprint(got), "at once") {
		t.Fatalf("tickets past the limit: %v", got)
	}
	f.events(0)
}

// A signal's body over max_bytes is refused, never recorded, with or
// without a declared length.
func TestWriteBackSignalTooLarge(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "signal", "max_bytes": 8})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(507, "PUT", wbFile, strings.NewReader("123456789"), nil)
	d.expect(507, "PUT", wbFile, chunked{strings.NewReader("123456789")}, nil)
	d.expect(507, "PUT", wbFolder+"~$tmp.txt", chunked{strings.NewReader("123456789")}, nil)
	f.events(0)
	code, body, _ := d.do("PUT", wbFile, chunked{strings.NewReader("12345678")}, nil)
	if code != 403 || !strings.Contains(string(body), "recorded") {
		t.Fatalf("at the limit: %d %s", code, body)
	}
	f.events(1)
}

// A body that streams as a multipart upload keeps the upload's id on its
// held row; when its process stops mid-way the reaper aborts it.
func TestWriteBackStreamAbort(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 40 << 20})
	tok := f.writer.tokenFor("Finder", nil)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // a failed test never leaves a request hanging
	done := make(chan int, 1)
	go func() {
		code, _, _ := wbDo(f.env, true, tok, "PUT", wbFolder+"big.bin",
			&stalled{head: bytes.Repeat([]byte("x"), 17<<20), release: release, fail: true}, nil)
		done <- code
	}()
	var key, upload string
	waitFor(t, "a multipart upload under way", func() bool {
		err := f.pool.QueryRow(f.ctx, `SELECT object_key, upload_id FROM transform_writeback_held WHERE upload_id IS NOT NULL`).Scan(&key, &upload)
		return err == nil
	})
	if _, err := f.svc.Blob.ListParts(f.ctx, key, upload); err != nil {
		t.Fatalf("upload not under way: %v", err)
	}
	// As if the process had stopped: the row is past its time.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Blob.ListParts(f.ctx, key, upload); err == nil {
		t.Fatal("multipart upload left behind")
	}
	free()
	if code := <-done; code >= 200 && code < 300 {
		t.Fatalf("a broken body was stored: %d", code)
	}
	f.events(0)
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("held rows left: %d", n)
	}
}

// The reaper never deletes anything of an event a consumer holds a live
// claim on; once the claim ends it does.
func TestWriteBackReapSparesClaims(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(204, "PUT", wbFile, strings.NewReader("changed"), nil)
	var id, key string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text, object_key FROM transform_writebacks`).Scan(&id, &key); err != nil {
		t.Fatal(err)
	}
	f.h.ok("POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{"seconds": 600})
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writebacks SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Blob.Size(f.ctx, key); err != nil {
		t.Fatalf("bytes reaped under a live claim: %v", err)
	}
	if code, b, _ := f.h.do("GET", "/api/v1/transforms/writebacks/"+id+"/content", nil); code != 200 || string(b) != "changed" {
		t.Fatalf("content under a claim: %d %s", code, b)
	}
	if got := f.h.ok("GET", "/api/v1/transforms/writebacks/"+id, nil); got["state"] != "claimed" {
		t.Fatalf("state: %v", got["state"])
	}
	// The claim runs out: the event is due, and goes.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writebacks SET claim_expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Blob.Size(f.ctx, key); err == nil {
		t.Fatal("bytes kept after the claim ended")
	}
	if got := f.h.ok("GET", "/api/v1/transforms/writebacks/"+id, nil); got["state"] != "expired" {
		t.Fatalf("state after: %v", got["state"])
	}
}

// A transform manager sees nothing of an event on an item they can't read,
// even under an anchor they can: not in the feed, not by id, not its bytes.
func TestWriteBackManagerItemAccess(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(204, "PUT", wbFile, strings.NewReader("secret"), nil)
	mgr := f.as(member2)
	f.h.ok("PATCH", "/api/v1/admin/users/"+mgr.user["id"].(string), map[string]any{"capabilities": map[string]any{"manage_transforms": true}})
	feed := "/api/v1/transforms/writebacks?binding_id=" + f.binding
	items := list(mgr.ok("GET", feed, nil)["items"])
	if len(items) != 1 {
		t.Fatalf("manager before restricting: %v", items)
	}
	id := items[0]["id"].(string)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.item, map[string]any{"restricted": true})
	f.h.ok("POST", "/api/v1/nodes/"+f.item+"/grants", map[string]any{"principal_type": "user", "principal_id": f.writer.user["id"], "role": "contributor"})
	mgr.ok("GET", "/api/v1/resolve?path=/Library", nil) // still reads the anchor
	if got := list(mgr.ok("GET", feed, nil)["items"]); len(got) != 0 {
		t.Fatalf("manager sees an unreadable item's event: %v", got)
	}
	mgr.expect(404, "GET", "/api/v1/transforms/writebacks/"+id, nil)
	mgr.expect(404, "GET", "/api/v1/transforms/writebacks/"+id+"/content", nil)
	mgr.expect(404, "POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{})
	if got := list(f.h.ok("GET", feed, nil)["items"]); len(got) != 1 {
		t.Fatalf("admin: %v", got)
	}
}

// feedEvent is one item of the feed as a follower reads it.
type feedEvent struct {
	ID    string `json:"id"`
	Seq   int64  `json:"seq"`
	Path  string `json:"path"`
	State string `json:"state"`
}

// follower reads the feed with its cursor, as a consumer does, until stop.
func follower(e *env, token string, stop <-chan struct{}) <-chan []feedEvent {
	out := make(chan []feedEvent, 1)
	go func() {
		var seen []feedEvent
		after := int64(0)
		for {
			select {
			case <-stop:
				out <- seen
				return
			default:
			}
			code, b := bearerGet(e, token, fmt.Sprintf("/api/v1/transforms/writebacks?wait=1&after=%d", after), nil)
			if code != 200 {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			var page struct {
				Items []feedEvent `json:"items"`
				Next  int64       `json:"next"`
			}
			if json.Unmarshal(b, &page) == nil {
				seen = append(seen, page.Items...)
				after = page.Next
			}
		}
	}()
	return out
}

// A follower of the feed's cursor misses nothing: not an event whose
// writer committed after a later one's, and not an event whose claim ran
// out (it comes again, later in the feed).
func TestWriteBackFeedCursor(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	// One writer is slow to commit after taking its place in the feed.
	if _, err := f.pool.Exec(f.ctx, `CREATE FUNCTION wb_slow_event() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.path = 'slow.txt' THEN PERFORM pg_sleep(1.5); END IF; RETURN NEW; END $$;
		CREATE TRIGGER wb_slow_event AFTER INSERT ON transform_writebacks FOR EACH ROW EXECUTE FUNCTION wb_slow_event()`); err != nil {
		t.Fatal(err)
	}
	feedTok := f.h.tokenFor("feed", nil)
	stop := make(chan struct{})
	seen := follower(f.env, feedTok, stop)
	// Two writers, each within their bodies-in-flight limit.
	toks := []string{f.writer.tokenFor("Finder", nil), f.h.tokenFor("Finder", nil)}
	var wg sync.WaitGroup
	put := func(tok, name string) {
		defer wg.Done()
		if code, b, _ := wbDo(f.env, true, tok, "PUT", wbFolder+name, strings.NewReader(name), nil); code != 201 {
			t.Errorf("PUT %s: %d %s", name, code, b)
		}
	}
	wg.Add(1)
	go put(toks[0], "slow.txt")
	time.Sleep(300 * time.Millisecond)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go put(toks[i%2], fmt.Sprintf("fast%d.txt", i))
	}
	wg.Wait()
	// The writes are in; the follower catches up.
	paths := func(evs []feedEvent) map[string]int {
		m := map[string]int{}
		for _, e := range evs {
			m[e.Path]++
		}
		return m
	}
	var slowID string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM transform_writebacks WHERE path = 'slow.txt'`).Scan(&slowID); err != nil {
		t.Fatal(err)
	}
	// A consumer claims slow.txt and stops; its claim runs out.
	f.h.ok("POST", "/api/v1/transforms/writebacks/"+slowID+"/claim", map[string]any{"seconds": 60})
	time.Sleep(1500 * time.Millisecond)
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writebacks SET claim_expires_at = now() - interval '1 second' WHERE id = $1`, slowID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	close(stop)
	evs := <-seen
	got := paths(evs)
	for i := 0; i < 6; i++ {
		if got[fmt.Sprintf("fast%d.txt", i)] != 1 {
			t.Fatalf("follower saw %v", got)
		}
	}
	if got["slow.txt"] != 2 {
		t.Fatalf("slow.txt seen %d times (once when written, once when its claim ran out): %v", got["slow.txt"], evs)
	}
	var last int64
	for _, e := range evs {
		if e.Seq <= last {
			t.Fatalf("feed out of order: %v", evs)
		}
		last = e.Seq
	}
	if again := evs[len(evs)-1]; again.Path != "slow.txt" || again.State != "new" {
		t.Fatalf("re-opened event: %+v", again)
	}
}
