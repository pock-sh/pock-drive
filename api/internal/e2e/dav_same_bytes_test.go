package e2e

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
)

// Copying a folder again over WebDAV (Explorer's "Replace") sends every
// file again. A file whose bytes are already the current version must not
// become another identical version: the PUT succeeds and nothing changes.
func TestWebDAVSameBytesIsNoOp(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	ch.mkdir(ch.root(), "Project")
	d := e.dav(ch.tokenFor("Explorer", nil))
	big := bytes.Repeat([]byte("0123456789abcdef"), (17<<20)/16) // over one part: the multipart path

	versions := func(p string) int {
		id := ch.ok("GET", "/api/v1/resolve?path="+url.QueryEscape(strings.TrimPrefix(p, "/dav")), nil)["id"].(string)
		return len(list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"]))
	}
	for _, c := range []struct {
		name string
		body []byte
	}{{"small.txt", []byte("alpha")}, {"big.bin", big}} {
		p := "/dav/Project/" + c.name
		d.expect(201, "PUT", p, bytes.NewReader(c.body), nil)
		etag := d.propfind(p, "0")[""].ETag
		d.expect(204, "PUT", p, bytes.NewReader(c.body), nil)
		if got := versions(p); got != 1 {
			t.Fatalf("%s: the same bytes again made %d versions, want 1", c.name, got)
		}
		if again := d.propfind(p, "0")[""].ETag; again != etag {
			t.Fatalf("%s: ETag changed on an identical PUT: %s -> %s", c.name, etag, again)
		}
		// Different bytes are still a new version.
		d.expect(204, "PUT", p, strings.NewReader("changed"), nil)
		if got := versions(p); got != 2 {
			t.Fatalf("%s: a changed file made %d versions, want 2", c.name, got)
		}
	}
}
