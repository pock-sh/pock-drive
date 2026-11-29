package core

import (
	"context"
	"math"
	"os"
	"strings"
	"unicode"
)

// SearchTuning holds the relevance knobs of search and passages. The
// defaults are calibrated for EmbeddingGemma 2 (Q8_0) vectors and the
// bge-reranker-v2-m3 cross-encoder on the eval set
// (api/internal/e2e/testdata/search_eval.json); docs/search.md explains
// each one and how to re-measure after a model change.
type SearchTuning struct {
	// SimFloor is the cosine similarity a hit found by meaning alone needs.
	// With this model unrelated query/passage pairs score 0.45-0.65, so the
	// floor sits above that band.
	SimFloor float64
	// SimDrop drops meaning-only hits this far below the query's best
	// similarity: the best match sets the bar for the rest.
	SimDrop float64
	// SimLow and SimHigh map cosine similarity onto 0-1 relevance (linear,
	// clamped) when there is no reranker.
	SimLow, SimHigh float64
	// MinCoverage is the share of a query's telling words a partial
	// keyword or filename match must contain (literal matches of every
	// word always count).
	MinCoverage float64
	// RerankPool is how many fused candidates the reranker scores.
	RerankPool int
	// RerankCenter and RerankScale turn the reranker's logit into 0-1
	// relevance: sigmoid((logit - center) / scale). The center is the logit
	// that reads as relevance 0.5.
	RerankCenter, RerankScale float64
	// RerankFloor is the relevance a hit needs on the reranker's word
	// alone. A hit with other evidence (similarity over SimFloor, or a
	// keyword match) needs only RerankSupported: two signals agreeing. A
	// literal match of every word always stays. RerankRatio also drops
	// hits below this share of the best hit's relevance.
	RerankFloor, RerankSupported, RerankRatio float64
	// ByRelevance orders hits without a reranker by relevance (fusion
	// order breaking ties) instead of by fusion order alone.
	ByRelevance bool
	// RerankChars caps the passage text sent per candidate.
	RerankChars int
	// NoNameTiers turns name tiers off: names that match as a whole (exact,
	// a prefix, every word at a word start) then rank by fusion like any
	// other hit, as before tiers. DRIVE_SEARCH_NAME_TIERS=0 sets it.
	NoNameTiers bool
}

var DefaultSearchTuning = SearchTuning{
	SimFloor:        0.66,
	SimDrop:         0.08,
	SimLow:          0.60,
	SimHigh:         0.80,
	MinCoverage:     0.5,
	RerankPool:      30,
	RerankCenter:    0,
	RerankScale:     2,
	RerankFloor:     0.07,
	RerankSupported: 0.02,
	RerankRatio:     0.05,
	RerankChars:     1000,
}

func (s *Service) tuning() SearchTuning {
	if s.Tuning != nil {
		return *s.Tuning
	}
	t := DefaultSearchTuning
	t.NoNameTiers = t.NoNameTiers || nameTiersOff
	return t
}

// nameTiersOff: DRIVE_SEARCH_NAME_TIERS=0 turns name tiers off without a
// code change (a rollback switch; docs/search.md).
var nameTiersOff = os.Getenv("DRIVE_SEARCH_NAME_TIERS") == "0"

// simRelevance maps a cosine similarity onto 0-1.
func (t SearchTuning) simRelevance(sim float64) float64 {
	if sim <= 0 || t.SimHigh <= t.SimLow {
		return 0
	}
	return clamp01((sim - t.SimLow) / (t.SimHigh - t.SimLow))
}

// rerankRelevance maps a reranker logit onto 0-1.
func (t SearchTuning) rerankRelevance(logit float64) float64 {
	scale := t.RerankScale
	if scale <= 0 {
		scale = 1
	}
	return 1 / (1 + math.Exp(-(logit-t.RerankCenter)/scale))
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

// Relevance bands, shared with the UI's wording (docs/search.md).
const (
	relStrong = 0.7 // "Strong match"
	relGood   = 0.4 // "Good match"
)

// terms are a query's telling words, prepared once per search.
type terms struct {
	// names holds an ILIKE pattern per telling word: the English stem when
	// it is a prefix of the word ("reports" → %report%), else the word.
	names []string
	// en holds the distinct English tsquery of each telling word
	// ('report', 'rfi-042' <-> 'rfi' <-> '042'); OR-ed for matching and
	// counted one by one for coverage.
	en []string
	// words holds the telling word each names pattern came from.
	words []string
}

// coverage is SQL counting the telling words a chunk's English vector
// holds, one inline test per word (cheaper per row than unnesting an array).
func (t terms) coverage(b *sqlArgs) string {
	if len(t.en) == 0 {
		return `0`
	}
	parts := make([]string, len(t.en))
	for i, q := range t.en {
		parts[i] = `(c.tsv_en @@ ` + b.add(q) + `::tsquery)::int`
	}
	return `(` + strings.Join(parts, ` + `) + `)`
}

// orQuery is the tsquery text matching any telling word, or "".
func (t terms) orQuery() string {
	if len(t.en) == 0 {
		return ""
	}
	parts := make([]string, len(t.en))
	for i, q := range t.en {
		parts[i] = "(" + q + ")"
	}
	return strings.Join(parts, " | ")
}

// need is how many of n telling words a partial match must contain.
func need(n int, share float64) int {
	if n <= 1 {
		return n
	}
	return max(1, int(math.Ceil(share*float64(n)-1e-9)))
}

// queryWords splits a query into lower-case words, punctuation around them
// trimmed, inner punctuation kept (RFI-042, C/7, 3.2).
func queryWords(q string, limit int) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Fields(strings.ToLower(q)) {
		w := strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if w == "" || seen[w] || len(out) >= limit {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// queryTerms asks Postgres's English configuration for each word's stem,
// dropping stop words and the words questions are made of ("show me",
// "where is"). A query of nothing but those keeps all its words.
func queryTerms(ctx context.Context, db querier, q string) (terms, error) {
	words := queryWords(q, 16)
	if len(words) == 0 {
		return terms{}, nil
	}
	rows, err := db.Query(ctx, `SELECT plainto_tsquery('english', w)::text FROM unnest($1::text[]) WITH ORDINALITY u(w, i) ORDER BY i`, words)
	if err != nil {
		return terms{}, err
	}
	stems := make([]string, 0, len(words))
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return terms{}, err
		}
		stems = append(stems, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return terms{}, err
	}
	build := func(skipQuestion bool) terms {
		var t terms
		seen := map[string]bool{}
		for i, w := range words {
			tq := stems[i]
			if tq == "" || (skipQuestion && questionStop[w]) {
				continue
			}
			pat := w
			if stem := lexeme(tq); len(stem) >= 3 && strings.HasPrefix(w, stem) {
				pat = stem
			}
			if !seen[tq] {
				seen[tq] = true
				t.en = append(t.en, tq)
				t.names = append(t.names, pat)
				t.words = append(t.words, w)
			}
		}
		return t
	}
	t := build(true)
	if len(t.en) == 0 {
		t = build(false)
	}
	return t, nil
}

// lexeme is the single lexeme of a one-word tsquery ('report' → report),
// or "" for anything more complex.
func lexeme(tq string) string {
	if len(tq) < 3 || tq[0] != '\'' || tq[len(tq)-1] != '\'' || strings.ContainsAny(tq[1:len(tq)-1], "'&|!<") {
		return ""
	}
	return tq[1 : len(tq)-1]
}

// rerankDoc is what the cross-encoder reads for one candidate: its name
// (folders and files without text are judged on it alone), then the
// passages that matched, trimmed.
func rerankDoc(name string, passages []string, chars int) string {
	var b strings.Builder
	b.WriteString(name)
	left := chars
	for _, p := range passages {
		p = strings.Join(strings.Fields(p), " ")
		if p == "" || left <= 0 {
			continue
		}
		if len(p) > left {
			cut := left
			for cut > 0 && p[cut]&0xC0 == 0x80 {
				cut--
			}
			p = p[:cut] + "…"
		}
		b.WriteString("\n")
		b.WriteString(p)
		left -= len(p)
	}
	return b.String()
}
