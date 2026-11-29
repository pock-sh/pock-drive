// Package rerank calls a cross-encoder reranker (llama.cpp llama-server
// started with --reranking: POST /v1/rerank, Jina/Cohere-style) to score how
// well each candidate passage answers a search query.
package rerank

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"
)

type Client struct {
	// Probabilities says the server's scores are already 0-1 probabilities
	// rather than logits.
	Probabilities bool

	url, key, model string
	timeout         time.Duration
	http            *http.Client
}

// New returns a client; an empty url means reranking is off. timeout bounds
// one rerank call (search degrades to its own order when it runs out).
func New(url, key, model string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Client{url: url, key: key, model: model, timeout: timeout, http: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) Enabled() bool          { return c != nil && c.url != "" }
func (c *Client) Model() string          { return c.model }
func (c *Client) Timeout() time.Duration { return c.timeout }

// Rerank returns one logit per document, in the order given: how strongly
// the cross-encoder judges that document relevant to the query (higher is
// better; search maps it onto 0-1 with a calibrated sigmoid). llama.cpp
// returns bge-reranker's raw logit; models whose head already yields a
// probability (Qwen3-Reranker's yes/no) are turned back into a logit, so
// both read on one scale.
func (c *Client) Rerank(ctx context.Context, query string, docs []string) ([]float64, error) {
	if !c.Enabled() {
		return nil, errors.New("reranker not configured")
	}
	if len(docs) == 0 {
		return []float64{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"model": c.model, "query": query, "documents": docs, "top_n": len(docs)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/rerank", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reranker: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Results []struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	scores := make([]float64, len(docs))
	seen := make([]bool, len(docs))
	for _, r := range out.Results {
		if r.Index < 0 || r.Index >= len(docs) || seen[r.Index] {
			return nil, errors.New("reranker: bad index")
		}
		seen[r.Index] = true
		if c.Probabilities {
			scores[r.Index] = Logit(r.Score)
		} else {
			scores[r.Index] = r.Score
		}
	}
	for _, ok := range seen {
		if !ok {
			return nil, errors.New("reranker: missing results")
		}
	}
	return scores, nil
}

// Sigmoid maps a logit to (0, 1).
func Sigmoid(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

// Logit is the inverse of Sigmoid, clamped to ±20.
func Logit(p float64) float64 {
	p = math.Min(math.Max(p, 2e-9), 1-2e-9)
	return math.Log(p / (1 - p))
}

// Health reports whether the reranker answers (llama-server GET /health).
func (c *Client) Health(ctx context.Context) error {
	if !c.Enabled() {
		return errors.New("reranker not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/health", nil)
	if err != nil {
		return err
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("reranker: HTTP %d", resp.StatusCode)
	}
	return nil
}
