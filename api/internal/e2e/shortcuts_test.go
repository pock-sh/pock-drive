package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func (c *client) putRaw(path, ctype string, body []byte) (int, map[string]any) {
	c.e.t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, "PUT", c.e.ts.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-Drive-Request", "1")
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func pngBytes(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		for y := range 8 {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func byName(page map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range list(page["items"]) {
		out[x["name"].(string)] = x
	}
	return out
}

func targetID(n map[string]any) string {
	t, _ := n["target"].(map[string]any)
	if t == nil {
		return ""
	}
	return t["id"].(string)
}

func TestShortcuts(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	alpha, links := ch.mkdir(root, "Alpha"), ch.mkdir(root, "Links")
	f := ch.upload(alpha, "plan.pdf", "application/pdf", []byte("%PDF plan"))
	fid := f["id"].(string)
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})

	sa := ch.expect(201, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": alpha})
	if sa["kind"] != "shortcut" || sa["name"] != "Alpha" || targetID(sa) != alpha || sa["can"].(map[string]any)["upload"] == true {
		t.Fatalf("shortcut: %v", sa)
	}
	sf := ch.expect(201, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": fid, "name": "The plan.pdf"})
	// A shortcut to a shortcut points at the real thing.
	again := ch.expect(201, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": sa["id"], "name": "Alpha again"})
	if targetID(again) != alpha {
		t.Fatalf("chained shortcut: %v", again)
	}
	ch.expect(409, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": alpha})
	ch.expect(201, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": secret})
	ch.expect(422, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": root})
	br.expect(404, "POST", "/api/v1/nodes/"+links+"/shortcuts", map[string]any{"target_id": secret, "name": "x"})

	// Folder shortcuts sort with folders; the target carries the file details.
	page := ch.ok("GET", "/api/v1/nodes/"+links+"/children", nil)
	if got := names(page); strings.Join(got, ",") != "Alpha,Alpha again,Secret,The plan.pdf" {
		t.Fatalf("order: %v", got)
	}
	items := byName(page)
	if tgt := items["The plan.pdf"]["target"].(map[string]any); tgt["current_version"] == nil || tgt["name"] != "plan.pdf" {
		t.Fatalf("file target: %v", tgt)
	}
	if items["Alpha"]["target"].(map[string]any)["preview"] == nil {
		t.Fatal("a folder shortcut should carry its target's preview")
	}
	// A shortcut grants nothing: Ben sees it, but not where it goes.
	if bi := byName(br.ok("GET", "/api/v1/nodes/"+links+"/children", nil)); bi["Secret"] == nil || bi["Secret"]["target"] != nil || targetID(bi["Alpha"]) != alpha {
		t.Fatalf("member2 view: %v", bi)
	}
	// Nor does it open a restricted area to an admin without an audited override.
	if hi := byName(h.ok("GET", "/api/v1/nodes/"+links+"/children", nil)); hi["Secret"]["target"] != nil {
		t.Fatalf("admin followed a shortcut into a restricted area: %v", hi["Secret"])
	}

	sid := sf["id"].(string)
	// The original knows its shortcuts, and they follow it when it moves.
	if got := names(ch.ok("GET", "/api/v1/nodes/"+alpha+"/shortcuts", nil)); strings.Join(got, ",") != "Alpha,Alpha again" {
		t.Fatalf("shortcuts to Alpha: %v", got)
	}
	moved := ch.mkdir(root, "Archive")
	ch.ok("PATCH", "/api/v1/nodes/"+alpha, map[string]any{"parent_id": moved, "name": "Alpha (old)"})
	if n := ch.ok("GET", "/api/v1/nodes/"+sa["id"].(string), nil)["node"].(map[string]any); targetID(n) != alpha ||
		n["target"].(map[string]any)["name"] != "Alpha (old)" {
		t.Fatalf("shortcut after its target moved: %v", n)
	}
	ch.ok("PATCH", "/api/v1/nodes/"+alpha, map[string]any{"parent_id": root, "name": "Alpha"})
	ch.expect(422, "GET", "/api/v1/nodes/"+sid+"/download", nil)
	ch.expect(422, "POST", "/api/v1/nodes/"+sid+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	ch.expect(422, "POST", "/api/v1/nodes/"+sid+"/links", map[string]any{"mode": "view"})
	ch.expect(422, "PUT", "/api/v1/pins/"+sa["id"].(string), nil)
	ch.expect(422, "PATCH", "/api/v1/nodes/"+sid, map[string]any{"restricted": true})
	ch.ok("PATCH", "/api/v1/nodes/"+sid, map[string]any{"name": "Plan shortcut.pdf"})

	// A zip has the content, not the shortcuts.
	code, body, _ := ch.do("GET", "/api/v1/nodes/"+links+"/zip", nil)
	if code != 200 {
		t.Fatalf("zip: %d", code)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "Links/" {
		t.Fatalf("zip should hold only the empty folder: %v", err)
	}

	// The mount shows a shortcut as a symlink to its target's path.
	dev, _ := e.linkDevice(ch, "laptop")
	m := entries(dev.ok("GET", "/api/mount/v1/manifest", nil))
	if tg, _ := m["/Links/Alpha"]["target"].(string); tg != "/Alpha" {
		t.Fatalf("mount shortcut: %v", m["/Links/Alpha"])
	}
	if tg, _ := m["/Links/Plan shortcut.pdf"]["target"].(string); tg != "/Alpha/plan.pdf" {
		t.Fatalf("mount file shortcut: %v", m["/Links/Plan shortcut.pdf"])
	}

	// Trashing the target breaks the shortcut; restoring mends it.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+fid, nil)
	if n := ch.ok("GET", "/api/v1/nodes/"+sid, nil)["node"].(map[string]any); n["target"] != nil {
		t.Fatalf("trashed target still resolves: %v", n)
	}
	if m := entries(dev.ok("GET", "/api/mount/v1/manifest", nil)); m["/Links/Plan shortcut.pdf"] != nil {
		t.Fatal("a broken shortcut shouldn't be mounted")
	}
	ch.ok("POST", "/api/v1/nodes/"+fid+"/restore", nil)
	if n := ch.ok("GET", "/api/v1/nodes/"+sid, nil)["node"].(map[string]any); targetID(n) != fid {
		t.Fatalf("restored target: %v", n)
	}
	// Deleting it forever leaves the shortcut broken for good.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+fid, nil)
	ch.expect(204, "DELETE", "/api/v1/trash/"+fid, nil)
	var tid *string
	if err := e.pool.QueryRow(e.ctx, `SELECT target_id::text FROM nodes WHERE id = $1`, sid).Scan(&tid); err != nil || tid != nil {
		t.Fatalf("purged target id kept: %v %v", tid, err)
	}
	// The shortcut itself trashes and restores like anything else.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+sid, nil)
	ch.ok("POST", "/api/v1/nodes/"+sid+"/restore", nil)
}

func TestFolderCovers(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	site := ch.mkdir(root, "Site")
	path := "/api/v1/nodes/" + site + "/cover"

	ch.expect(404, "GET", path, nil)
	red := pngBytes(t, color.RGBA{200, 0, 0, 255})
	code, n := ch.putRaw(path, "image/png", red)
	if code != 200 || n["cover_id"] == nil {
		t.Fatalf("set cover: %d %v", code, n)
	}
	if got := ch.fetch(path); !bytes.Equal(got, red) {
		t.Fatal("cover bytes differ")
	}
	if byName(ch.ok("GET", "/api/v1/nodes/"+root+"/children", nil))["Site"]["cover_id"] != n["cover_id"] {
		t.Fatal("listing should carry the cover id")
	}
	if code, _ := ch.putRaw(path, "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)); code != 422 {
		t.Fatalf("svg cover: %d", code)
	}
	if code, _ := ch.putRaw(path, "image/png", nil); code != 422 {
		t.Fatalf("empty cover: %d", code)
	}
	if code, _ := br.putRaw(path, "image/png", red); code != 403 {
		t.Fatalf("someone else's folder: %d", code)
	}
	f := ch.upload(site, "a.txt", "text/plain", []byte("a"))
	if code, _ := ch.putRaw("/api/v1/nodes/"+f["id"].(string)+"/cover", "image/png", red); code != 422 {
		t.Fatalf("file cover: %d", code)
	}

	// Use a picture already in the drive: its thumbnail is copied.
	photo := ch.upload(site, "photo.jpg", "image/jpeg", []byte("jpeg"))
	thumb := pngBytes(t, color.RGBA{0, 0, 200, 255})
	vid := photo["current_version"].(map[string]any)["id"].(string)
	key := "derived/" + vid + "/t.webp"
	if err := e.svc.Blob.PutSmall(e.ctx, key, "image/webp", thumb); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1, 'thumbnail', $2, 'image/webp', $3)`,
		vid, key, len(thumb)); err != nil {
		t.Fatal(err)
	}
	ch.expect(422, "PUT", path, map[string]any{"from_id": f["id"]})
	old := n["cover_id"].(string)
	n = ch.ok("PUT", path, map[string]any{"from_id": photo["id"]})
	if n["cover_id"] == old || !bytes.Equal(ch.fetch(path), thumb) {
		t.Fatal("cover from file")
	}
	if _, err := e.svc.Blob.Size(e.ctx, "covers/"+site+"/"+old); err == nil {
		t.Fatal("the replaced cover should be deleted")
	}
	// Ben can see the folder, so he sees the cover.
	if !bytes.Equal(br.fetch(path), thumb) {
		t.Fatal("viewer can't see cover")
	}

	ch.expect(204, "DELETE", path, nil)
	ch.expect(404, "GET", path, nil)
	if ch.ok("GET", "/api/v1/nodes/"+site, nil)["node"].(map[string]any)["cover_id"] != nil {
		t.Fatal("cover not removed")
	}
	// Deleting the folder forever deletes its cover.
	n = ch.ok("PUT", path, map[string]any{"from_id": photo["id"]})
	ch.expect(204, "DELETE", "/api/v1/nodes/"+site, nil)
	ch.expect(204, "DELETE", "/api/v1/trash/"+site, nil)
	if _, err := e.svc.Blob.Size(e.ctx, "covers/"+site+"/"+n["cover_id"].(string)); err == nil {
		t.Fatal("purged folder's cover is still stored")
	}
}
