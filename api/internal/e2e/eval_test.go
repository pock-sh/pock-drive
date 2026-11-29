package e2e

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/embed"
)

// The eval set: a small AEC drive and questions with known answers
// (testdata/search_eval.json).
type evalCorpus struct {
	Docs []struct {
		Name     string `json:"name"`
		Folder   string `json:"folder"`
		Modality string `json:"modality"`
		Chunks   []struct {
			Text      string `json:"text"`
			Page      int    `json:"page"`
			Paragraph int    `json:"paragraph"`
			Sheet     string `json:"sheet"`
			Row       int    `json:"row"`
		} `json:"chunks"`
	} `json:"docs"`
	Queries []evalQuery `json:"queries"`
}

type evalQuery struct {
	Q        string   `json:"q"`
	Want     []string `json:"want"`
	Nonsense bool     `json:"nonsense"`
}

// evalMetrics are one configuration's results over the whole set.
type evalMetrics struct {
	mrr, recall5, found, reject float64
	results                     float64 // mean results per answerable query
	p50, max                    time.Duration
}

// Thresholds the eval fails under, set from measured results (docs/search.md):
// a regression of a few queries trips them.
var evalThresholds = map[string]evalMetrics{
	"keyword": {mrr: 0.75, recall5: 0.80, reject: 1.00}, // measured 0.833 / 0.843 / 100%
	"fusion":  {mrr: 0.92, recall5: 0.97, reject: 1.00}, // measured 0.967 / 1.000 / 100%
	"rerank":  {mrr: 0.92, recall5: 0.97, reject: 1.00}, // measured 0.967 / 1.000 / 100% (Qwen3-Reranker-0.6B)
}

func envSecret(name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	if f := os.Getenv(name + "_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// TestSearchEval loads the eval corpus through the real API with real
// EmbeddingGemma 2 vectors, runs every query through /search, and reports
// MRR@10, recall@5 and how many out-of-domain queries came back empty, with
// and without the reranker. Opt-in: DRIVE_TEST_EVAL=1 and
// DRIVE_EVAL_EMBED_URL (+ DRIVE_EVAL_EMBED_KEY or DRIVE_EVAL_EMBED_KEY_FILE);
// DRIVE_EVAL_RERANK_URL (+ _KEY/_KEY_FILE, DRIVE_EVAL_RERANK_SCORES) adds
// the reranked run. DRIVE_EVAL_CALIBRATE=1 also prints the similarity and
// reranker score distributions the relevance floors are set from.
func TestSearchEval(t *testing.T) {
	if os.Getenv("DRIVE_TEST_EVAL") == "" {
		t.Skip("set DRIVE_TEST_EVAL=1 (and DRIVE_EVAL_EMBED_URL) to run")
	}
	embedURL := os.Getenv("DRIVE_EVAL_EMBED_URL")
	if embedURL == "" {
		t.Fatal("DRIVE_EVAL_EMBED_URL is required")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "search_eval.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus evalCorpus
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	e := setup(t, "")
	e.svc.Embed = embed.New(embedURL, envSecret("DRIVE_EVAL_EMBED_KEY"), getenv("DRIVE_EVAL_EMBED_MODEL", "embeddinggemma-2-Q8_0"))
	ch := e.as(member)
	root := ch.root()

	folders := map[string]string{"": root}
	var mkdirs func(path string) string
	mkdirs = func(path string) string {
		if id, ok := folders[path]; ok {
			return id
		}
		parent, name := "", path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			parent, name = path[:i], path[i+1:]
		}
		id := ch.mkdir(mkdirs(parent), name)
		folders[path] = id
		return id
	}
	mimes := map[string]string{".pdf": "application/pdf", ".jpg": "image/jpeg",
		".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}
	type pending struct {
		node, modality, text string
		ordinal              int
		loc                  map[string]any
		prompt               string
	}
	var chunks []pending
	for _, d := range corpus.Docs {
		id := ch.upload(mkdirs(d.Folder), d.Name, mimes[strings.ToLower(filepath.Ext(d.Name))], []byte(d.Name))["id"].(string)
		mod := d.Modality
		if mod == "" {
			mod = "text"
		}
		for i, c := range d.Chunks {
			loc := map[string]any{}
			if c.Page > 0 {
				loc["page"] = c.Page
			}
			if c.Paragraph > 0 {
				loc["paragraph"] = c.Paragraph
			}
			if c.Sheet != "" {
				loc["sheet"] = c.Sheet
			}
			if c.Row > 0 {
				loc["row"] = c.Row
			}
			// The worker's EmbeddingGemma 2 document prompt.
			chunks = append(chunks, pending{node: id, modality: mod, text: c.Text, ordinal: i, loc: loc,
				prompt: "title: " + d.Name + " | text: " + c.Text})
		}
	}
	for i := 0; i < len(chunks); i += 16 {
		batch := chunks[i:min(i+16, len(chunks))]
		in := make([]string, len(batch))
		for j, c := range batch {
			in[j] = c.prompt
		}
		vs, err := e.svc.Embed.Embed(e.ctx, in)
		if err != nil {
			t.Fatalf("embedder: %v", err)
		}
		for j, c := range batch {
			loc, _ := json.Marshal(c.loc)
			if _, err := e.pool.Exec(e.ctx, `INSERT INTO chunks (node_id, version_id, ordinal, modality, content, locator, embedding, model_version)
				SELECT id, current_version_id, $2, $3, $4, $5, $6, 'eval' FROM nodes WHERE id = $1`,
				c.node, c.ordinal, c.modality, c.text, loc, pgvector.NewVector(vs[j])); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)
	e.pool.Exec(e.ctx, `ANALYZE`)
	t.Logf("eval corpus: %d files, %d passages, %d queries", len(corpus.Docs), len(chunks), len(corpus.Queries))

	if os.Getenv("DRIVE_EVAL_CALIBRATE") != "" {
		evalCalibrate(t, e, corpus)
	}
	verbose := os.Getenv("DRIVE_EVAL_VERBOSE") != ""
	if verbose {
		e.svc.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	failed := false
	for _, mode := range evalModes(t, e) {
		mode.apply()
		var m evalMetrics
		var lat []time.Duration
		answerable, nonsense, reranked := 0, 0, 0
		for _, q := range corpus.Queries {
			t0 := time.Now()
			res := ch.ok("GET", "/api/v1/search?limit=10&q="+url.QueryEscape(q.Q), nil)
			lat = append(lat, time.Since(t0))
			items := list(res["items"])
			names := hitNames(res)
			if res["reranked"] == true {
				reranked++
			}
			desc := func() string {
				var top []string
				for i, it := range items {
					if i == 4 {
						break
					}
					rel, _ := it["relevance"].(float64)
					top = append(top, fmt.Sprintf("%s (%.2f)", names[i], rel))
				}
				return fmt.Sprintf("%d results: %s", len(items), strings.Join(top, ", "))
			}
			if q.Nonsense {
				nonsense++
				if len(items) == 0 {
					m.reject++
				} else if verbose {
					t.Logf("  [%s] nonsense %q → %s", mode.name, q.Q, desc())
				}
				continue
			}
			answerable++
			m.results += float64(len(items))
			rank := 0
			got5 := 0
			for i, n := range names {
				for _, w := range q.Want {
					if n == w {
						if rank == 0 {
							rank = i + 1
						}
						if i < 5 {
							got5++
						}
					}
				}
			}
			if rank > 0 {
				m.mrr += 1 / float64(rank)
				m.found++
			}
			// recall@5 counts the first target only when several are
			// acceptable answers to the same question.
			m.recall5 += float64(min(got5, 1))
			if verbose && rank != 1 {
				t.Logf("  [%s] %q → rank %d; %s", mode.name, q.Q, rank, desc())
			}
		}
		if mode.name == "rerank" && reranked < answerable/2 {
			t.Errorf("rerank: only %d of %d answerable queries were reranked (is the reranker reachable?)", reranked, answerable)
			failed = true
		}
		m.mrr /= float64(answerable)
		m.recall5 /= float64(answerable)
		m.found /= float64(answerable)
		m.results /= float64(answerable)
		m.reject /= float64(max(nonsense, 1))
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		m.p50, m.max = lat[len(lat)/2], lat[len(lat)-1]
		t.Logf("%-8s MRR@10 %.3f  recall@5 %.3f  found %.3f  results/query %.1f  nonsense rejected %.0f%%  latency p50 %s max %s",
			mode.name, m.mrr, m.recall5, m.found, m.results, 100*m.reject, m.p50.Round(time.Millisecond), m.max.Round(time.Millisecond))
		if th, ok := evalThresholds[mode.name]; ok && os.Getenv("DRIVE_EVAL_NO_THRESHOLDS") == "" {
			if m.mrr < th.mrr || m.recall5 < th.recall5 || m.reject < th.reject {
				t.Errorf("%s below thresholds: MRR@10 %.3f (min %.2f), recall@5 %.3f (min %.2f), nonsense rejected %.2f (min %.2f)",
					mode.name, m.mrr, th.mrr, m.recall5, th.recall5, m.reject, th.reject)
				failed = true
			}
		}
	}
	if failed && !verbose {
		t.Log("DRIVE_EVAL_VERBOSE=1 lists the queries that missed")
	}
}
