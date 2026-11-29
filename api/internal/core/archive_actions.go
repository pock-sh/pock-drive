package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// The manual archive actions on a file or folder: archive now, ask for deep
// files back, move one file back to Standard, and the summary the details
// panel shows. They only write object_tiers rows (SyncTiers and
// AdvanceRestores talk to storage), except moving a file back, which copies
// the object inside the request. A folder is handled by one SQL statement
// over its subtree, never a loop of storage calls.

const (
	defaultRestoreDays = 7
	maxRestoreDays     = 30
)

// ArchiveCount is how many files, and how many bytes, an action touched.
type ArchiveCount struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// ArchiveSummary counts a file's versions, or everything under a folder (not
// trashed, current and old versions, distinct objects), by where they are.
type ArchiveSummary struct {
	Standard  ArchiveCount `json:"standard"`
	Archive   ArchiveCount `json:"archive"`
	Deep      ArchiveCount `json:"deep"` // deep and not readable
	Restoring ArchiveCount `json:"restoring"`
	Restored  ArchiveCount `json:"restored"`
}

// RestoreIn asks for deep files back. Days is 1-30 (nil: 7); Speed is
// standard (default) or bulk; Version picks one version of a file.
type RestoreIn struct {
	Days    *int   `json:"days"`
	Speed   string `json:"speed"`
	Version string `json:"version"`
}

func (s *Service) archiveRequired() error {
	if !s.archiveOn() {
		return errf(ErrNotConfigured, "archive tiers are off on this drive")
	}
	return nil
}

// archiveScope is a SELECT of (object_key, size) for the ready versions an
// action covers, with its arguments. A file: all its ready versions, or just
// the version byID names. A folder: every file in its subtree that is not
// trashed (its current versions only when current is set, else every ready
// version), skipping files inside a restricted subfolder the caller has no
// rank of at least `rank` in. Callers add their own placeholders from
// len(args)+1.
func archiveScope(n *Node, a Actor, rank int, byID *uuid.UUID, current bool) (string, []any) {
	if n.Kind == "file" {
		if byID != nil {
			return `SELECT DISTINCT v.object_key, v.size FROM versions v WHERE v.id = $1 AND v.status = 'ready'`, []any{*byID}
		}
		return `SELECT DISTINCT v.object_key, v.size FROM versions v WHERE v.node_id = $1 AND v.status = 'ready'`, []any{n.ID}
	}
	uid, staff := userArgs(a)
	admin := a.User != nil && a.User.IsAdmin()
	cur := ""
	if current {
		cur = ` AND v.id = fn.current_version_id`
	}
	return `SELECT DISTINCT v.object_key, v.size
		FROM node_paths np
		JOIN nodes fn ON fn.id = np.descendant_id
		JOIN versions v ON v.node_id = fn.id AND v.status = 'ready'` + cur + `
		WHERE np.ancestor_id = $1 AND fn.kind = 'file' AND fn.trashed_at IS NULL
		  AND (NOT EXISTS (SELECT 1 FROM node_paths p2 JOIN nodes r ON r.id = p2.ancestor_id
		                   WHERE p2.descendant_id = fn.id AND p2.depth < np.depth AND r.restricted)
		       OR drive_access_rank($2::uuid, $3::boolean, $4::boolean, fn.id) >= $5)`,
		[]any{n.ID, uid, staff, admin, rank}
}

func scanCount(row pgx.Row) (*ArchiveCount, error) {
	var c ArchiveCount
	if err := row.Scan(&c.Files, &c.Bytes); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Service) archiveTarget(ctx context.Context, a Actor, id uuid.UUID, check func(Can) bool) (*Node, error) {
	n, err := s.require(ctx, s.DB, a, id, check)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" && n.Kind != "folder" {
		return nil, errf(ErrInvalid, "a shortcut has no content; use its target")
	}
	return n, nil
}

// ArchiveSummaryOf counts where a file's versions, or a folder's contents, are.
func (s *Service) ArchiveSummaryOf(ctx context.Context, a Actor, id uuid.UUID) (*ArchiveSummary, error) {
	if err := s.archiveRequired(); err != nil {
		return nil, err
	}
	// A folder's numbers are what a restore there would touch (current
	// versions), which only managers may ask for, as for the folder actions; a
	// file's are its versions, for anyone who can read it.
	n, err := s.archiveTarget(ctx, a, id, func(c Can) bool { return true })
	if err != nil {
		return nil, err
	}
	if n.Kind == "folder" && !n.Can.Manage {
		return nil, Forbidden(a)
	}
	scope, args := archiveScope(n, a, RankManager, nil, n.Kind == "folder")
	rows, err := s.DB.Query(ctx, `SELECT bucket, count(*), coalesce(sum(size), 0)::bigint FROM (
			SELECT CASE WHEN t.object_key IS NULL THEN 'standard'
			            WHEN t.release_after IS NOT NULL THEN (CASE t.confirmed_class WHEN 'DEEP_ARCHIVE' THEN 'deep'
			                                                   WHEN 'GLACIER_IR' THEN 'archive' ELSE 'standard' END)
			            WHEN t.tier = 'archive' THEN 'archive'
			            WHEN t.restore_status = 'requested' THEN 'restoring'
			            WHEN t.restore_status = 'ready' AND t.restore_expires_at > now() THEN 'restored'
			            ELSE 'deep' END AS bucket, s.size
			FROM (`+scope+`) s LEFT JOIN object_tiers t ON t.object_key = s.object_key) x GROUP BY bucket`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sum := &ArchiveSummary{}
	for rows.Next() {
		var (
			b string
			c ArchiveCount
		)
		if err := rows.Scan(&b, &c.Files, &c.Bytes); err != nil {
			return nil, err
		}
		switch b {
		case "standard":
			sum.Standard = c
		case "archive":
			sum.Archive = c
		case "deep":
			sum.Deep = c
		case "restoring":
			sum.Restoring = c
		case "restored":
			sum.Restored = c
		}
	}
	return sum, rows.Err()
}

// ArchiveNow marks a file's versions, or every eligible file under a folder,
// for Archive or Deep archive now. An archive mark is raised to deep, a deep
// one is never lowered, a watch row (untagged, readable) is marked afresh, and
// files under 128 KB are skipped. Rows only: the sync chore moves the objects.
func (s *Service) ArchiveNow(ctx context.Context, a Actor, id uuid.UUID, tier string) (*ArchiveCount, error) {
	if err := s.archiveRequired(); err != nil {
		return nil, err
	}
	n, err := s.archiveTarget(ctx, a, id, func(c Can) bool { return c.Manage })
	if err != nil {
		return nil, err
	}
	if tier != TierArchive && tier != TierDeep {
		return nil, errf(ErrInvalid, "tier must be archive or deep")
	}
	scope, args := archiveScope(n, a, RankManager, nil, false)
	p := len(args)
	args = append(args, archiveMinBytes, tier, a.userID())
	var out *ArchiveCount
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		out, err = scanCount(tx.QueryRow(ctx, `WITH c AS (
				SELECT s.object_key, s.size FROM (`+scope+`) s
				WHERE s.size >= $`+itoa(p+1)+` AND s.object_key LIKE 'objects/%'),
			ins AS (
				INSERT INTO object_tiers (object_key, tier, reason, set_by)
				SELECT object_key, $`+itoa(p+2)+`, 'manual', $`+itoa(p+3)+` FROM c
				ON CONFLICT (object_key) DO UPDATE SET tier = EXCLUDED.tier, reason = 'manual', set_by = EXCLUDED.set_by,
					set_at = now(), confirmed_at = NULL, settled = false, attempted_at = NULL, release_after = NULL
				WHERE (object_tiers.tier = 'archive' AND EXCLUDED.tier = 'deep' AND object_tiers.restore_status IS NULL)
				   OR object_tiers.release_after IS NOT NULL
				RETURNING object_key)
			SELECT count(*), coalesce(sum(c.size), 0)::bigint FROM ins JOIN c USING (object_key)`, args...))
		if err != nil {
			return err
		}
		if out.Files == 0 {
			return nil
		}
		return s.emit(ctx, tx, a, EventIn{Type: "archive.set", NodeID: &id, Override: n.overrideFor(RankManager),
			Data: map[string]any{"name": n.Name, "tier": tier, "files": out.Files, "bytes": out.Bytes}})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RestoreArchived asks storage to bring deep files back: one file (anyone who
// can read it) or every blocked deep file under a folder (managers). It writes
// the request on the rows; AdvanceRestores asks storage. For one file it also
// runs the row through that step once, so a file storage never moved is back
// at once. Rows already requested or readable are left as they are; a restore
// whose window has run out can be asked for again before the chore clears it.
func (s *Service) RestoreArchived(ctx context.Context, a Actor, id uuid.UUID, in RestoreIn) (*ArchiveCount, error) {
	if err := s.archiveRequired(); err != nil {
		return nil, err
	}
	if a.LinkID != nil || a.User == nil {
		return nil, ErrForbidden
	}
	days := defaultRestoreDays
	if in.Days != nil {
		days = *in.Days
	}
	if days < 1 || days > maxRestoreDays {
		return nil, errf(ErrInvalid, "days must be between 1 and 30")
	}
	speed := in.Speed
	if speed == "" {
		speed = "standard"
	}
	if speed != "standard" && speed != "bulk" {
		return nil, errf(ErrInvalid, "speed must be standard or bulk")
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	var byID *uuid.UUID
	var key string
	switch n.Kind {
	case "folder":
		if !n.Can.Manage {
			return nil, Forbidden(a)
		}
	case "file":
		if s.ArchiveRestoreManagers && !n.Can.Manage {
			return nil, Forbidden(a)
		}
		v, err := s.pickVersion(ctx, n, in.Version)
		if err != nil {
			return nil, err
		}
		byID, key = &v.id, v.key
		tiers, err := tierRows(ctx, s.DB, []string{key})
		if err != nil {
			return nil, err
		}
		if r := tiers[key]; r == nil || r.watching() || r.tier != TierDeep {
			return nil, errf(ErrInvalid, "only files in deep archive need restoring")
		}
	default:
		return nil, errf(ErrInvalid, "a shortcut has no content; use its target")
	}
	scope, args := archiveScope(n, a, RankManager, byID, true)
	p := len(args)
	args = append(args, a.User.ID, days, speed)
	var out *ArchiveCount
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		out, err = scanCount(tx.QueryRow(ctx, `WITH c AS (SELECT s.object_key, s.size FROM (`+scope+`) s),
			up AS (
				UPDATE object_tiers t SET restore_status = 'requested', restore_requested_at = now(),
					restore_requested_by = $`+itoa(p+1)+`, restore_days = $`+itoa(p+2)+`, restore_speed = $`+itoa(p+3)+`,
					restore_expires_at = NULL, attempted_at = NULL
				FROM c WHERE t.object_key = c.object_key AND t.tier = 'deep' AND t.release_after IS NULL
				  AND (t.restore_status IS NULL OR (t.restore_status = 'ready' AND coalesce(t.restore_expires_at <= now(), true)))
				RETURNING c.size)
			SELECT count(*), coalesce(sum(size), 0)::bigint FROM up`, args...))
		if err != nil {
			return err
		}
		if out.Files == 0 {
			return nil
		}
		return s.emit(ctx, tx, a, EventIn{Type: "archive.restore_requested", NodeID: &id, Override: n.overrideFor(RankViewer),
			Data: map[string]any{"name": n.Name, "files": out.Files, "bytes": out.Bytes, "days": days, "speed": speed}})
	})
	if err != nil {
		return nil, err
	}
	if key != "" && out.Files > 0 {
		s.advanceKey(ctx, key)
	}
	return out, nil
}

// MoveToStandard brings one file's object back to Standard for good and
// forgets its mark. A deep file must be restored first.
func (s *Service) MoveToStandard(ctx context.Context, a Actor, id uuid.UUID, version string) (*Node, error) {
	if err := s.archiveRequired(); err != nil {
		return nil, err
	}
	if a.LinkID != nil {
		return nil, ErrForbidden
	}
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Manage })
	if err != nil {
		return nil, err
	}
	switch n.Kind {
	case "folder":
		return nil, errf(ErrInvalid, "Move files back one at a time")
	case "file":
	default:
		return nil, errf(ErrInvalid, "a shortcut has no content; use its target")
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return nil, err
	}
	tiers, err := tierRows(ctx, s.DB, []string{v.key})
	if err != nil {
		return nil, err
	}
	r := tiers[v.key]
	if r == nil {
		return nil, errf(ErrInvalid, "this file is not archived")
	}
	if r.blocked() {
		return nil, archivedError(n.Name, r)
	}
	if err := s.toStandardAs(ctx, v.key, true); err != nil {
		return nil, err
	}
	s.emitNow(context.WithoutCancel(ctx), a, EventIn{Type: "archive.cleared", NodeID: &id, Override: n.overrideFor(RankManager),
		Data: map[string]any{"name": n.Name, "tier": r.tier}})
	return s.loadTagged(ctx, a, id)
}

// toStandard moves an object back to Standard (storage unmarks it, and copies
// it only when it was moved) and deletes its row. A deep object that is not
// restored stays as it is and the answer is ErrArchived.
func (s *Service) toStandard(ctx context.Context, key string) error {
	return s.toStandardAs(ctx, key, false)
}

// toStandardAs is toStandard; touch also counts the owning files as read, in
// the same statement as the row delete. Without storage tiering (the mode is
// off) nothing can be moved and the row may be all that says the object is
// archived, so the answer is not_configured and nothing is deleted. The
// storage copy runs detached from the request with its own deadline
// (ArchiveMoveTimeout): the request still waits for it, but a closed tab or a
// proxy timeout must not cancel a multi-GB copy half way. Once it is done the
// row delete does not depend on the request either.
func (s *Service) toStandardAs(ctx context.Context, key string, touch bool) error {
	if s.Tiering == nil {
		return errf(ErrNotConfigured, "archive tiers are off on this drive")
	}
	// The row as it is before the move: only this mark is forgotten below. One
	// made while the copy ran (raised to deep, set_at moved) stays, and the
	// sync chore tags the object for it again.
	before, err := tierRows(ctx, s.DB, []string{key})
	if err != nil {
		return err
	}
	row := before[key]
	keepNote := false // set when the last untag failed: the sync chore tries again
	if row != nil {
		// Noted first: if this is killed after the row is deleted and before
		// the second untag below, a later sync run does that untag.
		note, err := s.noteTagCheck(ctx, key)
		if err != nil {
			return err
		}
		defer func() {
			if !keepNote {
				s.clearTagCheck(ctx, note)
			}
		}()
	}
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.archiveMoveTimeout())
	err = s.Tiering.ToStandard(mctx, key)
	cancel()
	gone := false
	if err != nil {
		switch {
		case errors.Is(err, blob.ErrNotFound):
			// The object is gone: nothing to move; drop the row below.
			gone = true
		case errors.Is(err, blob.ErrNotReadable):
			var name string
			_ = s.DB.QueryRow(ctx, `SELECT n.name FROM versions v JOIN nodes n ON n.id = v.node_id WHERE v.object_key = $1`, key).Scan(&name)
			if tiers, terr := tierRows(ctx, s.DB, []string{key}); terr == nil && tiers[key] != nil {
				return archivedError(name, tiers[key])
			}
			return &Error{Code: ErrArchived, Msg: fmt.Sprintf("“%s” is in deep archive. Restore it to open the original.", name)}
		default:
			return err
		}
	}
	if row == nil {
		return nil
	}
	bg := context.WithoutCancel(ctx)
	q := `WITH d AS (DELETE FROM object_tiers WHERE object_key = $1 AND set_at = $2 RETURNING 1)
		SELECT count(*) FROM d`
	if touch {
		q = `WITH d AS (DELETE FROM object_tiers WHERE object_key = $1 AND set_at = $2 RETURNING 1),
			u AS (UPDATE nodes SET read_at = now() WHERE id IN (SELECT node_id FROM versions WHERE object_key = $1) RETURNING 1)
		SELECT (SELECT count(*) FROM d) + 0 * (SELECT count(*) FROM u)`
	}
	var dropped int
	if err := s.DB.QueryRow(bg, q, key, row.setAt).Scan(&dropped); err != nil {
		return err
	}
	if dropped == 0 || gone {
		return nil
	}
	// Untag once more now that the row is gone: the sync chore may have tagged
	// the object between storage's own untag and the delete. A tag it writes
	// after the delete it takes off itself (untagStray).
	uctx, ucancel := context.WithTimeout(bg, archiveCleanupTimeout)
	defer ucancel()
	if err := s.Tiering.Unmark(uctx, key); err != nil && !errors.Is(err, blob.ErrNotFound) {
		if s.Log != nil {
			s.Log.Error("untag after a move back to Standard", "key", key, "err", err)
		}
		keepNote = true
	}
	return nil
}
