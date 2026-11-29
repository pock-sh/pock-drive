package e2e

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// The desktop drive app (W:) lists folders with /api/v1/nodes/{id}/children
// and reads bytes with GET /api/mount/v1/nodes/{id}/content and a device
// token. These tests are its contract for generated files (transform
// outputs): what /children says about them, and what every read the app can
// send gets back. A generated file has no versions: current_version is null,
// the validator is the result ETag ("r-<sha256>"), and the size is exact only
// when size_exact.

// desktopFile is one source file; its generated copy has the same bytes.
type desktopFile struct {
	name string
	data []byte
	id   string // the generated copy's id
	etag string // `"r-<sha256>"`
}

// desktopReply is one answer as the app's HTTP client sees it.
type desktopReply struct {
	status int
	body   []byte
	hdr    http.Header
	length int64 // resp.ContentLength: -1 when the answer gives none
}

// desktopGet sends a request exactly as the app does: a bearer device token,
// Accept: */*, the given query and headers. No transparent decompression,
// so lengths are those on the wire.
func desktopGet(t *testing.T, e *env, token, method, path string, hdr map[string]string) desktopReply {
	t.Helper()
	req, _ := http.NewRequestWithContext(e.ctx, method, e.ts.URL+path, nil)
	req.Header.Set("Accept", "*/*")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	tr := e.ts.Client().Transport.(*http.Transport).Clone()
	tr.DisableCompression = true
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return desktopReply{status: resp.StatusCode, body: b, hdr: resp.Header, length: resp.ContentLength}
}

// clientAccepts applies the app's own rules for an answer to a read of
// [off, off+length) (length 0: to the end) sent with ifRange (driveapi
// Download): 206 must start at off and carry what Content-Range says, 200
// must have a Content-Length and, when a validator was sent, that ETag; any
// other status is an error. It returns the bytes the app would keep.
func clientAccepts(r desktopReply, off, length int64, ifRange string) ([]byte, error) {
	switch r.status {
	case http.StatusPartialContent:
		var start, end, total int64
		if _, err := fmt.Sscanf(r.hdr.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil {
			return nil, fmt.Errorf("bad Content-Range %q", r.hdr.Get("Content-Range"))
		}
		if start != off {
			return nil, fmt.Errorf("asked for offset %d, got %d", off, start)
		}
		if int64(len(r.body)) < end-start+1 {
			return nil, fmt.Errorf("short body: %d of %d", len(r.body), end-start+1)
		}
		return r.body[:end-start+1], nil
	case http.StatusOK:
		if r.length < 0 {
			return nil, fmt.Errorf("no length on a full answer")
		}
		if ifRange != "" && r.hdr.Get("ETag") != "" && r.hdr.Get("ETag") != ifRange {
			return nil, fmt.Errorf("server sent another version")
		}
		if off > int64(len(r.body)) {
			return nil, fmt.Errorf("skip to offset: short body")
		}
		b := r.body[off:]
		if length > 0 && length < int64(len(b)) {
			b = b[:length]
		}
		return b, nil
	default:
		return nil, fmt.Errorf("unexpected status %d", r.status)
	}
}

// desktopClientFixture: an item whose source/ holds files of several sizes,
// and a binding copying each to revit-2048/ (generated, same bytes).
func desktopClientFixture(t *testing.T) (*env, *client, string, []*desktopFile) {
	e := setup(t, "")
	seedTestProvider(e)
	fakeInlineWorker(e, nil)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	src := h.mkdir(item, "source")
	rnd := rand.New(rand.NewSource(7))
	files := []*desktopFile{
		{name: "revit-material.json", data: make([]byte, 1_513)},
		{name: "preview.jpg", data: make([]byte, 25_377)},
		{name: "base_color.jpg", data: make([]byte, 521_735)},
		{name: "bump.png", data: make([]byte, 1_740_668)},
		{name: "glossiness.png", data: make([]byte, 9<<20+4_321)}, // over the app's 8 MiB chunk and 4 MiB read-ahead
	}
	for _, f := range files {
		rnd.Read(f.data)
		f.etag = fmt.Sprintf(`"r-%x"`, sha256.Sum256(f.data))
		h.upload(src, f.name, "application/octet-stream", f.data)
	}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Textures", "graph": copyGraph()})
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "revit-2048"})
	folder := h.ok("GET", "/api/v1/resolve?path=/Library/Item/revit-2048", nil)["id"].(string)
	for _, f := range files {
		f.id = h.ok("GET", "/api/v1/resolve?path=/Library/Item/revit-2048/"+f.name, nil)["id"].(string)
	}
	return e, h, folder, files
}

// TestDesktopClientReadsGeneratedFiles replays the desktop app's sequence
// against real generated files: list with /children, then every content
// request the app can produce, checked byte for byte against the file and
// against the app's own acceptance rules; then the same reads through
// /api/v1/nodes/{id}/download and WebDAV.
func TestDesktopClientReadsGeneratedFiles(t *testing.T) {
	e, h, folder, files := desktopClientFixture(t)
	mount := e.linkMount(h, "DESIGNER-PC", false)
	byName := map[string]*desktopFile{}
	for _, f := range files {
		byName[f.name] = f
	}
	// Two files are built before the app looks (someone opened them on the
	// web); the others are built by the app's first read.
	for _, name := range []string{"base_color.jpg", "glossiness.png"} {
		if c, b, _ := h.raw("GET", "/api/v1/nodes/"+byName[name].id+"/download", nil, nil); c != 200 || !bytes.Equal(b, byName[name].data) {
			t.Fatalf("web read of %s: %d, %d bytes", name, c, len(b))
		}
	}

	// 1. The listing the app reads.
	kids := list(mount.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"])
	if len(kids) != len(files) {
		t.Fatalf("children: %d entries, want %d", len(kids), len(files))
	}
	for _, k := range kids {
		f := byName[k["name"].(string)]
		g, _ := k["generated"].(map[string]any)
		if f == nil || k["id"] != f.id || k["kind"] != "file" || k["current_version"] != nil || g == nil {
			t.Fatalf("child: %v", k)
		}
		built := f.name == "base_color.jpg" || f.name == "glossiness.png"
		if g["built"] != built || g["size_exact"] != built {
			t.Fatalf("child %s: built=%v size_exact=%v, want %v", f.name, g["built"], g["size_exact"], built)
		}
		if built {
			// Exact size and the result ETag: no probe needed.
			if k["size"] != float64(len(f.data)) || g["etag"] != f.etag {
				t.Fatalf("built child %s: size %v etag %v, want %d %s", f.name, k["size"], g["etag"], len(f.data), f.etag)
			}
		} else if g["etag"] != nil {
			t.Fatalf("unbuilt child %s has an etag: %v", f.name, g["etag"])
		}
	}

	content := func(f *desktopFile, query string) string {
		return "/api/mount/v1/nodes/" + f.id + "/content" + query
	}
	rng := func(off, length int64) string {
		if length <= 0 {
			return "bytes=" + strconv.FormatInt(off, 10) + "-"
		}
		return "bytes=" + strconv.FormatInt(off, 10) + "-" + strconv.FormatInt(off+length-1, 10)
	}
	// expectRead checks one read the app sends: the status, the headers and
	// the exact bytes, then that the app itself accepts the answer.
	expectRead := func(label string, f *desktopFile, r desktopReply, off, length int64, ifRange string, wantStatus int) {
		t.Helper()
		size := int64(len(f.data))
		end := size
		if length > 0 {
			end = min(off+length, size)
		}
		if r.status != wantStatus {
			t.Fatalf("%s %s: status %d, want %d: %.200s", f.name, label, r.status, wantStatus, r.body)
		}
		if r.hdr.Get("ETag") != f.etag {
			t.Fatalf("%s %s: ETag %q, want %q", f.name, label, r.hdr.Get("ETag"), f.etag)
		}
		switch wantStatus {
		case http.StatusPartialContent:
			want := fmt.Sprintf("bytes %d-%d/%d", off, end-1, size)
			if r.hdr.Get("Content-Range") != want || r.length != end-off || !bytes.Equal(r.body, f.data[off:end]) {
				t.Fatalf("%s %s: Content-Range %q (want %q), length %d (want %d), body %d bytes, equal=%v",
					f.name, label, r.hdr.Get("Content-Range"), want, r.length, end-off, len(r.body), bytes.Equal(r.body, f.data[off:end]))
			}
		case http.StatusOK:
			if r.hdr.Get("Content-Range") != "" || r.length != size || !bytes.Equal(r.body, f.data) {
				t.Fatalf("%s %s: 200 with Content-Range %q, length %d (want %d), body %d bytes", f.name, label, r.hdr.Get("Content-Range"), r.length, size, len(r.body))
			}
		}
		got, err := clientAccepts(r, off, length, ifRange)
		if err != nil {
			t.Fatalf("%s %s: the app refuses the answer: %v", f.name, label, err)
		}
		if !bytes.Equal(got, f.data[off:end]) {
			t.Fatalf("%s %s: the app keeps %d wrong bytes", f.name, label, len(got))
		}
	}

	// 2. A file not built yet, first read at an offset: the read builds it
	// and answers that range.
	bump := byName["bump.png"]
	r := desktopGet(t, e, mount.bear, "GET", content(bump, ""), map[string]string{"Range": rng(1_000_000, 65_536)})
	expectRead("first read at an offset (builds)", bump, r, 1_000_000, 65_536, "", 206)
	// A file not built yet, read as the app's build probe (one byte).
	js := byName["revit-material.json"]
	r = desktopGet(t, e, mount.bear, "GET", content(js, ""), map[string]string{"Range": rng(0, 1)})
	expectRead("one-byte build probe", js, r, 0, 1, "", 206)
	// HEAD of a file not built yet never builds: no length, no ETag.
	prev := byName["preview.jpg"]
	r = desktopGet(t, e, mount.bear, "HEAD", content(prev, ""), nil)
	if r.status != 200 || r.hdr.Get("ETag") != "" || r.hdr.Get("Content-Length") != "" {
		t.Fatalf("HEAD not built: %d %v", r.status, r.hdr)
	}

	// 3. Every read the app can send, on every file.
	for _, f := range files {
		size := int64(len(f.data))
		half := size / 2
		cases := []struct {
			label   string
			query   string
			ifRange string
			off     int64
			length  int64
			status  int
		}{
			{"whole file as one range", "", "", 0, size, 206},
			{"first read: size + read-ahead", "", "", 0, min(size, 64<<10+4<<20), 206},
			{"small first chunk", "", "", 0, min(size, 4096), 206},
			{"second range at an offset", "", "", half, min(100_000, size-half), 206},
			{"8 MiB chunk", "", "", 0, min(size, 8<<20), 206},
			{"open-ended tail", "", "", size - 10, 0, 206},
			{"pinned to the result ETag", "", f.etag, half, min(100_000, size-half), 206},
			{"empty version parameter", "?version=", "", 0, min(size, 4096), 206},
			// A validator a generated file can never have: the range is
			// ignored and the whole file comes back with its length and
			// its own ETag, as HTTP says (the app then sees another ETag).
			{`If-Range "v-"`, "", `"v-"`, 0, 100, 200},
			{`If-Range "v-<node id>"`, "", `"v-` + f.id + `"`, half, 100, 200},
		}
		for _, c := range cases {
			hdr := map[string]string{"Range": rng(c.off, c.length)}
			if c.ifRange != "" {
				hdr["If-Range"] = c.ifRange
			}
			r := desktopGet(t, e, mount.bear, "GET", content(f, c.query), hdr)
			if c.status == 200 {
				// The app would refuse this (another ETag): that is the point,
				// it can never mix bytes. The answer itself must be exact.
				if r.status != 200 || r.hdr.Get("ETag") != f.etag || r.length != size || !bytes.Equal(r.body, f.data) || r.hdr.Get("Content-Range") != "" {
					t.Fatalf("%s %s: %d, ETag %q, length %d, body %d", f.name, c.label, r.status, r.hdr.Get("ETag"), r.length, len(r.body))
				}
				if _, err := clientAccepts(r, c.off, c.length, c.ifRange); err == nil {
					t.Fatalf("%s %s: the app should refuse another ETag", f.name, c.label)
				}
				continue
			}
			expectRead(c.label, f, r, c.off, c.length, c.ifRange, c.status)
		}
		// No Range at all: 200 with the whole file and its length.
		r := desktopGet(t, e, mount.bear, "GET", content(f, ""), nil)
		expectRead("no range", f, r, 0, 0, "", 200)

		// A version on a generated id: 422 with a code of its own, whatever
		// else is sent (the app must not send one).
		for _, hd := range []map[string]string{nil, {"Range": rng(0, 100), "If-Range": `"v-` + f.id + `"`}} {
			for _, m := range []string{"GET", "HEAD"} {
				r := desktopGet(t, e, mount.bear, m, content(f, "?version="+f.id), hd)
				if r.status != 422 || (m == "GET" && errCode(r.body) != "generated_no_versions") {
					t.Fatalf("%s %s with version=<node id>: %d %s", f.name, m, r.status, r.body)
				}
			}
		}
		// Past the end: 416 with the size.
		r = desktopGet(t, e, mount.bear, "GET", content(f, ""), map[string]string{"Range": rng(size, 10)})
		if r.status != 416 || r.hdr.Get("Content-Range") != "bytes */"+strconv.FormatInt(size, 10) {
			t.Fatalf("%s past the end: %d %v", f.name, r.status, r.hdr)
		}
		// HEAD once built: exact length and the result ETag.
		r = desktopGet(t, e, mount.bear, "HEAD", content(f, ""), nil)
		if r.status != 200 || r.hdr.Get("ETag") != f.etag || r.hdr.Get("Content-Length") != strconv.FormatInt(size, 10) {
			t.Fatalf("%s HEAD built: %d %v", f.name, r.status, r.hdr)
		}
		// If-None-Match with the result ETag: 304.
		if r := desktopGet(t, e, mount.bear, "GET", content(f, ""), map[string]string{"If-None-Match": f.etag}); r.status != 304 {
			t.Fatalf("%s If-None-Match: %d", f.name, r.status)
		}
	}

	// 4. The listing now has every file built, exact, with its ETag.
	for _, k := range list(mount.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"]) {
		f, g := byName[k["name"].(string)], k["generated"].(map[string]any)
		if g["built"] != true || g["size_exact"] != true || k["size"] != float64(len(f.data)) || g["etag"] != f.etag || k["current_version"] != nil {
			t.Fatalf("children after reads: %v", k)
		}
	}

	// 5. The same reads through the web download route and WebDAV (what
	// "used to work") give the same bytes, statuses and ETags.
	dav := e.dav(h.tokenFor("Finder", nil))
	for _, f := range files {
		size := int64(len(f.data))
		half := size / 2
		for _, c := range []struct {
			label  string
			hdr    map[string]string
			off    int64
			length int64
			status int
		}{
			{"no range", nil, 0, 0, 200},
			{"range at an offset", map[string]string{"Range": rng(half, min(100_000, size-half))}, half, min(100_000, size-half), 206},
			{"whole file as one range", map[string]string{"Range": rng(0, size)}, 0, size, 206},
			{"pinned to the result ETag", map[string]string{"Range": rng(half, 100), "If-Range": f.etag}, half, 100, 206},
		} {
			code, b, hd := h.raw("GET", "/api/v1/nodes/"+f.id+"/download", nil, c.hdr)
			cl, _ := strconv.ParseInt(hd.Get("Content-Length"), 10, 64)
			expectRead("download: "+c.label, f, desktopReply{status: code, body: b, hdr: hd, length: cl}, c.off, c.length, "", c.status)
			code, b, hd = dav.do("GET", "/dav/Library/Item/revit-2048/"+f.name, nil, c.hdr)
			cl, _ = strconv.ParseInt(hd.Get("Content-Length"), 10, 64)
			expectRead("webdav: "+c.label, f, desktopReply{status: code, body: b, hdr: hd, length: cl}, c.off, c.length, "", c.status)
		}
	}
}

// TestGeneratedETagAgrees: a built generated file's ETag is one value
// everywhere: generated.etag in /children and in the node read, the mount
// generated listing, the mount content route (GET and HEAD), /download,
// HEAD /content, and the bytes behind the signed /content URL. It is absent
// before the build, and a rebuild with other bytes changes it everywhere.
func TestGeneratedETagAgrees(t *testing.T) {
	e, h, folder, files := desktopClientFixture(t)
	mount := e.linkMount(h, "DESIGNER-PC", false)
	f := files[2] // base_color.jpg
	src := h.ok("GET", "/api/v1/resolve?path=/Library/Item/source/"+f.name, nil)["id"].(string)

	// listed returns the ETag each listing gives f ("" when absent).
	listed := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, k := range list(mount.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"]) {
			if k["id"] == f.id {
				out["children"], _ = k["generated"].(map[string]any)["etag"].(string)
			}
		}
		node, _ := mount.ok("GET", "/api/v1/nodes/"+f.id, nil)["node"].(map[string]any)
		g, _ := node["generated"].(map[string]any)
		if g == nil {
			t.Fatalf("node read without generated: %v", node)
		}
		out["node"], _ = g["etag"].(string)
		gl, _ := generatedListing(t, mount, folder)
		out["mount listing"], _ = gl[f.name]["etag"].(string)
		return out
	}
	// read returns the ETag each content route answers, checking the bytes.
	read := func(want []byte) map[string]string {
		t.Helper()
		out := map[string]string{}
		r := desktopGet(t, e, mount.bear, "GET", "/api/mount/v1/nodes/"+f.id+"/content", nil)
		if r.status != 200 || !bytes.Equal(r.body, want) {
			t.Fatalf("mount content: %d, %d bytes", r.status, len(r.body))
		}
		out["mount content"] = r.hdr.Get("ETag")
		out["mount HEAD"] = desktopGet(t, e, mount.bear, "HEAD", "/api/mount/v1/nodes/"+f.id+"/content", nil).hdr.Get("ETag")
		c, b, hd := h.raw("GET", "/api/v1/nodes/"+f.id+"/download", nil, nil)
		if c != 200 || !bytes.Equal(b, want) {
			t.Fatalf("download: %d, %d bytes", c, len(b))
		}
		out["download"] = hd.Get("ETag")
		_, _, hd = h.raw("HEAD", "/api/v1/nodes/"+f.id+"/content", nil, nil)
		out["content HEAD"] = hd.Get("ETag")
		u := h.ok("GET", "/api/v1/nodes/"+f.id+"/content?redirect=0", nil)["url"].(string)
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		b, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !bytes.Equal(b, want) {
			t.Fatalf("signed content: %d, %d bytes", resp.StatusCode, len(b))
		}
		out["signed content bytes"] = fmt.Sprintf(`"r-%x"`, sha256.Sum256(b))
		return out
	}
	same := func(label, want string, got ...map[string]string) {
		t.Helper()
		for _, m := range got {
			for k, v := range m {
				if v != want {
					t.Fatalf("%s: %s gives %q, want %q (all: %v)", label, k, v, want, got)
				}
			}
		}
	}

	same("not built", "", listed())
	same("built", f.etag, read(f.data), listed())

	// The changes feed (what a sync client follows): note the cursor.
	_, cur, _, _ := mount.pull(0, "")
	mentions := func(cs []map[string]any) []string {
		var out []string
		for _, c := range cs {
			id := c["id"]
			if n, ok := c["node"].(map[string]any); ok {
				id = n["id"]
			}
			if c["folder_id"] != nil {
				id = c["folder_id"]
			}
			out = append(out, fmt.Sprint(c["op"], " ", id))
		}
		return out
	}

	// The source changes: the output is rebuilt with other bytes.
	next := bytes.Repeat([]byte("rebuilt "), 70_000)
	h.uploadWith(h.ok("GET", "/api/v1/resolve?path=/Library/Item/source", nil)["id"].(string), f.name, next,
		map[string]any{"conflict": "new_version", "mime": "application/octet-stream"}, "")
	if got := h.ok("GET", "/api/v1/nodes/"+src, nil)["node"].(map[string]any)["current_version"].(map[string]any)["size"]; got != float64(len(next)) {
		t.Fatalf("source version: size %v", got)
	}
	for k, v := range listed() {
		if v == f.etag {
			t.Fatalf("%s still gives the old ETag after the source changed", k)
		}
	}
	// The feed names the source file (a real node), never the generated
	// folder or file: a client re-lists the generated folders beside the
	// changed source's item itself (docs/mount.md).
	cs, cur, _, _ := mount.pull(cur, "")
	if findChange(cs, "upsert", src) == nil {
		t.Fatalf("source change not in the feed: %v", mentions(cs))
	}
	for _, c := range cs {
		if s := fmt.Sprint(c); strings.Contains(s, f.id) || strings.Contains(s, folder) {
			t.Fatalf("the feed mentions generated ids: %v", mentions(cs))
		}
	}
	nextTag := fmt.Sprintf(`"r-%x"`, sha256.Sum256(next))
	same("rebuilt", nextTag, read(next), listed())
	// A build completing writes nothing to the feed.
	if cs, _, _, _ := mount.pull(cur, ""); len(cs) != 0 {
		t.Fatalf("a build put entries in the feed: %v", mentions(cs))
	}
}
