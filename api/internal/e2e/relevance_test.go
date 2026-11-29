package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

// Keywords match by stem and by most words, not every word; filenames too.
func TestSearchKeywordCoverage(t *testing.T) {
	e := setup(t, "") // no embedder: keywords and names alone
	ch := e.as(member)
	root := ch.root()
	dir := ch.mkdir(root, "Reports")
	fire := ch.upload(dir, "L3 assessment.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	rfi := ch.upload(dir, "Bracket query.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	named := ch.upload(dir, "Fire_Report_Collins.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	ch.upload(dir, "Fire extinguisher log.xlsx", "application/vnd.ms-excel", []byte("x"))
	e.chunk(fire, 0, "The fire engineering report confirms the building satisfies the safety requirements of the code.", map[string]any{"page": 1}, nil)
	e.chunk(rfi, 0, "RFI-042: the curtain wall bracket at gridline C/7 clashes with the slab edge.", map[string]any{"page": 2}, nil)
	e.chunk(named, 0, "Basement car park.", map[string]any{"page": 1}, nil)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	search := func(q string) map[string]any { return ch.ok("GET", "/api/v1/search?q="+url.QueryEscape(q), nil) }
	// Plural, and "fire" + "report" by stem: the passage and the name.
	if got := hitNames(search("fire reports")); len(got) < 2 || !contains(got, "L3 assessment.pdf") || !contains(got, "Fire_Report_Collins.pdf") {
		t.Fatalf("stems: %v", got)
	}
	// A question: most of its telling words, none of its stop words.
	res := search("does the building meet fire safety requirements")
	if got := hitNames(res); len(got) == 0 || got[0] != "L3 assessment.pdf" {
		t.Fatalf("question: %v", got)
	}
	if h := list(res["items"])[0]; h["relevance"].(float64) < 0.3 || h["match"] != "keyword" {
		t.Fatalf("question hit: %v", h)
	}
	// Codes stay literal.
	for _, q := range []string{"RFI-042", "C/7 bracket"} {
		if got := hitNames(search(q)); len(got) != 1 || got[0] != "Bracket query.pdf" {
			t.Fatalf("%s: %v", q, got)
		}
	}
	// One telling word in five is not a match.
	if got := hitNames(search("fire hiking trails in tasmania")); len(got) != 0 {
		t.Fatalf("weak partial match: %v", got)
	}
	// Every word as written ranks first and reads as a strong match.
	res = search("fire engineering report")
	if h := list(res["items"])[0]; h["node"].(map[string]any)["name"] != "L3 assessment.pdf" || h["relevance"].(float64) < 0.7 {
		t.Fatalf("literal: %v", res["items"])
	}
	// The live box still wants every word in the name.
	if got := hitNames(ch.ok("GET", "/api/v1/search?quick=1&q="+url.QueryEscape("fire report"), nil)); len(got) != 1 || got[0] != "Fire_Report_Collins.pdf" {
		t.Fatalf("quick: %v", got)
	}
}

// Meaning-only hits need the similarity floor; nonsense finds nothing, and
// all=1 shows what was held back.
func TestSearchRelevanceFloor(t *testing.T) {
	// Questions about stairs embed on axis 0; anything else on axis 9.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i, s := range in.Input {
			v := unitVec(map[int]float32{9: 1})
			if strings.Contains(s, "stair") {
				v = unitVec(map[int]float32{0: 1})
			}
			data = append(data, map[string]any{"index": i, "embedding": v.Slice()})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch := e.as(member)
	root := ch.root()
	spec := ch.upload(root, "Spec.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	notes := ch.upload(root, "Notes.docx", "application/msword", []byte("d"))["id"].(string)
	other := ch.upload(root, "Other.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	// cos 0.8 and 0.62 with the stairs axis; the third is unrelated (0.5
	// with everything, the band this model gives unrelated text).
	near, weak, junk := unitVec(map[int]float32{0: 0.8, 1: 0.6}), unitVec(map[int]float32{0: 0.62, 1: 0.7846}), unitVec(map[int]float32{0: 0.5, 9: 0.5, 2: 0.707})
	e.chunk(spec, 0, "Two fire-isolated egress routes per storey.", map[string]any{"page": 12}, &near)
	e.chunk(notes, 0, "The client asked about the lobby joinery.", map[string]any{"paragraph": 2}, &weak)
	e.chunk(other, 0, "Rainwater tank in the basement.", map[string]any{"page": 1}, &junk)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	res := ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("how wide are the stairs"), nil)
	got := hitNames(res)
	if len(got) != 1 || got[0] != "Spec.pdf" || res["hidden"].(float64) != 1 || res["reranked"] != false {
		t.Fatalf("floor: %v %v", got, res)
	}
	if rel := list(res["items"])[0]["relevance"].(float64); rel < 0.9 {
		t.Fatalf("cos 0.8 should read as strong: %v", rel)
	}
	// all=1 brings back the weaker one, not the noise.
	if all := hitNames(ch.ok("GET", "/api/v1/search?all=1&q="+url.QueryEscape("how wide are the stairs"), nil)); len(all) != 2 || all[1] != "Notes.docx" {
		t.Fatalf("all=1: %v", all)
	}
	// Nonsense: nothing, and nothing held back worth showing.
	res = ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("pizza recipe with mozzarella"), nil)
	if len(list(res["items"])) != 0 || res["hidden"].(float64) != 0 {
		t.Fatalf("nonsense: %v", res)
	}
}

// The reranker orders and judges; when it fails, search still answers.
func TestSearchRerank(t *testing.T) {
	unit := make([]float32, 768)
	unit[0] = 1
	embedStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": unit}}})
	}))
	defer embedStub.Close()
	var calls, fail, slow atomic.Int32
	var lastAuth atomic.Value
	rr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		lastAuth.Store(r.Header.Get("Authorization"))
		if fail.Load() == 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		if slow.Load() == 1 {
			time.Sleep(300 * time.Millisecond)
		}
		var in struct {
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		// Probabilities, like Qwen3-Reranker: it prefers the spec.
		res := []map[string]any{}
		for i, d := range in.Documents {
			p := 0.0001
			switch {
			case strings.Contains(d, "Spec"):
				p = 0.99
			case strings.Contains(d, "Minutes"):
				p = 0.3
			}
			res = append(res, map[string]any{"index": i, "relevance_score": p})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	}))
	defer rr.Close()
	e := setup(t, embedStub.URL)
	ch := e.as(member)
	root := ch.root()
	v := func(c float32) pgvector.Vector { return unitVec(map[int]float32{0: c, 1: 1 - c}) }
	spec := ch.upload(root, "Spec.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	mins := ch.upload(root, "Minutes 14 Oct.docx", "application/msword", []byte("d"))["id"].(string)
	junk := ch.upload(root, "Invoice.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	a, b, c := v(0.95), v(0.9), v(0.85)
	e.chunk(spec, 0, "Plant: chillers on the roof.", map[string]any{"page": 4}, &a)
	e.chunk(mins, 0, "Agreed to move the plant room to the roof.", map[string]any{"paragraph": 3}, &b)
	e.chunk(junk, 0, "Amount payable within 30 days.", map[string]any{"page": 1}, &c)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	q := "/api/v1/search?q=" + url.QueryEscape("where did we decide to put the plant room")
	plain := hitNames(ch.ok("GET", q, nil))
	if len(plain) != 3 || plain[0] != "Minutes 14 Oct.docx" {
		t.Fatalf("without a reranker: %v", plain)
	}
	e.svc.Rerank = rerank.New(rr.URL, "rk", "qwen3-reranker-0.6b-q8_0", 200*time.Millisecond)
	e.svc.Rerank.Probabilities = true
	res := ch.ok("GET", q, nil)
	got := hitNames(res)
	if res["reranked"] != true || len(got) != 2 || got[0] != "Spec.pdf" || got[1] != "Minutes 14 Oct.docx" || res["hidden"].(float64) != 1 {
		t.Fatalf("reranked: %v %v", got, res)
	}
	items := list(res["items"])
	if r0, r1 := items[0]["relevance"].(float64), items[1]["relevance"].(float64); r0 < 0.9 || r1 < 0.2 || r1 > 0.5 || items[0]["score"].(float64) != 1 {
		t.Fatalf("relevance: %v %v", r0, r1)
	}
	if lastAuth.Load() != "Bearer rk" {
		t.Fatalf("auth: %v", lastAuth.Load())
	}
	// Passages too.
	ps := list(ch.ok("GET", "/api/v1/nodes/"+root+"/passages?q="+url.QueryEscape("where did we decide to put the plant room"), nil)["passages"])
	if len(ps) != 2 || ps[0]["name"] != "Spec.pdf" || ps[0]["relevance"].(float64) < 0.9 {
		t.Fatalf("reranked passages: %v", ps)
	}
	// A failing or slow reranker degrades to fusion order, not an error.
	for _, mode := range []*atomic.Int32{&fail, &slow} {
		mode.Store(1)
		before := calls.Load()
		res = ch.ok("GET", q, nil)
		if res["reranked"] != false || len(hitNames(res)) != 3 || calls.Load() == before {
			t.Fatalf("degraded: %v", res)
		}
		mode.Store(0)
	}
}

// A chunk found by both keywords and meaning is one snippet, not two.
func TestSearchSnippetsOncePerChunk(t *testing.T) {
	unit := make([]float32, 768)
	unit[0] = 1
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": unit}}})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch := e.as(member)
	root := ch.root()
	mins := ch.upload(root, "minutes.txt", "text/plain", []byte("m"))["id"].(string)
	v := unitVec(map[int]float32{0: 1})
	e.chunk(mins, 0, "Minutes. The meeting decided the chillers are installed on the roof.", map[string]any{"char": 0}, &v)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	res := ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("what was decided in the meeting"), nil)
	items := list(res["items"])
	if len(items) != 1 || items[0]["match"] != "both" {
		t.Fatalf("want one hit from both sides: %v", items)
	}
	if snips := items[0]["snippets"].([]any); len(snips) != 1 {
		t.Fatalf("one chunk, one snippet: %v", snips)
	}
}

// A video's shots and sound windows are snippets of their time (and still),
// never of the file name they carry as content.
func TestSearchMediaSnippets(t *testing.T) {
	unit := make([]float32, 768)
	unit[0] = 1
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": unit}}})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch := e.as(member)
	root := ch.root()
	const name = "VID_0412.mp4"
	vid := ch.upload(root, name, "video/mp4", []byte("v"))["id"].(string)
	poster, shot, sound := unitVec(map[int]float32{0: 1}), unitVec(map[int]float32{0: 1, 1: 0.1}), unitVec(map[int]float32{0: 1, 1: 0.3})
	e.chunkAs(vid, 0, "image", name, map[string]any{}, &poster) // nearest, but only the name
	e.chunkAs(vid, 1, "video", name, map[string]any{"start": 42, "end": 48, "frames": 3, "frame": 42}, &shot)
	e.chunkAs(vid, 2, "audio", name, map[string]any{"start": 60, "end": 90}, &sound)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	res := ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("coral reef underwater"), nil)
	items := list(res["items"])
	if len(items) != 1 {
		t.Fatalf("want the video: %v", items)
	}
	snips := list(items[0]["snippets"])
	if len(snips) != 2 {
		t.Fatalf("want a shot and a sound window: %v", snips)
	}
	for i, want := range []string{"video", "audio"} {
		s := snips[i]
		if s["text"] != "" || s["modality"] != want {
			t.Fatalf("snippet %d: %v", i, s)
		}
	}
	if loc := snips[0]["locator"].(map[string]any); loc["frame"] != 42.0 || loc["start"] != 42.0 || loc["end"] != 48.0 {
		t.Fatalf("shot locator: %v", loc)
	}
	if loc := snips[1]["locator"].(map[string]any); loc["start"] != 60.0 {
		t.Fatalf("sound locator: %v", loc)
	}

	// Found by its name alone (no embedder): no snippet repeats the name.
	k := setup(t, "")
	kc := k.as(member)
	kv := kc.upload(kc.root(), name, "video/mp4", []byte("v"))["id"].(string)
	k.chunkAs(kv, 0, "image", name, map[string]any{}, nil)
	k.chunkAs(kv, 1, "video", name, map[string]any{"start": 0, "end": 5, "frames": 1, "frame": 0}, nil)
	k.chunkAs(kv, 2, "audio", name, map[string]any{"start": 0, "end": 120}, nil)
	k.pool.Exec(k.ctx, `DELETE FROM jobs`)
	res = kc.ok("GET", "/api/v1/search?q="+url.QueryEscape("VID_0412"), nil)
	if items := list(res["items"]); len(items) != 1 || len(list(items[0]["snippets"])) != 0 {
		t.Fatalf("name match: %v", items)
	}
}
