// Package embed calls the EmbeddingGemma 2 server (either llama.cpp OpenAI-compatible
// /v1/embeddings or the local EmbeddingGemma 2 /embed/gemma HTTP service) for search
// queries and document indexing.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type Client struct {
	url, key, model string
	http            *http.Client
}

func New(url, key, model string) *Client {
	return &Client{
		url:   strings.TrimRight(url, "/"),
		key:   key,
		model: model,
		http:  &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) Enabled() bool { return c != nil && c.url != "" }
func (c *Client) Model() string { return c.model }

func (c *Client) isGemmaNative() bool {
	return strings.HasSuffix(c.url, "/embed/gemma")
}

// QueryPrefix is EmbeddingGemma 2's asymmetric search-query instruction (for OpenAI-style endpoints).
func QueryPrefix(q string) string { return "task: search result | query: " + q }

// EmbedQuery embeds a single search query with the asymmetric SearchQuery prompt.
func (c *Client) EmbedQuery(ctx context.Context, q string) ([]float32, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, errors.New("embedder: empty query")
	}
	if c.isGemmaNative() {
		vecs, err := c.embedGemma(ctx, []string{truncateUTF8(q, 5500)}, "query")
		if err != nil || len(vecs) == 0 {
			return nil, err
		}
		return vecs[0], nil
	}
	vecs, err := c.Embed(ctx, []string{QueryPrefix(q)})
	if err != nil || len(vecs) == 0 {
		return nil, err
	}
	return vecs[0], nil
}

// EmbedDocuments embeds one or more document texts using the Document prompt.
func (c *Client) EmbedDocuments(ctx context.Context, docs []string) ([][]float32, error) {
	if !c.Enabled() {
		return nil, errors.New("embedder not configured")
	}
	if len(docs) == 0 {
		return nil, nil
	}
	if c.isGemmaNative() {
		out := make([][]float32, 0, len(docs))
		// meme-gemma admits 1..8 texts per request, max 6000 chars each.
		for i := 0; i < len(docs); i += 4 {
			end := i + 4
			if end > len(docs) {
				end = len(docs)
			}
			batch := make([]string, 0, end-i)
			for _, d := range docs[i:end] {
				t := strings.TrimSpace(truncateUTF8(d, 5500))
				if t == "" {
					t = "(empty)"
				}
				batch = append(batch, t)
			}
			vecs, err := c.embedGemma(ctx, batch, "document")
			if err != nil {
				return nil, err
			}
			out = append(out, vecs...)
		}
		return out, nil
	}
	return c.Embed(ctx, docs)
}

func (c *Client) embedGemma(ctx context.Context, texts []string, kind string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"texts": texts, "kind": kind})
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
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
		if resp.StatusCode == http.StatusTooManyRequests {
			resp.Body.Close()
			lastErr = errors.New("embedder: HTTP 429 (busy)")
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(250*(attempt+1)) * time.Millisecond):
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("embedder: HTTP %d", resp.StatusCode)
		}
		var out struct {
			Vectors [][]float32 `json:"vectors"`
			Dim     int         `json:"dim"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if decErr != nil {
			return nil, decErr
		}
		if len(out.Vectors) != len(texts) {
			return nil, fmt.Errorf("embedder: expected %d vectors, got %d", len(texts), len(out.Vectors))
		}
		vecs := make([][]float32, len(out.Vectors))
		for i, v := range out.Vectors {
			nv := normalize(v)
			if len(nv) != 768 {
				return nil, fmt.Errorf("embedder: expected 768 dims, got %d", len(nv))
			}
			if !finite(nv) {
				return nil, errors.New("embedder: vector is not finite")
			}
			vecs[i] = nv
		}
		return vecs, nil
	}
	return nil, lastErr
}

// Embed returns one L2-normalised 768-d vector per input.
func (c *Client) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	if !c.Enabled() {
		return nil, errors.New("embedder not configured")
	}
	if c.isGemmaNative() {
		// Detect QueryPrefix automatically for backwards compatibility with callers using Embed([QueryPrefix(q)]).
		kind := "document"
		cleaned := make([]string, len(inputs))
		const qpref = "task: search result | query: "
		allQuery := len(inputs) > 0
		for i, s := range inputs {
			if strings.HasPrefix(s, qpref) {
				cleaned[i] = truncateUTF8(strings.TrimPrefix(s, qpref), 5500)
			} else {
				allQuery = false
				cleaned[i] = truncateUTF8(s, 5500)
			}
			if strings.TrimSpace(cleaned[i]) == "" {
				cleaned[i] = "(empty)"
			}
		}
		if allQuery {
			kind = "query"
		}
		return c.embedGemma(ctx, cleaned, kind)
	}
	body, _ := json.Marshal(map[string]any{"model": c.model, "input": inputs})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/embeddings", bytes.NewReader(body))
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
		return nil, fmt.Errorf("embedder: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	vecs := make([][]float32, len(inputs))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) {
			return nil, errors.New("embedder: bad index")
		}
		vecs[d.Index] = normalize(d.Embedding)
	}
	for _, v := range vecs {
		if len(v) != 768 {
			return nil, fmt.Errorf("embedder: expected 768 dims, got %d", len(v))
		}
		if !finite(v) {
			return nil, errors.New("embedder: vector is not finite")
		}
	}
	return vecs, nil
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	s = s[:maxBytes]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func finite(v []float32) bool {
	nonZero := false
	for _, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
		nonZero = nonZero || x != 0
	}
	return nonZero
}

func normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	n := math.Sqrt(sum)
	if n == 0 {
		return v
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / n)
	}
	return out
}

// Health reports whether the embedder answers.
func (c *Client) Health(ctx context.Context) error {
	if !c.Enabled() {
		return errors.New("embedder not configured")
	}
	healthURL := c.url + "/health"
	if c.isGemmaNative() {
		healthURL = strings.TrimSuffix(c.url, "/embed/gemma") + "/health"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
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
		return fmt.Errorf("embedder: HTTP %d", resp.StatusCode)
	}
	return nil
}
