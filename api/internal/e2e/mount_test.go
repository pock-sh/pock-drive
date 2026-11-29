package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// get sends a GET with extra headers (Range, If-None-Match).
func (c *client) get(path string, hdr map[string]string) (int, string, http.Header) {
	c.e.t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, http.MethodGet, c.e.ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if c.bear != "" {
		req.Header.Set("Authorization", "Bearer "+c.bear)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// linkDevice runs the device-code flow end to end and returns a client
// holding the device's mount token.
func (e *env) linkDevice(approver *client, machine string) (*client, string) {
	e.t.Helper()
	app := e.anon()
	app.csrf = false
	l := app.expect(201, "POST", "/api/mount/v1/link", map[string]any{"client": "pock-drive-test", "machine": machine, "app_version": "0.0.1"})
	code, dev := l["user_code"].(string), l["device_code"].(string)
	if !strings.Contains(l["verification_url"].(string), "/link?code="+code) {
		e.t.Fatalf("verification url: %v", l)
	}
	app.expect(428, "POST", "/api/mount/v1/link/token", map[string]any{"device_code": dev})
	info := approver.ok("GET", "/api/v1/device-links/"+strings.ToLower(strings.ReplaceAll(code, "-", "")), nil)
	if info["machine"] != machine || info["status"] != "pending" {
		e.t.Fatalf("link info: %v", info)
	}
	approver.ok("POST", "/api/v1/device-links/"+code+"/approve", map[string]any{})
	tok := app.ok("POST", "/api/mount/v1/link/token", map[string]any{"device_code": dev})
	app.expect(410, "POST", "/api/mount/v1/link/token", map[string]any{"device_code": dev}) // exactly once
	return approver.withToken(tok["token"].(string)), tok["device_id"].(string)
}

func entries(m map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range list(m["entries"]) {
		out[x["path"].(string)] = x
	}
	return out
}

func TestMount(t *testing.T) {
	e := setup(t, "")
	h, ch, br, guest := e.as(admin), e.as(member), e.as(member2), e.as(contractor)
	root := ch.root()
	proj := ch.mkdir(root, "Project")
	a := ch.upload(proj, "a.txt", "text/plain", []byte("alpha"))
	secret := ch.mkdir(proj, "Secret")
	ch.upload(secret, "c.txt", "text/plain", []byte("charlie"))
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	inside := ch.mkdir(secret, "For Ben")
	ch.ok("POST", "/api/v1/nodes/"+inside+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})

	// Guests can't link without the mount capability; codes are case- and dash-insensitive.
	app := e.anon()
	l := app.expect(201, "POST", "/api/mount/v1/link", map[string]any{"client": "x", "machine": "m"})
	guest.expect(403, "GET", "/api/v1/device-links/"+l["user_code"].(string), nil)
	app.expect(422, "POST", "/api/mount/v1/link", map[string]any{"client": "", "machine": "m"})
	ch.expect(404, "GET", "/api/v1/device-links/ZZZZ-ZZZZ", nil)
	ch.ok("POST", "/api/v1/device-links/"+l["user_code"].(string)+"/deny", nil)
	app.expect(403, "POST", "/api/mount/v1/link/token", map[string]any{"device_code": l["device_code"]})

	mount, devID := e.linkDevice(br, "BEN-PC")
	boot := mount.ok("GET", "/api/mount/v1/bootstrap", nil)
	if boot["contract"] != "pock-drive/1" || boot["read_only"] != false {
		t.Fatalf("bootstrap: %v", boot)
	}

	// Ben sees the project, not the restricted folder, and the folder shared
	// with him inside it under "Shared with me".
	code, _, hdr := mount.get("/api/mount/v1/manifest", nil)
	if code != 200 {
		t.Fatalf("manifest: %d", code)
	}
	m := mount.ok("GET", "/api/mount/v1/manifest", nil)
	got := entries(m)
	if got["/Project/a.txt"] == nil || got["/Project"]["parent_id"] != nil || got["/Shared with me/For Ben"] == nil {
		t.Fatalf("manifest paths: %v", keysOf(got))
	}
	for p := range got {
		if strings.Contains(p, "Secret") || strings.Contains(p, "c.txt") {
			t.Fatalf("restricted content in manifest: %s", p)
		}
	}
	if got["/Project/a.txt"]["writable"] != false || got["/Shared with me/For Ben"]["can_upload"] != true {
		t.Fatalf("permissions: %v %v", got["/Project/a.txt"], got["/Shared with me/For Ben"])
	}
	etag := hdr.Get("ETag")
	if c, _, _ := mount.get("/api/mount/v1/manifest", map[string]string{"If-None-Match": etag}); c != 304 {
		t.Fatalf("unchanged manifest: %d", c)
	}
	ch.upload(proj, "b.txt", "text/plain", []byte("bravo"))
	if c, _, _ := mount.get("/api/mount/v1/manifest", map[string]string{"If-None-Match": etag}); c != 200 {
		t.Fatalf("changed manifest should not be 304: %d", c)
	}

	// Bytes come through the API, whole or one range; access is checked per read.
	aid := a["id"].(string)
	if c, body, _ := mount.get("/api/mount/v1/nodes/"+aid+"/content", nil); c != 200 || body != "alpha" {
		t.Fatalf("content: %d %q", c, body)
	}
	if c, body, hh := mount.get("/api/mount/v1/nodes/"+aid+"/content", map[string]string{"Range": "bytes=1-3"}); c != 206 || body != "lph" || hh.Get("Content-Range") != "bytes 1-3/5" {
		t.Fatalf("range: %d %q %v", c, body, hh.Get("Content-Range"))
	}
	if c, _, _ := mount.get("/api/mount/v1/nodes/"+aid+"/content", map[string]string{"Range": "bytes=0-1,3-4"}); c != 416 {
		t.Fatalf("multi-range: %d", c)
	}
	if c, _, _ := mount.get("/api/mount/v1/nodes/"+aid+"/content", map[string]string{"Range": "bytes=99-"}); c != 416 {
		t.Fatalf("out of range: %d", c)
	}
	var cid string
	for _, x := range list(ch.ok("GET", "/api/v1/nodes/"+secret+"/children", nil)["items"]) {
		if x["name"] == "c.txt" {
			cid = x["id"].(string)
		}
	}
	mount.expect(404, "GET", "/api/mount/v1/nodes/"+cid+"/content", nil)

	// Heartbeats show on the person's devices and the admin list.
	mount.expect(204, "POST", "/api/mount/v1/heartbeat", map[string]any{"state": "mounted", "mount_path": `D:\`, "app_version": "0.0.2"})
	mount.expect(422, "POST", "/api/mount/v1/heartbeat", map[string]any{"state": "error", "error_code": "Something <b>bad</b>"})
	devs := list(br.ok("GET", "/api/v1/devices", nil)["items"])
	if len(devs) != 1 || devs[0]["state"] != "mounted" || devs[0]["app_version"] != "0.0.2" || devs[0]["last_heartbeat_at"] == nil {
		t.Fatalf("devices: %v", devs)
	}
	if len(list(h.ok("GET", "/api/v1/admin/devices", nil)["items"])) != 1 {
		t.Fatal("admin devices")
	}
	ch.expect(403, "GET", "/api/v1/admin/devices", nil)
	if len(list(br.ok("GET", "/api/v1/tokens", nil)["items"])) != 0 {
		t.Fatal("mount tokens must not show as API tokens")
	}

	// Saves from the mount are conditional on the version the app read.
	shared := got["/Shared with me/For Ben"]["id"].(string)
	f := mount.upload(shared, "draft.txt", "text/plain", []byte("one"))
	v1 := f["current_version"].(map[string]any)["id"].(string)
	mount.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": shared, "name": "draft.txt", "size": 3, "mime": "text/plain",
		"conflict": "new_version", "base_version_id": v1})
	// Carl saves a new version in the web meanwhile.
	tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": shared, "name": "draft.txt", "size": 3, "mime": "text/plain", "conflict": "new_version"})
	putParts(t, tk, []byte("two"))
	ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
	res := mount.expect(409, "POST", "/api/v1/uploads", map[string]any{"parent_id": shared, "name": "draft.txt", "size": 3, "mime": "text/plain",
		"conflict": "new_version", "base_version_id": v1})
	if res["error"] != "version_conflict" {
		t.Fatalf("stale save: %v", res)
	}

	// Mount endpoints need a mount token: not a session, not an API token.
	ch.expect(401, "GET", "/api/mount/v1/manifest", nil)
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "script"})
	ch.withToken(tok["token"].(string)).expect(403, "GET", "/api/mount/v1/manifest", nil)

	// A guest given the drive app sees what's shared with them at the top.
	gid := guest.user["id"].(string)
	h.ok("PATCH", "/api/v1/admin/users/"+gid, map[string]any{"capabilities": map[string]any{"mount": true}})
	ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "viewer"})
	gm, _ := e.linkDevice(guest, "CLIENT-MAC")
	gotG := entries(gm.ok("GET", "/api/mount/v1/manifest", nil))
	if gotG["/Project/a.txt"] == nil || gotG["/Project"]["parent_id"] != nil {
		t.Fatalf("guest manifest: %v", keysOf(gotG))
	}

	// Unlinking stops the token at once.
	br.expect(204, "DELETE", "/api/v1/devices/"+devID, nil)
	mount.expect(401, "GET", "/api/mount/v1/manifest", nil)
	br.expect(404, "DELETE", "/api/v1/devices/"+devID, nil)
	ev := list(h.ok("GET", "/api/v1/admin/events?type=device.revoked", nil)["items"])
	if len(ev) != 1 {
		t.Fatalf("device.revoked events: %v", ev)
	}
}

func keysOf(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
