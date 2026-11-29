package e2e

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"testing"
)

// davClient is a minimal WebDAV client, as Finder talks: HTTP Basic with a
// personal token as the password.
type davClient struct {
	e     *env
	token string
}

func (e *env) dav(token string) *davClient { return &davClient{e: e, token: token} }

// tokenFor makes a personal API token for c (the Tokens page does this).
func (c *client) tokenFor(name string, extra map[string]any) string {
	c.e.t.Helper()
	body := map[string]any{"name": name}
	for k, v := range extra {
		body[k] = v
	}
	return c.expect(201, "POST", "/api/v1/tokens", body)["token"].(string)
}

func (d *davClient) do(method, p string, body io.Reader, hdr map[string]string) (int, []byte, http.Header) {
	d.e.t.Helper()
	req, _ := http.NewRequestWithContext(d.e.ctx, method, d.e.ts.URL+p, body)
	if d.token != "" {
		req.SetBasicAuth("finder", d.token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := d.e.anon().http.Do(req)
	if err != nil {
		d.e.t.Fatalf("%s %s: %v", method, p, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func (d *davClient) expect(want int, method, p string, body io.Reader, hdr map[string]string) ([]byte, http.Header) {
	d.e.t.Helper()
	code, b, h := d.do(method, p, body, hdr)
	if code != want {
		d.e.t.Fatalf("%s %s: got %d, want %d: %s", method, p, code, want, b)
	}
	return b, h
}

// chunked hides a body's length, so the request goes out
// Transfer-Encoding: chunked with no Content-Length, as Finder sends it.
type chunked struct{ r io.Reader }

func (c chunked) Read(p []byte) (int, error) { return c.r.Read(p) }

type davProp struct {
	Name     string `xml:"displayname"`
	Length   string `xml:"getcontentlength"`
	ETag     string `xml:"getetag"`
	Modified string `xml:"getlastmodified"`
	Created  string `xml:"creationdate"`
	Type     struct {
		Collection *struct{} `xml:"collection"`
	} `xml:"resourcetype"`
	Locks []struct {
		Token string `xml:"locktoken>href"`
	} `xml:"lockdiscovery>activelock"`
}

type davItem struct {
	href string
	davProp
}

// propfind lists a path (Depth 1) by name; "" is the path itself.
func (d *davClient) propfind(p, depth string) map[string]davItem {
	d.e.t.Helper()
	b, _ := d.expect(207, "PROPFIND", p, strings.NewReader(`<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop>`+
		`<D:displayname/><D:getcontentlength/><D:getetag/><D:getlastmodified/><D:creationdate/><D:resourcetype/><D:lockdiscovery/>`+
		`<X:appledoubleheader xmlns:X="http://www.apple.com/webdav_fs/props/"/></D:prop></D:propfind>`), map[string]string{"Depth": depth})
	var ms struct {
		Responses []struct {
			Href     string `xml:"href"`
			Propstat []struct {
				Prop   davProp `xml:"prop"`
				Status string  `xml:"status"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(b, &ms); err != nil {
		d.e.t.Fatalf("PROPFIND %s: %v\n%s", p, err, b)
	}
	self, _ := url.PathUnescape(strings.TrimSuffix(p, "/"))
	out := map[string]davItem{}
	for _, r := range ms.Responses {
		it := davItem{href: r.Href}
		for _, ps := range r.Propstat {
			if strings.Contains(ps.Status, "200") {
				it.davProp = ps.Prop
			}
		}
		h, _ := url.PathUnescape(strings.TrimSuffix(r.Href, "/"))
		if h == self {
			out[""] = it
			continue
		}
		out[path.Base(h)] = it
	}
	return out
}

func davNames(m map[string]davItem) []string {
	var out []string
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	return out
}

func TestWebDAV(t *testing.T) {
	e := setup(t, "")
	h, ch, br, guest := e.as(admin), e.as(member), e.as(member2), e.as(contractor)
	root := ch.root()
	proj := ch.mkdir(root, "Project")
	ch.upload(proj, "a.txt", "text/plain", []byte("alpha"))
	secret := ch.mkdir(proj, "Secret")
	ch.upload(secret, "c.txt", "text/plain", []byte("charlie"))
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	inside := ch.mkdir(secret, "For Ben")
	ch.ok("POST", "/api/v1/nodes/"+inside+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
	ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
	shared := ch.mkdir(root, "Guest corner")
	ch.upload(shared, "brief.txt", "text/plain", []byte("for casey"))
	ch.ok("POST", "/api/v1/nodes/"+shared+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})

	d := e.dav(ch.tokenFor("Finder", nil))
	db := e.dav(br.tokenFor("Finder", nil))
	dh := e.dav(h.tokenFor("Finder", nil))

	// Auth: Basic with a token; anything else is 401 with a Basic challenge.
	for _, bad := range []*davClient{e.dav(""), e.dav("odt_not-a-real-token"), e.dav("hunter2")} {
		code, _, hd := bad.do("PROPFIND", "/dav/", nil, map[string]string{"Depth": "0"})
		if code != 401 || !strings.HasPrefix(hd.Get("WWW-Authenticate"), "Basic ") {
			t.Fatalf("bad credentials: %d %q", code, hd.Get("WWW-Authenticate"))
		}
	}
	_, hd := e.dav("").expect(200, "OPTIONS", "/dav/", nil, nil)
	if hd.Get("DAV") != "1, 2" || !strings.Contains(hd.Get("Allow"), "LOCK") {
		t.Fatalf("OPTIONS: %v", hd)
	}
	d.expect(403, "PROPFIND", "/dav/", nil, map[string]string{"Depth": "infinity"})

	// Listing follows the person's own access, as the mount manifest does.
	top := d.propfind("/dav/", "1")
	if _, ok := top["Project"]; !ok || top["Project"].Type.Collection == nil || top[""].Type.Collection == nil {
		t.Fatalf("top: %v", top)
	}
	if got := davNames(d.propfind("/dav/Project/", "1")); len(got) != 2 || !contains(got, "a.txt") || !contains(got, "Secret") {
		t.Fatalf("owner's Project: %v", got)
	}
	a := d.propfind("/dav/Project/a.txt", "0")[""]
	if a.Length != "5" || !strings.HasPrefix(a.ETag, `"v-`) || a.Modified == "" || a.Created == "" || a.Name != "a.txt" {
		t.Fatalf("a.txt props: %+v", a)
	}
	if got := davNames(db.propfind("/dav/Project/", "1")); len(got) != 1 || got[0] != "a.txt" {
		t.Fatalf("Ben sees the restricted folder: %v", got)
	}
	db.expect(404, "PROPFIND", "/dav/Project/Secret/", nil, map[string]string{"Depth": "0"})
	db.expect(404, "GET", "/dav/Project/Secret/c.txt", nil, nil)
	if _, ok := db.propfind("/dav/", "1")["Shared with me"]; !ok {
		t.Fatal("Ben's grant inside the restricted folder isn't under Shared with me")
	}
	if got := davNames(db.propfind("/dav/Shared%20with%20me/", "1")); len(got) != 1 || got[0] != "For Ben" {
		t.Fatalf("Shared with me: %v", got)
	}
	db.expect(201, "PUT", "/dav/Shared%20with%20me/For%20Ben/note.txt", strings.NewReader("hi"), nil)
	// An admin's override of restricted areas is web-only: never listed here.
	if got := davNames(dh.propfind("/dav/Project/", "1")); contains(got, "Secret") {
		t.Fatalf("admin override listed over WebDAV: %v", got)
	}
	dh.expect(404, "PROPFIND", "/dav/Project/Secret/", nil, map[string]string{"Depth": "0"})
	// Guests: the items shared with them are the top level.
	h.ok("PATCH", "/api/v1/admin/users/"+guest.user["id"].(string), map[string]any{"capabilities": map[string]bool{"mount": true, "api_access": true}})
	dg := e.dav(guest.tokenFor("Finder", nil))
	if got := davNames(dg.propfind("/dav/", "1")); len(got) != 1 || got[0] != "Guest corner" {
		t.Fatalf("guest top: %v", got)
	}
	if b, _ := dg.expect(200, "GET", "/dav/Guest%20corner/brief.txt", nil, nil); string(b) != "for casey" {
		t.Fatalf("guest read: %q", b)
	}
	dg.expect(403, "PUT", "/dav/Guest%20corner/x.txt", strings.NewReader("x"), nil)
	// A read-only token reads but never writes.
	ro := e.dav(ch.tokenFor("RO", map[string]any{"read_only": true}))
	ro.propfind("/dav/Project/", "1")
	ro.expect(403, "PUT", "/dav/Project/ro.txt", strings.NewReader("x"), nil)
	ro.expect(403, "LOCK", "/dav/Project/a.txt", strings.NewReader(lockBody), nil)

	// PUT, chunked with no length (multipart: three 16 MiB parts), then
	// again over it: a new version. If-Match guards a conditional save.
	big := randomBytes(40 << 20)
	req, _ := http.NewRequestWithContext(e.ctx, "PUT", e.ts.URL+"/dav/Project/big.bin", chunked{bytes.NewReader(big)})
	req.SetBasicAuth("finder", d.token)
	resp, err := e.anon().http.Do(req)
	if err != nil || resp.StatusCode != 201 || resp.Header.Get("ETag") == "" {
		t.Fatalf("chunked PUT: %v %v", err, resp)
	}
	resp.Body.Close()
	v1 := resp.Header.Get("ETag")
	bigNode := ch.ok("GET", "/api/v1/resolve?path=/Project/big.bin", nil)
	if bigNode["size"].(float64) != float64(len(big)) {
		t.Fatalf("stored size: %v", bigNode["size"])
	}
	if got := ch.fetch("/api/v1/nodes/" + bigNode["id"].(string) + "/content"); !bytes.Equal(got, big) {
		t.Fatal("chunked PUT bytes differ")
	}
	_, hd = d.expect(204, "PUT", "/dav/Project/big.bin", chunked{strings.NewReader("small now")}, map[string]string{"If-Match": v1})
	d.expect(412, "PUT", "/dav/Project/big.bin", strings.NewReader("stale"), map[string]string{"If-Match": v1})
	d.expect(412, "PUT", "/dav/Project/big.bin", strings.NewReader("x"), map[string]string{"If-None-Match": "*"})
	if vs := list(ch.ok("GET", "/api/v1/nodes/"+bigNode["id"].(string)+"/versions", nil)["items"]); len(vs) != 2 || hd.Get("ETag") == v1 {
		t.Fatalf("versions after PUT over: %v", vs)
	}
	// Finder's "create empty, then PUT the bytes" makes one version, not two.
	d.expect(201, "PUT", "/dav/Project/finder.txt", strings.NewReader(""), nil)
	d.expect(204, "PUT", "/dav/Project/finder.txt", chunked{strings.NewReader("real bytes")}, map[string]string{"X-Expected-Entity-Length": "10"})
	fid := ch.ok("GET", "/api/v1/resolve?path=/Project/finder.txt", nil)["id"].(string)
	if vs := list(ch.ok("GET", "/api/v1/nodes/"+fid+"/versions", nil)["items"]); len(vs) != 1 || vs[0]["size"].(float64) != 10 {
		t.Fatalf("placeholder versions: %v", vs)
	}

	// Range reads through the download path; the ETag revalidates.
	b, hd := d.expect(206, "GET", "/dav/Project/a.txt", nil, map[string]string{"Range": "bytes=1-3"})
	if string(b) != "lph" || hd.Get("Content-Range") != "bytes 1-3/5" || hd.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("range: %q %v", b, hd)
	}
	d.expect(304, "GET", "/dav/Project/a.txt", nil, map[string]string{"If-None-Match": hd.Get("ETag")})
	if _, hd := d.expect(200, "HEAD", "/dav/Project/a.txt", nil, nil); hd.Get("Content-Length") != "5" {
		t.Fatalf("HEAD: %v", hd)
	}
	d.expect(405, "GET", "/dav/Project/", nil, nil)

	// Names: macOS sends NFD; the drive stores NFC and finds either.
	d.expect(201, "PUT", "/dav/Project/Caf%C3%A9.txt", strings.NewReader("nfc"), nil)
	if b, _ := d.expect(200, "GET", "/dav/Project/Cafe%CC%81.txt", nil, nil); string(b) != "nfc" {
		t.Fatalf("NFD lookup: %q", b)
	}
	d.expect(204, "PUT", "/dav/Project/Cafe%CC%81.txt", strings.NewReader("nfd"), nil)
	if n := ch.ok("GET", "/api/v1/resolve?path=/Project/Café.txt", nil); n["name"] != "Café.txt" {
		t.Fatalf("stored name: %v", n["name"])
	}

	// MKCOL, MOVE (rename + move), DELETE to the trash.
	d.expect(201, "MKCOL", "/dav/Project/New", nil, nil)
	d.expect(405, "MKCOL", "/dav/Project/New", nil, nil)
	d.expect(409, "MKCOL", "/dav/Project/Nope/Deeper", nil, nil)
	d.expect(201, "MOVE", "/dav/Project/a.txt", nil, map[string]string{"Destination": e.ts.URL + "/dav/Project/New/b.txt"})
	d.expect(404, "GET", "/dav/Project/a.txt", nil, nil)
	if b, _ := d.expect(200, "GET", "/dav/Project/New/b.txt", nil, nil); string(b) != "alpha" {
		t.Fatalf("moved bytes: %q", b)
	}
	d.expect(201, "COPY", "/dav/Project/New/b.txt", nil, map[string]string{"Destination": "/dav/Project/b-copy.txt"})
	d.expect(412, "COPY", "/dav/Project/New/b.txt", nil, map[string]string{"Destination": "/dav/Project/b-copy.txt", "Overwrite": "F"})
	// Saving over a file by renaming a temporary one keeps its history.
	d.expect(201, "PUT", "/dav/Project/b.tmp", strings.NewReader("beta 2"), nil)
	d.expect(204, "MOVE", "/dav/Project/b.tmp", nil, map[string]string{"Destination": "/dav/Project/b-copy.txt"})
	copyID := ch.ok("GET", "/api/v1/resolve?path=/Project/b-copy.txt", nil)["id"].(string)
	if vs := list(ch.ok("GET", "/api/v1/nodes/"+copyID+"/versions", nil)["items"]); len(vs) != 2 {
		t.Fatalf("save-over-by-rename versions: %v", vs)
	}
	d.expect(204, "DELETE", "/dav/Project/New", nil, nil)
	d.expect(404, "PROPFIND", "/dav/Project/New/", nil, map[string]string{"Depth": "0"})
	if got := names(ch.ok("GET", "/api/v1/trash", nil)); !contains(got, "New") {
		t.Fatalf("DELETE didn't go to the trash: %v", got)
	}

	// LOCK / UNLOCK. Another person's lock keeps their changes off (423);
	// one's own lock doesn't get in the way.
	b, hd = d.expect(200, "LOCK", "/dav/Project/b-copy.txt", strings.NewReader(lockBody), map[string]string{"Timeout": "Second-600", "Depth": "0"})
	tok := hd.Get("Lock-Token")
	if !strings.HasPrefix(tok, "<opaquelocktoken:") || !strings.Contains(string(b), "activelock") {
		t.Fatalf("LOCK: %q %s", tok, b)
	}
	db.expect(201, "PUT", "/dav/Project/ben.txt", strings.NewReader("hello"), nil)
	db.expect(423, "PUT", "/dav/Project/b-copy.txt", strings.NewReader("mine now"), nil)
	db.expect(423, "LOCK", "/dav/Project/b-copy.txt", strings.NewReader(lockBody), nil)
	db.expect(423, "DELETE", "/dav/Project/b-copy.txt", nil, nil)
	d.expect(204, "PUT", "/dav/Project/b-copy.txt", strings.NewReader("still mine"), map[string]string{"If": "(" + tok + ")"})
	if locks := d.propfind("/dav/Project/b-copy.txt", "0")[""].Locks; len(locks) != 1 || "<"+locks[0].Token+">" != tok {
		t.Fatalf("lockdiscovery: %v", locks)
	}
	d.expect(200, "LOCK", "/dav/Project/b-copy.txt", nil, map[string]string{"If": "(" + tok + ")", "Timeout": "Second-60"})
	d.expect(204, "UNLOCK", "/dav/Project/b-copy.txt", nil, map[string]string{"Lock-Token": tok})
	d.expect(409, "UNLOCK", "/dav/Project/b-copy.txt", nil, map[string]string{"Lock-Token": tok})
	db.expect(204, "PUT", "/dav/Project/b-copy.txt", strings.NewReader("ben's"), nil)
	// A lock taken through a shortcut holds the file itself.
	links := ch.mkdir(root, "Links")
	ch.expect(201, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": copyID, "name": "Via.txt"})
	_, hd = d.expect(200, "LOCK", "/dav/Links/Via.txt", strings.NewReader(lockBody), map[string]string{"Depth": "0"})
	db.expect(423, "PUT", "/dav/Project/b-copy.txt", strings.NewReader("around the shortcut"), nil)
	d.expect(204, "UNLOCK", "/dav/Links/Via.txt", nil, map[string]string{"Lock-Token": hd.Get("Lock-Token")})
	// A deep lock holds a whole folder against everyone, so adding files
	// there isn't enough to take one.
	drop := ch.mkdir(root, "Drop")
	ch.ok("POST", "/api/v1/nodes/"+drop+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "contributor"})
	dg.expect(403, "LOCK", "/dav/Drop/", strings.NewReader(lockBody), map[string]string{"Depth": "infinity"})
	_, hd = dg.expect(200, "LOCK", "/dav/Drop/", strings.NewReader(lockBody), map[string]string{"Depth": "0"})
	dg.expect(204, "UNLOCK", "/dav/Drop/", nil, map[string]string{"Lock-Token": hd.Get("Lock-Token")})
	// LOCK on a new name creates the file empty, as Finder expects.
	d.expect(201, "LOCK", "/dav/Project/locked-new.txt", strings.NewReader(lockBody), nil)
	if l := d.propfind("/dav/Project/locked-new.txt", "0")[""]; l.Length != "0" {
		t.Fatalf("lock-created file: %+v", l)
	}

	// macOS bookkeeping is accepted and dropped: never stored or listed.
	for _, p := range []string{"/dav/Project/._b-copy.txt", "/dav/Project/.DS_Store", "/dav/._.", "/dav/.Spotlight-V100/Store-V2/x"} {
		d.expect(201, "PUT", p, strings.NewReader("\x00\x05\x16\x07appledouble"), nil)
		d.expect(404, "GET", p, nil, nil)
		d.expect(404, "PROPFIND", p, nil, map[string]string{"Depth": "0"})
		d.expect(200, "LOCK", p, strings.NewReader(lockBody), nil)
		d.expect(204, "DELETE", p, nil, nil)
	}
	d.expect(201, "MKCOL", "/dav/.Trashes", nil, nil)
	if got := davNames(d.propfind("/dav/Project/", "1")); contains(got, "._b-copy.txt") || contains(got, ".DS_Store") {
		t.Fatalf("noise listed: %v", got)
	}
	var stored int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM nodes WHERE name LIKE '.\_%' OR name IN ('.DS_Store', '.Spotlight-V100', '.Trashes')`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("noise stored: %d %v", stored, err)
	}

	// Governance: a full quota is 507; a legal hold is 423.
	h.ok("PUT", "/api/v1/admin/folders/"+proj+"/quota", map[string]any{"bytes": 50 << 20})
	d.expect(507, "PUT", "/dav/Project/too-big.bin", bytes.NewReader(randomBytes(20<<20)), nil)
	d.expect(507, "PUT", "/dav/Project/too-big.bin", chunked{bytes.NewReader(randomBytes(20 << 20))}, nil)
	if code, _, _ := d.do("GET", "/dav/Project/too-big.bin", nil, nil); code != 404 {
		t.Fatalf("a refused save left a file: %d", code)
	}
	h.ok("PUT", "/api/v1/admin/folders/"+proj+"/quota", map[string]any{"bytes": nil})
	h.expect(201, "POST", "/api/v1/admin/holds", map[string]any{"node_id": proj, "reason": "litigation"})
	d.expect(423, "DELETE", "/dav/Project/b-copy.txt", nil, nil)
	d.expect(204, "PUT", "/dav/Project/b-copy.txt", strings.NewReader("versions are fine under a hold"), nil)
	// Save-by-rename can't trash the temporary file under a hold, so it is
	// refused before the original is touched.
	before := len(list(ch.ok("GET", "/api/v1/nodes/"+copyID+"/versions", nil)["items"]))
	d.expect(201, "PUT", "/dav/Project/b3.tmp", strings.NewReader("beta 3"), nil)
	d.expect(423, "MOVE", "/dav/Project/b3.tmp", nil, map[string]string{"Destination": "/dav/Project/b-copy.txt"})
	if after := len(list(ch.ok("GET", "/api/v1/nodes/"+copyID+"/versions", nil)["items"])); after != before {
		t.Fatalf("a refused MOVE changed the destination: %d versions, was %d", after, before)
	}

	// Audit: changes through WebDAV are the usual events, channel "dav".
	acts := list(ch.ok("GET", "/api/v1/nodes/"+copyID+"/activity", nil)["items"])
	var davEvents int
	for _, ev := range acts {
		if ev["channel"] == "dav" {
			davEvents++
		}
	}
	if davEvents == 0 {
		t.Fatalf("no dav events: %v", acts)
	}
}

const lockBody = `<?xml version="1.0" encoding="utf-8"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope>` +
	`<D:locktype><D:write/></D:locktype><D:owner><D:href>http://www.apple.com/webdav_fs/</D:href></D:owner></D:lockinfo>`
