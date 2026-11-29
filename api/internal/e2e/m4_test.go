package e2e

import (
	"strconv"
	"testing"
)

func ids(page map[string]any) []string {
	var out []string
	for _, x := range list(page["items"]) {
		out = append(out, x["id"].(string))
	}
	return out
}

func TestPins(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	a, b := ch.mkdir(root, "Alpha"), ch.mkdir(root, "Bravo")
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	f := ch.upload(a, "a.txt", "text/plain", []byte("a"))

	ch.expect(204, "PUT", "/api/v1/pins/"+a, nil)
	ch.expect(204, "PUT", "/api/v1/pins/"+b, nil)
	ch.expect(204, "PUT", "/api/v1/pins/"+a, nil) // again: no-op
	if got := ids(ch.ok("GET", "/api/v1/pins", nil)); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("pins: %v", got)
	}
	ch.expect(204, "PUT", "/api/v1/pins", map[string]any{"ids": []string{b, "01a17571-bf72-7b2f-860b-000000000000"}})
	if got := ids(ch.ok("GET", "/api/v1/pins", nil)); got[0] != b || got[1] != a {
		t.Fatalf("reordered pins: %v", got)
	}
	ch.expect(422, "PUT", "/api/v1/pins/"+f["id"].(string), nil)
	br.expect(404, "PUT", "/api/v1/pins/"+secret, nil)
	h.expect(404, "PUT", "/api/v1/pins/"+secret, nil) // an admin override isn't a pin
	if len(ids(br.ok("GET", "/api/v1/pins", nil))) != 0 {
		t.Fatal("pins are per person")
	}

	// Trashed pins drop out of the list and come back on restore.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+a, nil)
	if got := ids(ch.ok("GET", "/api/v1/pins", nil)); len(got) != 1 || got[0] != b {
		t.Fatalf("trashed pin listed: %v", got)
	}
	ch.ok("POST", "/api/v1/nodes/"+a+"/restore", nil)
	if len(ids(ch.ok("GET", "/api/v1/pins", nil))) != 2 {
		t.Fatal("restored pin missing")
	}
	ch.expect(204, "DELETE", "/api/v1/pins/"+a, nil)
	ch.expect(204, "DELETE", "/api/v1/pins/"+a, nil)
	for i := range 49 {
		ch.expect(204, "PUT", "/api/v1/pins/"+ch.mkdir(root, "P"+strconv.Itoa(i)), nil)
	}
	ch.expect(422, "PUT", "/api/v1/pins/"+a, nil)
}

func TestFolderPreviews(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	parent := ch.mkdir(root, "Site")
	photos := ch.mkdir(parent, "Photos")
	ch.mkdir(parent, "Empty")
	secret := ch.mkdir(parent, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	thumb := func(folder, name string) string {
		n := ch.upload(folder, name, "image/jpeg", []byte(name))
		vid := n["current_version"].(map[string]any)["id"].(string)
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1::uuid, 'thumbnail', 'derived/'||$1::text||'/t.webp', 'image/webp', 1)`, vid); err != nil {
			t.Fatal(err)
		}
		return n["id"].(string)
	}
	var made []string
	for i := range 5 {
		made = append(made, thumb(photos, "IMG_"+strconv.Itoa(i)+".jpg"))
	}
	ch.upload(photos, "notes.txt", "text/plain", []byte("no thumbnail"))
	thumb(secret, "private.jpg")

	previews := func(c *client) map[string][]map[string]any {
		out := map[string][]map[string]any{}
		for _, x := range list(c.ok("GET", "/api/v1/nodes/"+parent+"/children", nil)["items"]) {
			if x["kind"] == "folder" {
				out[x["name"].(string)] = list(x["preview"])
			}
		}
		return out
	}
	got := previews(ch)
	if len(got["Photos"]) != 4 || got["Photos"][0]["id"] != made[4] || len(got["Empty"]) != 0 || len(got["Secret"]) != 1 {
		t.Fatalf("previews: %v", got)
	}
	if got["Photos"][0]["version_id"] == nil {
		t.Fatal("preview needs the version id for the thumbnail URL")
	}
	// Ben can't open Secret, so it's neither listed nor previewed.
	if gb := previews(br); gb["Secret"] != nil || len(gb["Photos"]) != 4 {
		t.Fatalf("member2 previews: %v", gb)
	}
	// An admin sees Secret through the audited override, but not its contents.
	if gh := previews(h); len(gh["Secret"]) != 0 || len(gh["Photos"]) != 4 {
		t.Fatalf("admin override leaked a preview: %v", gh["Secret"])
	}
}

func TestLiveActivity(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})

	up := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": root, "name": "Survey.e57", "size": 40 << 20, "mime": "application/octet-stream"})
	ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": secret, "name": "Merger.pdf", "size": 10, "mime": "application/pdf"})
	putPart(t, partURLs(up)[1], randomBytes(16<<20))
	done := ch.upload(root, "Plans.pdf", "application/pdf", []byte("%PDF plans"))

	mine := ch.ok("GET", "/api/v1/activity/live", nil)
	ups := list(mine["uploads"])
	if len(ups) != 2 || mine["queue"] != nil {
		t.Fatalf("mine uploads: %v", mine)
	}
	var survey map[string]any
	for _, u := range ups {
		if u["name"] == "Survey.e57" {
			survey = u
		}
	}
	if survey == nil || survey["uploaded_bytes"].(float64) != 16<<20 || survey["user"].(map[string]any)["email"] == "" {
		t.Fatalf("survey upload: %v", ups)
	}
	jobs := list(mine["processing"])
	if len(jobs) != 1 || jobs[0]["name"] != "Plans.pdf" || jobs[0]["stage"] != "extract" || jobs[0]["status"] != "queued" {
		t.Fatalf("processing: %v", jobs)
	}

	if other := br.ok("GET", "/api/v1/activity/live", nil); len(list(other["uploads"])) != 0 || len(list(other["processing"])) != 0 {
		t.Fatalf("someone else's activity leaked: %v", other)
	}
	br.expect(403, "GET", "/api/v1/activity/live?scope=all", nil)
	br.expect(422, "GET", "/api/v1/activity/live?scope=everything", nil)

	// A failed job shows its error; admins see everyone's, with restricted names masked.
	if _, err := e.pool.Exec(e.ctx, `UPDATE jobs SET status = 'failed', finished_at = now(), last_error = 'pdf: broken xref' WHERE payload->>'version_id' = $1`,
		done["current_version"].(map[string]any)["id"]); err != nil {
		t.Fatal(err)
	}
	all := h.ok("GET", "/api/v1/activity/live?scope=all", nil)
	names := map[string]bool{}
	for _, u := range list(all["uploads"]) {
		names[u["name"].(string)] = true
	}
	if !names["Survey.e57"] || names["Merger.pdf"] || !names["(restricted area)"] {
		t.Fatalf("admin uploads: %v", names)
	}
	j := list(all["processing"])
	if len(j) != 1 || j[0]["status"] != "failed" || j[0]["error"] != "pdf: broken xref" {
		t.Fatalf("admin processing: %v", j)
	}
	q := all["queue"].(map[string]any)["extract"].(map[string]any)
	if q["failed_24h"].(float64) != 1 {
		t.Fatalf("queue: %v", all["queue"])
	}
}
