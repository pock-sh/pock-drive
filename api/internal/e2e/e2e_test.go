package e2e

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pgvector/pgvector-go"
)

const (
	admin      = "harrison@pock.example"
	member     = "carl@pock.example"
	member2    = "ben@pock.example"
	contractor = "contractor@example.com"
)

func TestSessionsAndCSRF(t *testing.T) {
	e := setup(t, "")
	anon := e.anon()
	anon.expect(401, "GET", "/api/v1/me", nil)
	cfg := anon.ok("GET", "/api/v1/config", nil)
	if cfg["auth_mode"] != "dev" {
		t.Fatalf("config: %v", cfg)
	}

	c := e.as(member)
	me := c.ok("GET", "/api/v1/me", nil)
	if me["user"].(map[string]any)["email"] != member || me["root_id"] == "" {
		t.Fatalf("me: %v", me)
	}
	// Cookie writes without the CSRF header are refused.
	c.csrf = false
	c.expect(403, "POST", "/api/v1/nodes/"+c.root()+"/folders", map[string]any{"name": "x"})
	c.csrf = true
	c.ok("POST", "/api/v1/logout", nil)
	c.expect(401, "GET", "/api/v1/me", nil)
}

func TestFoldersFilesAndTrash(t *testing.T) {
	e := setup(t, "")
	c := e.as(member)
	root := c.root()
	proj := c.mkdir(root, "Projects")
	c.expect(409, "POST", "/api/v1/nodes/"+root+"/folders", map[string]any{"name": "Projects"})
	renamed := c.expect(201, "POST", "/api/v1/nodes/"+root+"/folders", map[string]any{"name": "Projects", "conflict": "rename"})
	if renamed["name"] != "Projects (1)" {
		t.Fatalf("rename conflict: %v", renamed["name"])
	}

	body := []byte("Timber cladding schedule for level 3.\n")
	f := c.upload(proj, "notes.txt", "text/plain", body)
	if f["kind"] != "file" || f["size"].(float64) != float64(len(body)) {
		t.Fatalf("uploaded node: %v", f)
	}
	id := f["id"].(string)
	if got := c.fetch("/api/v1/nodes/" + id + "/content"); !bytes.Equal(got, body) {
		t.Fatalf("download mismatch: %q", got)
	}
	// New version through conflict=new_version.
	t2 := c.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "notes.txt", "size": 3, "mime": "text/plain", "conflict": "new_version"})
	putParts(t, t2, []byte("v2!"))
	c.ok("POST", "/api/v1/uploads/"+t2["upload_id"].(string)+"/complete", map[string]any{})
	vs := c.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)
	if n := len(list(vs["items"])); n != 2 {
		t.Fatalf("versions: %d", n)
	}
	if got := c.fetch("/api/v1/nodes/" + id + "/content"); string(got) != "v2!" {
		t.Fatalf("current version content: %q", got)
	}

	// Path + rename + move.
	sub := c.mkdir(proj, "Sub")
	c.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "schedule.txt", "parent_id": sub})
	got := c.ok("GET", "/api/v1/nodes/"+id, nil)
	path := list(got["path"])
	if len(path) != 3 || path[2]["name"] != "Sub" {
		t.Fatalf("path after move: %v", path)
	}
	if r := c.ok("GET", "/api/v1/resolve?path=/Projects/Sub/schedule.txt", nil); r["id"] != id {
		t.Fatalf("resolve by path: %v", r)
	}

	// Trash the parent: the file goes with it; restore brings both back.
	c.expect(204, "DELETE", "/api/v1/nodes/"+proj, nil)
	c.expect(404, "GET", "/api/v1/nodes/"+id, nil)
	tr := c.ok("GET", "/api/v1/trash", nil)
	if !contains(names(tr), "Projects") {
		t.Fatalf("trash: %v", names(tr))
	}
	c.ok("POST", "/api/v1/nodes/"+proj+"/restore", nil)
	c.ok("GET", "/api/v1/nodes/"+id, nil)

	// Large file: multipart straight to S3.
	big := bytes.Repeat([]byte("0123456789abcdef"), (33<<20)/16+7)
	fb := c.upload(proj, "big.bin", "application/octet-stream", big)
	if fb["size"].(float64) != float64(len(big)) {
		t.Fatalf("multipart size: %v", fb["size"])
	}

	// Permanent delete.
	c.expect(204, "DELETE", "/api/v1/nodes/"+sub, nil)
	c.expect(204, "DELETE", "/api/v1/trash/"+sub, nil)
	c.expect(404, "POST", "/api/v1/nodes/"+sub+"/restore", nil)

	// Activity shows the history.
	act := c.ok("GET", "/api/v1/nodes/"+proj+"/activity", nil)
	if len(list(act["items"])) == 0 {
		t.Fatal("no activity on folder")
	}
}

func TestPermissions(t *testing.T) {
	e := setup(t, "")
	h, ch, br, guest := e.as(admin), e.as(member), e.as(member2), e.as(contractor)
	root := h.root()

	// All staff contribute at the top level; guests see nothing there.
	shared := ch.mkdir(root, "Shared work")
	if !contains(names(br.ok("GET", "/api/v1/nodes/"+root+"/children", nil)), "Shared work") {
		t.Fatal("member can't see a top-level folder")
	}
	guest.expect(404, "GET", "/api/v1/nodes/"+root+"/children", nil)
	guest.expect(404, "GET", "/api/v1/nodes/"+shared, nil)

	// Contributors can't rename someone else's folder; the creator (manager) can.
	br.expect(403, "PATCH", "/api/v1/nodes/"+shared, map[string]any{"name": "mine now"})

	// A restricted folder stops inheritance.
	hr := h.mkdir(root, "HR")
	h.ok("PATCH", "/api/v1/nodes/"+hr, map[string]any{"restricted": true})
	ch.expect(404, "GET", "/api/v1/nodes/"+hr, nil)
	if contains(names(ch.ok("GET", "/api/v1/nodes/"+root+"/children", nil)), "HR") {
		t.Fatal("restricted folder listed to a member without a grant")
	}
	g := h.ok("POST", "/api/v1/nodes/"+hr+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "viewer"})
	n := ch.ok("GET", "/api/v1/nodes/"+hr, nil)["node"].(map[string]any)
	if n["role"] != "viewer" || n["can"].(map[string]any)["upload"] == true {
		t.Fatalf("viewer grant: %v", n)
	}
	h.expect(204, "DELETE", "/api/v1/grants/"+g["id"].(string), nil)
	ch.expect(404, "GET", "/api/v1/nodes/"+hr, nil)

	// Groups.
	grp := h.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Design"})
	h.expect(204, "POST", "/api/v1/admin/groups/"+grp["id"].(string)+"/members", map[string]any{"user_id": br.user["id"]})
	h.ok("POST", "/api/v1/nodes/"+hr+"/grants", map[string]any{"principal_type": "group", "principal_id": grp["id"], "role": "editor"})
	if br.ok("GET", "/api/v1/nodes/"+hr, nil)["node"].(map[string]any)["role"] != "editor" {
		t.Fatal("group grant not effective")
	}
	ch.expect(403, "GET", "/api/v1/admin/users", nil)

	// Guests: invited onto one folder, capped at editor, found under Shared.
	client := ch.mkdir(shared, "Client X")
	ch.ok("POST", "/api/v1/nodes/"+client+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "manager"})
	gn := guest.ok("GET", "/api/v1/nodes/"+client, nil)
	node := gn["node"].(map[string]any)
	if node["role"] != "editor" || node["can"].(map[string]any)["share"] == true {
		t.Fatalf("guest cap: %v", node)
	}
	for _, p := range list(gn["path"]) {
		if p["id"] != nil && p["id"] != client {
			t.Fatalf("guest path leaks a parent: %v", gn["path"])
		}
	}
	if !contains(names(guest.ok("GET", "/api/v1/shared", nil)), "Client X") {
		t.Fatal("guest's shared view is missing the folder")
	}
	guest.upload(client, "markup.pdf", "application/pdf", []byte("%PDF-1.4 fake"))
	guest.expect(403, "POST", "/api/v1/nodes/"+client+"/links", map[string]any{"mode": "download"})
	if p := guest.ok("GET", "/api/v1/principals?q=chr", nil); len(list(p["users"])) != 0 {
		t.Fatal("guest can enumerate people")
	}

	// Admins can act anywhere; inside a restricted area it is audited as an override.
	h.ok("PATCH", "/api/v1/nodes/"+client, map[string]any{"restricted": true})
	h.ok("POST", "/api/v1/nodes/"+client+"/folders", map[string]any{"name": "admin was here"})
	ev := h.ok("GET", "/api/v1/admin/events?node_id="+client, nil)
	if len(list(ev["items"])) == 0 {
		t.Fatal("no audit events")
	}
}

func TestShareLinks(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	anon := e.anon()
	root := ch.root()
	dir := ch.mkdir(root, "Deliverables")
	f := ch.upload(dir, "report.txt", "text/plain", []byte("final report"))

	l := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "download", "password": "hunter22"})
	tok := l["url"].(string)[strings.LastIndex(l["url"].(string), "/s/")+3:]
	base := "/api/public/links/" + tok
	if r := anon.ok("GET", base, nil); r["requires_password"] != true || r["node"] != nil {
		t.Fatalf("locked link leaks: %v", r)
	}
	anon.expect(401, "GET", base+"/children", nil)
	anon.expect(403, "POST", base+"/unlock", map[string]any{"password": "nope"})
	anon.expect(204, "POST", base+"/unlock", map[string]any{"password": "hunter22"})
	// Whether downloads are counted against a limit (never the numbers).
	if r := anon.ok("GET", base, nil); r["uses_limited"] != false {
		t.Fatalf("unlimited link: uses_limited %v", r["uses_limited"])
	}
	capped := ch.expect(201, "POST", "/api/v1/nodes/"+f["id"].(string)+"/links", map[string]any{"mode": "download", "max_uses": 2})
	cappedURL := capped["url"].(string)
	if r := anon.ok("GET", "/api/public/links/"+cappedURL[strings.LastIndex(cappedURL, "/s/")+3:], nil); r["uses_limited"] != true || r["max_uses"] != nil || r["uses"] != nil {
		t.Fatalf("limited link: %v", r)
	}
	kids := anon.ok("GET", base+"/children", nil)
	if !contains(names(kids), "report.txt") {
		t.Fatalf("link listing: %v", kids)
	}
	if got := anon.fetch(base + "/content?node_id=" + f["id"].(string)); string(got) != "final report" {
		t.Fatalf("link download: %q", got)
	}

	// Upload link: outsiders drop files in; names never collide.
	inbox := ch.mkdir(root, "Inbox")
	ul := ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "upload"})
	ub := "/api/public/links/" + ul["url"].(string)[strings.LastIndex(ul["url"].(string), "/s/")+3:]
	for i := 0; i < 2; i++ {
		tk := anon.expect(201, "POST", ub+"/uploads", map[string]any{"name": "photo.jpg", "size": 4, "mime": "image/jpeg"})
		putParts(t, tk, []byte("jpeg"))
		anon.ok("POST", ub+"/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
	}
	got := names(ch.ok("GET", "/api/v1/nodes/"+inbox+"/children", nil))
	if !contains(got, "photo.jpg") || !contains(got, "photo (1).jpg") {
		t.Fatalf("upload link results: %v", got)
	}
	anon.expect(403, "GET", ub+"/children", nil)

	// Restricting a subfolder stops the link reaching into it.
	private := ch.mkdir(dir, "private")
	ch.ok("PATCH", "/api/v1/nodes/"+private, map[string]any{"restricted": true})
	anon.expect(404, "GET", base+"/children?folder_id="+private, nil)

	// Revoke kills it.
	ch.expect(204, "DELETE", "/api/v1/links/"+l["id"].(string), nil)
	anon.expect(404, "GET", base, nil)

	// Links die with their creator's access.
	l2 := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "view"})
	b2 := "/api/public/links/" + l2["url"].(string)[strings.LastIndex(l2["url"].(string), "/s/")+3:]
	anon.ok("GET", b2, nil)
	h := e.as(admin)
	h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{
		"public_links": false, "upload_links": false, "api_access": true, "webhooks": true, "mount": true}})
	anon.expect(404, "GET", b2, nil)
}

func TestTokensAndMCP(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	work := ch.mkdir(root, "Agent work")
	other := ch.mkdir(root, "Elsewhere")

	ro := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "reader", "read_only": true})
	rc := ch.withToken(ro["token"].(string))
	rc.ok("GET", "/api/v1/nodes/"+root+"/children", nil)
	rc.expect(403, "POST", "/api/v1/nodes/"+root+"/folders", map[string]any{"name": "nope"})
	rc.expect(403, "POST", "/api/v1/tokens", map[string]any{"name": "escalate"})

	scoped := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent", "read_only": false, "root_node_id": work})
	sc := ch.withToken(scoped["token"].(string))
	sc.expect(404, "GET", "/api/v1/nodes/"+other, nil)
	sc.ok("GET", "/api/v1/nodes/"+work, nil)

	// MCP over streamable HTTP with the scoped token.
	cl := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	httpc := &http.Client{Transport: &bearer{tok: scoped["token"].(string), rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := cl.Connect(e.ctx, &mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(e.ctx, nil)
	if err != nil || len(tools.Tools) != 19 {
		t.Fatalf("tools: %v %v", err, tools)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	for _, n := range []string{"list_tags", "tag_items", "suggest_tags"} {
		if !names[n] {
			t.Fatalf("tool %s not registered", n)
		}
	}
	// Tools behind a switch: notifications are off here, so their two tools
	// aren't listed and can't be called; on, both are listed.
	notifyTools := []string{"my_notifications", "mark_notifications_read"}
	for _, n := range notifyTools {
		if names[n] {
			t.Fatalf("tool %s listed with notifications off", n)
		}
		if _, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: n, Arguments: map[string]any{}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("%s with notifications off: %v", n, err)
		}
	}
	e.svc.Notifications = true
	on, err := sess.ListTools(e.ctx, nil)
	if err != nil || len(on.Tools) != 21 {
		t.Fatalf("tools with notifications on: %v %v", err, on)
	}
	onNames := map[string]bool{}
	for _, tl := range on.Tools {
		onNames[tl.Name] = true
	}
	for _, n := range notifyTools {
		if !onNames[n] {
			t.Fatalf("tool %s not listed with notifications on", n)
		}
	}
	e.svc.Notifications = false
	call := func(name string, args map[string]any) (string, bool) {
		res, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	if out, isErr := call("write_text_file", map[string]any{"name": "summary.md", "content": "# Summary\nAll good."}); isErr || !strings.Contains(out, "summary.md") {
		t.Fatalf("write_text_file: %s", out)
	}
	out, _ := call("list_folder", nil)
	if !strings.Contains(out, "summary.md") {
		t.Fatalf("list_folder at token root: %s", out)
	}
	if out, isErr := call("get_item", map[string]any{"id": other}); !isErr {
		t.Fatalf("scoped token read outside its root: %s", out)
	}
	if out, isErr := call("create_folder", map[string]any{"name": "drafts"}); isErr {
		t.Fatalf("create_folder: %s", out)
	}
	if out, isErr := call("set_location", map[string]any{"id": work, "lat": -33.8688, "lon": 151.1956, "label": "Pyrmont"}); isErr || !strings.Contains(out, `"label": "Pyrmont"`) {
		t.Fatalf("set_location: %s", out)
	}
	if out, isErr := call("set_location", map[string]any{"id": work, "clear": true}); isErr || strings.Contains(out, "Pyrmont") {
		t.Fatalf("set_location clear: %s", out)
	}
	// The file was written under the person's name, via mcp.
	act := ch.ok("GET", "/api/v1/nodes/"+work+"/activity", nil)
	found := false
	for _, ev := range list(act["items"]) {
		if ev["type"] == "file.created" && ev["channel"] == "mcp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("mcp write not attributed: %v", act["items"])
	}
	// Bad tokens are refused.
	bad := &http.Client{Transport: &bearer{tok: "odt_nope", rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	if _, err := mcp.NewClient(&mcp.Implementation{Name: "x", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: bad}, nil); err == nil {
		t.Fatal("mcp accepted a bad token")
	}
	// Revoked tokens stop working.
	ch.expect(204, "DELETE", "/api/v1/tokens/"+ro["id"].(string), nil)
	rc.expect(401, "GET", "/api/v1/me", nil)
}

type bearer struct {
	tok string
	rt  http.RoundTripper
}

func (b *bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return b.rt.RoundTrip(r)
}

func TestSearch(t *testing.T) {
	// A stub embedder: every input maps to the same unit vector, so any
	// chunk stored with that vector is a perfect semantic match.
	unit := make([]float32, 768)
	unit[0] = 1
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []any `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i := range in.Input {
			data = append(data, map[string]any{"index": i, "embedding": unit})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch, guest := e.as(member), e.as(contractor)
	root := ch.root()
	dir := ch.mkdir(root, "Facades")
	f := ch.upload(dir, "spec.txt", "text/plain", []byte("x"))
	pic := ch.upload(dir, "IMG_0042.jpg", "image/jpeg", []byte("jpeg"))
	// Index them the way the worker would.
	_, err := e.pool.Exec(e.ctx, `INSERT INTO chunks (node_id, version_id, ordinal, modality, content, locator)
		SELECT id, current_version_id, 0, 'text', 'The facade uses vertical timber cladding with black steel flashings.', '{"page": 3}' FROM nodes WHERE id = $1`, f["id"])
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.pool.Exec(e.ctx, `INSERT INTO chunks (node_id, version_id, ordinal, modality, content, embedding)
		SELECT id, current_version_id, 0, 'image', '', $2 FROM nodes WHERE id = $1`, pic["id"], pgvector.NewVector(unit))
	if err != nil {
		t.Fatal(err)
	}
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	res := ch.ok("GET", "/api/v1/search?q=timber+cladding", nil)
	hits := list(res["items"])
	if res["semantic"] != true || len(hits) < 2 {
		t.Fatalf("search: %v", res)
	}
	if hits[0]["node"].(map[string]any)["name"] != "spec.txt" || hits[0]["match"] != "keyword" {
		t.Fatalf("keyword hit first: %v", hits[0])
	}
	var sawPic bool
	for _, h := range hits {
		if h["node"].(map[string]any)["name"] == "IMG_0042.jpg" && h["match"] == "semantic" {
			sawPic = true
		}
	}
	if !sawPic {
		t.Fatalf("semantic image hit missing: %v", hits)
	}
	snip := list(hits[0]["snippets"])
	if len(snip) == 0 || !strings.Contains(snip[0]["text"].(string), "timber") {
		t.Fatalf("snippet: %v", hits[0]["snippets"])
	}
	if got := list(guest.ok("GET", "/api/v1/search?q=timber", nil)["items"]); len(got) != 0 {
		t.Fatalf("guest sees search results: %v", got)
	}
	// Indexed status is visible on the node.
	n := ch.ok("GET", "/api/v1/nodes/"+pic["id"].(string), nil)["node"].(map[string]any)
	if n["indexed"] != "semantic" {
		t.Fatalf("indexed: %v", n["indexed"])
	}
}

func TestWebhooksAndStream(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	dir := ch.mkdir(root, "Watched")

	got := make(chan *http.Request, 10)
	bodies := make(chan []byte, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r
		bodies <- b
	}))
	defer recv.Close()
	wh := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"file.created"}})
	secret := wh["secret"].(string)

	// Live stream as another member.
	req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+"/api/v1/stream", nil)
	resp, err := br.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", err, resp)
	}
	defer resp.Body.Close()
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	time.Sleep(200 * time.Millisecond)

	go e.runner.Run(e.ctx)
	ch.upload(dir, "drawing.pdf", "application/pdf", []byte("%PDF"))

	select {
	case r := <-got:
		b := <-bodies
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(b)
		if r.Header.Get("X-Drive-Signature") != "sha256="+hex.EncodeToString(m.Sum(nil)) {
			t.Fatal("bad webhook signature")
		}
		var p map[string]any
		_ = json.Unmarshal(b, &p)
		if p["type"] != "file.created" || p["node"].(map[string]any)["path"] != "/Watched/drawing.pdf" {
			t.Fatalf("webhook payload: %s", b)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("webhook never delivered")
	}
	ds := ch.ok("GET", "/api/v1/webhooks/"+wh["id"].(string)+"/deliveries", nil)
	deadline := time.Now().Add(5 * time.Second)
	for list(ds["items"])[0]["status"] != "delivered" && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		ds = ch.ok("GET", "/api/v1/webhooks/"+wh["id"].(string)+"/deliveries", nil)
	}
	if list(ds["items"])[0]["status"] != "delivered" {
		t.Fatalf("delivery: %v", ds)
	}

	timeout := time.After(5 * time.Second)
	for {
		select {
		case l := <-lines:
			if strings.HasPrefix(l, "data: ") && strings.Contains(l, `"file.created"`) {
				return
			}
		case <-timeout:
			t.Fatal(fmt.Sprintf("no change event on the stream"))
		}
	}
}

// Ticking one capability leaves the others as they were.
func TestAdminCapabilityPatchMerges(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	u := h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"mount": false}})
	caps := u["capabilities"].(map[string]any)
	if caps["mount"] != false || caps["public_links"] != true || caps["upload_links"] != true || caps["api_access"] != true || caps["webhooks"] != true {
		t.Fatalf("partial patch changed other capabilities: %v", caps)
	}
	u = h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"manage_transforms": true}})
	caps = u["capabilities"].(map[string]any)
	if caps["mount"] != false || caps["manage_transforms"] != true || caps["api_access"] != true {
		t.Fatalf("second patch: %v", caps)
	}
	h.expect(422, "PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"teleport": true}})
}
