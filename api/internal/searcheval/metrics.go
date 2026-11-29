package searcheval

import (
	"math"
	"sort"
	"time"

	"github.com/google/uuid"
)

// QueryScore is one query's result against its judgements.
type QueryScore struct {
	// RR is the reciprocal rank of the first relevant result in the top 10
	// (0 when none is).
	RR float64
	// Recall5 is the share of relevant files in the top 5, out of at most 5.
	Recall5 float64
	// NDCG10 is graded: gain 2^grade-1, ideal order from the judgements.
	NDCG10 float64
	// Precision10 is the share of returned results in the top 10 that are
	// relevant (0 with no results).
	Precision10 float64
	Results     int
}

// Score rates one ranked result list. grades holds every file judged
// relevant (grade 1-3); anything else counts as not relevant.
func Score(ranked []uuid.UUID, grades map[uuid.UUID]int) QueryScore {
	s := QueryScore{Results: len(ranked)}
	rel, top5, top10 := 0, 0, 0
	for _, g := range grades {
		if g > 0 {
			rel++
		}
	}
	dcg := 0.0
	for i, id := range ranked {
		g := grades[id]
		if i >= 10 {
			break
		}
		if g > 0 {
			top10++
			if i < 5 {
				top5++
			}
			if s.RR == 0 {
				s.RR = 1 / float64(i+1)
			}
		}
		dcg += gain(g) / math.Log2(float64(i+2))
	}
	if rel > 0 {
		s.Recall5 = float64(top5) / float64(min(rel, 5))
		if ideal := idealDCG(grades, 10); ideal > 0 {
			s.NDCG10 = dcg / ideal
		}
	}
	if n := min(len(ranked), 10); n > 0 {
		s.Precision10 = float64(top10) / float64(n)
	}
	return s
}

func gain(g int) float64 {
	if g <= 0 {
		return 0
	}
	return math.Pow(2, float64(g)) - 1
}

func idealDCG(grades map[uuid.UUID]int, k int) float64 {
	gs := make([]int, 0, len(grades))
	for _, g := range grades {
		if g > 0 {
			gs = append(gs, g)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(gs)))
	out := 0.0
	for i, g := range gs {
		if i >= k {
			break
		}
		out += gain(g) / math.Log2(float64(i+2))
	}
	return out
}

// Summary is one mode's results over the whole judgement set.
type Summary struct {
	Mode string `json:"mode"`
	// Answerable queries have relevant files; None queries have none in the
	// drive and should find nothing.
	Answerable int     `json:"answerable"`
	None       int     `json:"none"`
	MRR        float64 `json:"mrr"`
	Recall5    float64 `json:"recall5"`
	NDCG10     float64 `json:"ndcg10"`
	// Precision10 is the mean share of relevant results among those shown
	// (top 10), over answerable queries that returned any.
	Precision10 float64 `json:"precision10"`
	// ZeroRate is the share of answerable queries that found nothing.
	ZeroRate float64 `json:"zero_rate"`
	// NoneEmpty is the share of None queries that rightly found nothing.
	NoneEmpty float64 `json:"none_empty"`
	// Results is the mean number of results per answerable query.
	Results float64 `json:"results"`
	// Reranked counts the searches the reranker ordered.
	Reranked int           `json:"reranked"`
	P50      time.Duration `json:"p50"`
	Max      time.Duration `json:"max"`
}

type accumulator struct {
	s         Summary
	precN     int
	latencies []time.Duration
}

func (a *accumulator) add(answerable bool, sc QueryScore, took time.Duration, reranked bool) {
	a.latencies = append(a.latencies, took)
	if reranked {
		a.s.Reranked++
	}
	if !answerable {
		a.s.None++
		if sc.Results == 0 {
			a.s.NoneEmpty++
		}
		return
	}
	a.s.Answerable++
	a.s.MRR += sc.RR
	a.s.Recall5 += sc.Recall5
	a.s.NDCG10 += sc.NDCG10
	a.s.Results += float64(sc.Results)
	if sc.Results == 0 {
		a.s.ZeroRate++
	} else {
		a.s.Precision10 += sc.Precision10
		a.precN++
	}
}

func (a *accumulator) summary() Summary {
	s := a.s
	if n := float64(s.Answerable); n > 0 {
		s.MRR /= n
		s.Recall5 /= n
		s.NDCG10 /= n
		s.Results /= n
		s.ZeroRate /= n
	}
	if a.precN > 0 {
		s.Precision10 /= float64(a.precN)
	}
	if s.None > 0 {
		s.NoneEmpty /= float64(s.None)
	}
	if len(a.latencies) > 0 {
		l := append([]time.Duration(nil), a.latencies...)
		sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
		s.P50, s.Max = l[len(l)/2], l[len(l)-1]
	}
	return s
}
