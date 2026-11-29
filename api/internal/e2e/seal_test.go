package e2e

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func TestSeal(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	ancestor := ch.mkdir(root, "Library")
	pub := ch.mkdir(ancestor, "Release")
	dir := ch.mkdir(pub, "nested")
	outside := ch.mkdir(root, "Elsewhere")
	old := ch.upload(dir, "a.txt", "text/plain", []byte("first"))
	id := old["id"].(string)
	v1 := old["current_version"].(map[string]any)["id"].(string)
	ch.uploadOver(dir, "a.txt", "text/plain", []byte("second"))
	ch.upload(outside, "other.txt", "text/plain", []byte("outside"))
	trash := ch.mkdir(dir, "trashed")
	ch.ok("DELETE", nodes+trash, nil)
	upload := map[string]any{"name": "pending", "parent_id": dir, "size": 1, "fingerprint": "local"}
	ticket := ch.ok("POST", "/api/v1/uploads", upload)
	signed, err := url.Parse(ticket["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(signed.Query().Get("X-Amz-SignedHeaders"), "if-none-match") || ticket["headers"].(map[string]any)["If-None-Match"] != "*" {
		t.Fatal("single PUT did not require create-only storage")
	}
	putParts(t, ticket, []byte("x"))
	// Retrying the same PUT after a lost acknowledgement is safe: clients
	// can proceed to complete when storage confirms the object exists.
	retry, err := http.NewRequest("PUT", signed.String(), strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range ticket["headers"].(map[string]any) {
		retry.Header.Set(k, v.(string))
	}
	resp, err := http.DefaultClient.Do(retry)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("create-only retry: %d", resp.StatusCode)
	}
	pending := "/api/v1/uploads/" + ticket["upload_id"].(string)
	link := ch.ok("POST", nodes+dir+"/links", map[string]any{"mode": "upload"})
	_, token, _ := strings.Cut(link["url"].(string), "/s/")
	drop := "/api/public/links/" + token + "/uploads"
	anon := e.anon()
	publicTicket := anon.ok("POST", drop, map[string]any{"name": "delivery", "size": 1})
	putParts(t, publicTicket, []byte("x"))
	publicPending := drop + "/" + publicTicket["upload_id"].(string)
	device, _ := e.linkDevice(ch, "Seal test")
	davToken := ch.tokenFor("DAV", nil)
	d := e.dav(davToken)
	_, lockHeaders := d.expect(200, "LOCK", "/dav/Library/Release/nested/a.txt", strings.NewReader(lockBody), nil)
	lockToken := lockHeaders.Get("Lock-Token")
	httpc := &http.Client{Transport: &bearer{tok: davToken, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "seal-test", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	seal := nodes + pub + "/seal"
	ch.expect(403, "POST", seal, nil)
	caps := ch.user["capabilities"].(map[string]any)
	caps["manage_transforms"] = true
	h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": caps})
	ch.ok("POST", seal, nil)
	ch.ok("POST", seal, nil) // retry does not duplicate the event
	ch.expect(403, "DELETE", seal, nil)
	ch.ok("PATCH", nodes+ancestor, map[string]any{"parent_id": outside})
	for _, node := range []string{pub, dir, id} {
		got := ch.ok("GET", nodes+node, nil)["node"].(map[string]any)
		can := got["can"].(map[string]any)
		if got["sealed"] != true || can["write"] != true || can["delete"] != false || can["upload"] != false {
			t.Fatalf("seal and permissions after ancestor move on %s: %v", node, got)
		}
	}

	manifest := entries(device.ok("GET", "/api/mount/v1/manifest", nil))
	if folder, file := manifest["/Elsewhere/Library/Release/nested"], manifest["/Elsewhere/Library/Release/nested/a.txt"]; folder["can_upload"] != false || file["writable"] != false {
		t.Fatalf("sealed mount permissions: %v %v", folder, file)
	}
	type args = map[string]any
	const path = "/dav/Elsewhere/Library/Release/nested/"
	const external = "/dav/Elsewhere/other.txt"
	for _, r := range []struct {
		via, method, path string
		body              args
	}{
		{"public", "GET", strings.TrimSuffix(drop, "/uploads"), nil},
		{"http", "POST", nodes + dir + "/folders", args{"name": "sub"}},
		{"http", "POST", nodes + dir + "/shortcuts", args{"target_id": outside}},
		{"http", "PATCH", nodes + id, args{"name": "renamed"}},
		{"http", "PATCH", nodes + pub, args{"name": "other"}},
		{"http", "PATCH", nodes + id, args{"parent_id": outside}},
		{"http", "PATCH", nodes + ancestor, args{"parent_id": dir}},
		{"http", "DELETE", nodes + id, nil},
		{"http", "DELETE", nodes + ancestor, nil},
		{"http", "POST", nodes + trash + "/restore", nil},
		{"http", "DELETE", "/api/v1/trash/" + trash, nil},
		{"http", "POST", nodes + id + "/versions/" + v1 + "/restore", nil},
		{"http", "POST", "/api/v1/uploads", upload},
		{"http", "POST", "/api/v1/uploads", args{"parent_id": dir, "name": "a.txt", "conflict": "new_version"}},
		{"member", "POST", pending + "/parts", args{"numbers": []int{1}}},
		{"member", "POST", pending + "/complete", args{}},
		{"mount", "POST", "/api/v1/uploads", args{"parent_id": dir, "name": "mounted"}},
		{"public", "POST", drop, args{"name": "delivery2", "size": 1}},
		{"public", "POST", publicPending + "/parts", args{"numbers": []int{1}}},
		{"public", "POST", publicPending + "/complete", args{}},
		{"http", "POST", nodes + dir + "/links", args{"mode": "upload"}},
		{"http", "PATCH", "/api/v1/links/" + link["id"].(string), args{"message": "changed"}},
		{"http", "PUT", nodes + dir + "/cover", args{"from_id": id}},
		{"http", "DELETE", nodes + dir + "/cover", nil},
		{"http", "PUT", nodes + dir + "/auto-thumbnail", args{"enabled": false}},
		{"dav", "PUT", path + "a.txt", nil},
		{"dav", "PUT", path + "new.txt", nil},
		{"dav", "MKCOL", path + "new", nil},
		{"dav", "DELETE", path + "a.txt", nil},
		{"dav", "LOCK", path + "new.txt", args{"xml": lockBody}},
		{"dav", "LOCK", path + "a.txt", args{"xml": lockBody}},
		{"dav", "LOCK", path + "a.txt", args{"If": "(" + lockToken + ")"}},
		{"dav", "PROPPATCH", path + "a.txt", args{"xml": `<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:getlastmodified/></D:prop></D:set></D:propertyupdate>`}},
		{"dav", "MOVE", path + "a.txt", args{"Destination": external}},
		{"dav", "MOVE", external, args{"Destination": path + "moved"}},
		{"dav", "COPY", external, args{"Destination": path + "a.txt"}},
		{"mcp", "create_folder", "", args{"parent_id": dir, "name": "folder"}},
		{"mcp", "write_text_file", "", args{"parent_id": dir, "name": "a.txt", "content": "third"}},
		{"mcp", "rename_item", "", args{"id": id, "name": "new"}},
		{"mcp", "move_item", "", args{"id": id, "parent_id": outside}},
		{"mcp", "trash_item", "", args{"id": id}},
	} {
		t.Run(r.via+"/"+r.method+r.path, func(t *testing.T) {
			var code int
			var msg []byte
			switch r.via {
			case "dav":
				hdr := map[string]string{}
				if dest, ok := r.body["Destination"].(string); ok {
					hdr["Destination"] = dest
				}
				if match, ok := r.body["If"].(string); ok {
					hdr["If"] = match
				}
				body, _ := r.body["xml"].(string)
				if r.method == "PUT" {
					body = "changed"
				}
				code, msg, _ = d.do(r.method, r.path, strings.NewReader(body), hdr)
			case "mcp":
				res, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: r.method, Arguments: r.body})
				if err != nil || !res.IsError {
					t.Fatalf("%s: %v %v", r.method, res, err)
				}
				if !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "sealed") {
					t.Fatal(res.Content)
				}
				return
			default:
				c := map[string]*client{"http": h, "member": ch, "public": anon, "mount": device}[r.via]
				code, msg, _ = c.do(r.method, r.path, r.body)
			}
			if code != 403 {
				t.Fatalf("got %d %s", code, msg)
			}
		})
	}
	if b, _ := d.expect(200, "GET", external, nil, nil); string(b) != "outside" {
		t.Fatalf("refused MOVE changed destination: %q", b)
	}
	d.expect(204, "UNLOCK", path+"a.txt", nil, map[string]string{"Lock-Token": lockToken})
	if n, err := e.svc.DetectIncidents(e.ctx); err != nil || n != 0 {
		t.Fatalf("guard reported %d incidents: %v", n, err)
	}
	if b := ch.fetch(nodes + id + "/content"); string(b) != "second" {
		t.Fatalf("content %q", b)
	}
	ch.tag(id, args{"add": []string{"published"}})
	ch.ok("PUT", "/api/v1/pins/"+dir, nil)
	ch.ok("PUT", nodes+id+"/geo", args{"lat": 1, "lon": 2})
	ch.ok("POST", nodes+dir+"/links", args{"mode": "view"})
	ch.ok("DELETE", pending, nil)
	anon.ok("DELETE", publicPending, nil)
	h.ok("PATCH", "/api/v1/admin/settings", args{"trash_purge_days": 7})
	e.exec(`UPDATE nodes SET trashed_at = now() - interval '8 days' WHERE id = $1`, trash)
	if n, err := e.svc.PurgeOldTrash(e.ctx); n != 0 || err != nil {
		t.Fatalf("purging sealed trash: %d %v", n, err)
	}
	h.ok("DELETE", seal, nil)
	h.ok("DELETE", seal, nil)
	ch.mkdir(dir, "writable again")
	for _, typ := range []string{"folder.sealed", "folder.unsealed"} {
		if len(adminEvents(h, typ)) != 1 {
			t.Fatalf("expected one %s", typ)
		}
	}
}

func TestSealDuringStream(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	folder := ch.mkdir(ch.root(), "Deliveries")
	u, err := e.svc.UserByID(e.ctx, uuid.MustParse(ch.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := e.svc.SaveStream(e.ctx, core.Actor{User: u, Channel: "dav"}, core.UploadIn{ParentID: uuid.MustParse(folder), Name: "delivery.txt", Size: 1}, r)
		r.CloseWithError(err)
		done <- err
	}()
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	} // reservation committed; publication still waiting for EOF
	e.as(admin).ok("POST", "/api/v1/nodes/"+folder+"/seal", nil)
	w.Close()
	if err := <-done; !errors.Is(err, core.ErrForbidden) {
		t.Fatalf("stream published after seal: %v", err)
	}
	if kids := names(ch.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)); len(kids) != 0 {
		t.Fatalf("visible after seal: %v", kids)
	}
}

func TestSealScopeAndUpgrade(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	const nodes = "/api/v1/nodes/"
	outer := ch.mkdir(ch.root(), "Published")
	inner := ch.mkdir(outer, "Edition")
	n := ch.upload(inner, "old.txt", "text/plain", []byte("legacy"))
	caps := ch.user["capabilities"].(map[string]any)
	caps["manage_transforms"] = true
	h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": caps})
	ch.expect(403, "POST", nodes+ch.root()+"/seal", nil) // capability without manage access
	ch.expect(422, "POST", nodes+n["id"].(string)+"/seal", nil)
	scoped := ch.withToken(ch.tokenFor("publication", map[string]any{"root_node_id": outer}))
	reader := ch.withToken(ch.tokenFor("read only", map[string]any{"read_only": true}))
	reader.expect(403, "POST", nodes+inner+"/seal", nil)
	e.exec(`UPDATE versions SET immutable_object=false WHERE node_id=$1`, n["id"])
	scoped.expect(409, "POST", nodes+inner+"/seal", nil)
	e.exec(`UPDATE versions SET ready_at=now()-interval '61 minutes' WHERE node_id=$1`, n["id"])
	scoped.ok("POST", nodes+inner+"/seal", nil)
	h.ok("POST", nodes+outer+"/seal", nil)
	h.ok("DELETE", nodes+outer+"/seal", nil)
	ch.mkdir(outer, "new edition")
	ch.expect(403, "POST", nodes+inner+"/folders", map[string]any{"name": "change"})
}
