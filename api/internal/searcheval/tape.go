package searcheval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"
)

// Tape records the reranker calls searches make and replays the reranker's
// answers, so the reranked mode can run where the reranker can't be reached
// (production pods can't reach the dev reranker): record the calls next to
// the data, answer them anywhere the reranker is (Fill), replay them next to
// the data. A call is keyed by its exact request body, so a replay answers
// only the candidate pools that were recorded; a changed pool misses and
// that search falls back to fusion order (counted in Misses).
type Tape struct {
	mu sync.Mutex
	// Requests are the recorded /v1/rerank bodies, Responses the
	// reranker's answers, both by the body's SHA-256.
	Requests  map[string]json.RawMessage `json:"requests"`
	Responses map[string]json.RawMessage `json:"responses"`
	Misses    int                        `json:"-"`
	Hits      int                        `json:"-"`
}

func NewTape() *Tape {
	return &Tape{Requests: map[string]json.RawMessage{}, Responses: map[string]json.RawMessage{}}
}

func LoadTape(path string) (*Tape, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	t := NewTape()
	if err := json.Unmarshal(b, t); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if t.Requests == nil {
		t.Requests = map[string]json.RawMessage{}
	}
	if t.Responses == nil {
		t.Responses = map[string]json.RawMessage{}
	}
	return t, nil
}

func (t *Tape) Save(path string) error {
	t.mu.Lock()
	b, err := json.Marshal(t)
	t.mu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func key(body []byte) string {
	h := sha256.Sum256(body)
	return hex.EncodeToString(h[:])
}

// Serve starts a stand-in reranker on loopback. It answers recorded calls
// from the tape; any other call is recorded (when record is set) and
// refused with 503, so search falls back to fusion order.
func (t *Tape) Serve(record bool) (url string, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/rerank" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		k := key(body)
		t.mu.Lock()
		resp, ok := t.Responses[k]
		if ok {
			t.Hits++
		} else {
			t.Misses++
			if record {
				t.Requests[k] = append(json.RawMessage(nil), body...)
			}
		}
		t.mu.Unlock()
		if !ok {
			http.Error(w, "not on the tape", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	})}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String(), func() { _ = srv.Close() }, nil
}

// Fill sends every recorded call without an answer to the reranker at url
// and keeps its answers. It returns how many it answered.
func (t *Tape) Fill(ctx context.Context, url, apiKey string) (int, error) {
	t.mu.Lock()
	var todo []string
	for k := range t.Requests {
		if _, ok := t.Responses[k]; !ok {
			todo = append(todo, k)
		}
	}
	t.mu.Unlock()
	sort.Strings(todo)
	c := &http.Client{Timeout: 2 * time.Minute}
	for i, k := range todo {
		t.mu.Lock()
		body := t.Requests[k]
		t.mu.Unlock()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/v1/rerank", bytes.NewReader(body))
		if err != nil {
			return i, err
		}
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := c.Do(req)
		if err != nil {
			return i, err
		}
		out, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return i, err
		}
		if resp.StatusCode != http.StatusOK {
			return i, fmt.Errorf("reranker: HTTP %d", resp.StatusCode)
		}
		t.mu.Lock()
		t.Responses[k] = out
		t.mu.Unlock()
	}
	return len(todo), nil
}
