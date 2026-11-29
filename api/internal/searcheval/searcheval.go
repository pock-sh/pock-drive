// Package searcheval measures search quality on a live drive: it runs the
// real core search, as an admin, for a set of judged queries and reports
// per-query results and MRR, recall@5, nDCG@10, precision and the zero-result
// rate, per configuration (keywords only, fusion, reranked). It only reads:
// its database pool is read-only and its searches leave no audit event.
//
// The judgements file (JSON, see Judgments) names files by id or by name, so
// it holds the drive's file names; keep real ones out of git.
// testdata/example.json is a synthetic example.
package searcheval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pock-sh/pock-drive/api/internal/db"
	pgxvec "github.com/pgvector/pgvector-go/pgx"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
)

// Judgments are the queries and what answers them.
type Judgments struct {
	Note    string  `json:"note,omitempty"`
	Queries []Query `json:"queries"`
}

// Query is one search and its graded answers.
type Query struct {
	Q string `json:"q"`
	// Source is where the query came from: "log" (someone searched it),
	// "label" (written for the eval).
	Source string `json:"source,omitempty"`
	// Relevant grades the files that answer it, by node id or by name
	// (every file of that name): 3 the answer, 2 clearly relevant, 1
	// related. None: nothing in the drive answers it, so it should find
	// nothing.
	Relevant map[string]int `json:"relevant,omitempty"`
	Note     string         `json:"note,omitempty"`
}

func LoadJudgments(r io.Reader) (Judgments, error) {
	var j Judgments
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return j, fmt.Errorf("judgements: %w", err)
	}
	for i, q := range j.Queries {
		if strings.TrimSpace(q.Q) == "" {
			return j, fmt.Errorf("judgements: query %d is empty", i+1)
		}
		for k, g := range q.Relevant {
			if g < 0 || g > 3 {
				return j, fmt.Errorf("judgements: %q: grade %d for %q is not 0-3", q.Q, g, k)
			}
		}
	}
	return j, nil
}

// ConnectReadOnly opens a pool whose every transaction is read-only, with
// the pgvector types registered. Unlike db.Connect it creates nothing.
func ConnectReadOnly(ctx context.Context, url string) (*db.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.ConnConfig.RuntimeParams["application_name"] = "drive-search-eval"
	cfg.MaxConns = 4
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error { return pgxvec.RegisterTypes(ctx, c) }
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return db.WrapPG(pool), nil
}

// Mode is one search configuration to measure.
type Mode struct {
	Name   string
	Embed  *embed.Client  // nil or disabled: keywords and names only
	Rerank *rerank.Client // nil: no reranker
	Tuning *core.SearchTuning
}

type Options struct {
	Modes []Mode
	// Limit is the page size searched (the web app asks for 30).
	Limit int
	// Top is how many results per query the report lists (0: summary only).
	Top int
	// Out receives the report.
	Out io.Writer
}

// Actor is who the eval searches as: an admin, so every file counts.
func Actor() core.Actor {
	return core.Actor{User: &core.User{ID: uuid.Nil, Name: "search eval", BaseRole: "admin", IsStaff: true, Kind: "service"}, Channel: "system"}
}

// Run searches every query in every mode and reports. svc's Embed, Rerank
// and Tuning are set per mode.
func Run(ctx context.Context, svc *core.Service, j Judgments, opt Options) ([]Summary, error) {
	if opt.Limit <= 0 {
		opt.Limit = 30
	}
	if opt.Out == nil {
		opt.Out = io.Discard
	}
	grades, names, warn, err := resolve(ctx, svc, j)
	if err != nil {
		return nil, err
	}
	for _, w := range warn {
		fmt.Fprintln(opt.Out, "warning:", w)
	}
	a := Actor()
	var out []Summary
	for _, m := range opt.Modes {
		svc.Embed, svc.Rerank, svc.Tuning = m.Embed, m.Rerank, m.Tuning
		if svc.Embed == nil {
			svc.Embed = embed.New("", "", "")
		}
		acc := &accumulator{s: Summary{Mode: m.Name}}
		for i, q := range j.Queries {
			t0 := time.Now()
			res, err := svc.Search(ctx, a, core.SearchIn{Q: q.Q, Limit: opt.Limit, NoEvent: true})
			if err != nil {
				return nil, fmt.Errorf("%s: %q: %w", m.Name, q.Q, err)
			}
			took := time.Since(t0)
			ranked := make([]uuid.UUID, len(res.Items))
			for k, it := range res.Items {
				ranked[k] = it.Node.ID
			}
			sc := Score(ranked, grades[i])
			acc.add(len(grades[i]) > 0, sc, took, res.Reranked)
			if opt.Top > 0 {
				all, err := svc.Search(ctx, a, core.SearchIn{Q: q.Q, Limit: opt.Limit, All: true, NoEvent: true})
				if err != nil {
					return nil, fmt.Errorf("%s: %q (all): %w", m.Name, q.Q, err)
				}
				report(opt.Out, m.Name, q, res, all, sc, grades[i], names, opt.Top, took)
			}
		}
		s := acc.summary()
		out = append(out, s)
	}
	fmt.Fprintln(opt.Out)
	WriteSummaries(opt.Out, out)
	return out, nil
}

// WriteSummaries prints one line per mode.
func WriteSummaries(w io.Writer, ss []Summary) {
	fmt.Fprintf(w, "%-10s %6s %6s %6s %6s %6s %6s %7s %6s %8s %9s\n",
		"mode", "MRR", "R@5", "nDCG10", "P@10", "zero", "none∅", "results", "rerank", "p50", "max")
	for _, s := range ss {
		fmt.Fprintf(w, "%-10s %6.3f %6.3f %6.3f %6.3f %6.3f %6.3f %7.1f %6d %8s %9s\n",
			s.Mode, s.MRR, s.Recall5, s.NDCG10, s.Precision10, s.ZeroRate, s.NoneEmpty, s.Results, s.Reranked,
			s.P50.Round(time.Millisecond), s.Max.Round(time.Millisecond))
	}
	if len(ss) > 0 {
		fmt.Fprintf(w, "(%d answerable queries, %d that should find nothing)\n", ss[0].Answerable, ss[0].None)
	}
}

// resolve turns each query's judged keys into node ids. Names match every
// live file or folder of that name.
func resolve(ctx context.Context, svc *core.Service, j Judgments) (grades []map[uuid.UUID]int, names map[uuid.UUID]string, warn []string, err error) {
	rows, err := svc.DB.Query(ctx, `SELECT id, name FROM nodes WHERE trashed_at IS NULL AND parent_id IS NOT NULL`)
	if err != nil {
		return nil, nil, nil, err
	}
	names = map[uuid.UUID]string{}
	byName := map[string][]uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		names[id] = name
		byName[name] = append(byName[name], id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	for _, q := range j.Queries {
		g := map[uuid.UUID]int{}
		for k, grade := range q.Relevant {
			var ids []uuid.UUID
			if id, err := uuid.Parse(k); err == nil {
				if _, ok := names[id]; ok {
					ids = []uuid.UUID{id}
				}
			} else {
				ids = byName[k]
			}
			if len(ids) == 0 {
				warn = append(warn, fmt.Sprintf("%q: no live file %q", q.Q, k))
			}
			for _, id := range ids {
				if grade > g[id] {
					g[id] = grade
				}
			}
		}
		for id, grade := range g {
			if grade == 0 {
				delete(g, id)
			}
		}
		grades = append(grades, g)
	}
	return grades, names, warn, nil
}

func report(w io.Writer, mode string, q Query, res, all *core.SearchResult, sc QueryScore, grades map[uuid.UUID]int, names map[uuid.UUID]string, top int, took time.Duration) {
	kind := "answerable"
	if len(grades) == 0 {
		kind = "should find nothing"
	}
	fmt.Fprintf(w, "\n[%s] %q (%s, %s): %d results, %d held back; RR %.2f R@5 %.2f nDCG %.2f  %s\n",
		mode, q.Q, q.Source, kind, len(res.Items), res.Hidden, sc.RR, sc.Recall5, sc.NDCG10, took.Round(time.Millisecond))
	kept := map[uuid.UUID]bool{}
	shown := map[uuid.UUID]bool{}
	for i, it := range res.Items {
		kept[it.Node.ID] = true
		if i < top {
			shown[it.Node.ID] = true
			fmt.Fprintf(w, "  %3d  g%d  %.3f  %-8s %-5s  %s\n", i+1, grades[it.Node.ID], it.Relevance, it.Match, "kept", it.Node.Name)
		}
	}
	held := 0
	found := map[uuid.UUID]bool{}
	for _, it := range all.Items {
		found[it.Node.ID] = true
		if kept[it.Node.ID] || held >= top {
			continue
		}
		held++
		shown[it.Node.ID] = true
		fmt.Fprintf(w, "    -  g%d  %.3f  %-8s %-5s  %s\n", grades[it.Node.ID], it.Relevance, it.Match, "held", it.Node.Name)
	}
	var missing []string
	for id, g := range grades {
		if !kept[id] && !found[id] {
			missing = append(missing, fmt.Sprintf("%s (g%d)", names[id], g))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Fprintf(w, "  not found: %s\n", strings.Join(missing, ", "))
	}
}

// ReadFile reads judgements from a path, or stdin for "-".
func ReadFile(path string) (Judgments, error) {
	if path == "-" || path == "" {
		return LoadJudgments(os.Stdin)
	}
	f, err := os.Open(path)
	if err != nil {
		return Judgments{}, err
	}
	defer f.Close()
	return LoadJudgments(f)
}
