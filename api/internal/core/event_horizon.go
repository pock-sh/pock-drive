package core

import (
	"context"
	"strconv"
	"sync"
	"time"
)

const (
	horizonWarnAfter = 30 * time.Second // no progress this long before a warning
	horizonWarnEvery = time.Minute      // at most one warning this often
)

// horizonMark is a candidate horizon: seq, the last seq handed out, read
// before bound, a transaction id taken just after. It is settled once no
// transaction with an id below bound is still running.
type horizonMark struct {
	seq   int64
	bound uint64
}

// horizonFollower is one reader's horizon state: the candidate it keeps
// across calls, and how long since its horizon last settled.
type horizonFollower struct {
	mark     *horizonMark // an unsettled candidate, kept until it settles
	progress time.Time    // when the horizon last settled (or was first asked for)
	warned   time.Time    // last warning since then; zero when none
}

// horizonMu guards every Service's horizonFollowers and their contents.
var horizonMu sync.Mutex

func (s *Service) horizonFollower(name string) *horizonFollower {
	horizonMu.Lock()
	defer horizonMu.Unlock()
	if s.horizonFollowers == nil {
		s.horizonFollowers = map[string]*horizonFollower{}
	}
	f := s.horizonFollowers[name]
	if f == nil {
		f = &horizonFollower{}
		s.horizonFollowers[name] = f
	}
	return f
}

// settle picks a horizon given this call's fresh candidate and the
// server's current xmin (call with horizonMu held). The fresh one wins when
// it has settled (the newest horizon; the kept one is then older and
// dropped). Otherwise the kept one, when it has settled, is used and the
// fresh one is kept in its place. An unsettled kept candidate is never
// replaced by a newer one: a newer one settles no sooner, and under steady
// overlapping writes it would never get the chance.
func (f *horizonFollower) settle(fresh horizonMark, xmin uint64) (int64, bool) {
	if xmin >= fresh.bound {
		f.mark = nil
		return fresh.seq, true
	}
	if f.mark != nil && xmin >= f.mark.bound {
		h := f.mark.seq
		f.mark = &fresh
		return h, true
	}
	if f.mark == nil {
		f.mark = &fresh
	}
	return 0, false
}

// observe records one call's outcome at now (call with horizonMu held).
// warn is how long the follower has made no progress when a warning is due
// (past horizonWarnAfter, at most once per horizonWarnEvery); recovered is
// how long it made none when it moves again after a warning.
func (f *horizonFollower) observe(now time.Time, settled bool) (warn, recovered time.Duration) {
	if f.progress.IsZero() {
		f.progress = now
	}
	if settled {
		if !f.warned.IsZero() {
			recovered = now.Sub(f.progress)
		}
		f.progress, f.warned = now, time.Time{}
		return 0, recovered
	}
	stuck := now.Sub(f.progress)
	if stuck > horizonWarnAfter && (f.warned.IsZero() || now.Sub(f.warned) >= horizonWarnEvery) {
		f.warned = now
		return stuck, 0
	}
	return 0, 0
}

// noteHorizon logs a follower held back for long, and its moving again.
// The xmin is server-wide, so one long-running or idle-in-transaction
// session anywhere on the database server holds back every follower
// without failing anything. The oldest open write transaction is named
// when pg_stat_activity shows it (sessions of the drive's own role, or all
// with pg_read_all_stats).
func (s *Service) noteHorizon(ctx context.Context, follower string, warn, recovered time.Duration) {
	if s.Log == nil {
		return
	}
	if recovered > 0 {
		s.Log.Info("event log follower moving again", "follower", follower, "stalled_for", recovered.Round(time.Second).String())
	}
	if warn == 0 {
		return
	}
	attrs := []any{"follower", follower, "stalled_for", warn.Round(time.Second).String()}
	var (
		pid   int32
		state *string
		age   float64
	)
	if err := s.DB.QueryRow(ctx, `SELECT pid, state, extract(epoch FROM now() - xact_start)::float8 FROM pg_stat_activity
		WHERE backend_xid IS NOT NULL AND xact_start IS NOT NULL AND pid <> pg_backend_pid()
		ORDER BY xact_start LIMIT 1`).Scan(&pid, &state, &age); err == nil {
		attrs = append(attrs, "oldest_xact_pid", pid, "oldest_xact_age", time.Duration(age*float64(time.Second)).Round(time.Second).String())
		if state != nil {
			attrs = append(attrs, "oldest_xact_state", *state)
		}
	}
	s.Log.Warn("event log follower stalled: an open transaction on the database server holds back the event horizon", attrs...)
}

// takeHorizonMark reads the last seq handed out, then takes a transaction
// id of its own (a statement of its own, so it commits at once).
func (s *Service) takeHorizonMark(ctx context.Context) (horizonMark, error) {
	var m horizonMark
	if err := s.DB.QueryRow(ctx, `SELECT coalesce(pg_sequence_last_value('events_seq_seq'), 0)`).Scan(&m.seq); err != nil {
		return m, err
	}
	var bound string
	if err := s.DB.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&bound); err != nil {
		return m, err
	}
	var err error
	m.bound, err = strconv.ParseUint(bound, 10, 64)
	return m, err
}

// eventHorizon is how far the reader follower, following the event log by
// seq, may read: every event with a seq at or below it has committed or
// never will. It must not be called inside a transaction.
//
// seq is taken when an event is inserted, not when it commits, so a later
// seq can be visible while a smaller one is still in an open transaction.
// A reader that moved its cursor past that one would skip it for good.
//
// Why a candidate (seq S read at T0, then bound B, an id taken at T1) holds
// whenever it settles, however much later: every seq up to S was handed
// out before T0, and its transaction had its id before its seq (the
// column's default, migration 0039), so before T1. Ids are handed out in
// increasing order, so all of those ids are below B. Once the server's
// xmin is at or past B, none of them is running: each of those seqs has
// committed or never will. (The snapshot's xmax is not such a bound: it is
// one past the last finished id, and transactions with larger ids may
// already be running.)
//
// Each call takes a fresh candidate and reads the xmin once (again every
// 20 ms until wait). An unsettled candidate is kept for the next call, so
// even when some write transaction is open at every instant, a call
// returns the candidate an earlier call took once the transactions open
// then have ended. Each follower keeps its own, so one reader using and
// replacing a candidate never hands the other a brand-new one.
//
// ok is false when nothing has settled by wait (a long transaction is
// open): the reader stays where it is and tries again later.
func (s *Service) eventHorizon(ctx context.Context, follower string, wait time.Duration) (horizon int64, ok bool, err error) {
	if s.DB.IsSQLite() {
		var n int64
		if err := s.DB.QueryRow(ctx, `SELECT coalesce(max(seq), 0) FROM events`).Scan(&n); err != nil {
			return 0, false, err
		}
		return n, true, nil
	}
	f := s.horizonFollower(follower)
	fresh, err := s.takeHorizonMark(ctx)
	if err != nil {
		return 0, false, err
	}
	deadline := time.Now().Add(wait)
	for {
		var xmin string
		if err := s.DB.QueryRow(ctx, `SELECT pg_snapshot_xmin(pg_current_snapshot())::text`).Scan(&xmin); err != nil {
			return 0, false, err
		}
		x, err := strconv.ParseUint(xmin, 10, 64)
		if err != nil {
			return 0, false, err
		}
		now := time.Now()
		done := false
		var warn, recovered time.Duration
		horizonMu.Lock()
		horizon, ok = f.settle(fresh, x)
		if done = ok || !now.Before(deadline); done {
			warn, recovered = f.observe(now, ok)
		}
		horizonMu.Unlock()
		if done {
			s.noteHorizon(ctx, follower, warn, recovered)
			return horizon, ok, nil
		}
		select {
		case <-ctx.Done():
			return 0, false, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
