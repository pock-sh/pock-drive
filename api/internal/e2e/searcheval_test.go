package e2e

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/searcheval"
)

// The search eval runs the real search as an admin, reads only, and scores
// judged queries.
func TestSearchEvalHarness(t *testing.T) {
	e := setup(t, "") // keywords and names only
	ch := e.as(member)
	root := ch.root()
	dir := ch.mkdir(root, "Reports")
	fire := ch.upload(dir, "L3 assessment.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	ch.upload(dir, "Fire_Report_Collins.pdf", "application/pdf", []byte("%PDF"))
	ch.upload(dir, "Minutes.docx", "application/msword", []byte("x"))
	e.chunk(fire, 0, "The fire engineering report confirms the building satisfies the safety requirements of the code.", map[string]any{"page": 1}, nil)

	ro, err := searcheval.ConnectReadOnly(e.ctx, e.pool.PG().Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Exec(e.ctx, `INSERT INTO jobs (kind, payload) VALUES ('x', '{}')`); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("the eval's pool can write: %v", err)
	}

	j, err := searcheval.LoadJudgments(strings.NewReader(`{"queries":[
		{"q":"fire engineering report","relevant":{"` + fire + `":3,"Fire_Report_Collins.pdf":2}},
		{"q":"minutes","relevant":{"Minutes.docx":3,"Gone.pdf":1}},
		{"q":"hiking trails in tasmania"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var before int
	e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&before)

	svc := &core.Service{DB: ro, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var out strings.Builder
	sums, err := searcheval.Run(e.ctx, svc, j, searcheval.Options{Modes: []searcheval.Mode{{Name: "keyword"}}, Top: 5, Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	s := sums[0]
	if s.Answerable != 2 || s.None != 1 || s.MRR != 1 || s.NoneEmpty != 1 || s.ZeroRate != 0 {
		t.Fatalf("summary %+v\n%s", s, out.String())
	}
	for _, want := range []string{`no live file "Gone.pdf"`, "L3 assessment.pdf", "Fire_Report_Collins.pdf", "keyword"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report lacks %q:\n%s", want, out.String())
		}
	}
	var after int
	e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events`).Scan(&after)
	if after != before {
		t.Fatalf("the eval wrote %d events", after-before)
	}
}
