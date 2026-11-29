package e2e

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Write-backs (docs/transforms.md, "Write-backs"): writes into a generated
// folder are refused as before, refused and recorded (signal), or kept in
// a holding area and recorded (capture). The generated folder never
// changes and no node is ever made.

const (
	wbFolder = "/dav/Library/Item/preview/"
	wbFile   = "/dav/Library/Item/preview/a.txt"
	wbLock   = `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>finder</D:owner></D:lockinfo>`
	patchBod = `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:getlastmodified/></D:prop></D:set></D:propertyupdate>`
)

type wbFixture struct {
	*readFixture
	writer *client
	folder string // the generated folder's id
}

// writeBackFixture: Library/Item/source/a.txt -> preview/a.txt ("FIRST!"),
// built, with the rule's write_back set to policy (nil: absent).
func writeBackFixture(t *testing.T, policy map[string]any) *wbFixture {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": "!"}}
	if policy != nil {
		f.rule["write_back"] = policy
	}
	f.setRule()
	f.read("FIRST!") // built
	folder := f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	return &wbFixture{readFixture: f, writer: f.reader, folder: folder}
}

func (f *wbFixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *wbFixture) events(want int) {
	f.t.Helper()
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE state <> 'superseded'`); n != want {
		rows, _ := f.pool.Query(f.ctx, `SELECT op, path, state, coalesce(sha256,''), repeats FROM transform_writebacks ORDER BY seq`)
		var got []string
		for rows.Next() {
			var op, p, st, sha string
			var rep int
			_ = rows.Scan(&op, &p, &st, &sha, &rep)
			got = append(got, fmt.Sprintf("%s %s %s %.8s x%d", op, p, st, sha, rep))
		}
		rows.Close()
		f.t.Fatalf("events=%d want %d: %v", n, want, got)
	}
}

// noNodes: nothing was ever created under the item by a write-back.
func (f *wbFixture) noNodes() {
	f.t.Helper()
	if n := f.count(`SELECT count(*) FROM nodes WHERE name NOT IN ('Library','Item','source','a.txt') AND kind <> 'root' AND parent_id IS NOT NULL
		AND created_at > now() - interval '1 hour' AND name NOT LIKE 'Shared%'`); n != 0 {
		f.t.Fatalf("write-backs created %d nodes", n)
	}
}

func (f *wbFixture) generatedUnchanged() {
	f.t.Helper()
	f.read("FIRST!")
	d := f.dav(f.h.tokenFor("check", nil))
	if names := davNames(d.propfind(wbFolder, "1")); len(names) != 1 {
		f.t.Fatalf("generated folder listing changed: %v", names)
	}
}

func TestWriteBackRefuseUnchanged(t *testing.T) {
	f := writeBackFixture(t, nil)
	b := f.h.ok("PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
	if wb := b["write_back"].(map[string]any); wb["mode"] != "refuse" || wb["max_bytes"] != float64(16<<20) || wb["keep_days"] != float64(30) {
		t.Fatalf("default policy: %v", wb)
	}
	d := f.dav(f.writer.tokenFor("Finder", nil))
	for _, r := range []struct{ method, path, dest, body string }{
		{"PUT", wbFile, "", "x"}, {"PUT", wbFolder + "new.txt", "", "x"}, {"MKCOL", wbFolder + "sub", "", ""},
		{"DELETE", wbFile, "", ""}, {"MOVE", wbFile, wbFolder + "b.txt", ""}, {"PROPPATCH", wbFile, "", patchBod},
		{"LOCK", wbFolder + "new.txt", "", wbLock}, {"PUT", wbFolder + "~$a.txt", "", "x"}, {"PUT", wbFolder + "Thumbs.db", "", "x"},
	} {
		hdr := map[string]string{}
		if r.dest != "" {
			hdr["Destination"] = r.dest
		}
		code, body, h := d.do(r.method, r.path, strings.NewReader(r.body), hdr)
		if code != 403 || !(strings.Contains(string(body), "read-only") || strings.Contains(string(body), "can't be added here")) || h.Get("X-Drive-Write-Back") != "" {
			t.Fatalf("%s %s: %d %s", r.method, r.path, code, body)
		}
	}
	w := f.writer
	gen := w.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a.txt", nil)
	if _, ok := gen["generated"].(map[string]any)["write_back"]; ok {
		t.Fatalf("refuse shows a hint: %v", gen["generated"])
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "n.txt", "size": 1, "mime": "text/plain"}},
		{"POST", "/api/v1/nodes/" + f.folder + "/folders", map[string]any{"name": "sub"}},
		{"DELETE", "/api/v1/nodes/" + f.ref, nil},
		{"PATCH", "/api/v1/nodes/" + f.ref, map[string]any{"name": "b.txt"}},
	} {
		code, body, _ := w.do(c.method, c.path, c.body)
		if code != 403 || strings.Contains(string(body), "write_back") {
			t.Fatalf("API %s %s: %d %s", c.method, c.path, code, body)
		}
	}
	f.events(0)
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("held %d", n)
	}
	f.noNodes()
	f.generatedUnchanged()
}

func TestWriteBackSignal(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "signal"})
	// Saving the rule without write_back (an older client) keeps the policy.
	delete(f.rule, "write_back")
	if wb := f.h.ok("PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)["write_back"].(map[string]any); wb["mode"] != "signal" {
		t.Fatalf("policy dropped: %v", wb)
	}
	d := f.dav(f.writer.tokenFor("Finder", nil))
	code, body, h := d.do("PUT", wbFile, strings.NewReader("changed"), nil)
	if code != 403 || !strings.Contains(string(body), "recorded") || h.Get("X-Drive-Write-Back") != "signal" {
		t.Fatalf("signal PUT: %d %s %v", code, body, h)
	}
	f.events(1)
	var key *string
	var sha string
	var size int64
	if err := f.pool.QueryRow(f.ctx, `SELECT object_key, sha256, size FROM transform_writebacks`).Scan(&key, &sha, &size); err != nil || key != nil || sha == "" || size != 7 {
		t.Fatalf("signal keeps no bytes: %v %v %s %d", err, key, sha, size)
	}
	// Saving the generated bytes back unchanged is the plain refusal.
	code, body, _ = d.do("PUT", wbFile, strings.NewReader("FIRST!"), nil)
	if code != 403 || strings.Contains(string(body), "recorded") {
		t.Fatalf("unchanged: %d %s", code, body)
	}
	f.events(1)
	// The API's refusal carries its own code and the outcome.
	got := f.writer.expect(403, "POST", "/api/v1/nodes/"+f.folder+"/folders", map[string]any{"name": "sub"})
	if got["error"] != "generated_write_recorded" || got["write_back"].(map[string]any)["recorded"] != true {
		t.Fatalf("API signal: %v", got)
	}
	got = f.writer.expect(403, "POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "n.txt", "size": 3, "mime": "text/plain"})
	if got["error"] != "generated_write_recorded" {
		t.Fatalf("upload signal: %v", got)
	}
	f.events(3)
	f.noNodes()
	f.generatedUnchanged()
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("signal left held entries: %d", n)
	}
}

func TestWriteBackCapture(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	w := f.writer
	gen := w.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a.txt", nil)["generated"].(map[string]any)
	if gen["write_back"] != "capture" {
		t.Fatalf("hint: %v", gen)
	}
	tok := w.tokenFor("Finder", nil)
	d := f.dav(tok)

	// A changed file: 204, kept, the folder unchanged.
	_, h := d.expect(204, "PUT", wbFile, strings.NewReader("changed"), nil)
	if h.Get("X-Drive-Write-Back") != "capture" {
		t.Fatalf("header: %v", h)
	}
	f.events(1)
	// Its writer reads back what they saved for a while; everyone else, the
	// generated file.
	if b, _ := d.expect(200, "GET", wbFile, nil, nil); string(b) != "changed" {
		t.Fatalf("writer's read after capture: %s", b)
	}
	if b, _ := f.dav(f.h.tokenFor("other", nil)).expect(200, "GET", wbFile, nil, nil); string(b) != "FIRST!" {
		t.Fatalf("generated read after capture: %s", b)
	}
	var key string
	if err := f.pool.QueryRow(f.ctx, `SELECT object_key FROM transform_writebacks`).Scan(&key); err != nil || !strings.HasPrefix(key, "writebacks/") {
		t.Fatalf("captured key: %v %s", err, key)
	}
	// The same bytes again moments later: one event, counted.
	d.expect(204, "PUT", wbFile, strings.NewReader("changed"), nil)
	f.events(1)
	if n := f.count(`SELECT repeats FROM transform_writebacks`); n != 1 {
		t.Fatalf("repeats=%d", n)
	}
	// The generated bytes: nothing recorded.
	d.expect(204, "PUT", wbFile, strings.NewReader("FIRST!"), nil)
	f.events(1)
	// Newer bytes supersede the unhandled event and its bytes go.
	d.expect(204, "PUT", wbFile, strings.NewReader("changed again"), nil)
	f.events(1)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE state = 'superseded' AND object_key IS NULL AND superseded_by IS NOT NULL`); n != 1 {
		t.Fatalf("superseded: %d", n)
	}
	if _, err := f.svc.Blob.Size(f.ctx, key); err == nil {
		t.Fatal("superseded bytes kept")
	}

	// A new name: 201; its writer finds it (depth 0, GET, the listing);
	// everyone else doesn't.
	d.expect(201, "PUT", wbFolder+"new.txt", strings.NewReader("brand new"), nil)
	if one := d.propfind(wbFolder+"new.txt", "0")[""]; one.Length != "9" {
		t.Fatalf("writer's depth 0: %+v", one)
	}
	if b, _ := d.expect(200, "GET", wbFolder+"new.txt", nil, nil); string(b) != "brand new" {
		t.Fatalf("writer's GET: %s", b)
	}
	if names := davNames(d.propfind(wbFolder, "1")); len(names) != 2 {
		t.Fatalf("writer's listing: %v", names)
	}
	admin := f.dav(f.h.tokenFor("admin", nil))
	admin.expect(404, "PROPFIND", wbFolder+"new.txt", nil, map[string]string{"Depth": "0"})
	f.events(2)

	// Junk is answered as stored and never recorded.
	for _, n := range []string{"Thumbs.db", "desktop.ini", ".DS_Store", "._new.txt"} {
		d.expect(201, "PUT", wbFolder+n, strings.NewReader("junk"), nil)
	}
	f.events(2)

	// The upload API: a ticket into the holding area, the normal response
	// with a write_back marker.
	ticket := w.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "up.txt", "size": 6, "mime": "text/plain"})
	if ticket["write_back"].(map[string]any)["mode"] != "capture" || ticket["method"] != "single" {
		t.Fatalf("ticket: %v", ticket)
	}
	putParts(t, ticket, []byte("upload"))
	done := w.ok("POST", "/api/v1/uploads/"+ticket["upload_id"].(string)+"/complete", map[string]any{})
	if done["write_back"].(map[string]any)["recorded"] != true || done["name"] != "up.txt" || done["parent_id"] != f.folder {
		t.Fatalf("complete: %v", done)
	}
	again := w.ok("POST", "/api/v1/uploads/"+ticket["upload_id"].(string)+"/complete", map[string]any{})
	if again["write_back"].(map[string]any)["id"] != done["write_back"].(map[string]any)["id"] {
		t.Fatalf("complete retried: %v", again)
	}
	f.events(3)
	// A new version of the generated file through the API.
	ticket = w.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "a.txt", "size": 3, "mime": "text/plain", "conflict": "new_version"})
	putParts(t, ticket, []byte("v2!"))
	done = w.ok("POST", "/api/v1/uploads/"+ticket["upload_id"].(string)+"/complete", map[string]any{})
	if done["id"] != f.ref || done["write_back"].(map[string]any)["recorded"] != true {
		t.Fatalf("new version: %v", done)
	}
	f.events(3) // supersedes the earlier a.txt event (same writer, same path)

	// mkdir, rename and delete through the API: 202 with the outcome.
	got := w.expect(202, "POST", "/api/v1/nodes/"+f.folder+"/folders", map[string]any{"name": "sub"})
	if got["write_back"].(map[string]any)["recorded"] != true {
		t.Fatalf("mkdir: %v", got)
	}
	w.expect(202, "PATCH", "/api/v1/nodes/"+f.ref, map[string]any{"name": "b.txt"})
	w.expect(202, "DELETE", "/api/v1/nodes/"+f.ref, nil)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE op = 'move' AND destination = 'b.txt'`); n != 1 {
		t.Fatal("move not recorded")
	}
	// new.txt, up.txt, sub, and the delete of a.txt: each later write to
	// a.txt superseded the one before it.
	f.events(4)
	f.noNodes()
	f.generatedUnchanged()

	// The activity entry names no path.
	var data string
	if err := f.pool.QueryRow(f.ctx, `SELECT data::text FROM events WHERE type = 'transform.write_back' LIMIT 1`).Scan(&data); err != nil ||
		strings.Contains(data, "a.txt") || strings.Contains(data, "preview") || !strings.Contains(data, "write_back_id") {
		t.Fatalf("activity data: %v %s", err, data)
	}
	guest := f.as(contractor)
	guest.expect(404, "GET", "/api/v1/nodes/"+f.item+"/activity", nil)
	if _, b, _ := w.do("GET", "/api/v1/nodes/"+f.item+"/activity", nil); !strings.Contains(string(b), "transform.write_back") {
		t.Fatalf("writer's activity: %s", b)
	}
}

func TestWriteBackPermissions(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	// A viewer: today's refusal, nothing recorded, no hint.
	lib := f.h.ok("GET", "/api/v1/resolve?path=/Library", nil)["id"].(string)
	guest := f.as(member2)
	f.h.ok("PATCH", "/api/v1/nodes/"+lib, map[string]any{"restricted": true})
	f.h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": f.writer.user["id"], "role": "contributor"})
	f.h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	gen := guest.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a.txt", nil)["generated"].(map[string]any)
	if _, ok := gen["write_back"]; ok {
		t.Fatalf("viewer hint: %v", gen)
	}
	gd := f.dav(guest.tokenFor("Finder", nil))
	for _, p := range []string{wbFile, wbFolder + "new.txt"} {
		code, body, _ := gd.do("PUT", p, strings.NewReader("x"), nil)
		if code != 403 || strings.Contains(string(body), "recorded") {
			t.Fatalf("viewer PUT %s: %d %s", p, code, body)
		}
	}
	gd.expect(403, "LOCK", wbFolder+"new.txt", strings.NewReader(wbLock), nil)
	guest.expect(403, "POST", "/api/v1/nodes/"+f.folder+"/folders", map[string]any{"name": "sub"})
	// A read-only token of a writer: refused up front.
	ro := f.dav(f.writer.tokenFor("ro", map[string]any{"read_only": true}))
	ro.expect(403, "PUT", wbFile, strings.NewReader("x"), nil)
	// Accept patterns leave other paths to today's refusal.
	f.rule["write_back"] = map[string]any{"mode": "capture", "accept": []string{"*.json"}}
	f.setRule()
	d := f.dav(f.writer.tokenFor("Finder", nil))
	if code, body, _ := d.do("PUT", wbFolder+"x.txt", strings.NewReader("x"), nil); code != 403 || !strings.Contains(string(body), "can't be added here") {
		t.Fatalf("not accepted: %d %s", code, body)
	}
	d.expect(201, "PUT", wbFolder+"revit-material.json", strings.NewReader(`{"a":1}`), nil)
	f.events(1)
	f.noNodes()
}

func TestWriteBackFinderSequence(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	p := wbFolder + "copied.json"
	// Finder copying a file in: noise, LOCK (creates it empty), a zero-byte
	// PUT, PROPPATCH, the real PUT chunked, PROPPATCH, UNLOCK.
	d.expect(201, "PUT", wbFolder+"._copied.json", strings.NewReader("apple double"), nil)
	_, h := d.expect(201, "LOCK", p, strings.NewReader(wbLock), map[string]string{"Timeout": "Second-60"})
	token := strings.Trim(h.Get("Lock-Token"), "<>")
	if token == "" {
		t.Fatalf("lock token: %v", h)
	}
	d.expect(207, "PROPFIND", p, nil, map[string]string{"Depth": "0"})
	d.expect(204, "PUT", p, strings.NewReader(""), map[string]string{"If": "(<" + token + ">)"})
	d.expect(207, "PROPPATCH", p, strings.NewReader(patchBod), nil)
	d.expect(204, "PUT", p, chunked{strings.NewReader(`{"roughness":0.4}`)}, map[string]string{"X-Expected-Entity-Length": "17", "If": "(<" + token + ">)"})
	d.expect(207, "PROPPATCH", p, strings.NewReader(patchBod), nil)
	d.expect(200, "LOCK", p, nil, map[string]string{"If": "(<" + token + ">)", "Timeout": "Second-60"}) // refresh
	d.expect(204, "UNLOCK", p, nil, map[string]string{"Lock-Token": "<" + token + ">"})
	if b, _ := d.expect(200, "GET", p, nil, nil); string(b) != `{"roughness":0.4}` {
		t.Fatalf("read back: %s", b)
	}
	f.events(1)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE path = 'copied.json' AND size = 17 AND op = 'put' AND surface = 'webdav'`); n != 1 {
		t.Fatal("one 17-byte put")
	}
	// macOS safe-save over the generated file: a temporary file, renamed
	// over the original.
	tmp := wbFolder + "a.txt.sb-0123abcd-AbCdEf"
	d.expect(201, "PUT", tmp, strings.NewReader("saved"), nil)
	d.expect(204, "MOVE", tmp, nil, map[string]string{"Destination": wbFile, "Overwrite": "T"})
	f.events(2)
	d.expect(404, "PROPFIND", tmp, nil, map[string]string{"Depth": "0"})
	f.noNodes()
	f.generatedUnchanged()
}

func TestWriteBackExplorerSequence(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Explorer", nil))
	// Office's save: owner file, write a temporary, rename the original
	// away, rename the temporary over it, delete the old one and the owner
	// file. Explorer locks and proppatches as it goes.
	owner := wbFolder + "~$a.txt"
	d.expect(201, "LOCK", owner, strings.NewReader(wbLock), nil)
	d.expect(204, "PUT", owner, strings.NewReader("owner"), nil)
	tmp, away := wbFolder+"~WRD0001.tmp", wbFolder+"~WRL0002.tmp"
	d.expect(201, "PUT", tmp, strings.NewReader("office bytes"), nil)
	d.expect(207, "PROPPATCH", tmp, strings.NewReader(patchBod), nil)
	d.expect(201, "MOVE", wbFile, nil, map[string]string{"Destination": away})
	d.expect(201, "MOVE", tmp, nil, map[string]string{"Destination": wbFile, "Overwrite": "T"}) // the name was free
	d.expect(204, "DELETE", away, nil, nil)
	d.expect(204, "DELETE", owner, nil, nil)
	f.events(1)
	var size int64
	if err := f.pool.QueryRow(f.ctx, `SELECT size FROM transform_writebacks WHERE path = 'a.txt' AND op = 'put'`).Scan(&size); err != nil || size != 12 {
		t.Fatalf("one put of the new bytes: %v %d", err, size)
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind <> 'ghost'`); n != 0 {
		t.Fatalf("held left: %d", n)
	}
	// Explorer's new-file sequence: a zero-byte PUT then the real one.
	d.expect(201, "PUT", wbFolder+"new.json", strings.NewReader(""), nil)
	d.expect(204, "PUT", wbFolder+"new.json", strings.NewReader("{}"), nil)
	f.events(2)
	// MKCOL then a file inside it.
	d.expect(201, "MKCOL", wbFolder+"maps", nil, nil)
	d.expect(201, "PUT", wbFolder+"maps/n.png", strings.NewReader("png"), nil)
	f.events(4)
	f.noNodes()
	f.generatedUnchanged()
}

func TestWriteBackLimits(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture", "max_bytes": 8, "quota_bytes": 16})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(507, "PUT", wbFolder+"big.txt", strings.NewReader("123456789"), nil)
	d.expect(507, "PUT", wbFolder+"big.txt", chunked{strings.NewReader("123456789")}, nil)
	if got := f.writer.expect(413, "POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "big.txt", "size": 9, "mime": "text/plain"}); got["error"] != "quota_exceeded" {
		t.Fatalf("upload too large: %v", got)
	}
	d.expect(201, "PUT", wbFolder+"one.txt", strings.NewReader("12345678"), nil)
	d.expect(201, "PUT", wbFolder+"two.txt", strings.NewReader("12345678"), nil)
	code, body, _ := d.do("PUT", wbFolder+"three.txt", strings.NewReader("1"), nil)
	if code != 507 || !strings.Contains(string(body), "holds as many") {
		t.Fatalf("binding quota: %d %s", code, body)
	}
	f.events(2)
	// Rate: per person per minute.
	old := core.WriteBackActorPerMinute
	core.WriteBackActorPerMinute = 2
	t.Cleanup(func() { core.WriteBackActorPerMinute = old })
	code, body, _ = f.writer.do("POST", "/api/v1/nodes/"+f.folder+"/folders", map[string]any{"name": "x"})
	if code != 429 || !strings.Contains(string(body), "last minute") {
		t.Fatalf("rate: %d %s", code, body)
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE object_key IS NOT NULL`); n != 0 {
		t.Fatalf("refused bytes held: %d", n)
	}
	// Policy validation.
	f.rule["write_back"] = map[string]any{"mode": "maybe", "max_bytes": 1 << 30, "keep_days": 0, "accept": []string{"[bad"}}
	got := f.h.expect(422, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
	for _, p := range []string{"write_back.mode", "write_back.max_bytes", "write_back.accept[0]"} {
		if !strings.Contains(fmt.Sprint(got), p) {
			t.Fatalf("problems miss %s: %v", p, got)
		}
	}
	f.rule["write_back"] = map[string]any{"mode": "capture", "service_id": f.writer.user["id"]}
	if got := f.h.expect(422, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule); !strings.Contains(fmt.Sprint(got), "service") {
		t.Fatalf("service must be a service account: %v", got)
	}
}

func TestWriteBackFeed(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	h := f.h
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Catalog"})["id"].(string)
	svc := f.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "feed"})["token"].(string))
	svcRO := f.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "ro", "read_only": true})["token"].(string))
	other := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Other"})["id"].(string)
	otherSvc := f.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+other+"/tokens", map[string]any{"name": "x"})["token"].(string))
	f.rule["write_back"] = map[string]any{"mode": "capture", "service_id": sid}
	f.setRule()
	// Only an admin names the service.
	h.ok("PATCH", "/api/v1/admin/users/"+f.writer.user["id"].(string), map[string]any{"capabilities": map[string]any{"manage_transforms": true}})
	f.rule["write_back"] = map[string]any{"mode": "capture", "service_id": other}
	f.writer.expect(403, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
	h.ok("PATCH", "/api/v1/admin/users/"+f.writer.user["id"].(string), map[string]any{"capabilities": map[string]any{"manage_transforms": false}})

	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(204, "PUT", wbFile, strings.NewReader("one"), nil)
	d.expect(201, "PUT", wbFolder+"b.json", strings.NewReader("two"), nil)

	feed := "/api/v1/transforms/writebacks?binding_id=" + f.binding
	page := svc.ok("GET", feed, nil)
	items := list(page["items"])
	if len(items) != 2 || items[0]["path"] != "a.txt" || items[1]["path"] != "b.json" || items[0]["seq"].(float64) >= items[1]["seq"].(float64) ||
		items[0]["base_sha256"] == nil || items[0]["generated_id"] != f.ref || items[0]["has_content"] != true {
		t.Fatalf("feed: %v", page)
	}
	if got := list(otherSvc.ok("GET", feed, nil)["items"]); len(got) != 0 {
		t.Fatalf("another service sees: %v", got)
	}
	f.writer.expect(403, "GET", feed, nil)
	// Paths only for those who can read the item.
	if got := list(h.ok("GET", feed, nil)["items"]); len(got) != 2 || got[0]["item_path"] != "/Library/Item" {
		t.Fatalf("admin feed: %v", got)
	}
	id := items[0]["id"].(string)
	otherSvc.expect(404, "GET", "/api/v1/transforms/writebacks/"+id, nil)
	code, b, hd := svc.do("GET", "/api/v1/transforms/writebacks/"+id+"/content", nil)
	if code != 200 || string(b) != "one" || hd.Get("Content-Disposition") == "" {
		t.Fatalf("content: %d %s", code, b)
	}
	code, b = bearerGet(f.env, svc.bear, "/api/v1/transforms/writebacks/"+id+"/content", map[string]string{"Range": "bytes=1-2"})
	if code != 206 || string(b) != "ne" {
		t.Fatalf("range: %d %s", code, b)
	}

	// Claim, conflict, resolve.
	svcRO.expect(403, "POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{})
	c := svc.ok("POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{"seconds": 60})
	if c["state"] != "claimed" {
		t.Fatalf("claim: %v", c)
	}
	h.expect(409, "POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{})
	h.expect(409, "POST", "/api/v1/transforms/writebacks/"+id+"/resolve", map[string]any{"state": "applied"})
	// A claim that runs out goes back to new.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writebacks SET claim_expires_at = now() - interval '1 second' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if got := svc.ok("GET", "/api/v1/transforms/writebacks/"+id, nil); got["state"] != "new" {
		t.Fatalf("expired claim: %v", got)
	}
	svc.ok("POST", "/api/v1/transforms/writebacks/"+id+"/claim", map[string]any{})
	r := svc.ok("POST", "/api/v1/transforms/writebacks/"+id+"/resolve", map[string]any{"state": "applied", "note": "USD updated", "result": map[string]any{"commit": "abc"}})
	if r["state"] != "applied" || r["note"] != "USD updated" || r["resolved_by"].(map[string]any)["id"] != sid {
		t.Fatalf("resolve: %v", r)
	}
	svc.ok("POST", "/api/v1/transforms/writebacks/"+id+"/resolve", map[string]any{"state": "applied"}) // a retry
	svc.expect(409, "POST", "/api/v1/transforms/writebacks/"+id+"/resolve", map[string]any{"state": "rejected"})
	if got := list(svc.ok("GET", feed+"&state=open", nil)["items"]); len(got) != 1 || got[0]["path"] != "b.json" {
		t.Fatalf("open: %v", got)
	}

	// Long poll: waits for the next event after the cursor. (The claim that
	// ran out put a.txt later in the feed: start after it.)
	next := fmt.Sprint(int64(svc.ok("GET", feed, nil)["next"].(float64)))
	start := time.Now()
	type res struct {
		code int
		body []byte
	}
	ch := make(chan res, 1)
	go func() {
		code, b := bearerGet(f.env, svc.bear, feed+"&wait=10&after="+next, nil)
		ch <- res{code, b}
	}()
	time.Sleep(500 * time.Millisecond)
	d.expect(201, "MKCOL", wbFolder+"new", nil, nil)
	got := <-ch
	if got.code != 200 || !strings.Contains(string(got.body), `"op":"mkdir"`) || time.Since(start) > 5*time.Second {
		t.Fatalf("long poll: %d %s after %v", got.code, got.body, time.Since(start))
	}
	// An empty wait returns after its time with the same cursor.
	last := list(svc.ok("GET", feed, nil)["items"])
	cursor := fmt.Sprint(int64(last[len(last)-1]["seq"].(float64)))
	start = time.Now()
	empty := svc.ok("GET", feed+"&wait=1&after="+cursor, nil)
	if len(list(empty["items"])) != 0 || fmt.Sprint(int64(empty["next"].(float64))) != cursor || time.Since(start) < time.Second {
		t.Fatalf("empty wait: %v", empty)
	}
}

func TestWriteBackReap(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(204, "PUT", wbFile, strings.NewReader("one"), nil)
	d.expect(201, "PUT", wbFolder+"~$lock.txt", strings.NewReader("temp"), nil)
	var key, heldKey string
	if err := f.pool.QueryRow(f.ctx, `SELECT object_key FROM transform_writebacks`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(f.ctx, `SELECT object_key FROM transform_writeback_held WHERE kind = 'temp'`).Scan(&heldKey); err != nil {
		t.Fatal(err)
	}
	// Nothing is due yet.
	if n, err := f.svc.ReapWriteBacks(f.ctx); err != nil || n != 0 {
		t.Fatalf("early reap: %d %v", n, err)
	}
	// Unhandled past keep_days: expired, bytes gone; held past its time: gone.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writebacks SET expires_at = now() - interval '1 second';
		UPDATE transform_writeback_held SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.ReapWriteBacks(f.ctx); err != nil || n != 2 {
		t.Fatalf("reap: %d %v", n, err)
	}
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE state = 'expired' AND object_key IS NULL AND expires_at > now()`); n != 1 {
		t.Fatal("not expired")
	}
	for _, k := range []string{key, heldKey} {
		if _, err := f.svc.Blob.Size(f.ctx, k); err == nil {
			t.Fatalf("%s kept", k)
		}
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held`); n != 0 {
		t.Fatalf("held rows: %d", n)
	}
	// A trashed item keeps its write-backs until they are due.
	d.expect(201, "PUT", wbFolder+"b.txt", strings.NewReader("two"), nil)
	if err := f.pool.QueryRow(f.ctx, `SELECT object_key FROM transform_writebacks WHERE path = 'b.txt'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.item, nil)
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Blob.Size(f.ctx, key); err != nil {
		t.Fatalf("trashed item lost its write-back: %v", err)
	}
	// Deleting the rule: bytes and rows go on the next reap.
	f.h.ok("POST", "/api/v1/nodes/"+f.item+"/restore", nil)
	f.h.expect(204, "DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
	if _, err := f.svc.ReapWriteBacks(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Blob.Size(f.ctx, key); err == nil {
		t.Fatal("bytes of a deleted rule kept")
	}
	if n := f.count(`SELECT count(*) FROM transform_writebacks`); n != 0 {
		t.Fatalf("rows of a deleted rule: %d", n)
	}
}

// bearerGet is a GET with a bearer token and extra headers, safe off the
// test goroutine.
func bearerGet(e *env, token, path string, hdr map[string]string) (int, []byte) {
	req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.anon().http.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}
