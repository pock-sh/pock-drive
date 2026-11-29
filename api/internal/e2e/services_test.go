package e2e

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServiceAccounts(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := h.root()

	// Only admins make services.
	ch.expect(403, "POST", "/api/v1/admin/services", map[string]any{"name": "Render farm"})
	sa := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Render farm", "description": "writes frames"})
	sid := sa["id"].(string)
	if sa["kind"] != "service" || sa["is_staff"] != false || sa["guard_exempt"] == true {
		t.Fatalf("service: %v", sa)
	}
	h.expect(409, "POST", "/api/v1/admin/services", map[string]any{"name": "render FARM"})

	// It can reach nothing until a folder is shared with it.
	renders := ch.mkdir(root, "Renders")
	ch.mkdir(root, "Everyone's")
	h.expect(422, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "scoped", "root_node_id": renders})
	tok := h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "farm"})
	svc := e.anon().withToken(tok["token"].(string))
	svc.expect(404, "GET", "/api/v1/nodes/"+root+"/children", nil)
	svc.expect(404, "GET", "/api/v1/nodes/"+renders, nil)

	// The share picker finds it by name but never shows its address.
	found := false
	for _, u := range list(ch.ok("GET", "/api/v1/principals?q=render", nil)["users"]) {
		if u["id"] == sid {
			found = u["email"] == "" || u["email"] == nil
		}
	}
	if !found {
		t.Fatal("service missing from the share picker, or shown with an email")
	}
	if len(list(ch.ok("GET", "/api/v1/principals?q=service.invalid", nil)["users"])) != 0 {
		t.Fatal("service found by its placeholder address")
	}

	// Shared like anyone; a manager grant is refused.
	ch.expect(422, "POST", "/api/v1/nodes/"+renders+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "manager"})
	g := ch.ok("POST", "/api/v1/nodes/"+renders+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	if p := g["principal"].(map[string]any); p["kind"] != "service" || p["email"] != nil {
		t.Fatalf("grant principal: %v", p)
	}

	// central access control doesn't decide about services: no central grant,
	// and the token still works.
	job := svc.mkdir(renders, "job-42")
	frame := svc.upload(job, "frame_0001.exr", "image/x-exr", []byte("frame"))
	if svc.ok("GET", "/api/v1/nodes/"+frame["id"].(string), nil)["node"].(map[string]any)["name"] != "frame_0001.exr" {
		t.Fatal("service can't read what it wrote")
	}
	svc.expect(404, "GET", "/api/v1/nodes/"+root+"/children", nil)

	// It can watch a folder it can read (a person would need Manage).
	recv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer recv.Close()
	svc.expect(201, "POST", "/api/v1/nodes/"+renders+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"file.created"}})
	e.as(member2).expect(403, "POST", "/api/v1/nodes/"+renders+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"file.created"}})

	// The audit log names it as a service.
	saw := false
	for _, ev := range list(h.ok("GET", "/api/v1/admin/events?node_id="+job, nil)["items"]) {
		if a := ev["actor"].(map[string]any); a["id"] == sid {
			saw = a["kind"] == "service"
		}
	}
	if !saw {
		t.Fatal("service actor not audited as a service")
	}

	// Not a person: absent from People, not counted as one.
	for _, u := range list(h.ok("GET", "/api/v1/admin/users", nil)["items"]) {
		if u["id"] == sid {
			t.Fatal("service listed among people")
		}
	}
	got := h.ok("GET", "/api/v1/admin/services/"+sid, nil)
	if got["tokens"].(float64) != 1 || got["folders"].(float64) != 1 || got["last_used_at"] == nil {
		t.Fatalf("service detail: %v", got)
	}

	// A token can be scoped to a shared folder; tokens list and revoke.
	scoped := h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "scoped", "root_node_id": renders, "read_only": true})
	sc := e.anon().withToken(scoped["token"].(string))
	sc.ok("GET", "/api/v1/nodes/"+job, nil)
	sc.expect(403, "POST", "/api/v1/nodes/"+job+"/folders", map[string]any{"name": "nope"})
	if n := len(list(h.ok("GET", "/api/v1/admin/services/"+sid+"/tokens", nil)["items"])); n != 2 {
		t.Fatalf("tokens: %d", n)
	}
	h.expect(204, "DELETE", "/api/v1/admin/services/"+sid+"/tokens/"+scoped["id"].(string), nil)
	sc.expect(401, "GET", "/api/v1/nodes/"+job, nil)
	h.expect(404, "DELETE", "/api/v1/admin/services/"+sid+"/tokens/"+scoped["id"].(string), nil)

	// Disabling stops its tokens at once; enabling brings them back.
	h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"disabled": true})
	svc.expect(401, "GET", "/api/v1/nodes/"+job, nil)
	h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"disabled": false, "name": "Render farm (prod)", "guard_exempt": true})
	svc.ok("GET", "/api/v1/nodes/"+job, nil)
	if got := h.ok("GET", "/api/v1/admin/services", nil); list(got["items"])[0]["name"] != "Render farm (prod)" || list(got["items"])[0]["guard_exempt"] != true {
		t.Fatalf("services: %v", got)
	}
}

func TestThumbnailFallback(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	site := ch.mkdir(root, "Site")
	model := ch.mkdir(site, "Model")
	thumbFor := func(n map[string]any) {
		vid := n["current_version"].(map[string]any)["id"].(string)
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1::uuid, 'thumbnail', 'derived/'||$1::text||'/t.webp', 'image/webp', 1)`, vid); err != nil {
			t.Fatal(err)
		}
	}
	usd := ch.upload(model, "tower.usd", "model/vnd.usd", []byte("#usda 1.0"))
	byName := func(c *client, folder string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, n := range list(c.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"]) {
			out[n["name"].(string)] = n
		}
		return out
	}
	if byName(ch, site)["Model"]["thumbnail_from"] != nil || byName(ch, model)["tower.usd"]["thumbnail_from"] != nil {
		t.Fatal("fallback with no thumbnail.png")
	}

	// A thumbnail.png (once it has a preview) stands in for the folder's
	// cover and for files without a preview of their own.
	png := ch.upload(model, "Thumbnail.PNG", "image/png", []byte("png"))
	thumbFor(png)
	from := func(n map[string]any) string {
		ref, _ := n["thumbnail_from"].(map[string]any)
		id, _ := ref["id"].(string)
		return id
	}
	pid := png["id"].(string)
	folder := byName(ch, site)["Model"]
	if from(folder) != pid || folder["auto_thumbnail"] != true {
		t.Fatalf("folder fallback: %v", folder)
	}
	files := byName(ch, model)
	if from(files["tower.usd"]) != pid || files["Thumbnail.PNG"]["thumbnail_from"] != nil {
		t.Fatalf("file fallback: %v", files)
	}
	if from(ch.ok("GET", "/api/v1/nodes/"+usd["id"].(string), nil)["node"].(map[string]any)) != pid {
		t.Fatal("fallback missing from a single node")
	}

	// A file with its own preview keeps it.
	jpg := ch.upload(model, "site.jpg", "image/jpeg", []byte("jpg"))
	thumbFor(jpg)
	if byName(ch, model)["site.jpg"]["thumbnail_from"] != nil {
		t.Fatal("fallback over a file's own preview")
	}

	// The folder can turn it off; only editors may.
	br.expect(403, "PUT", "/api/v1/nodes/"+model+"/auto-thumbnail", map[string]any{"enabled": false})
	off := ch.ok("PUT", "/api/v1/nodes/"+model+"/auto-thumbnail", map[string]any{"enabled": false})
	if off["auto_thumbnail"] != false || off["thumbnail_from"] != nil {
		t.Fatalf("turned off: %v", off)
	}
	if byName(ch, model)["tower.usd"]["thumbnail_from"] != nil {
		t.Fatal("file fallback after opting out")
	}
	ch.ok("PUT", "/api/v1/nodes/"+model+"/auto-thumbnail", map[string]any{"enabled": true})

	// Trashed thumbnails don't count.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+pid, nil)
	if from(byName(ch, site)["Model"]) != "" {
		t.Fatal("fallback to a trashed thumbnail")
	}
}
