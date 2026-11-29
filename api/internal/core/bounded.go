package core

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Bounded reads. Some reads any signed-in person can ask for are bounded in
// rows but still heavy on a large drive: a browse sorted by a tag, facets,
// the vocabulary, suggestions, "did you mean" scans. Each runs with a
// statement_timeout, and a request made of several statements with one
// budget for all of them, so one request can't tie the database up. Running
// out of time is ErrBusy (503 `query_timeout`), never a 500.

const (
	// tagQueryTimeout is the most one statement of a bounded read may take.
	tagQueryTimeout = 5 * time.Second
	// A request of several statements gets this many statements' time.
	requestBudgetStatements = 3
)

func (s *Service) queryTimeout() time.Duration {
	if s.TagQueryTimeout > 0 {
		return s.TagQueryTimeout
	}
	return tagQueryTimeout
}

// Budget is the deadline of one bounded request, for a caller that makes
// several (MCP's list_tags and its value lookups).
func (s *Service) Budget(ctx context.Context) (context.Context, context.CancelFunc) {
	return s.budget(ctx)
}

// budget gives a bounded request its deadline: every statement and call
// made with the returned context shares it.
func (s *Service) budget(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, requestBudgetStatements*s.queryTimeout())
}

// setStatementTimeout bounds each statement of the rest of tx.
func (s *Service) setStatementTimeout(ctx context.Context, tx pgx.Tx) error {
	ms := max(s.queryTimeout().Milliseconds(), 1)
	_, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, strconv.FormatInt(ms, 10))
	return err
}

// inTimeout runs fn in a read-only transaction whose statements each have
// the statement timeout. A deadline comes from the caller's context.
func (s *Service) inTimeout(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := s.setStatementTimeout(ctx, tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

// boundedRead is a whole bounded request: one budget, one transaction, and
// ErrBusy when either timeout cuts it short. fn's context carries the budget.
func (s *Service) boundedRead(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	bctx, cancel := s.budget(ctx)
	defer cancel()
	return tooHeavy(ctx, s.inTimeout(bctx, func(tx pgx.Tx) error { return fn(bctx, tx) }))
}

// tooHeavy turns a statement Postgres cancelled for its timeout (SQLSTATE
// 57014), or a budget that ran out, into ErrBusy. parent is the request's
// own context: when that is done the caller went away (or has its own
// deadline) and the error is theirs.
func tooHeavy(parent context.Context, err error) error {
	if err == nil || parent.Err() != nil {
		return err
	}
	var pe *pgconn.PgError
	if (errors.As(err, &pe) && pe.Code == "57014") || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Code: ErrBusy, Msg: "that took too long to work out; narrow it (a folder, fewer filters) or try again in a moment"}
	}
	return err
}

// txBeginner starts a transaction: the pool, or a transaction (a savepoint).
type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}
