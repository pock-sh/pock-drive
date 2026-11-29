package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// The two archive chores. ArchiveDue only writes object_tiers rows (what the
// drive wants); SyncTiers pushes those rows to storage and records the class
// storage reports. Both run on every API replica; a session-level
// advisory lock (on a dedicated connection) lets one replica at a time do the work, and every statement
// is idempotent besides, so a missed lock costs nothing.

const (
	// archiveChoreTimeout bounds one run of a chore that calls storage.
	archiveChoreTimeout = 5 * time.Minute
	// archiveCleanupTimeout bounds taking a tag off again after a run's own
	// deadline or the drive's shutdown: that step must not be skipped.
	archiveCleanupTimeout = 20 * time.Second
	// archiveBatch caps the rows one run writes or pushes.
	archiveBatch = 500
	// syncWorkers is how many storage calls run at once.
	syncWorkers = 16
	// DefaultArchiveRetryAfter / DefaultArchiveRecheckAfter are the Service's
	// back-offs (main sets them): a mark not pushed yet is retried no sooner
	// than this after its last attempt, and a pushed mark waiting for storage
	// to move it (a day or two on S3) is re-checked no sooner than this.
	DefaultArchiveRetryAfter   = 10 * time.Minute
	DefaultArchiveRecheckAfter = 6 * time.Hour
	// DefaultArchiveMoveTimeout bounds one move back to Standard (a
	// multi-GB multipart copy).
	DefaultArchiveMoveTimeout = 30 * time.Minute
	// archiveWatchSQL is how long a row the drive untagged is kept as a watch
	// (release_after) in case storage moves the object anyway: lifecycle
	// runs about once a day and acts on what it chose then.
	archiveWatchSQL           = `interval '48 hours'`
	lockArchiveDue      int64 = 0x6f6c73796e0001
	lockSyncTiers       int64 = 0x6f6c73796e0002
	lockAdvanceRestores int64 = 0x6f6c73796e0003
)

// tryChoreLock takes a session-level advisory lock on a pooled connection of
// its own (no transaction is held open across the chore's storage calls);
// done releases it. ok is false, silently, when another replica holds it.
func (s *Service) tryChoreLock(ctx context.Context, key int64) (done func(), ok bool, err error) {
	return s.DB.TryAdvisoryLock(ctx, key)
}

// archiveDueSQL selects the object keys the policy says are due. A folder's
// clock is the latest of read_at and the newest ready version over the files
// directly in it (not subfolders, not trashed); the files are due together
// once it is older than the folder's effective days. due is the stage's
// threshold expression over n (archive days) and d (deep days) of a folder;
// skip adds to the NOT EXISTS over object_tiers.
//
// The folders are settled first and once each (MATERIALIZED), so the policy
// walk (node_paths_descendant, folder_policies) runs per folder, not per file;
// the clock reads a folder's files through nodes_parent and their versions
// through versions (node_id, number); only then are the due folders' files
// joined. Files that already have a tier row are skipped so a full batch is
// never spent on them. Versions can share an object_key, so callers de-duplicate
// (after the LIMIT, which lets the join stop early instead of sorting).
//
// protect (a binding with never_archive is on) only ever removes files:
// objects any version of which is an input of such a binding
// (transform_archive_inputs, 0028, shortcut targets included). Without one
// the statement is exactly the one before transforms: even an unexecuted
// reference to the view raises the plan's estimated cost past
// jit_optimize_above_cost, and LLVM optimisation alone cost ~700 ms a pass.
func archiveDueSQL(due, skip string, protect bool) string {
	protected, exclude := "", ""
	if protect {
		protected = `protected AS MATERIALIZED (
	    SELECT DISTINCT v.object_key FROM transform_archive_inputs i JOIN versions v ON v.node_id = i.node_id),
	`
		exclude = `
	  AND NOT EXISTS (SELECT 1 FROM protected p WHERE p.object_key = v.object_key)`
	}
	return `
	WITH ` + protected + `f AS MATERIALIZED (
	    SELECT fo.id, ` + effectiveArchiveSQL("archive_after_days", "fo.id") + ` AS n,
	           ` + effectiveArchiveSQL("deep_archive_after_days", "fo.id") + ` AS d
	    FROM nodes fo WHERE fo.kind = 'folder' AND fo.trashed_at IS NULL),
	th AS MATERIALIZED (SELECT f.id, ` + due + ` AS days FROM f),
	df AS MATERIALIZED (
	    SELECT th.id FROM th
	    JOIN LATERAL (SELECT max(coalesce(greatest(c.read_at, (SELECT max(cv.ready_at) FROM versions cv
	                                                           WHERE cv.node_id = c.id AND cv.status = 'ready')), c.created_at)) AS last
	                  FROM nodes c WHERE c.parent_id = th.id AND c.kind = 'file' AND c.trashed_at IS NULL) a
	         ON a.last < now() - make_interval(days => th.days)
	    WHERE th.days > 0)
	SELECT v.object_key
	FROM df
	JOIN nodes fn ON fn.parent_id = df.id AND fn.kind = 'file' AND fn.trashed_at IS NULL
	JOIN versions v ON v.node_id = fn.id AND v.status = 'ready' AND v.size >= $1 AND v.object_key LIKE 'objects/%'
	WHERE NOT EXISTS (SELECT 1 FROM object_tiers t WHERE t.object_key = v.object_key` + skip + `)` + exclude + `
	LIMIT $2`
}

// ArchiveDue marks the files the folder policy says are due and returns how
// many rows it wrote (new, or raised from archive to deep). Deep runs first;
// the two stages share the batch cap. Watch rows (untagged, see SyncTiers)
// are left alone until they are released. It writes no events.
func (s *Service) ArchiveDue(ctx context.Context) (int, error) {
	if !s.archiveOn() {
		return 0, nil
	}
	done, ok, err := s.tryChoreLock(ctx, lockArchiveDue)
	if err != nil || !ok {
		return 0, err
	}
	defer done()
	var protect bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transform_bindings WHERE never_archive AND state = 'on')`).Scan(&protect); err != nil {
		return 0, err
	}
	total := 0
	// Deep: greatest(D, N+90) when Archive applies, D alone otherwise.
	deepDue := `CASE WHEN f.d > 0 THEN (CASE WHEN f.n > 0 THEN greatest(f.d, f.n + ` + itoa(deepGapDays) + `) ELSE f.d END) ELSE 0 END`
	tag, err := s.DB.Exec(ctx, `INSERT INTO object_tiers (object_key, tier, reason)
		SELECT DISTINCT object_key, 'deep', 'policy' FROM (`+archiveDueSQL(deepDue, ` AND (t.tier = 'deep' OR t.restore_status IS NOT NULL OR t.release_after IS NOT NULL)`, protect)+`) due
		ON CONFLICT (object_key) DO UPDATE SET tier = 'deep', reason = 'policy', set_at = now(), confirmed_at = NULL, settled = false, attempted_at = NULL
		WHERE object_tiers.tier = 'archive' AND object_tiers.restore_status IS NULL AND object_tiers.release_after IS NULL`, archiveMinBytes, archiveBatch)
	if err != nil {
		return 0, err
	}
	total += int(tag.RowsAffected())
	if left := archiveBatch - total; left > 0 {
		tag, err = s.DB.Exec(ctx, `INSERT INTO object_tiers (object_key, tier, reason)
			SELECT DISTINCT object_key, 'archive', 'policy' FROM (`+archiveDueSQL(`f.n`, ``, protect)+`) due
			ON CONFLICT (object_key) DO NOTHING`, archiveMinBytes, left)
		if err != nil {
			return total, err
		}
		total += int(tag.RowsAffected())
	}
	return total, nil
}

type syncRow struct {
	key, tier string
	setAt     time.Time
	restoreAt *time.Time
	days      int
	watch     bool // untagged, kept in case storage moves it (release_after set)
	released  bool // the watch is over (release_after has passed)
}

// SyncTiers pushes unconfirmed marks to storage and records the class storage
// reports, and re-checks pushed marks storage has not moved yet, tagging the
// object again at each look. It works only
// on unsettled rows, never-attempted first then oldest attempt, and stamps
// attempted_at on every attempt, so a row that keeps failing rotates to the
// back; unpushed rows are retried after ArchiveRetryAfter, pushed ones after
// ArchiveRecheckAfter. A row whose object is gone from storage is dropped.
// Storage has the last word on where an object is: a row seen in deep archive
// becomes deep whatever the drive asked for, and a row is never lowered
// because of what storage reports. A watch row (release_after set: the drive
// untagged it) is only looked at, never tagged: seen in an archive class it
// becomes an ordinary row of that tier; still in Standard once release_after
// has passed, it is deleted. It returns how many rows it handled.
func (s *Service) SyncTiers(ctx context.Context) (int, error) {
	if !s.archiveOn() || s.Tiering == nil {
		return 0, nil
	}
	done, ok, err := s.tryChoreLock(ctx, lockSyncTiers)
	if err != nil || !ok {
		return 0, err
	}
	defer done()
	// Before the rows are read: a watch row the sweep adds is looked at by
	// this same run.
	if n, err := s.sweepTagChecks(ctx); err != nil {
		s.Log.Error("archive tag checks", "err", err)
	} else if n > 0 {
		s.Log.Info("archive tag checks settled", "objects", n)
	}
	rs, err := s.DB.Query(ctx, `SELECT object_key, tier, set_at, restore_requested_at, coalesce(restore_days, 0),
			release_after IS NOT NULL, coalesce(release_after <= now(), false)
		FROM object_tiers
		WHERE NOT settled AND (attempted_at IS NULL OR attempted_at <= now() - make_interval(secs =>
		        CASE WHEN confirmed_at IS NULL THEN $2::float8 ELSE $3::float8 END))
		ORDER BY attempted_at NULLS FIRST LIMIT $1`,
		archiveBatch, s.ArchiveRetryAfter.Seconds(), s.ArchiveRecheckAfter.Seconds())
	if err != nil {
		return 0, ignoreCancel(ctx, err)
	}
	var rows []syncRow
	for rs.Next() {
		var r syncRow
		if err := rs.Scan(&r.key, &r.tier, &r.setAt, &r.restoreAt, &r.days, &r.watch, &r.released); err != nil {
			rs.Close()
			return 0, err
		}
		rows = append(rows, r)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return 0, ignoreCancel(ctx, err)
	}

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		n   int
		sem = make(chan struct{}, syncWorkers)
	)
	fr := &failRun{}
	for _, r := range rows {
		sem <- struct{}{}
		if fr.stopped() {
			<-sem
			break
		}
		wg.Add(1)
		go func(r syncRow) {
			defer wg.Done()
			defer func() { <-sem }()
			if s.syncOne(ctx, r, fr) {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}(r)
	}
	wg.Wait()
	fr.report(s, "archive sync stopped early: storage keeps failing the same way")
	return n, nil
}

// failStreak is how many consecutive storage failures of one class stop a
// chore run: a misconfigured bucket (AccessDenied on every call) must not
// flood the log or spend a request on every row.
const failStreak = 20

// failRun watches one chore run's storage calls. Each row's failure is logged
// at warn level by the caller; once failStreak calls in a row have failed with
// the same error class (blob.ErrorCode) the run stops starting new rows and
// report logs one error line. Safe for the run's concurrent workers; a nil
// failRun (one row outside a run) does nothing.
type failRun struct {
	mu     sync.Mutex
	code   string
	streak int
	stop   bool
}

func (f *failRun) ok() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code, f.streak = "", 0
}

func (f *failRun) failed(err error) {
	if f == nil {
		return
	}
	code := blob.ErrorCode(err)
	f.mu.Lock()
	defer f.mu.Unlock()
	if code == f.code {
		f.streak++
	} else {
		f.code, f.streak = code, 1
	}
	if f.streak >= failStreak {
		f.stop = true
	}
}

func (f *failRun) stopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stop
}

func (f *failRun) report(s *Service, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop {
		s.Log.Error(msg, "failures", f.streak, "code", f.code)
	}
}

// ignoreCancel hides the error a shutting-down context causes.
func ignoreCancel(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// syncOne handles one row and reports whether its write matched the row.
func (s *Service) syncOne(ctx context.Context, r syncRow, fr *failRun) bool {
	var (
		st  blob.ObjectState
		err error
	)
	m := blob.Mark{Tier: r.tier, SetAt: r.setAt, RestoreRequestedAt: r.restoreAt, RestoreDays: r.days}
	var note int64
	if r.watch {
		m = blob.Mark{} // untagged: the drive no longer asks storage for anything
	} else {
		// Noted before the tag is written, so a run killed before its own
		// cleanup below is cleaned up after by a later one (sweepTagChecks).
		if note, err = s.noteTagCheck(ctx, r.key); err != nil {
			if ctx.Err() == nil {
				s.Log.Error("note a tag check", "key", r.key, "err", err)
			}
			return false
		}
		// Tagged at every look, not only the first: a row still waiting for
		// storage to move its object gets a lost tag back.
		err = s.Tiering.Mark(ctx, r.key, r.tier)
	}
	// From here the object may carry the tag (a failed Mark can still have
	// written it): every way out that does not record it on the row checks the
	// row is still there to revisit (untagStray), also when this run's
	// deadline has passed or the drive is stopping. The note goes only once
	// that check has an answer.
	stray := func() {
		if r.watch {
			return
		}
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveCleanupTimeout)
		defer cancel()
		if s.untagStray(cctx, r.key) {
			s.clearTagCheck(cctx, note)
		}
	}
	if err == nil {
		st, err = s.Tiering.State(ctx, r.key, m)
	}
	if err != nil {
		stray()
		return s.syncFailed(ctx, r, err, fr)
	}
	fr.ok()
	// Guarded on tier and set_at: if the policy chore raised the row to deep
	// meanwhile it stays unsettled and the next run pushes the new tier.
	q := `UPDATE object_tiers SET confirmed_class = $4, confirmed_at = now(), attempted_at = now(), settled = $5
		WHERE object_key = $1 AND tier = $2 AND set_at = $3 AND release_after IS NULL`
	settled := st.Class == blob.ClassFor(r.tier)
	switch {
	case r.watch:
		return s.syncWatch(ctx, r, st.Class)
	case st.Class == blob.ClassDeep && r.tier != TierDeep:
		// Storage moved it to deep anyway (lifecycle had chosen it before its
		// tag changed): storage wins, the file is deep now.
		q = `UPDATE object_tiers SET tier = 'deep', confirmed_class = $4, confirmed_at = now(), attempted_at = now(), settled = $5
			WHERE object_key = $1 AND tier = $2 AND set_at = $3 AND release_after IS NULL`
		settled = true
	}
	// A deep row seen in GLACIER_IR is "not moved yet": it stays deep and
	// unsettled (the default above), never lowered.
	tag, err := s.DB.Exec(ctx, q, r.key, r.tier, r.setAt, st.Class, settled)
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Error("record storage class", "key", r.key, "err", err)
		}
		stray()
		return false
	}
	if tag.RowsAffected() == 0 {
		stray()
		return false
	}
	s.clearTagCheck(ctx, note)
	return true
}

// untagStray runs when the row the chore read and tagged for was changed
// while it worked. If the row is gone or has become a watch row (a move back
// to Standard, or a dropped restore, ran in between) the drive no longer asks
// storage for anything, so the tag just written comes off again: a tagged
// object without a row would be moved by lifecycle while the drive believes
// it readable. A row that is still an ordinary one (raised to deep, or marked
// afresh) keeps the tag; the next run pushes its tier.
// It reports whether the object is known to be right (false: the row could
// not be read or the untag failed, and the tag check stays for a later run).
func (s *Service) untagStray(ctx context.Context, key string) bool {
	var watch bool
	err := s.DB.QueryRow(ctx, `SELECT release_after IS NOT NULL FROM object_tiers WHERE object_key = $1`, key).Scan(&watch)
	if err == nil && !watch {
		return true
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false // unknown: leave the tag; a row, if there is one, is looked at again
	}
	if err := s.Tiering.Unmark(ctx, key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		s.Log.Error("untag an object the drive no longer marks", "key", key, "err", err)
		return false
	}
	return true
}

// syncWatch records what storage reports for a watch row: deep, or archive
// for a row whose tier was archive, ends the watch with an ordinary settled
// row of that class; a deep row seen in GLACIER_IR keeps watching (not moved
// yet, never lowered) and becomes a settled archive row only once the watch is
// over; Standard after the watch deletes the row; anything else is recorded
// and looked at again after the recheck delay.
func (s *Service) syncWatch(ctx context.Context, r syncRow, class string) bool {
	const watched = ` WHERE object_key = $1 AND set_at = $2 AND release_after IS NOT NULL`
	q, args := `UPDATE object_tiers SET confirmed_class = $3, confirmed_at = now(), attempted_at = now()`+watched, []any{r.key, r.setAt, class}
	switch {
	case class == blob.ClassDeep:
		q = `UPDATE object_tiers SET tier = 'deep', confirmed_class = $3, confirmed_at = now(), attempted_at = now(),
			settled = true, release_after = NULL` + watched
	case class == blob.ClassArchive && (r.tier == TierArchive || r.released):
		q = `UPDATE object_tiers SET tier = 'archive', confirmed_class = $3, confirmed_at = now(), attempted_at = now(),
			settled = true, release_after = NULL` + watched
	case class == blob.ClassStandard && r.released:
		q, args = `DELETE FROM object_tiers`+watched+` AND release_after <= now()`, args[:2]
	}
	tag, err := s.DB.Exec(ctx, q, args...)
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Error("record storage class", "key", r.key, "err", err)
		}
		return false
	}
	return tag.RowsAffected() > 0
}

func (s *Service) syncFailed(ctx context.Context, r syncRow, err error, fr *failRun) bool {
	if ctx.Err() != nil {
		return false // shutting down: not a storage failure
	}
	if errors.Is(err, blob.ErrNotFound) {
		// The object is gone: nothing left to archive.
		tag, derr := s.DB.Exec(ctx, `DELETE FROM object_tiers WHERE object_key = $1 AND set_at = $2`, r.key, r.setAt)
		if derr != nil {
			s.Log.Error("drop tier row for missing object", "key", r.key, "err", derr)
			return false
		}
		if tag.RowsAffected() > 0 {
			s.Log.Warn("archived object missing from storage; row dropped", "key", r.key)
		}
		return tag.RowsAffected() > 0
	}
	// Stamp the attempt so the row goes to the back of the line.
	if _, serr := s.DB.Exec(ctx, `UPDATE object_tiers SET attempted_at = now() WHERE object_key = $1 AND set_at = $2`, r.key, r.setAt); serr != nil && ctx.Err() == nil {
		s.Log.Error("stamp failed sync attempt", "key", r.key, "err", serr)
	}
	fr.failed(err)
	s.Log.Warn("sync archive tier", "key", r.key, "err", err)
	return false
}

type restoreRow struct {
	key, tier, speed string
	setAt            time.Time
	requestedAt      *time.Time
	by               *uuid.UUID
	days             int
	confirmedClass   *string
}

const restoreCols = `object_key, tier, set_at, restore_requested_at, restore_requested_by,
	coalesce(restore_days, 7), coalesce(restore_speed, 'standard'), confirmed_class`

func scanRestoreRow(row pgx.Row) (restoreRow, error) {
	var r restoreRow
	err := row.Scan(&r.key, &r.tier, &r.setAt, &r.requestedAt, &r.by, &r.days, &r.speed, &r.confirmedClass)
	return r, err
}

// AdvanceRestores moves requested restores along: it asks storage for deep
// files back, notices when a restored copy is readable (one archive.restored
// event per file, to the person who asked) and, after the copies run out,
// clears the restore so the file is blocked again. Rows whose object storage
// never moved to deep are readable at once: untagged and watched (dropRestore). It works on the requested rows
// never-attempted first, then oldest attempt, at most archiveBatch a run and
// syncWorkers storage calls at a time. It returns how many rows it moved.
func (s *Service) AdvanceRestores(ctx context.Context) (int, error) {
	if !s.archiveOn() || s.Tiering == nil {
		return 0, nil
	}
	done, ok, err := s.tryChoreLock(ctx, lockAdvanceRestores)
	if err != nil || !ok {
		return 0, err
	}
	defer done()
	rs, err := s.DB.Query(ctx, `UPDATE object_tiers t SET attempted_at = now()
		FROM (SELECT object_key FROM object_tiers
		      WHERE restore_status = 'requested'
		        AND (attempted_at IS NULL OR attempted_at <= now() - make_interval(secs => $2::float8))
		      ORDER BY attempted_at NULLS FIRST, restore_requested_at LIMIT $1) c
		WHERE t.object_key = c.object_key
		RETURNING t.`+restoreCols, archiveBatch, s.ArchiveRetryAfter.Seconds())
	if err != nil {
		return 0, ignoreCancel(ctx, err)
	}
	var rows []restoreRow
	for rs.Next() {
		r, err := scanRestoreRow(rs)
		if err != nil {
			rs.Close()
			return 0, err
		}
		rows = append(rows, r)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return 0, ignoreCancel(ctx, err)
	}
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		n   int
		sem = make(chan struct{}, syncWorkers)
	)
	fr := &failRun{}
	for _, r := range rows {
		sem <- struct{}{}
		if fr.stopped() {
			<-sem
			break
		}
		wg.Add(1)
		go func(r restoreRow) {
			defer wg.Done()
			defer func() { <-sem }()
			if s.advanceRestore(ctx, r, fr) {
				mu.Lock()
				n++
				mu.Unlock()
			}
		}(r)
	}
	wg.Wait()
	fr.report(s, "archive restores stopped early: storage keeps failing the same way")
	// Restored copies that ran out: blocked again, and asking works again.
	if _, err := s.DB.Exec(ctx, `UPDATE object_tiers SET restore_status = NULL, restore_requested_at = NULL,
			restore_requested_by = NULL, restore_expires_at = NULL, restore_days = NULL, restore_speed = NULL
		WHERE restore_status = 'ready' AND restore_expires_at < now()`); err != nil {
		return n, ignoreCancel(ctx, err)
	}
	return n, nil
}

// advanceKey runs one requested row through the chore's step (the request
// path for a single file); a row that is not requested is left alone.
func (s *Service) advanceKey(ctx context.Context, key string) {
	if s.Tiering == nil {
		return
	}
	r, err := scanRestoreRow(s.DB.QueryRow(ctx, `SELECT `+restoreCols+` FROM object_tiers WHERE object_key = $1 AND restore_status = 'requested'`, key))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			s.Log.Error("load restore row", "key", key, "err", err)
		}
		return
	}
	s.advanceRestore(ctx, r, nil)
}

// advanceRestore is the step for one requested row; it reports whether the
// row moved on or storage was asked.
func (s *Service) advanceRestore(ctx context.Context, r restoreRow, fr *failRun) bool {
	st, err := s.Tiering.State(ctx, r.key, blob.Mark{Tier: r.tier, SetAt: r.setAt, RestoreRequestedAt: r.requestedAt, RestoreDays: r.days})
	if err != nil {
		return s.restoreFailed(ctx, r, err, fr)
	}
	fr.ok()
	class := st.Class
	if class == blob.ClassStandard && r.confirmedClass != nil && *r.confirmedClass == blob.ClassArchive {
		// Raised from archive to deep and not moved yet: still where it was.
		class = blob.ClassArchive
	}
	switch class {
	case blob.ClassDeep:
	case blob.ClassArchive:
		// Storage has not moved it to deep yet: it is readable where it is.
		// Its tier is not lowered (lifecycle may still move it); untag and watch.
		return s.dropRestore(ctx, r, blob.ClassArchive, fr)
	default:
		return s.dropRestore(ctx, r, blob.ClassStandard, fr)
	}
	if st.Restoring {
		return false
	}
	if st.RestoreExpires != nil {
		return s.restoreReady(ctx, r, *st.RestoreExpires)
	}
	if err := s.Tiering.Restore(ctx, r.key, r.days, r.speed); err != nil {
		if errors.Is(err, blob.ErrNotReadable) {
			return s.dropRestore(ctx, r, blob.ClassStandard, fr) // not in a class that needs restoring
		}
		return s.restoreFailed(ctx, r, err, fr)
	}
	return true
}

// dropRestore: storage says there is nothing to restore (the object is
// readable in class, which it reported). The mark is not forgotten outright:
// the tag comes off so lifecycle leaves the object alone, and the row becomes
// a watch for 48 hours in case storage moves it anyway (SyncTiers looks).
func (s *Service) dropRestore(ctx context.Context, r restoreRow, class string, fr *failRun) bool {
	// Noted first: if this is killed after the row became a watch and before
	// the second untag below, a later sync run does that untag.
	note, err := s.noteTagCheck(ctx, r.key)
	if err != nil {
		return s.restoreFailed(ctx, r, err, fr)
	}
	keep := false
	defer func() {
		if !keep {
			s.clearTagCheck(ctx, note)
		}
	}()
	if err := s.Tiering.Unmark(ctx, r.key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		return s.restoreFailed(ctx, r, err, fr)
	}
	if !s.settleRestore(ctx, r, `UPDATE object_tiers SET release_after = now() + `+archiveWatchSQL+`,
			confirmed_class = $2, confirmed_at = now(), attempted_at = now(), settled = false,
			restore_status = NULL, restore_requested_at = NULL, restore_requested_by = NULL, restore_expires_at = NULL,
			restore_days = NULL, restore_speed = NULL
		WHERE object_key = $1 AND restore_status = 'requested'`, class) {
		return false
	}
	// Once more now that the row is a watch: the sync chore may have tagged
	// the object between the untag above and the row change. A tag it writes
	// after this it takes off itself (untagStray).
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveCleanupTimeout)
	defer cancel()
	if err := s.Tiering.Unmark(cctx, r.key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		s.Log.Error("untag after a dropped restore", "key", r.key, "err", err)
		keep = true // the sync chore tries again
	}
	return true
}

// settleRestore runs q (which ends the request) and, when it matched, counts
// the file as read so the folder's clock does not take it straight back.
func (s *Service) settleRestore(ctx context.Context, r restoreRow, q string, args ...any) bool {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q, append([]any{r.key}, args...)...)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE nodes SET read_at = now() WHERE id IN (SELECT node_id FROM versions WHERE object_key = $1)`, r.key)
		return err
	})
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Error("settle restore", "key", r.key, "err", err)
		}
		return false
	}
	return true
}

// restoreReady records that the restored copy is readable. Only the replica
// whose UPDATE finds the row still requested wins, and only the winner
// tells the person who asked, on every node that has a version of the object.
func (s *Service) restoreReady(ctx context.Context, r restoreRow, expires time.Time) bool {
	expires = expires.UTC().Truncate(time.Microsecond)
	won := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var by *uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE object_tiers SET restore_status = 'ready', restore_expires_at = $2
			WHERE object_key = $1 AND restore_status = 'requested' RETURNING restore_requested_by`, r.key, expires).Scan(&by)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another replica got there first
		}
		if err != nil {
			return err
		}
		won = true
		nodes, err := tx.Query(ctx, `SELECT DISTINCT n.id, n.name FROM versions v JOIN nodes n ON n.id = v.node_id
			WHERE v.object_key = $1 AND n.trashed_at IS NULL`, r.key)
		if err != nil {
			return err
		}
		type nref struct {
			id   uuid.UUID
			name string
		}
		var refs []nref
		for nodes.Next() {
			var x nref
			if err := nodes.Scan(&x.id, &x.name); err != nil {
				nodes.Close()
				return err
			}
			refs = append(refs, x)
		}
		nodes.Close()
		if err := nodes.Err(); err != nil {
			return err
		}
		for _, x := range refs {
			id := x.id
			if err := s.emit(ctx, tx, Actor{Channel: "system"}, EventIn{Type: "archive.restored", NodeID: &id,
				Data: map[string]any{"name": x.name, "requested_by": by, "restore_expires_at": expires}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Error("record restored copy", "key", r.key, "err", err)
		}
		return false
	}
	return won
}

// restoreFailed handles a storage error for a requested row: a missing object
// drops the row, anything else is logged (warn), counts towards stopping the
// run (failRun) and is retried after the back-off.
func (s *Service) restoreFailed(ctx context.Context, r restoreRow, err error, fr *failRun) bool {
	if ctx.Err() != nil {
		return false
	}
	if errors.Is(err, blob.ErrNotFound) {
		tag, derr := s.DB.Exec(ctx, `DELETE FROM object_tiers WHERE object_key = $1`, r.key)
		if derr != nil {
			s.Log.Error("drop tier row for missing object", "key", r.key, "err", derr)
			return false
		}
		if tag.RowsAffected() > 0 {
			s.Log.Warn("restoring object missing from storage; row dropped", "key", r.key)
		}
		return tag.RowsAffected() > 0
	}
	fr.failed(err)
	s.Log.Warn("advance restore", "key", r.key, "err", err)
	return false
}
