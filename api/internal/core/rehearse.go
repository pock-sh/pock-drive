package core

// Rehearsing a change: the drive's own path for a change (the same
// function a person's request goes through), run as someone in a
// transaction that is always rolled back. Every check that path makes
// runs, against the same rows, with the same actor; none of its writes
// stay. A script acting for a person uses it to ask "could this person
// make exactly this change by hand, right now?" (docs/scripts.md, "Writes
// in a person's run"), so a guard that depends on who is acting (a role,
// a restricted folder, a protected database, a tag rule, a link
// capability) is judged for the person, by the code that judges their own
// requests, before the change is made as the script's identity.
//
// In a rehearsal emit and enqueue record nothing: they would take a
// sequence number (events.seq, jobs.id) that a rollback does not give
// back, and wake listeners (Hooks.OnEvent) for an event that never was.
// Nothing else on these paths writes outside the transaction.

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type rehearsalKey struct{}

// errRehearsed rolls a rehearsal back once its path has passed.
var errRehearsed = errors.New("core: rehearsal passed")

// rehearsing reports whether ctx is a rehearsal's.
func rehearsing(ctx context.Context) bool {
	v, _ := ctx.Value(rehearsalKey{}).(bool)
	return v
}

// rehearse runs fn in a transaction that is always rolled back: nil when
// fn passed, else fn's refusal.
func (s *Service) rehearse(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx = context.WithValue(ctx, rehearsalKey{}, true)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return errRehearsed
	})
	if errors.Is(err, errRehearsed) {
		return nil
	}
	return err
}
