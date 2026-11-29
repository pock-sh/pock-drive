package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

// A typo still finds the file by name, but only when no name holds the
// words as typed, only for words long enough to tell a typo from another
// word, and only for enough of the query's words.
func TestSearchTypoNames(t *testing.T) {
	e := setup(t, "") // names and keywords only
	ch := e.as(member)
	root := ch.root()
	ch.upload(root, "Kitchen_set.usd", "application/octet-stream", []byte("u"))
	ch.upload(root, "Kitchn notes.txt", "text/plain", []byte("n"))
	ch.mkdir(root, "Melbourne office")
	ch.upload(root, "Fork_payload.usd", "application/octet-stream", []byte("u"))
	ch.upload(root, "request.json", "application/json", []byte("{}"))
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	search := func(q string) []string { return hitNames(ch.ok("GET", "/api/v1/search?q="+url.QueryEscape(q), nil)) }
	if got := search("kitchen"); len(got) != 1 || got[0] != "Kitchen_set.usd" {
		t.Fatalf("a name holds the word: no typo matches: %v", got)
	}
	if got := search("kitchn"); len(got) != 1 || got[0] != "Kitchn notes.txt" {
		t.Fatalf("a name holds the word as typed: no near names: %v", got)
	}
	if got := search("kitchen sett"); len(got) == 0 || got[0] != "Kitchen_set.usd" {
		t.Fatalf("typo: the nearest name first: %v", got)
	}
	if got := search("melborne"); len(got) != 1 || got[0] != "Melbourne office" {
		t.Fatalf("typo: %v", got)
	}
	res := ch.ok("GET", "/api/v1/search?q=melborne", nil)
	if h := list(res["items"])[0]; h["relevance"].(float64) >= 0.7 {
		t.Fatalf("a near name is a partial match, not a strong one: %v", h)
	}
	// Four letters: "park" is as near "Fork_payload" as a typo would be.
	if got := search("park"); len(got) != 0 {
		t.Fatalf("short word: %v", got)
	}
	// One long word of three telling words is not enough of the query.
	if got := search("request a demo form"); len(got) != 0 {
		t.Fatalf("coverage: %v", got)
	}
}

// The reranker reads text. A picture or a video shot carries only its file
// name as text, so the reranker can't judge it: similarity does, as without
// a reranker, while text hits are still the reranker's to judge.
func TestSearchRerankPictures(t *testing.T) {
	unit := make([]float32, 768)
	unit[0] = 1
	embedStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": unit}}})
	}))
	defer embedStub.Close()
	rr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		// It knows nothing of giraffes in "IMG_0412.jpg" or in an invoice.
		res := []map[string]any{}
		for i := range in.Documents {
			res = append(res, map[string]any{"index": i, "relevance_score": 0.0001})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	}))
	defer rr.Close()
	e := setup(t, embedStub.URL)
	ch := e.as(member)
	root := ch.root()
	v := func(c float32) pgvector.Vector { return unitVec(map[int]float32{0: c, 1: 1 - c}) }
	photo := ch.upload(root, "IMG_0412.jpg", "image/jpeg", []byte("j"))["id"].(string)
	inv := ch.upload(root, "Invoice.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	pv, iv := v(0.9), v(0.85)
	e.chunkAs(photo, 0, "image", "IMG_0412.jpg", map[string]any{}, &pv)
	e.chunk(inv, 0, "Amount payable within 30 days.", map[string]any{"page": 1}, &iv)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	e.svc.Rerank = rerank.New(rr.URL, "", "qwen3-reranker-0.6b-q8_0", time.Second)
	e.svc.Rerank.Probabilities = true
	res := ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("giraffe"), nil)
	got := hitNames(res)
	if res["reranked"] != true || len(got) != 1 || got[0] != "IMG_0412.jpg" || res["hidden"].(float64) != 1 {
		t.Fatalf("the photo stays on its similarity, the invoice goes on the reranker's word: %v %v", got, res)
	}
	if rel := list(res["items"])[0]["relevance"].(float64); rel < 0.9 {
		t.Fatalf("relevance from similarity 0.99: %v", rel)
	}
	if !strings.Contains(strings.Join(hitNames(ch.ok("GET", "/api/v1/search?all=1&q=giraffe", nil)), ","), "Invoice.pdf") {
		t.Fatal("the invoice should be held back, not lost")
	}
}
