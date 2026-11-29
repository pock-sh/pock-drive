package e2e

import (
	"strconv"
	"strings"
	"testing"
)

func TestDerivativesAndOnDemandPages(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	n := ch.upload(secret, "Tender set.pdf", "application/pdf", []byte("%PDF-1.7 stand-in"))
	id := n["id"].(string)
	vid := n["current_version"].(map[string]any)["id"].(string)

	// What the worker writes for a 60-page PDF: thumbnail, pages 1-24, metadata.
	put := func(kind, key, mime string, body []byte) {
		if err := e.svc.Blob.PutSmall(e.ctx, key, mime, body); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1, $2, $3, $4, $5)`,
			vid, kind, key, mime, len(body)); err != nil {
			t.Fatal(err)
		}
	}
	base := "derived/" + vid + "/"
	put("thumbnail", base+"thumbnail.webp", "image/webp", []byte("thumb"))
	for p := 1; p <= 24; p++ {
		put("page-"+strconv.Itoa(p), base+"page-"+strconv.Itoa(p)+".webp", "image/webp", []byte("page "+strconv.Itoa(p)))
	}
	put("metadata", base+"metadata.json", "application/json",
		[]byte(`{"format":"pdf","page_count":60,"page_thumbnails":24,"preview":"ready"}`))

	d := ch.ok("GET", "/api/v1/nodes/"+id+"/derivatives", nil)
	if d["version_id"] != vid {
		t.Fatalf("version: %v", d["version_id"])
	}
	var kinds []string
	for _, it := range list(d["items"]) {
		kinds = append(kinds, it["kind"].(string))
	}
	if len(kinds) != 2 || kinds[0] != "metadata" || kinds[1] != "thumbnail" {
		t.Fatalf("items: %v", kinds)
	}
	pages, _ := d["pages"].([]any)
	if len(pages) != 24 || pages[0].(float64) != 1 || pages[23].(float64) != 24 {
		t.Fatalf("pages: %v", pages)
	}
	if meta, _ := d["metadata"].(map[string]any); meta["page_count"].(float64) != 60 {
		t.Fatalf("metadata: %v", d["metadata"])
	}

	if got := string(ch.fetch("/api/v1/nodes/" + id + "/derivatives/page-3")); got != "page 3" {
		t.Fatalf("page-3: %q", got)
	}
	if got := string(ch.fetch("/api/v1/nodes/" + id + "/derivatives/metadata")); got[0] != '{' {
		t.Fatalf("metadata: %q", got)
	}

	// Page 30 isn't drawn yet: one pages job for its block, however often it's asked for.
	pagesJobs := func() (n int, payload string) {
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*), coalesce(max(payload::text), '') FROM jobs WHERE kind = 'pages'`).Scan(&n, &payload); err != nil {
			t.Fatal(err)
		}
		return n, payload
	}
	for range 2 {
		code, body, h := ch.do("GET", "/api/v1/nodes/"+id+"/derivatives/page-30", nil)
		if code != 202 || h.Get("Retry-After") == "" {
			t.Fatalf("page-30: %d %s", code, body)
		}
	}
	if cnt, payload := pagesJobs(); cnt != 1 || payload != `{"last": 48, "first": 25, "version_id": "`+vid+`"}` {
		t.Fatalf("pages jobs: %d %s", cnt, payload)
	}
	// A block the worker gave up on stays missing instead of being retried forever.
	if _, err := e.pool.Exec(e.ctx, `UPDATE jobs SET status = 'failed' WHERE kind = 'pages'`); err != nil {
		t.Fatal(err)
	}
	ch.expect(404, "GET", "/api/v1/nodes/"+id+"/derivatives/page-30", nil)
	// Past the last page, and nonsense kinds.
	ch.expect(404, "GET", "/api/v1/nodes/"+id+"/derivatives/page-61", nil)
	ch.expect(404, "GET", "/api/v1/nodes/"+id+"/derivatives/preview", nil)
	ch.expect(422, "GET", "/api/v1/nodes/"+id+"/derivatives/page-01", nil)
	ch.expect(422, "GET", "/api/v1/nodes/"+id+"/derivatives/original", nil)
	if cnt, _ := pagesJobs(); cnt != 1 {
		t.Fatalf("pages jobs after misses: %d", cnt)
	}

	// A Revit family's GLB copy for the 3D viewer, also as a signed URL (the
	// viewer fetches without cookies).
	chair := ch.upload(secret, "Chair.rfa", "application/octet-stream", []byte("rfa stand-in"))
	chairID := chair["id"].(string)
	vid = chair["current_version"].(map[string]any)["id"].(string)
	put("model", "derived/"+vid+"/model.glb", "model/gltf-binary", []byte("glTF stand-in"))
	if got := string(ch.fetch("/api/v1/nodes/" + chairID + "/derivatives/model")); got != "glTF stand-in" {
		t.Fatalf("model: %q", got)
	}
	signed := ch.ok("GET", "/api/v1/nodes/"+chairID+"/derivatives/model?redirect=0", nil)
	if u, _ := signed["url"].(string); !strings.Contains(u, "model.glb") {
		t.Fatalf("signed model url: %v", signed)
	}

	// Ben can't read the restricted folder, so he sees no derivatives either.
	br.expect(404, "GET", "/api/v1/nodes/"+id+"/derivatives", nil)
	br.expect(404, "GET", "/api/v1/nodes/"+id+"/derivatives/thumbnail", nil)

	// A file with nothing derived lists nothing.
	plain := ch.upload(root, "notes.txt", "text/plain", []byte("hello"))
	d = ch.ok("GET", "/api/v1/nodes/"+plain["id"].(string)+"/derivatives", nil)
	if len(list(d["items"])) != 0 || d["metadata"] != nil {
		t.Fatalf("plain file: %v", d)
	}
}
