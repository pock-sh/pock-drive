package e2e

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// What WebDAV clients read back after writing into a generated folder that
// captures (docs/transforms.md, "Write-backs", "What a writer sees"): for
// a while, what they saved, where they saved it; names they moved or
// deleted away gone. Everyone else sees the generated folder unchanged.

// Office over WebDAV (Word, Excel; the Windows mini-redirector): an owner
// file, the new bytes in a temporary file, the original moved away, the
// temporary renamed to the original's name with Overwrite: F, the moved
// original deleted. Then it reads the file back, expecting what it wrote.
func TestWriteBackOfficeSave(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Word", nil))
	owner, tmp, away := wbFolder+"~$a.txt", wbFolder+"~WRD0001.tmp", wbFolder+"~WRL0002.tmp"
	d.expect(201, "LOCK", owner, strings.NewReader(wbLock), nil)
	d.expect(204, "PUT", owner, strings.NewReader("owner"), nil)
	d.expect(201, "PUT", tmp, strings.NewReader("office bytes"), nil)
	d.expect(201, "MOVE", wbFile, nil, map[string]string{"Destination": away, "Overwrite": "F"})
	d.expect(404, "PROPFIND", wbFile, nil, map[string]string{"Depth": "0"})
	if listed := d.propfind(wbFolder, "1"); listed["a.txt"].href != "" {
		t.Fatalf("moved-away name still listed: %v", davNames(listed))
	}
	_, h := d.expect(201, "MOVE", tmp, nil, map[string]string{"Destination": wbFile, "Overwrite": "F"})
	etag := h.Get("ETag")
	if !strings.HasPrefix(etag, `"wb-`) {
		t.Fatalf("MOVE answered no ETag: %v", h)
	}
	d.expect(204, "DELETE", away, nil, nil)
	d.expect(204, "DELETE", owner, nil, nil)
	f.events(1)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE path = 'a.txt' AND op = 'put' AND size = 12`); n != 1 {
		t.Fatal("one put of the new bytes")
	}
	// Read back: the bytes, length and ETag it saved, by name and listed,
	// so it never sees "changed by someone else". One ETag everywhere.
	readBack(t, d, "office bytes", etag)
	// Its lock refresh keeps that view while the document is open.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET expires_at = now() + interval '1 minute' WHERE kind = 'ghost'`); err != nil {
		t.Fatal(err)
	}
	d.expect(200, "LOCK", wbFile, strings.NewReader(wbLock), nil)
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind = 'ghost' AND path = 'a.txt' AND expires_at > now() + interval '9 minutes'`); n != 1 {
		t.Fatal("lock refresh didn't extend the placeholder")
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind NOT IN ('ghost')`); n != 0 {
		t.Fatalf("held left: %d", n)
	}
	// Saving again, conditionally: a stale ETag is refused, the current one
	// accepted, superseding the first put.
	d.expect(412, "PUT", wbFile, strings.NewReader("stale"), map[string]string{"If-Match": `"wb-00000000-0000-0000-0000-000000000000"`})
	d.expect(412, "PUT", wbFile, strings.NewReader("stale"), map[string]string{"If-None-Match": "*"})
	_, h = d.expect(204, "PUT", wbFile, strings.NewReader("office bytes 2"), map[string]string{"If-Match": etag})
	if h.Get("ETag") == etag {
		t.Fatalf("second save's ETag: %v", h)
	}
	readBack(t, d, "office bytes 2", h.Get("ETag"))
	f.events(1)
	f.noNodes()
	f.generatedUnchanged()
	othersSeeGenerated(t, f)
	// When that view runs out, the generated file is back.
	if _, err := f.pool.Exec(f.ctx, `UPDATE transform_writeback_held SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if b, _ := d.expect(200, "GET", wbFile, nil, nil); string(b) != "FIRST!" {
		t.Fatalf("after: %s", b)
	}
}

// macOS apps saving through file coordination on a WebDAV volume: a
// "(A Document Being Saved By …)" folder, the new bytes inside, renamed
// over the original, the folder deleted. Then Finder renames and deletes.
func TestWriteBackMacSafeSaveAndFinder(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	d := f.dav(f.writer.tokenFor("Finder", nil))
	dir := wbFolder + url.PathEscape("(A Document Being Saved By TextEdit)")
	d.expect(201, "MKCOL", dir, nil, nil)
	d.expect(201, "PUT", dir+"/a.txt", strings.NewReader("saved"), nil)
	if names := davNames(d.propfind(dir+"/", "1")); len(names) != 1 {
		t.Fatalf("safe-save folder lists: %v", names)
	}
	d.expect(204, "MOVE", dir+"/a.txt", nil, map[string]string{"Destination": wbFile, "Overwrite": "T"})
	d.expect(204, "DELETE", dir+"/", nil, nil)
	f.events(1)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE path = 'a.txt' AND op = 'put' AND size = 5`); n != 1 {
		t.Fatal("one put of a.txt")
	}
	if n := f.count(`SELECT count(*) FROM transform_writeback_held WHERE kind <> 'ghost'`); n != 0 {
		t.Fatalf("held left: %d", n)
	}
	if b, _ := d.expect(200, "GET", wbFile, nil, nil); string(b) != "saved" {
		t.Fatalf("read back: %s", b)
	}

	// A new file and a new folder with a file in it: listed for their
	// writer after a refresh, not for anyone else.
	d.expect(201, "PUT", wbFolder+"notes.json", strings.NewReader("{}"), nil)
	d.expect(201, "MKCOL", wbFolder+"maps", nil, nil)
	d.expect(201, "PUT", wbFolder+"maps/n.png", strings.NewReader("png"), nil)
	listed := d.propfind(wbFolder, "1")
	if listed["notes.json"].Length != "2" || listed["maps"].Type.Collection == nil || listed["a.txt"].Length != "5" {
		t.Fatalf("writer's listing: %v", davNames(listed))
	}
	if inner := d.propfind(wbFolder+"maps/", "1"); inner["n.png"].Length != "3" {
		t.Fatalf("new folder's listing: %v", davNames(inner))
	}
	f.generatedUnchanged()
	othersSeeGenerated(t, f)
	f.dav(f.h.tokenFor("other", nil)).expect(404, "PROPFIND", wbFolder+"notes.json", nil, map[string]string{"Depth": "0"})

	// Finder renames the generated file: recorded; for its writer the old
	// name is gone and the new one there.
	d.expect(201, "MOVE", wbFile, nil, map[string]string{"Destination": wbFolder + "renamed.txt"})
	d.expect(404, "PROPFIND", wbFile, nil, map[string]string{"Depth": "0"})
	listed = d.propfind(wbFolder, "1")
	if _, ok := listed["a.txt"]; ok {
		t.Fatalf("renamed-away name listed: %v", davNames(listed))
	}
	if _, ok := listed["renamed.txt"]; !ok {
		t.Fatalf("new name not listed: %v", davNames(listed))
	}
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE op = 'move' AND destination = 'renamed.txt'`); n != 1 {
		t.Fatal("rename not recorded")
	}
	// With that view cleared, a delete is recorded and the name is gone
	// for its writer.
	if _, err := f.pool.Exec(f.ctx, `DELETE FROM transform_writeback_held`); err != nil {
		t.Fatal(err)
	}
	d.expect(204, "DELETE", wbFile, nil, nil)
	d.expect(404, "GET", wbFile, nil, nil)
	if n := f.count(`SELECT count(*) FROM transform_writebacks WHERE op = 'delete' AND path = 'a.txt'`); n != 1 {
		t.Fatal("delete not recorded")
	}
	f.noNodes()
	f.generatedUnchanged()
}

// readBack: GET, HEAD, If-None-Match, PROPFIND (by name and listed) all
// give the writer body with the one ETag etag.
func readBack(t *testing.T, d *davClient, body, etag string) {
	t.Helper()
	if b, h := d.expect(200, "GET", wbFile, nil, nil); string(b) != body || h.Get("ETag") != etag {
		t.Fatalf("GET: %s %v want %s", b, h.Get("ETag"), etag)
	}
	if _, h := d.expect(200, "HEAD", wbFile, nil, nil); h.Get("ETag") != etag || h.Get("Content-Length") != fmt.Sprint(len(body)) {
		t.Fatalf("HEAD: %v want %s", h, etag)
	}
	d.expect(304, "GET", wbFile, nil, map[string]string{"If-None-Match": etag})
	if one := d.propfind(wbFile, "0")[""]; one.Length != fmt.Sprint(len(body)) || one.ETag != etag {
		t.Fatalf("PROPFIND: %+v want %s", one, etag)
	}
	if listed := d.propfind(wbFolder, "1")["a.txt"]; listed.Length != fmt.Sprint(len(body)) || listed.ETag != etag {
		t.Fatalf("listed: %+v want %s", listed, etag)
	}
}

// othersSeeGenerated: another person, over WebDAV, sees the generated
// folder exactly as built: no saved bytes, no held names.
func othersSeeGenerated(t *testing.T, f *wbFixture) {
	t.Helper()
	o := f.dav(f.h.tokenFor("someone else", nil))
	b, h := o.expect(200, "GET", wbFile, nil, nil)
	if string(b) != "FIRST!" || strings.HasPrefix(h.Get("ETag"), `"wb-`) {
		t.Fatalf("someone else's GET: %s %v", b, h.Get("ETag"))
	}
	if one := o.propfind(wbFile, "0")[""]; one.Length != "6" || strings.HasPrefix(one.ETag, `"wb-`) {
		t.Fatalf("someone else's PROPFIND: %+v", one)
	}
	listed := o.propfind(wbFolder, "1")
	if names := davNames(listed); len(names) != 1 || listed["a.txt"].Length != "6" || strings.HasPrefix(listed["a.txt"].ETag, `"wb-`) {
		t.Fatalf("someone else's listing: %v %+v", names, listed["a.txt"])
	}
}
