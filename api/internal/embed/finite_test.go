package embed

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFinite(t *testing.T) {
	ok := make([]float32, 768)
	ok[3] = 1
	nan := append([]float32(nil), ok...)
	nan[5] = float32(math.NaN())
	inf := append([]float32(nil), ok...)
	inf[7] = float32(math.Inf(1))
	if !finite(ok) || finite(nan) || finite(inf) || finite(make([]float32, 768)) {
		t.Fatal("finite")
	}
}

// A degenerate vector from the embedder is an error (search then runs on
// words alone), never a vector that ranks chunks at random.
func TestEmbedRejectsZeroVector(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": make([]float32, 768)}}})
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "", "m").Embed(context.Background(), []string{"q"}); err == nil {
		t.Fatal("zero vector accepted")
	}
}
