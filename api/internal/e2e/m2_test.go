package e2e

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
)

func TestVersionRestore(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	dir := ch.mkdir(root, "Specs")
	f := ch.upload(dir, "spec.txt", "text/plain", []byte("version one"))
	id := f["id"].(string)
	tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": dir, "name": "spec.txt", "size": 11, "mime": "text/plain", "conflict": "new_version"})
	putParts(t, tk, []byte("version two"))
	ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})

	vs := list(ch.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
	var v1 string
	for _, v := range vs {
		if v["number"].(float64) == 1 {
			v1 = v["id"].(string)
		}
	}
	// Old versions download directly.
	if got := ch.fetch("/api/v1/nodes/" + id + "/content?version=1"); string(got) != "version one" {
		t.Fatalf("old version download: %q", got)
	}
	// A contributor who didn't create the file can't restore it.
	br.expect(403, "POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
	n := ch.ok("POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
	if n["current_version"].(map[string]any)["number"].(float64) != 3 {
		t.Fatalf("restore should add version 3: %v", n["current_version"])
	}
	if got := ch.fetch("/api/v1/nodes/" + id + "/content"); string(got) != "version one" {
		t.Fatalf("restored content: %q", got)
	}
	// Restoring the current version is refused; purge still works with shared objects.
	cur := n["current_version"].(map[string]any)["id"].(string)
	ch.expect(422, "POST", "/api/v1/nodes/"+id+"/versions/"+cur+"/restore", nil)
	act := list(ch.ok("GET", "/api/v1/nodes/"+id+"/activity", nil)["items"])
	if act[0]["type"] != "file.updated" || act[0]["data"].(map[string]any)["restored_from"] == nil {
		t.Fatalf("restore event: %v", act[0])
	}
	ch.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)
	ch.expect(204, "DELETE", "/api/v1/trash/"+id, nil)
}

func zipNames(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("not a zip (%d bytes): %v", len(b), err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			out[f.Name] = ""
			continue
		}
		r, _ := f.Open()
		c, _ := io.ReadAll(r)
		r.Close()
		out[f.Name] = string(c)
	}
	return out
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestZipDownloads(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	proj := ch.mkdir(root, "Project")
	ch.upload(proj, "a.txt", "text/plain", []byte("alpha"))
	sub := ch.mkdir(proj, "Drawings")
	ch.upload(sub, "b.txt", "text/plain", []byte("bravo"))
	ch.mkdir(proj, "Empty")
	secret := ch.mkdir(proj, "Secret")
	ch.upload(secret, "c.txt", "text/plain", []byte("charlie"))
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	gone := ch.upload(proj, "old.txt", "text/plain", []byte("trash"))
	ch.expect(204, "DELETE", "/api/v1/nodes/"+gone["id"].(string), nil)

	// Carl restricted Secret but kept manage of it, so he gets everything.
	code, b, h := ch.do("GET", "/api/v1/nodes/"+proj+"/zip", nil)
	if code != 200 || h.Get("Content-Type") != "application/zip" || !strings.Contains(h.Get("Content-Disposition"), "Project.zip") {
		t.Fatalf("zip: %d %v", code, h)
	}
	got := zipNames(t, b)
	want := []string{"Project/", "Project/Drawings/", "Project/Drawings/b.txt", "Project/Empty/", "Project/Secret/", "Project/Secret/c.txt", "Project/a.txt"}
	if strings.Join(keys(got), ",") != strings.Join(want, ",") || got["Project/Drawings/b.txt"] != "bravo" {
		t.Fatalf("zip contents: %v", keys(got))
	}
	// Ben can't open Secret: it isn't in his zip at all, not even its name.
	_, b, _ = br.do("GET", "/api/v1/nodes/"+proj+"/zip", nil)
	for name := range zipNames(t, b) {
		if strings.Contains(name, "Secret") {
			t.Fatalf("restricted folder leaked into zip: %s", name)
		}
	}
	// Several items at once, with a name; unreadable ids are skipped.
	code, b, h = br.do("GET", "/api/v1/zip?ids="+sub+","+secret+"&name=handover", nil)
	if code != 200 || !strings.Contains(h.Get("Content-Disposition"), "handover.zip") {
		t.Fatalf("multi zip: %d %s", code, b)
	}
	if k := keys(zipNames(t, b)); strings.Join(k, ",") != "Drawings/,Drawings/b.txt" {
		t.Fatalf("multi zip contents: %v", k)
	}
	br.expect(404, "GET", "/api/v1/zip?ids="+secret, nil)
	e.anon().expect(401, "GET", "/api/v1/nodes/"+proj+"/zip", nil)

	// Through a download link: stops at restricted folders, counts a use.
	l := ch.expect(201, "POST", "/api/v1/nodes/"+proj+"/links", map[string]any{"mode": "download"})
	base := "/api/public/links/" + l["url"].(string)[strings.LastIndex(l["url"].(string), "/s/")+3:]
	anon := e.anon()
	code, b, _ = anon.do("GET", base+"/zip", nil)
	if code != 200 {
		t.Fatalf("link zip: %d %s", code, b)
	}
	lz := zipNames(t, b)
	if _, ok := lz["Project/a.txt"]; !ok {
		t.Fatalf("link zip contents: %v", keys(lz))
	}
	for name := range lz {
		if strings.Contains(name, "Secret") {
			t.Fatalf("link zip crossed a restricted folder: %s", name)
		}
	}
	code, b, _ = anon.do("GET", base+"/zip?folder_id="+sub, nil)
	if code != 200 || strings.Join(keys(zipNames(t, b)), ",") != "Drawings/,Drawings/b.txt" {
		t.Fatalf("link subfolder zip: %d", code)
	}
	links := list(ch.ok("GET", "/api/v1/nodes/"+proj+"/links", nil)["items"])
	if links[0]["uses"].(float64) < 2 {
		t.Fatalf("link zip uses not counted: %v", links[0]["uses"])
	}
	view := ch.expect(201, "POST", "/api/v1/nodes/"+proj+"/links", map[string]any{"mode": "view"})
	vb := "/api/public/links/" + view["url"].(string)[strings.LastIndex(view["url"].(string), "/s/")+3:]
	anon.expect(403, "GET", vb+"/zip", nil)

	// The download is audited.
	ev := list(ch.ok("GET", "/api/v1/nodes/"+proj+"/activity", nil)["items"])
	found := false
	for _, x := range ev {
		if x["type"] == "download.zip" {
			found = true
		}
	}
	if !found {
		t.Fatal("download.zip not recorded")
	}
}

func TestAdminOverview(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := h.root()
	dir := ch.mkdir(root, "Big folder")
	ch.upload(dir, "x.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 1000))
	ch.expect(200, "GET", "/api/v1/search?q=x", nil)
	ch.expect(403, "GET", "/api/v1/admin/overview", nil)

	o := h.ok("GET", "/api/v1/admin/overview?days=7", nil)
	daily := list(o["daily"])
	if len(daily) != 7 || len(list(o["storage"])) != 7 {
		t.Fatalf("window: %d daily, %d storage", len(daily), len(list(o["storage"])))
	}
	today := daily[6]
	if today["uploads"].(float64) != 1 || today["upload_bytes"].(float64) != 1000 || today["searches"].(float64) != 1 || today["active_users"].(float64) < 2 {
		t.Fatalf("today: %v", today)
	}
	if st := list(o["storage"]); st[6]["bytes"].(float64) != 1000 {
		t.Fatalf("storage today: %v", st[6])
	}
	health := o["health"].(map[string]any)
	if health["db"] != "ok" || health["s3"] != "ok" || health["embedder"] != "disabled" {
		t.Fatalf("health: %v", health)
	}
	top := list(o["top_folders"])
	if len(top) == 0 || top[0]["name"] != "Big folder" || top[0]["bytes"].(float64) != 1000 {
		t.Fatalf("top folders: %v", top)
	}
	if len(list(o["active_people"])) < 2 {
		t.Fatalf("active people: %v", o["active_people"])
	}
	_ = http.StatusOK
}
