package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// The browser's "Storage rejected the upload (404)": two starts of the same
// local file into the same folder (dropped twice, a second tab, the
// "Unfinished" list) resume the same pending upload and so share one
// multipart upload. When one finishes and completes it, storage answers the
// other's next part PUT with 404 NoSuchUpload; aborting it does the same.
// Completing again is what tells the client which: the file (it is there),
// or gone (start afresh).
func TestUploadSharedResumeStorage404(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	folder := h.mkdir(h.root(), "Models")
	data := bytes.Repeat([]byte("x"), 40<<20) // over the 32 MiB single-PUT limit: multipart
	start := func(name, fp string) map[string]any {
		code, b, _ := h.do("POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": name, "size": len(data),
			"mime": "application/octet-stream", "fingerprint": fp})
		if code != 200 && code != 201 {
			t.Fatalf("start: %d %s", code, b)
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	// Storage answers 404 before reading the part and closes the
	// connection. Sent plainly, the 16 MiB body races that close and loses
	// often under load (a broken pipe instead of the answer, on every retry
	// alike), so the PUT waits for storage's word before sending the body
	// (storagePutExpect): the 404 is then always read. It must say
	// NoSuchUpload, the case clients are told to settle with complete.
	putStatus := func(u string, body []byte) int {
		code, b := storagePutExpect(t, u, body)
		if code == http.StatusNotFound && !bytes.Contains(b, []byte("NoSuchUpload")) {
			t.Fatalf("part PUT: 404 without NoSuchUpload: %s", b)
		}
		return code
	}
	firstPart := func(tk map[string]any) string { return list(tk["parts"])[0]["url"].(string) }

	t.Run("completed by the other task", func(t *testing.T) {
		one := start("model_a.skp", "v1|model_a.skp|1|1")
		two := start("model_a.skp", "v1|model_a.skp|1|1")
		if one["method"] != "multipart" || two["upload_id"] != one["upload_id"] || two["resumed"] != true {
			t.Fatalf("the second start should resume the first: %v / %v", one["upload_id"], two["upload_id"])
		}
		parts := putParts(t, one, data)
		node := h.ok("POST", "/api/v1/uploads/"+one["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
		if got := putStatus(firstPart(two), data[:16<<20]); got != http.StatusNotFound {
			t.Fatalf("part PUT after the shared upload completed: %d, want 404 (NoSuchUpload)", got)
		}
		again := h.ok("POST", "/api/v1/uploads/"+two["upload_id"].(string)+"/complete", map[string]any{})
		if again["id"] != node["id"] {
			t.Fatalf("complete after 404: %v, want the same file %v", again["id"], node["id"])
		}
	})

	t.Run("aborted elsewhere", func(t *testing.T) {
		one := start("model_b.skb", "v1|model_b.skb|1|1")
		h.expect(204, "DELETE", "/api/v1/uploads/"+one["upload_id"].(string), nil)
		if got := putStatus(firstPart(one), data[:16<<20]); got != http.StatusNotFound {
			t.Fatalf("part PUT after abort: %d, want 404", got)
		}
		if code, b, _ := h.do("POST", "/api/v1/uploads/"+one["upload_id"].(string)+"/complete", map[string]any{}); code != 404 && code != 410 {
			t.Fatalf("complete after abort: %d %s, want gone", code, b)
		}
		// Starting again begins afresh rather than resuming what storage lost.
		if fresh := start("model_b.skb", "v1|model_b.skb|1|1"); fresh["upload_id"] == one["upload_id"] {
			t.Fatalf("resumed an aborted upload")
		}
	})
}
