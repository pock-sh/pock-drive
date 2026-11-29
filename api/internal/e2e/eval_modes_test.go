package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

type evalMode struct {
	name  string
	apply func()
}

// evalModes are the configurations the eval runs: fusion and floor alone,
// then with the reranker when DRIVE_EVAL_RERANK_URL is set.
// DRIVE_EVAL_TUNING (JSON, SearchTuning field names) overrides knobs for a
// sweep.
func evalModes(t *testing.T, e *env) []evalMode {
	tune := core.DefaultSearchTuning
	if s := os.Getenv("DRIVE_EVAL_TUNING"); s != "" {
		if err := json.Unmarshal([]byte(s), &tune); err != nil {
			t.Fatalf("DRIVE_EVAL_TUNING: %v", err)
		}
		t.Logf("tuning: %+v", tune)
	}
	emb := e.svc.Embed
	modes := []evalMode{
		// The embedder down: keywords and filenames only.
		{"keyword", func() { e.svc.Embed, e.svc.Rerank, e.svc.Tuning = embed.New("", "", ""), nil, &tune }},
		{"fusion", func() { e.svc.Embed, e.svc.Rerank, e.svc.Tuning = emb, nil, &tune }},
	}
	if c := evalReranker(); c != nil {
		modes = append(modes, evalMode{"rerank", func() { e.svc.Embed, e.svc.Rerank, e.svc.Tuning = emb, c, &tune }})
	}
	return modes
}

func evalReranker() *rerank.Client {
	u := os.Getenv("DRIVE_EVAL_RERANK_URL")
	if u == "" {
		return nil
	}
	key := envSecret("DRIVE_EVAL_RERANK_KEY")
	if key == "" {
		key = envSecret("DRIVE_EVAL_EMBED_KEY")
	}
	ms, _ := strconv.Atoi(getenv("DRIVE_EVAL_RERANK_TIMEOUT_MS", "3000"))
	c := rerank.New(u, key, getenv("DRIVE_EVAL_RERANK_MODEL", "qwen3-reranker-0.6b-q8_0"), time.Duration(ms)*time.Millisecond)
	c.Probabilities = getenv("DRIVE_EVAL_RERANK_SCORES", "probability") == "probability"
	return c
}

// evalCalibrate prints, per query, how its target scores against the best
// other file (cosine similarity of the best passage, and the reranker's
// logit when one is configured), then the distributions the floors are
// read from.
func evalCalibrate(t *testing.T, e *env, corpus evalCorpus) {
	rr := evalReranker()
	docs := map[string]string{}
	var names []string
	for _, d := range corpus.Docs {
		var parts []string
		for _, c := range d.Chunks {
			parts = append(parts, c.Text)
		}
		docs[d.Name] = d.Name + "\n" + strings.Join(parts, "\n")
		names = append(names, d.Name)
	}
	type stat struct{ target, other []float64 }
	var sim, logit stat
	var nonsenseSim, nonsenseLogit []float64
	for _, q := range corpus.Queries {
		vs, err := e.svc.Embed.Embed(e.ctx, []string{embed.QueryPrefix(q.Q)})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := e.pool.Query(e.ctx, `SELECT n.name, max(1 - (c.embedding <=> $1)) FROM chunks c JOIN nodes n ON n.id = c.node_id GROUP BY n.name`,
			pgvector.NewVector(vs[0]))
		if err != nil {
			t.Fatal(err)
		}
		sims := map[string]float64{}
		for rows.Next() {
			var n string
			var s float64
			_ = rows.Scan(&n, &s)
			sims[n] = s
		}
		rows.Close()
		var logits map[string]float64
		if rr != nil {
			in := make([]string, len(names))
			for i, n := range names {
				in[i] = docs[n]
			}
			ls, err := rr.Rerank(e.ctx, q.Q, in)
			if err != nil {
				t.Fatalf("reranker: %v", err)
			}
			logits = map[string]float64{}
			for i, n := range names {
				logits[n] = ls[i]
			}
		}
		split := func(score map[string]float64) (target, other float64, otherName string) {
			target, other = -1e9, -1e9
			for n, s := range score {
				want := false
				for _, w := range q.Want {
					want = want || w == n
				}
				if want {
					target = max(target, s)
				} else if s > other {
					other, otherName = s, n
				}
			}
			return
		}
		ts, os_, on := split(sims)
		line := fmt.Sprintf("%-50q sim target %.3f other %.3f (%s)", q.Q, ts, os_, on)
		if q.Nonsense {
			nonsenseSim = append(nonsenseSim, os_)
			line = fmt.Sprintf("%-50q sim best %.3f (%s)", q.Q, os_, on)
		} else {
			sim.target, sim.other = append(sim.target, ts), append(sim.other, os_)
		}
		if logits != nil {
			tl, ol, oln := split(logits)
			if q.Nonsense {
				nonsenseLogit = append(nonsenseLogit, ol)
				line += fmt.Sprintf(" | logit best %.2f (%s)", ol, oln)
			} else {
				logit.target, logit.other = append(logit.target, tl), append(logit.other, ol)
				line += fmt.Sprintf(" | logit target %.2f other %.2f (%s)", tl, ol, oln)
			}
		}
		t.Log(line)
	}
	pct := func(xs []float64) string {
		if len(xs) == 0 {
			return "-"
		}
		s := append([]float64(nil), xs...)
		sort.Float64s(s)
		at := func(p float64) float64 { return s[int(p*float64(len(s)-1))] }
		return fmt.Sprintf("min %.3f p10 %.3f p50 %.3f p90 %.3f max %.3f", s[0], at(0.1), at(0.5), at(0.9), s[len(s)-1])
	}
	t.Logf("similarity, targets:            %s", pct(sim.target))
	t.Logf("similarity, best other file:    %s", pct(sim.other))
	t.Logf("similarity, nonsense best file: %s", pct(nonsenseSim))
	if rr != nil {
		t.Logf("reranker logit, targets:            %s", pct(logit.target))
		t.Logf("reranker logit, best other file:    %s", pct(logit.other))
		t.Logf("reranker logit, nonsense best file: %s", pct(nonsenseLogit))
	}
}
