package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/migrations"
)

// horizonDB is a scratch database with every migration applied.
func horizonDB(t *testing.T) *db.Pool {
	t.Helper()
	base := os.Getenv("DRIVE_TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("DRIVE_TEST_REQUIRE") == "1" {
			t.Fatal("DRIVE_TEST_DATABASE_URL is required")
		}
		t.Skip("set DRIVE_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	b := make([]byte, 6)
	rand.Read(b) //nolint:errcheck
	name := "drive_test_horizon_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	pool, err := db.Open(ctx, "postgres", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if c, err := pgx.Connect(context.Background(), base); err == nil {
			c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") //nolint:errcheck
			c.Close(context.Background())
		}
	})
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	return pool
}

// An event whose transaction is still open holds back the horizon, even
// when a later seq has committed; once it ends, both are below it.
func TestEventHorizonWaitsForOpenTransactions(t *testing.T) {
	pool := horizonDB(t)
	ctx := context.Background()
	s := &Service{DB: pool}
	const insert = `INSERT INTO events (id, type, actor_kind, channel) VALUES (gen_random_uuid(), 'test', 'system', 'system') RETURNING seq`

	h, ok, err := s.eventHorizon(ctx, "test", 5*time.Second) // other sessions on the server may hold it a moment
	if err != nil || !ok || h != 0 {
		t.Fatalf("empty log: %d %v %v", h, ok, err)
	}
	// The open transaction's first write is the event itself: it takes its
	// id from the column default, before its seq.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var held, later int64
	if err := tx.QueryRow(ctx, insert).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, insert).Scan(&later); err != nil || later <= held {
		t.Fatalf("later seq %d after %d: %v", later, held, err)
	}
	if h, ok, err := s.eventHorizon(ctx, "test", 200*time.Millisecond); err != nil || (ok && h >= held) {
		t.Fatalf("horizon %d settled (%v) while seq %d is open: %v", h, ok, held, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// reach calls until the horizon is at least want: a call may settle on
	// an older candidate first while other sessions on the server hold back
	// the newest one.
	reach := func(what string, want int64) {
		t.Helper()
		var h int64
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			got, ok, err := s.eventHorizon(ctx, "test", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if ok && got >= want {
				return
			}
			h = max(h, got)
		}
		t.Fatalf("%s: horizon reached %d, want %d", what, h, want)
	}
	reach("after commit", later)
	// A rolled-back seq (a gap for good) doesn't hold it back once over.
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var gone int64
	if err := tx.QueryRow(ctx, insert).Scan(&gone); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	reach("after rollback", gone)
}

// horizonCheck is the webhook dispatcher's path: one check, no waiting.
func horizonCheck(ctx context.Context, s *Service) (int64, bool, error) {
	return s.eventHorizon(ctx, "test", 0)
}

// A transaction that took its id before another's but its seq after, and
// committed first, doesn't let the horizon pass the other's open seq.
func TestEventHorizonOlderXidLaterSeq(t *testing.T) {
	pool := horizonDB(t)
	ctx := context.Background()
	s := &Service{DB: pool}
	const insert = `INSERT INTO events (id, type, actor_kind, channel) VALUES (gen_random_uuid(), 'test', 'system', 'system') RETURNING seq`

	older, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer older.Rollback(ctx)                                                 //nolint:errcheck
	if _, err := older.Exec(ctx, `SELECT pg_current_xact_id()`); err != nil { // its id, no event yet
		t.Fatal(err)
	}
	newer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer newer.Rollback(ctx) //nolint:errcheck
	var held, later int64
	if err := newer.QueryRow(ctx, insert).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if err := older.QueryRow(ctx, insert).Scan(&later); err != nil || later <= held {
		t.Fatalf("later seq %d after %d: %v", later, held, err)
	}
	if err := older.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if h, ok, err := s.eventHorizon(ctx, "test", 100*time.Millisecond); err != nil || (ok && h >= held) {
			t.Fatalf("horizon %d settled (%v) while seq %d is open: %v", h, ok, held, err)
		}
	}
	if err := newer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		h, ok, err := s.eventHorizon(ctx, "test", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if ok && h >= later {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("after commit: %d %v, want %d", h, ok, later)
		}
	}
}

// Under steady overlapping writes (a write transaction open at every
// instant, short writes committing meanwhile) the zero-wait check still
// advances past events whose transactions have ended, and never past one
// still open.
func TestEventHorizonProgressUnderOverlap(t *testing.T) {
	pool := horizonDB(t)
	ctx := context.Background()
	s := &Service{DB: pool}
	const insert = `INSERT INTO events (id, type, actor_kind, channel) VALUES (gen_random_uuid(), 'test', 'system', 'system') RETURNING seq`

	begin := func() (pgx.Tx, int64) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var seq int64
		if err := tx.QueryRow(ctx, insert).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		return tx, seq
	}
	const steps = 20
	open, openSeq := begin()
	defer func() { open.Rollback(ctx) }() //nolint:errcheck
	closedBy := make([]int64, steps)      // the highest seq whose transaction had ended, at each step
	var best int64 = -1
	settled := 0
	for i := 0; i < steps; i++ {
		next, nextSeq := begin() // opened before the previous one ends
		if err := open.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var quick int64 // a short write commits meanwhile
		if err := pool.QueryRow(ctx, insert).Scan(&quick); err != nil {
			t.Fatal(err)
		}
		closedBy[i] = quick
		open, openSeq = next, nextSeq
		// Zero-wait checks, repeated while this step's transaction stays
		// open: other sessions on the server (tests of other packages) may
		// hold the horizon back for a moment, ours alone must not.
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			h, ok, err := horizonCheck(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				if h >= openSeq {
					t.Fatalf("step %d: horizon %d reaches seq %d, whose transaction is open", i, h, openSeq)
				}
				settled++
				best = max(best, h)
				break
			}
		}
	}
	if settled < steps-1 || best < closedBy[steps-3] {
		t.Fatalf("under overlap the horizon settled in %d of %d steps, reaching %d (events up to %d had ended 2 steps earlier)",
			settled, steps, best, closedBy[steps-3])
	}
}

// A kept candidate is used once it settles and replaced only then (or when
// a fresh one settles first); an unsettled one is never replaced.
func TestEventHorizonKeepsCandidate(t *testing.T) {
	var f horizonFollower
	step := func(fresh horizonMark, xmin uint64, wantH int64, wantOK bool, wantMark *horizonMark) {
		t.Helper()
		h, ok := f.settle(fresh, xmin)
		if h != wantH || ok != wantOK || (f.mark == nil) != (wantMark == nil) || (f.mark != nil && *f.mark != *wantMark) {
			t.Fatalf("settle(%v, %d) = %d %v, kept %v; want %d %v, kept %v", fresh, xmin, h, ok, f.mark, wantH, wantOK, wantMark)
		}
	}
	step(horizonMark{10, 100}, 90, 0, false, &horizonMark{10, 100})  // kept
	step(horizonMark{20, 110}, 95, 0, false, &horizonMark{10, 100})  // not replaced by a newer one
	step(horizonMark{30, 120}, 105, 10, true, &horizonMark{30, 120}) // kept one used, fresh one kept
	step(horizonMark{40, 130}, 125, 30, true, &horizonMark{40, 130}) // again: progress under overlap
	step(horizonMark{50, 140}, 141, 50, true, nil)                   // fresh one settled: newest wins
	step(horizonMark{60, 150}, 149, 0, false, &horizonMark{60, 150}) // kept again
}

// A follower that makes no progress for over 30 s warns, then at most once
// a minute, however its single checks go; it reports moving again only
// after a stall it warned about, and starts over.
func TestEventHorizonWarnThrottle(t *testing.T) {
	var f horizonFollower
	t0 := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	check := func(d time.Duration, settled bool, wantWarn, wantRecovered time.Duration) {
		t.Helper()
		if warn, rec := f.observe(t0.Add(d), settled); warn != wantWarn || rec != wantRecovered {
			t.Fatalf("at %v settled=%v: warn %v recovered %v, want %v %v", d, settled, warn, rec, wantWarn, wantRecovered)
		}
	}
	// Unsettled checks between settled ones are progress, however long.
	check(0, false, 0, 0)
	check(20*time.Second, false, 0, 0)
	check(25*time.Second, true, 0, 0)
	check(50*time.Second, false, 0, 0)
	check(54*time.Second, true, 0, 0)
	check(80*time.Second, false, 0, 0)
	// No progress since 54 s: warn at 31 s of it, then once a minute.
	check(85*time.Second, false, 31*time.Second, 0)
	check(100*time.Second, false, 0, 0)
	check(144*time.Second, false, 0, 0)
	check(145*time.Second, false, 91*time.Second, 0)
	check(150*time.Second, true, 0, 96*time.Second)
	check(151*time.Second, true, 0, 0)
	// The next stall starts over.
	check(182*time.Second, false, 31*time.Second, 0)
}
