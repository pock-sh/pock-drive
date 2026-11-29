package searcheval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

// Record where the reranker is out of reach, fill where it is, replay.
func TestTape(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tape.json")

	rec := NewTape()
	u, stop, err := rec.Serve(true)
	if err != nil {
		t.Fatal(err)
	}
	c := rerank.New(u, "", "m", time.Second)
	if _, err := c.Rerank(ctx, "fire report", []string{"a", "b"}); err == nil {
		t.Fatal("recording should refuse the call (search falls back)")
	}
	stop()
	if len(rec.Requests) != 1 || rec.Misses != 1 {
		t.Fatalf("recorded %d, misses %d", len(rec.Requests), rec.Misses)
	}
	if err := rec.Save(path); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "key", http.StatusUnauthorized)
			return
		}
		var in struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		res := []map[string]any{}
		for i := range in.Documents {
			res = append(res, map[string]any{"index": i, "relevance_score": float64(i + 1)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	}))
	defer up.Close()
	filled, err := LoadTape(path)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := filled.Fill(ctx, up.URL, "k"); err != nil || n != 1 {
		t.Fatalf("fill: %d %v", n, err)
	}
	if n, _ := filled.Fill(ctx, up.URL, "k"); n != 0 || calls.Load() != 1 {
		t.Fatalf("a filled tape asks again: %d, %d calls", n, calls.Load())
	}
	if err := filled.Save(path); err != nil {
		t.Fatal(err)
	}

	play, err := LoadTape(path)
	if err != nil {
		t.Fatal(err)
	}
	u, stop, err = play.Serve(false)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	c = rerank.New(u, "", "m", time.Second)
	scores, err := c.Rerank(ctx, "fire report", []string{"a", "b"})
	if err != nil || len(scores) != 2 || scores[0] != 1 || scores[1] != 2 {
		t.Fatalf("replay: %v %v", scores, err)
	}
	// A pool that was never recorded misses: search falls back.
	if _, err := c.Rerank(ctx, "fire report", []string{"a", "c"}); err == nil {
		t.Fatal("unrecorded call answered")
	}
	if play.Hits != 1 || play.Misses != 1 || len(play.Requests) != 1 {
		t.Fatalf("hits %d misses %d requests %d", play.Hits, play.Misses, len(play.Requests))
	}
}
