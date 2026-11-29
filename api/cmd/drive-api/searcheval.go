package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
	"github.com/pock-sh/pock-drive/api/internal/searcheval"
)

const searchEvalUsage = `drive-api search-eval: measure search on this drive against judged queries (read-only).

  drive-api search-eval [flags] < judgments.json
  drive-api search-eval -fill-tape tape.json -rerank-url URL

Environment: DRIVE_DATABASE_URL, DRIVE_EMBED_URL/_KEY/_MODEL, and optionally
DRIVE_RERANK_URL/_KEY/_MODEL/_SCORES/_TIMEOUT_MS, as for serve. _KEY may come
from a file named by _KEY_FILE. The database pool is read-only and searches
leave no audit event.

Reranked runs where the reranker is out of reach: -rerank-record writes the
calls (that run uses fusion order), -fill-tape answers them from a reachable
reranker, -rerank-tape replays the answers.

`

// searchEval runs the search eval (internal/searcheval).
func searchEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search-eval", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), searchEvalUsage); fs.PrintDefaults() }
	var (
		judgments = fs.String("judgments", "-", "judgements JSON file (- for stdin)")
		modes     = fs.String("modes", "", "comma-separated: keyword, fusion, rerank (default fusion, plus rerank when a reranker or tape is set)")
		tuning    = fs.String("tuning", "", `JSON overriding core.DefaultSearchTuning fields, e.g. {"SimFloor":0.64}`)
		top       = fs.Int("top", 8, "results listed per query (0: summary only)")
		limit     = fs.Int("limit", 30, "page size searched")
		jsonOut   = fs.String("json", "", "also write the summaries as JSON to this file")
		record    = fs.String("rerank-record", "", "record the reranker calls to this tape file (the run itself uses fusion order)")
		tape      = fs.String("rerank-tape", "", "answer reranker calls from this tape file")
		fill      = fs.String("fill-tape", "", "answer the calls recorded in this tape file with -rerank-url, then exit")
		rerankURL = fs.String("rerank-url", "", "reranker URL (default DRIVE_RERANK_URL)")
		verbose   = fs.Bool("v", false, "log warnings (embedding or reranker failures)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ru := strings.TrimRight(firstNonEmpty(*rerankURL, os.Getenv("DRIVE_RERANK_URL")), "/")
	rkey := firstNonEmpty(envOrFile("DRIVE_RERANK_KEY"), envOrFile("DRIVE_EMBED_KEY"))

	if *fill != "" {
		if ru == "" {
			return errors.New("-fill-tape needs -rerank-url or DRIVE_RERANK_URL")
		}
		t, err := searcheval.LoadTape(*fill)
		if err != nil {
			return err
		}
		n, err := t.Fill(ctx, ru, rkey)
		if serr := t.Save(*fill); err == nil {
			err = serr
		}
		fmt.Fprintf(os.Stderr, "answered %d calls; %d on the tape\n", n, len(t.Responses))
		return err
	}

	j, err := searcheval.ReadFile(*judgments)
	if err != nil {
		return err
	}
	dbURL := os.Getenv("DRIVE_DATABASE_URL")
	if dbURL == "" {
		return errors.New("DRIVE_DATABASE_URL is required")
	}
	pool, err := searcheval.ConnectReadOnly(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	tune := core.DefaultSearchTuning
	if *tuning != "" {
		dec := json.NewDecoder(strings.NewReader(*tuning))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&tune); err != nil {
			return fmt.Errorf("-tuning: %w", err)
		}
	}
	emb := embed.New(strings.TrimRight(os.Getenv("DRIVE_EMBED_URL"), "/"), envOrFile("DRIVE_EMBED_KEY"), firstNonEmpty(os.Getenv("DRIVE_EMBED_MODEL"), "embeddinggemma-2-Q8_0"))

	var rr *rerank.Client
	var t *searcheval.Tape
	rmodel := firstNonEmpty(os.Getenv("DRIVE_RERANK_MODEL"), "qwen3-reranker-0.6b-q8_0")
	timeout := 10 * time.Second
	if ms, err := strconv.ParseFloat(os.Getenv("DRIVE_RERANK_TIMEOUT_MS"), 64); err == nil && ms > 0 {
		timeout = time.Duration(ms * float64(time.Millisecond))
	}
	switch {
	case *record != "" || *tape != "":
		if *record != "" && *tape != "" {
			return errors.New("-rerank-record and -rerank-tape are exclusive")
		}
		t = searcheval.NewTape()
		if *tape != "" {
			if t, err = searcheval.LoadTape(*tape); err != nil {
				return err
			}
		}
		u, stop, err := t.Serve(*record != "")
		if err != nil {
			return err
		}
		defer stop()
		rr = rerank.New(u, "", rmodel, timeout)
	case ru != "":
		rr = rerank.New(ru, rkey, rmodel, timeout)
	}
	if rr != nil {
		rr.Probabilities = firstNonEmpty(os.Getenv("DRIVE_RERANK_SCORES"), "probability") == "probability"
	}

	names := strings.Split(*modes, ",")
	if *modes == "" {
		names = []string{"fusion"}
		if rr != nil {
			names = append(names, "rerank")
		}
	}
	var ms []searcheval.Mode
	for _, n := range names {
		switch strings.TrimSpace(n) {
		case "keyword":
			ms = append(ms, searcheval.Mode{Name: "keyword", Tuning: &tune})
		case "fusion":
			ms = append(ms, searcheval.Mode{Name: "fusion", Embed: emb, Tuning: &tune})
		case "rerank":
			if rr == nil {
				return errors.New("mode rerank needs DRIVE_RERANK_URL, -rerank-url, -rerank-record or -rerank-tape")
			}
			ms = append(ms, searcheval.Mode{Name: "rerank", Embed: emb, Rerank: rr, Tuning: &tune})
		default:
			return fmt.Errorf("unknown mode %q (keyword | fusion | rerank)", n)
		}
	}
	if !emb.Enabled() {
		fmt.Fprintln(os.Stderr, "warning: DRIVE_EMBED_URL unset: fusion runs on keywords and names only")
	}

	level := slog.LevelError
	if *verbose {
		level = slog.LevelWarn
	}
	svc := &core.Service{DB: pool, Log: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))}
	sums, err := searcheval.Run(ctx, svc, j, searcheval.Options{Modes: ms, Limit: *limit, Top: *top, Out: os.Stdout})
	if err != nil {
		return err
	}
	if t != nil {
		fmt.Printf("reranker tape: %d answered, %d not on the tape\n", t.Hits, t.Misses)
		if *record != "" {
			if err := t.Save(*record); err != nil {
				return err
			}
			fmt.Printf("recorded %d calls to %s\n", len(t.Requests), *record)
		}
	}
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(sums, "", "  ")
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// envOrFile reads name, or the file named by name_FILE.
func envOrFile(name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	if f := os.Getenv(name + "_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}
