package searcheval

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func ids(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestScore(t *testing.T) {
	d := ids(12)
	// The answer (3) at rank 2, a related file (1) at rank 4, one relevant
	// file (2) never found.
	grades := map[uuid.UUID]int{d[1]: 3, d[3]: 1, d[11]: 2}
	s := Score([]uuid.UUID{d[0], d[1], d[2], d[3], d[4]}, grades)
	if !near(s.RR, 0.5) {
		t.Fatalf("RR %v", s.RR)
	}
	if !near(s.Recall5, 2.0/3) {
		t.Fatalf("recall@5 %v", s.Recall5)
	}
	if !near(s.Precision10, 2.0/5) {
		t.Fatalf("precision %v", s.Precision10)
	}
	dcg := 7/math.Log2(3) + 1/math.Log2(5)
	ideal := 7/math.Log2(2) + 3/math.Log2(3) + 1/math.Log2(4)
	if !near(s.NDCG10, dcg/ideal) {
		t.Fatalf("nDCG %v want %v", s.NDCG10, dcg/ideal)
	}

	// The ideal order scores 1; nothing found scores 0 everywhere.
	if s := Score([]uuid.UUID{d[1], d[11], d[3]}, grades); !near(s.NDCG10, 1) || !near(s.RR, 1) || !near(s.Recall5, 1) {
		t.Fatalf("ideal: %+v", s)
	}
	if s := Score(nil, grades); s.RR != 0 || s.NDCG10 != 0 || s.Precision10 != 0 || s.Results != 0 {
		t.Fatalf("empty: %+v", s)
	}
	// Only the top 10 count, and recall@5 is out of at most 5.
	many := map[uuid.UUID]int{}
	for _, id := range d {
		many[id] = 1
	}
	if s := Score(d, many); !near(s.Recall5, 1) || !near(s.Precision10, 1) || s.Results != 12 {
		t.Fatalf("many: %+v", s)
	}
	if s := Score(append([]uuid.UUID{}, d[:10]...), map[uuid.UUID]int{d[11]: 3}); s.RR != 0 {
		t.Fatalf("past the top 10: %+v", s)
	}
}

func TestSummary(t *testing.T) {
	a := &accumulator{s: Summary{Mode: "fusion"}}
	a.add(true, QueryScore{RR: 1, Recall5: 1, NDCG10: 1, Precision10: 0.5, Results: 2}, 10*time.Millisecond, true)
	a.add(true, QueryScore{}, 30*time.Millisecond, false) // found nothing
	a.add(false, QueryScore{Results: 0}, 20*time.Millisecond, false)
	a.add(false, QueryScore{Results: 3}, 40*time.Millisecond, false)
	s := a.summary()
	if s.Answerable != 2 || s.None != 2 || !near(s.MRR, 0.5) || !near(s.ZeroRate, 0.5) || !near(s.NoneEmpty, 0.5) ||
		!near(s.Precision10, 0.5) || !near(s.Results, 1) || s.Reranked != 1 || s.P50 != 30*time.Millisecond || s.Max != 40*time.Millisecond {
		t.Fatalf("summary: %+v", s)
	}
	var b strings.Builder
	WriteSummaries(&b, []Summary{s})
	if !strings.Contains(b.String(), "fusion") || !strings.Contains(b.String(), "0.500") {
		t.Fatalf("report:\n%s", b.String())
	}
}

func TestLoadJudgments(t *testing.T) {
	j, err := LoadJudgments(strings.NewReader(`{"queries":[{"q":"fire report","relevant":{"Fire.pdf":3}},{"q":"nonsense"}]}`))
	if err != nil || len(j.Queries) != 2 || j.Queries[0].Relevant["Fire.pdf"] != 3 {
		t.Fatalf("%+v %v", j, err)
	}
	if ex, err := ReadFile("testdata/example.json"); err != nil || len(ex.Queries) != 4 {
		t.Fatalf("example: %v", err)
	}
	for _, bad := range []string{
		`{"queries":[{"q":""}]}`,
		`{"queries":[{"q":"x","relevant":{"a":4}}]}`,
		`{"queries":[{"q":"x","grades":{}}]}`,
	} {
		if _, err := LoadJudgments(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
