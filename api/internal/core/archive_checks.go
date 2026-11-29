package core

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// Tag checks (object_tier_checks). A tier tag on an object the drive has no
// ordinary row for is the one state that must not last: lifecycle moves the
// object while the drive believes it readable. The chores take such a tag off
// themselves, but only if they live long enough. So every operation that can
// leave one behind notes the object first (noteTagCheck) and removes its own
// note once its cleanup is done; a note that outlives its operation (the
// process was killed, or the cleanup failed) is settled by the sync chore.

// tagCheckBatch is how many overdue notes one sync run settles.
const tagCheckBatch = 200

// tagCheckAge is how old a note must be before the sync chore settles it:
// longer than the slowest operation that writes one (a move back to Standard)
// can run, so a note is never settled under a live operation.
func (s *Service) tagCheckAge() time.Duration {
	return s.archiveMoveTimeout() + 30*time.Minute
}

// noteTagCheck records that key's tag needs a second look and returns the
// note's id (0 when the note could not be written).
func (s *Service) noteTagCheck(ctx context.Context, key string) (int64, error) {
	var id int64
	err := s.DB.QueryRow(ctx, `INSERT INTO object_tier_checks (object_key) VALUES ($1) RETURNING id`, key).Scan(&id)
	return id, err
}

// clearTagCheck removes one note, also when ctx is done: the operation that
// wrote it has finished its cleanup.
func (s *Service) clearTagCheck(ctx context.Context, id int64) {
	if id == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveCleanupTimeout)
	defer cancel()
	if _, err := s.DB.Exec(cctx, `DELETE FROM object_tier_checks WHERE id = $1`, id); err != nil && s.Log != nil {
		s.Log.Warn("clear a tag check", "id", id, "err", err)
	}
}

// sweepTagChecks settles the notes that outlived their operation and reports
// how many objects it settled. Called by SyncTiers under its lock.
func (s *Service) sweepTagChecks(ctx context.Context) (int, error) {
	rs, err := s.DB.Query(ctx, `SELECT object_key, max(noted_at) FROM object_tier_checks
		WHERE noted_at <= now() - make_interval(secs => $1::float8)
		GROUP BY object_key ORDER BY min(noted_at) LIMIT $2`, s.tagCheckAge().Seconds(), tagCheckBatch)
	if err != nil {
		return 0, ignoreCancel(ctx, err)
	}
	type due struct {
		key string
		at  time.Time
	}
	var all []due
	for rs.Next() {
		var d due
		if err := rs.Scan(&d.key, &d.at); err != nil {
			rs.Close()
			return 0, err
		}
		all = append(all, d)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return 0, ignoreCancel(ctx, err)
	}
	n := 0
	for _, d := range all {
		if ctx.Err() != nil {
			break
		}
		if !s.settleTagCheck(ctx, d.key) {
			continue // looked at again on the next run
		}
		// Only the notes seen above: one written since belongs to an
		// operation that may still be running.
		if _, err := s.DB.Exec(ctx, `DELETE FROM object_tier_checks WHERE object_key = $1 AND noted_at <= $2`, d.key, d.at); err != nil {
			return n, ignoreCancel(ctx, err)
		}
		n++
	}
	return n, nil
}

// settleTagCheck makes storage agree with the drive for one noted object and
// reports whether the note can go. An ordinary row keeps its tag (the sync
// chore tags and follows it). A watch row or no row means the drive asks
// storage for nothing, so the tag comes off; with no row at all a watch row is
// added, in case lifecycle had already chosen the object while it was tagged
// (the sync chore then records where storage put it, so the drive knows the
// file is archived and offers Restore).
func (s *Service) settleTagCheck(ctx context.Context, key string) bool {
	var watch bool
	err := s.DB.QueryRow(ctx, `SELECT release_after IS NOT NULL FROM object_tiers WHERE object_key = $1`, key).Scan(&watch)
	switch {
	case err == nil && !watch:
		return true
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return false
	}
	hadRow := err == nil
	if err := s.Tiering.Unmark(ctx, key); err != nil {
		if errors.Is(err, blob.ErrNotFound) {
			return true // the object is gone
		}
		s.Log.Warn("tag check: untag", "key", key, "err", err)
		return false
	}
	if hadRow {
		return true
	}
	st, err := s.Tiering.State(ctx, key, blob.Mark{})
	if err != nil {
		if errors.Is(err, blob.ErrNotFound) {
			return true
		}
		s.Log.Warn("tag check: read storage class", "key", key, "err", err)
		return false
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at, release_after)
		SELECT $1, 'archive', 'policy', $2, now(), now() + `+archiveWatchSQL+`
		WHERE EXISTS (SELECT 1 FROM versions WHERE object_key = $1)
		ON CONFLICT (object_key) DO NOTHING`, key, st.Class)
	if err != nil {
		s.Log.Warn("tag check: watch the object", "key", key, "err", err)
		return false
	}
	s.Log.Warn("tag check: the drive had no row for this object; untagged and watching", "key", key, "class", st.Class)
	return true
}
