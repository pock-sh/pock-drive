package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func node(m map[string]any) map[string]any {
	if n, ok := m["node"].(map[string]any); ok {
		return n
	}
	return m
}

// TestClientModifiedTime: a client's own file date round-trips to the
// millisecond on every read, is per version, is kept on copy, is settable by
// editors only, and is refused (with nothing created) when out of range.
func TestClientModifiedTime(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	root := owner.root()
	tower := owner.mkdir(root, "Avengers Tower")
	owner.ok("POST", "/api/v1/nodes/"+tower+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})

	const t1, t2 = "2019-03-04T05:06:07.123Z", "2021-12-31T23:59:59.999Z"
	data := []byte("schematics")
	// Given at start, then a different one at complete: complete's wins.
	tk := owner.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": tower, "name": "plans.txt", "size": len(data), "mime": "text/plain", "modified_at": t1})
	parts := putParts(t, tk, data)
	f := owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
	if f["modified_at"] != t1 {
		t.Fatalf("start's modified_at: %v", f["modified_at"])
	}
	id := f["id"].(string)
	tk = owner.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": tower, "name": "plans.txt", "size": len(data), "mime": "text/plain",
		"conflict": "new_version", "modified_at": t1})
	parts = putParts(t, tk, data)
	f = owner.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts, "modified_at": t2})
	if f["modified_at"] != t2 || f["current_version"].(map[string]any)["modified_at"] != t2 {
		t.Fatalf("complete's modified_at: %v", f)
	}
	// Every read: get, children (as a reader too), versions (per version).
	for _, c := range []*client{owner, guest} {
		if n := node(c.ok("GET", "/api/v1/nodes/"+id, nil)); n["modified_at"] != t2 {
			t.Fatalf("get: %v", n["modified_at"])
		}
		for _, n := range list(c.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)["items"]) {
			if n["id"] == id && n["modified_at"] != t2 {
				t.Fatalf("children: %v", n["modified_at"])
			}
		}
	}
	vs := list(owner.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
	if len(vs) != 2 || vs[0]["modified_at"] != t2 || vs[1]["modified_at"] != t1 {
		t.Fatalf("versions: %v", vs)
	}

	// An offset is the same instant, written back in UTC with milliseconds.
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": "2020-01-01T10:00:00.5+10:00"})
	if n := node(owner.ok("GET", "/api/v1/nodes/"+id, nil)); n["modified_at"] != "2020-01-01T00:00:00.500Z" {
		t.Fatalf("offset: %v", n["modified_at"])
	}
	// The server's updated_at is not the client's date.
	before := node(owner.ok("GET", "/api/v1/nodes/"+id, nil))["updated_at"]
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": t1})
	if after := node(owner.ok("GET", "/api/v1/nodes/"+id, nil))["updated_at"]; after != before {
		t.Fatalf("setting modified_at moved updated_at: %v -> %v", before, after)
	}
	// Readers can't set it; null clears it.
	if code, b, _ := guest.do("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": t2}); code != 403 {
		t.Fatalf("viewer set modified_at: %d %s", code, b)
	}
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": nil})
	if n := node(owner.ok("GET", "/api/v1/nodes/"+id, nil)); n["modified_at"] != nil {
		t.Fatalf("cleared: %v", n["modified_at"])
	}
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": t2})

	// Folders: on create, and kept on copy with the file's.
	folder := owner.expect(201, "POST", "/api/v1/nodes/"+tower+"/folders", map[string]any{"name": "Lab", "modified_at": "1999-12-31T23:59:59.000Z"})
	if folder["modified_at"] != "1999-12-31T23:59:59.000Z" {
		t.Fatalf("folder create: %v", folder)
	}
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"parent_id": folder["id"]})
	cp := owner.ok("POST", "/api/v1/nodes/"+folder["id"].(string)+"/copy", map[string]any{"parent_id": root, "conflict": "rename"})
	copyID, _ := cp["id"].(string)
	if copyID == "" {
		copyID, _ = node(cp)["id"].(string)
	}
	if copyID == "" {
		t.Fatalf("copy answer: %v", cp)
	}
	if n := node(owner.ok("GET", "/api/v1/nodes/"+copyID, nil)); n["modified_at"] != "1999-12-31T23:59:59.000Z" {
		t.Fatalf("copied folder: %v", n["modified_at"])
	}
	kids := list(owner.ok("GET", "/api/v1/nodes/"+copyID+"/children", nil)["items"])
	if len(kids) != 1 || kids[0]["modified_at"] != t2 {
		t.Fatalf("copied file: %v", kids)
	}

	// Range and precision. Any past back to 1601 is fine.
	for _, ok := range []string{"1601-01-01T00:00:00.000Z", "1980-01-01T00:00:00Z"} {
		owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": ok})
	}
	future := time.Now().Add(24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	for _, bad := range []string{"1600-12-31T23:59:59.999Z", future, "2020-01-01T00:00:00.1234Z", "yesterday"} {
		code, b, _ := owner.do("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": bad})
		if code != 422 || !strings.Contains(string(b), `"invalid_modified_at"`) || !strings.Contains(string(b), `"field":"modified_at"`) {
			t.Fatalf("PATCH %s: %d %s", bad, code, b)
		}
	}
}

// TestClientModifiedTimeRefusedAtStartLeavesNothing: a refused time at
// upload start creates no upload, so a retry without it is a clean start.
func TestClientModifiedTimeRefusedAtStartLeavesNothing(t *testing.T) {
	e := setup(t, "")
	owner := e.as(member)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	data := []byte("mark 7")
	future := time.Now().Add(time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	code, b, _ := owner.do("POST", "/api/v1/uploads", map[string]any{"parent_id": tower, "name": "suit.txt", "size": len(data), "mime": "text/plain", "modified_at": future})
	if code != 422 || !strings.Contains(string(b), `"error":"invalid_modified_at"`) || !strings.Contains(string(b), `"field":"modified_at"`) {
		t.Fatalf("future at start: %d %s", code, b)
	}
	if p := list(owner.ok("GET", "/api/v1/uploads", nil)["items"]); len(p) != 0 {
		t.Fatalf("a refused start left an upload: %v", p)
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM nodes WHERE name = 'suit.txt'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused start left a node: %d %v", n, err)
	}
	// The retry without it, under the same name, is a clean first version.
	f := owner.upload(tower, "suit.txt", "text/plain", data)
	if f["name"] != "suit.txt" || f["modified_at"] != nil || f["current_version"].(map[string]any)["number"].(float64) != 1 {
		t.Fatalf("retry: %v", f)
	}
}

// TestClientModifiedTimeDAVAndCheck: WebDAV clients' times are kept and
// listed as getlastmodified; the pre-check uses size + time only as a hint,
// and only when asked; a device token can do all of it within its scope.
func TestClientModifiedTimeDAVAndCheck(t *testing.T) {
	e := setup(t, "")
	owner := e.as(member)
	root := owner.root()
	tower := owner.mkdir(root, "Avengers Tower")
	d := e.dav(owner.tokenFor("Sync", nil))

	// PUT with X-OC-Mtime (sync tools).
	mt := time.Date(2018, 5, 6, 7, 8, 9, 0, time.UTC)
	_, hd := d.expect(201, "PUT", "/dav/Avengers%20Tower/jarvis.txt", strings.NewReader("hello"),
		map[string]string{"X-OC-Mtime": fmt.Sprint(mt.Unix())})
	if hd.Get("X-OC-MTime") != "accepted" {
		t.Fatalf("X-OC-Mtime not accepted: %v", hd)
	}
	if p := d.propfind("/dav/Avengers%20Tower/jarvis.txt", "0")[""]; p.Modified != mt.Format(http.TimeFormat) {
		t.Fatalf("getlastmodified after X-OC-Mtime: %q", p.Modified)
	}
	// PROPPATCH Win32LastModifiedTime (Windows).
	win := time.Date(2017, 1, 2, 3, 4, 5, 0, time.UTC)
	d.expect(207, "PROPPATCH", "/dav/Avengers%20Tower/jarvis.txt", strings.NewReader(`<?xml version="1.0" encoding="utf-8"?>`+
		`<D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:"><D:set><D:prop>`+
		`<Z:Win32LastModifiedTime>`+win.Format(http.TimeFormat)+`</Z:Win32LastModifiedTime>`+
		`<Z:Win32FileAttributes>00000020</Z:Win32FileAttributes></D:prop></D:set></D:propertyupdate>`), nil)
	if p := d.propfind("/dav/Avengers%20Tower/jarvis.txt", "0")[""]; p.Modified != win.Format(http.TimeFormat) {
		t.Fatalf("getlastmodified after Win32LastModifiedTime: %q", p.Modified)
	}
	var id string
	for _, n := range list(owner.ok("GET", "/api/v1/nodes/"+tower+"/children", nil)["items"]) {
		if n["name"] == "jarvis.txt" {
			id = n["id"].(string)
			if n["modified_at"] != "2017-01-02T03:04:05.000Z" {
				t.Fatalf("API after DAV: %v", n["modified_at"])
			}
		}
	}
	// A future date from a bad clock is dropped, and the save still works.
	_, hd = d.expect(204, "PUT", "/dav/Avengers%20Tower/jarvis.txt", strings.NewReader("hello again"),
		map[string]string{"X-OC-Mtime": fmt.Sprint(time.Now().Add(48 * time.Hour).Unix())})
	if hd.Get("X-OC-MTime") != "" {
		t.Fatalf("a future X-OC-Mtime was accepted")
	}

	// The pre-check: same size + same time is "probable" only when asked.
	owner.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": "2017-01-02T03:04:05.000Z"})
	file := map[string]any{"parent_id": tower, "name": "jarvis.txt", "size": len("hello again"), "modified_at": "2017-01-02T03:04:05.000Z"}
	it := list(owner.ok("POST", "/api/v1/uploads/check", map[string]any{"files": []any{file}})["items"])[0]
	if it["state"] != "different" || it["probable"] != nil {
		t.Fatalf("no hint asked: %v", it)
	}
	it = list(owner.ok("POST", "/api/v1/uploads/check", map[string]any{"files": []any{file}, "mtime_hint": true})["items"])[0]
	if it["state"] != "different" || it["probable"] != true || it["same_size"] != true {
		t.Fatalf("hint: %v", it)
	}
	file["modified_at"] = "2017-01-02T03:04:05.001Z"
	if it := list(owner.ok("POST", "/api/v1/uploads/check", map[string]any{"files": []any{file}, "mtime_hint": true})["items"])[0]; it["probable"] != nil {
		t.Fatalf("hint on a different time: %v", it)
	}

	// A device (mount) token: the check, PATCH modified_at and the feed.
	dev, _ := e.linkDevice(owner, "Avengers Tower workstation")
	if it := list(dev.ok("POST", "/api/v1/uploads/check", map[string]any{"files": []any{file}})["items"])[0]; it["state"] != "different" {
		t.Fatalf("device check: %v", it)
	}
	dev.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": "2016-06-06T06:06:06.066Z"})
	if n := node(owner.ok("GET", "/api/v1/nodes/"+id, nil)); n["modified_at"] != "2016-06-06T06:06:06.066Z" {
		t.Fatalf("device PATCH: %v", n["modified_at"])
	}
	// A read-only token sets no times (and, unable to upload, has no use
	// for the pre-check either).
	ro := owner.withToken(owner.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "Reader", "read_only": true})["token"].(string))
	ro.expect(403, "PATCH", "/api/v1/nodes/"+id, map[string]any{"modified_at": "2016-06-06T06:06:06.066Z"})
	ro.expect(403, "POST", "/api/v1/uploads/check", map[string]any{"files": []any{file}})
}
