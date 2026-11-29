package e2e

import (
	"bytes"
	"hash/crc32"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func putPart(t *testing.T, url string, body []byte) {
	t.Helper()
	req, _ := http.NewRequest("PUT", url, bytes.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT part: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT part: %d %s", resp.StatusCode, b)
	}
}

func (c *client) head(path string) (int, string, http.Header) {
	c.e.t.Helper()
	code, b, h := c.do("HEAD", path, nil)
	return code, string(b), h
}

func partURLs(m map[string]any) map[int]string {
	out := map[int]string{}
	for _, p := range list(m["parts"]) {
		out[int(p["number"].(float64))] = p["url"].(string)
	}
	return out
}

func partNumbers(m map[string]any, key string) []int {
	var out []int
	for _, p := range list(m[key]) {
		out = append(out, int(p["number"].(float64)))
	}
	return out
}

func randomBytes(n int) []byte {
	r := rand.New(rand.NewPCG(uint64(n), 7))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.IntN(256))
	}
	return b
}

func TestResumableUpload(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	data := randomBytes(40 << 20) // 16 + 16 + 8 MiB
	const mb = 1 << 20
	part := func(n int) []byte { return data[(n-1)*16*mb : min(n*16*mb, len(data))] }
	start := map[string]any{"parent_id": root, "name": "survey.e57", "size": len(data), "mime": "application/octet-stream", "fingerprint": "survey.e57|41943040|1761470000"}

	tk := ch.expect(201, "POST", "/api/v1/uploads", start)
	id := tk["upload_id"].(string)
	if tk["part_size"].(float64) != 16*mb || tk["part_count"].(float64) != 3 || len(partURLs(tk)) != 3 || tk["resumed"] != false {
		t.Fatalf("ticket: %v", tk)
	}
	urls := partURLs(tk)
	putPart(t, urls[1], part(1))
	putPart(t, urls[3], part(3))

	// Completing early says what's wrong instead of assembling a broken file.
	res := ch.expect(409, "POST", "/api/v1/uploads/"+id+"/complete", map[string]any{})
	if res["error"] != "upload_incomplete" || !strings.Contains(res["message"].(string), "[2]") {
		t.Fatalf("early complete: %v", res)
	}

	// After a reload the unfinished upload is listed, with its progress.
	pending := list(ch.ok("GET", "/api/v1/uploads", nil)["items"])
	if len(pending) != 1 || pending[0]["upload_id"] != id || pending[0]["fingerprint"] != start["fingerprint"] {
		t.Fatalf("pending uploads: %v", pending)
	}
	st := ch.ok("GET", "/api/v1/uploads/"+id, nil)
	if got := partNumbers(st, "uploaded"); len(got) != 2 || got[0] != 1 || got[1] != 3 || st["uploaded_bytes"].(float64) != 24*mb {
		t.Fatalf("status: %v", st)
	}

	// Starting the same file again resumes it: only part 2 is asked for.
	again := ch.expect(201, "POST", "/api/v1/uploads", start)
	if again["upload_id"] != id || again["resumed"] != true || len(partURLs(again)) != 1 || partURLs(again)[2] == "" {
		t.Fatalf("resume: %v", again)
	}

	// Fresh part URLs on demand; bad requests are refused.
	fresh := ch.ok("POST", "/api/v1/uploads/"+id+"/parts", map[string]any{"numbers": []int{2, 2}})
	if len(partURLs(fresh)) != 1 {
		t.Fatalf("fresh urls: %v", fresh)
	}
	ch.expect(422, "POST", "/api/v1/uploads/"+id+"/parts", map[string]any{"numbers": []int{4}})
	many := make([]int, 101)
	for i := range many {
		many[i] = 1
	}
	ch.expect(422, "POST", "/api/v1/uploads/"+id+"/parts", map[string]any{"numbers": many})
	e.as(member2).expect(404, "GET", "/api/v1/uploads/"+id, nil)
	e.as(member2).expect(404, "POST", "/api/v1/uploads/"+id+"/parts", map[string]any{"numbers": []int{2}})

	// A part of the wrong length doesn't count; re-sending it fixes it.
	putPart(t, partURLs(fresh)[2], []byte("x"))
	if got := partNumbers(ch.ok("GET", "/api/v1/uploads/"+id, nil), "uploaded"); len(got) != 2 {
		t.Fatalf("short part should not count: %v", got)
	}
	ch.expect(409, "POST", "/api/v1/uploads/"+id+"/complete", map[string]any{})
	putPart(t, partURLs(fresh)[2], part(2))

	// Complete needs no ETags from the client, and is safe to repeat.
	n := ch.ok("POST", "/api/v1/uploads/"+id+"/complete", map[string]any{})
	if n["size"].(float64) != float64(len(data)) {
		t.Fatalf("completed: %v", n)
	}
	if again := ch.ok("POST", "/api/v1/uploads/"+id+"/complete", map[string]any{}); again["id"] != n["id"] {
		t.Fatalf("repeat complete: %v", again)
	}
	if len(list(ch.ok("GET", "/api/v1/uploads", nil)["items"])) != 0 {
		t.Fatal("completed upload still pending")
	}
	if _, b, _ := ch.get("/api/v1/nodes/"+n["id"].(string)+"/download", nil); !bytes.Equal([]byte(b), data) {
		t.Fatal("downloaded bytes differ from upload")
	}
	// The same fingerprint again is a new upload now (the old one finished).
	start["conflict"] = "rename"
	if tk2 := ch.expect(201, "POST", "/api/v1/uploads", start); tk2["upload_id"] == id || tk2["resumed"] != false {
		t.Fatalf("finished upload must not be resumed: %v", tk2)
	}

	// Part size scales with the file so big files fit S3's 10,000 parts.
	huge := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": root, "name": "scan.las", "size": 60 << 30, "mime": "application/octet-stream"})
	if huge["part_size"].(float64) != 16*mb || huge["part_count"].(float64) != 3840 || len(partURLs(huge)) != 32 {
		t.Fatalf("60 GiB ticket: part_size %v count %v urls %d", huge["part_size"], huge["part_count"], len(partURLs(huge)))
	}
	ch.expect(204, "DELETE", "/api/v1/uploads/"+huge["upload_id"].(string), nil)
	biggest := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": root, "name": "max.bin", "size": 5 << 40, "mime": "application/octet-stream"})
	if ps, pc := biggest["part_size"].(float64), biggest["part_count"].(float64); ps != 525*mb || pc > 10000 {
		t.Fatalf("5 TiB ticket: part_size %v count %v", ps, pc)
	}
	ch.expect(204, "DELETE", "/api/v1/uploads/"+biggest["upload_id"].(string), nil)
	ch.expect(422, "POST", "/api/v1/uploads", map[string]any{"parent_id": root, "name": "too.big", "size": 5<<40 + 1})

	// Upload links resume the same way, without revealing drive ids.
	inbox := ch.mkdir(root, "Inbox")
	ul := ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "upload"})
	ub := "/api/public/links/" + ul["url"].(string)[strings.LastIndex(ul["url"].(string), "/s/")+3:]
	anon := e.anon()
	ls := map[string]any{"name": "site.mp4", "size": len(data), "mime": "video/mp4", "fingerprint": "site.mp4|1"}
	lt := anon.expect(201, "POST", ub+"/uploads", ls)
	lid := lt["upload_id"].(string)
	putPart(t, partURLs(lt)[1], part(1))
	lst := anon.ok("GET", ub+"/uploads/"+lid, nil)
	if lst["node_id"] != nil || lst["parent_id"] != nil || len(partNumbers(lst, "uploaded")) != 1 {
		t.Fatalf("link upload status: %v", lst)
	}
	lr := anon.expect(201, "POST", ub+"/uploads", ls)
	if lr["upload_id"] != lid || len(partURLs(lr)) != 2 {
		t.Fatalf("link resume: %v", lr)
	}
	lp := partURLs(anon.ok("POST", ub+"/uploads/"+lid+"/parts", map[string]any{"numbers": []int{2, 3}}))
	putPart(t, lp[2], part(2))
	putPart(t, lp[3], part(3))
	if done := anon.ok("POST", ub+"/uploads/"+lid+"/complete", map[string]any{}); done["size"].(float64) != float64(len(data)) {
		t.Fatalf("link complete: %v", done)
	}
	ab := anon.expect(201, "POST", ub+"/uploads", map[string]any{"name": "oops.bin", "size": 64 << 20})
	anon.expect(204, "DELETE", ub+"/uploads/"+ab["upload_id"].(string), nil)
	anon.expect(404, "GET", ub+"/uploads/"+ab["upload_id"].(string), nil)
}

func TestDownloadResume(t *testing.T) {
	e := setup(t, "")
	ch, h := e.as(member), e.as(admin)
	root := ch.root()
	data := randomBytes(100_000)
	f := ch.upload(ch.mkdir(root, "Models"), "model.rvt", "application/octet-stream", data)
	path := "/api/v1/nodes/" + f["id"].(string) + "/download"

	code, body, hd := ch.get(path, nil)
	if code != 200 || body != string(data) || hd.Get("Content-Length") != "100000" || hd.Get("Accept-Ranges") != "bytes" ||
		hd.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment;") || hd.Get("ETag") == "" {
		t.Fatalf("download: %d %v", code, hd)
	}
	etag := hd.Get("ETag")
	code, body, hd = ch.get(path, map[string]string{"Range": "bytes=50000-", "If-Range": etag})
	if code != 206 || body != string(data[50000:]) || hd.Get("Content-Range") != "bytes 50000-99999/100000" {
		t.Fatalf("resume: %d %v", code, hd)
	}
	if code, body, _ = ch.get(path, map[string]string{"Range": "bytes=50000-", "If-Range": `"stale"`}); code != 200 || len(body) != len(data) {
		t.Fatalf("stale If-Range must send the whole file: %d %d", code, len(body))
	}
	// The worker hashing the file later must not change the ETag: a download
	// begun before then still resumes.
	if _, err := e.pool.Exec(e.ctx, `UPDATE versions SET sha256 = repeat('ab', 32) WHERE id = $1`, f["current_version"].(map[string]any)["id"]); err != nil {
		t.Fatal(err)
	}
	if c, b, hh := ch.get(path, map[string]string{"Range": "bytes=99990-", "If-Range": etag}); c != 206 || b != string(data[99990:]) || hh.Get("ETag") != etag ||
		!strings.HasPrefix(hh.Get("Repr-Digest"), "sha-256=:") {
		t.Fatalf("resume after hashing: %d %v", c, hh)
	}
	// The resume isn't audited as a second download.
	if ev := list(h.ok("GET", "/api/v1/admin/events?type=file.downloaded", nil)["items"]); len(ev) != 2 {
		t.Fatalf("file.downloaded events: %d", len(ev))
	}
	if c, _, _ := e.as(contractor).get(path, nil); c != 404 {
		t.Fatalf("no access: %d", c)
	}

	// Share links: download mode streams the same way; view mode can't.
	dl := ch.expect(201, "POST", "/api/v1/nodes/"+f["id"].(string)+"/links", map[string]any{"mode": "download"})
	base := "/api/public/links/" + dl["url"].(string)[strings.LastIndex(dl["url"].(string), "/s/")+3:]
	if c, b, hh := e.anon().get(base+"/download", map[string]string{"Range": "bytes=0-9"}); c != 206 || b != string(data[:10]) || hh.Get("ETag") != etag {
		t.Fatalf("link download: %d", c)
	}
	vl := ch.expect(201, "POST", "/api/v1/nodes/"+f["id"].(string)+"/links", map[string]any{"mode": "view"})
	vbase := "/api/public/links/" + vl["url"].(string)[strings.LastIndex(vl["url"].(string), "/s/")+3:]
	if c, _, _ := e.anon().get(vbase+"/download", nil); c != 403 {
		t.Fatalf("view link download: %d", c)
	}
}

func TestExactZip(t *testing.T) {
	e := setup(t, "")
	ch, h := e.as(member), e.as(admin)
	root := ch.root()
	proj := ch.mkdir(root, "Handover")
	sub := ch.mkdir(proj, "Drawings")
	files := map[string][]byte{"a.pdf": randomBytes(70_000), "b.dwg": randomBytes(33 << 20)}
	ch.upload(proj, "a.pdf", "application/pdf", files["a.pdf"])
	ch.upload(sub, "b.dwg", "application/octet-stream", files["b.dwg"])
	path := "/api/v1/nodes/" + proj + "/zip"

	// Before the worker has checksummed the files: a streamed zip, no length.
	code, body, hd := ch.get(path, nil)
	if code != 200 || hd.Get("Content-Length") != "" || hd.Get("Accept-Ranges") != "" {
		t.Fatalf("streamed zip: %d %v", code, hd)
	}
	zipNames(t, []byte(body))

	// Simulate the worker's checksums; now the archive is laid out exactly.
	for name, b := range files {
		if _, err := e.pool.Exec(e.ctx, `UPDATE versions v SET crc32 = $1 FROM nodes n WHERE n.current_version_id = v.id AND n.name = $2`,
			int64(crc32.ChecksumIEEE(b)), name); err != nil {
			t.Fatal(err)
		}
	}
	code, body, hd = ch.get(path, nil)
	size, _ := strconv.Atoi(hd.Get("Content-Length"))
	if code != 200 || size != len(body) || hd.Get("Accept-Ranges") != "bytes" || hd.Get("ETag") == "" {
		t.Fatalf("exact zip: %d len=%s got=%d %v", code, hd.Get("Content-Length"), len(body), hd)
	}
	got := zipNames(t, []byte(body))
	if got["Handover/a.pdf"] != string(files["a.pdf"]) || got["Handover/Drawings/b.dwg"] != string(files["b.dwg"]) {
		t.Fatalf("exact zip contents: %v", keys(got))
	}
	etag := hd.Get("ETag")
	if c, hb, h3 := ch.head(path); c != 200 || hb != "" || h3.Get("Content-Length") != strconv.Itoa(size) || h3.Get("ETag") != etag {
		t.Fatalf("HEAD exact zip: %d %v", c, h3)
	}
	if _, again, h2 := ch.get(path, nil); again != body || h2.Get("ETag") != etag {
		t.Fatal("the same folder must zip to the same bytes")
	}

	// Resume in pieces, across file boundaries.
	var whole strings.Builder
	for _, r := range [][2]int{{0, 999}, {1000, size / 2}, {size/2 + 1, size - 1}} {
		c, part, hh := ch.get(path, map[string]string{"Range": "bytes=" + strconv.Itoa(r[0]) + "-" + strconv.Itoa(r[1]), "If-Range": etag})
		if c != 206 || len(part) != r[1]-r[0]+1 || hh.Get("Content-Range") != "bytes "+strconv.Itoa(r[0])+"-"+strconv.Itoa(r[1])+"/"+strconv.Itoa(size) {
			t.Fatalf("zip range %v: %d %v", r, c, hh)
		}
		whole.WriteString(part)
	}
	if whole.String() != body {
		t.Fatal("zip pieced together from ranges differs")
	}
	if c, tail, _ := ch.get(path, map[string]string{"Range": "bytes=-22"}); c != 206 || tail != body[size-22:] {
		t.Fatalf("suffix range: %d", c)
	}
	if c, _, _ := ch.get(path, map[string]string{"Range": "bytes=" + strconv.Itoa(size) + "-"}); c != 416 {
		t.Fatalf("range past the end: %d", c)
	}

	// Changing the folder changes the archive: a stale resume gets it whole.
	ch.upload(proj, "c.txt", "text/plain", []byte("late addition"))
	if _, err := e.pool.Exec(e.ctx, `UPDATE versions v SET crc32 = $1 FROM nodes n WHERE n.current_version_id = v.id AND n.name = 'c.txt'`,
		int64(crc32.ChecksumIEEE([]byte("late addition")))); err != nil {
		t.Fatal(err)
	}
	c, all, hh := ch.get(path, map[string]string{"Range": "bytes=1000-", "If-Range": etag})
	if c != 200 || hh.Get("ETag") == etag || zipNames(t, []byte(all))["Handover/c.txt"] != "late addition" {
		t.Fatalf("stale zip resume: %d", c)
	}

	// Ranged resumes aren't audited as new downloads: 3 whole requests, the
	// first range (from 0) and the stale resume that was sent whole.
	if ev := list(h.ok("GET", "/api/v1/admin/events?type=download.zip", nil)["items"]); len(ev) != 5 {
		t.Fatalf("download.zip events: %d", len(ev))
	}
}
