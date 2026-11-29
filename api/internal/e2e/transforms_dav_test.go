package e2e

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestTransformDAV: generated folders over WebDAV are listed without being
// built, read with exact bytes, and refuse every write.
func TestTransformDAV(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	// "first" (5 bytes) becomes "FIRST!" (6): the listed size is an estimate.
	f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": "!"}}
	f.setRule()
	d := f.dav(f.reader.tokenFor("Finder", nil))
	const item, folder, file = "/dav/Library/Item/", "/dav/Library/Item/preview/", "/dav/Library/Item/preview/a.txt"

	in := d.propfind(item, "1")
	if p, ok := in["preview"]; !ok || p.Type.Collection == nil || p.ETag != "" {
		t.Fatalf("item listing: %+v", in)
	}
	if _, ok := in["source"]; !ok || len(davNames(in)) != 2 {
		t.Fatalf("item listing: %v", davNames(in))
	}
	gen := d.propfind(folder, "1")
	a, ok := gen["a.txt"]
	if !ok || len(davNames(gen)) != 1 || a.Length != "5" || a.ETag != "" || a.Type.Collection != nil || a.Modified == "" {
		t.Fatalf("not built: %+v", gen)
	}
	if one := d.propfind(file, "0")[""]; one.Length != "5" || one.ETag != "" {
		t.Fatalf("depth 0: %+v", one)
	}
	f.runs(0) // listing never builds

	// HEAD never builds either.
	code, _, hd := d.do("HEAD", file, nil, nil)
	if code != 200 || hd.Get("ETag") != "" || hd.Get("Content-Length") != "" {
		t.Fatalf("HEAD not built: %d %v", code, hd)
	}
	f.runs(0)

	// GET builds, with the exact length.
	b, hd := d.expect(200, "GET", file, nil, nil)
	if string(b) != "FIRST!" || hd.Get("Content-Length") != "6" || !strings.HasPrefix(hd.Get("ETag"), `"r-`) {
		t.Fatalf("GET: %s %v", b, hd)
	}
	tag := hd.Get("ETag")
	f.runs(1)
	built := d.propfind(folder, "1")["a.txt"]
	if built.Length != "6" || built.ETag != tag {
		t.Fatalf("built: %+v want %s", built, tag)
	}
	code, _, hd = d.do("HEAD", file, nil, nil)
	if code != 200 || hd.Get("ETag") != tag || hd.Get("Content-Length") != "6" {
		t.Fatalf("HEAD built: %d %v", code, hd)
	}
	d.expect(304, "GET", file, nil, map[string]string{"If-None-Match": tag})
	if b, _ := d.expect(206, "GET", file, nil, map[string]string{"Range": "bytes=1-2"}); string(b) != "IR" {
		t.Fatalf("range: %s", b)
	}
	f.runs(1)

	// Every write is refused, as for "Shared with me"; nothing is created.
	real := "/dav/Library/Item/source/a.txt"
	refused := []struct{ method, path, dest, body string }{
		{"PUT", file, "", "x"},
		{"PUT", folder + "new.txt", "", "x"},
		{"MKCOL", folder + "sub", "", ""},
		{"DELETE", file, "", ""},
		{"DELETE", folder, "", ""},
		{"MOVE", file, "/dav/Library/Item/moved.txt", ""},
		{"MOVE", folder, "/dav/Library/Item/moved", ""},
		{"MOVE", real, folder + "a2.txt", ""},
		{"MOVE", real, file, ""},
		{"COPY", file, "/dav/Library/Item/copied.txt", ""},
		{"COPY", real, folder + "a2.txt", ""},
		{"COPY", real, file, ""},
		{"PROPPATCH", file, "", `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:getlastmodified/></D:prop></D:set></D:propertyupdate>`},
		{"PROPPATCH", folder, "", `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:getlastmodified/></D:prop></D:set></D:propertyupdate>`},
		{"LOCK", file, "", `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`},
		{"LOCK", folder + "new.txt", "", `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`},
	}
	for _, r := range refused {
		hdr := map[string]string{}
		if r.dest != "" {
			hdr["Destination"] = r.dest
		}
		code, b, _ := d.do(r.method, r.path, strings.NewReader(r.body), hdr)
		msg := string(b)
		if code != 403 || !(strings.Contains(msg, "read-only") || strings.Contains(msg, "can't be added here")) {
			t.Fatalf("%s %s -> %s: %d %s", r.method, r.path, r.dest, code, msg)
		}
		if r.method == "COPY" && r.path == file && !strings.Contains(msg, "download instead") {
			t.Fatalf("COPY out: %s", msg)
		}
	}
	var made int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM nodes WHERE name IN ('new.txt','sub','moved.txt','moved','copied.txt','a2.txt') OR (name='a.txt' AND parent_id<>$1)`, f.src).Scan(&made); err != nil || made != 0 {
		t.Fatalf("writes created %d nodes: %v", made, err)
	}
	d.expect(200, "GET", real, nil, nil) // the source wasn't moved
	if b, _ := d.expect(200, "GET", file, nil, nil); string(b) != "FIRST!" {
		t.Fatalf("after refusals: %s", b)
	}
	f.runs(1)

	// A reader who can't read the inputs finds nothing there: 404, not 403.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	if _, ok := d.propfind(item, "1")["preview"]; ok {
		t.Fatal("generated folder listed without input access")
	}
	for _, m := range []string{"PROPFIND", "GET", "HEAD", "DELETE", "PROPPATCH"} {
		for _, p := range []string{folder, file} {
			if code, b, _ := d.do(m, p, nil, map[string]string{"Depth": "0"}); code != 404 {
				t.Fatalf("no access %s %s: %d %s", m, p, code, b)
			}
		}
	}
	if code, b, _ := d.do("COPY", file, nil, map[string]string{"Destination": "/dav/Library/Item/x.txt"}); code != 404 {
		t.Fatalf("no access COPY: %d %s", code, b)
	}
}

// TestTransformDAVMiss: a GET of an unbuilt file follows the binding's
// on_miss like the HTTP API, and a failed build is 502.
func TestTransformDAVMiss(t *testing.T) {
	f := transformReadFixture(t)
	release := make(chan struct{})
	var broken atomic.Bool
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if broken.Load() && s.Op == "test.copy" {
			return errors.New("bad input")
		}
		return waitInlineStep(ctx, release)
	})
	d := f.dav(f.reader.tokenFor("Finder", nil))
	const file = "/dav/Library/Item/preview/a.txt"

	// fail answers at once whatever wait_seconds says: a long wait makes
	// "did not wait" plain on any machine.
	f.rule["on_miss"], f.rule["wait_seconds"] = "fail", 60
	f.setRule()
	start := time.Now()
	code, _, hd := d.do("GET", file, nil, nil)
	if code != 503 || hd.Get("Retry-After") == "" || time.Since(start) >= 30*time.Second {
		t.Fatalf("on_miss fail: %d %v (%s)", code, hd, time.Since(start))
	}
	f.runs(1)
	close(release)
	f.rule["on_miss"], f.rule["wait_seconds"] = "wait", 5
	f.setRule()
	if b, _ := d.expect(200, "GET", file, nil, nil); string(b) != "FIRST" {
		t.Fatalf("wait: %s", b)
	}
	f.runs(1)

	// A new source version: the build fails, and stays failed in back-off.
	broken.Store(true)
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	for range 2 {
		code, b, _ := d.do("GET", file, nil, nil)
		if code != 502 || !strings.Contains(string(b), "test.copy") || !strings.Contains(string(b), "bad input") {
			t.Fatalf("failed build: %d %s", code, b)
		}
	}
	f.runs(2)
	if code, _, hd := d.do("HEAD", file, nil, nil); code != 502 || hd.Get("ETag") != "" {
		t.Fatalf("HEAD failed: %d %v", code, hd)
	}
	f.runs(2)
}
