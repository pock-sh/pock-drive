package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Deferred processing (docs/api.md "Deferred processing", migration 0110).
//
// An uploader whose account has the defer_processing capability can say, per
// upload, how soon the drive should do its background work on the file
// (extract: previews, thumbnails, text, metadata; then embed, media...):
//
//   - "normal" (the default): queued as now.
//   - "deferred": queued at low priority. The jobs carry priority "deferred"
//     and the upload's folder; the worker takes them only when nothing else
//     is waiting, never more than DRIVE_WORKER_DEFERRED_CONCURRENCY at once,
//     and only once uploads into that folder have been quiet for
//     DeferredQuiet (deferred_folders), or DeferredCeiling after the folder's
//     oldest waiting upload, whichever is first.
//   - "none": nothing is queued. The file is processed when a person opens
//     it, or someone who can edit it asks (POST /nodes/{id}/process).
//
// Either way the file is stored, listed, downloadable, versioned and found by
// name at once. A person asking for the file's pictures (derivatives or the
// thumbnail) moves its waiting work to normal priority ("promoted"): at most
// OnDemandCap such jobs wait at once, drive-wide, so opening a folder of
// thousands of frames can't refill the queue. A claimed client SHA-256 is
// settled by its own prompt checksum job whatever the class.

const (
	ProcessingNormal   = "normal"
	ProcessingDeferred = "deferred"
	ProcessingNone     = "none"

	// Job payload priorities (the worker orders by them; transforms use
	// "eager", a separate pool).
	priorityDeferred = "deferred"
	priorityPromoted = "promoted"

	// OnDemandCap is how many on-demand jobs (promoted, or a none file
	// processed when opened) may wait at once, drive-wide.
	OnDemandCap = 32

	// DefaultDeferredQuiet is how long a folder must go without a deferred
	// upload before its deferred jobs may run (DRIVE_DEFERRED_QUIET_MINUTES).
	DefaultDeferredQuiet = 15 * time.Minute
	// MaxDeferredQuiet bounds the setting.
	MaxDeferredQuiet = 2 * time.Hour
	// DeferredCeiling: a folder whose uploads never go quiet has its
	// deferred jobs taken up anyway this long after its oldest waiting
	// upload (the worker uses the same 6 h, queue.DEFERRED_CEILING).
	DeferredCeiling = 6 * time.Hour

	// onDemandLock serialises the cap check with the promotion (any value
	// no other advisory lock uses: "defer" in ASCII).
	onDemandLock int64 = 0x6465666572
)

// deferredQuiet is the configured quiet period: 0 means the default; a
// negative value means none (a deferred job may run as soon as it's idle).
func (s *Service) deferredQuiet() time.Duration {
	switch q := s.DeferredQuiet; {
	case q < 0:
		return 0
	case q == 0:
		return DefaultDeferredQuiet
	case q > MaxDeferredQuiet:
		return MaxDeferredQuiet
	default:
		return q
	}
}

// parseProcessing checks an upload's processing field: "" and "normal" are
// normal (stored as NULL, returned ""), "deferred" and "none" are kept.
func parseProcessing(v string) (string, error) {
	switch v {
	case "", ProcessingNormal:
		return "", nil
	case ProcessingDeferred, ProcessingNone:
		return v, nil
	}
	return "", &Error{Code: ErrInvalid, Msg: `processing must be "normal", "deferred" or "none"`, Extra: map[string]any{"field": "processing"}}
}

// checkProcessing refuses a deferred or none upload by an account without
// the capability: refused, never silently processed as normal, so an
// integration learns at once that its hint isn't honoured.
func checkProcessing(a Actor, mode string) error {
	if mode == "" {
		return nil
	}
	if a.LinkID == nil && a.User != nil && a.User.Capabilities.DeferProcessing {
		return nil
	}
	return errf(ErrProcessingNotAllowed, fmt.Sprintf(`processing %q needs the defer_processing capability: an admin turns it on for this account`, mode))
}

// processingName is the ticket's processing value: always spelled out.
func processingName(mode string) string {
	if mode == "" {
		return ProcessingNormal
	}
	return mode
}

// enqueueProcessing queues a published version's background work for its
// class, in the publishing transaction. folder is the upload's destination.
func (s *Service) enqueueProcessing(ctx context.Context, tx pgx.Tx, vid, folder uuid.UUID, mode string) error {
	switch mode {
	case ProcessingNone:
		return nil
	case ProcessingDeferred:
		if err := enqueue(ctx, tx, "extract", map[string]any{"version_id": vid, "priority": priorityDeferred, "folder": folder}); err != nil {
			return err
		}
		return s.bumpDeferredFolder(ctx, tx, folder)
	}
	return enqueue(ctx, tx, "extract", map[string]any{"version_id": vid})
}

// bumpDeferredFolder pushes back the folder's quiet period: one row per
// folder, never a rewrite of its waiting jobs. waiting_since keeps the oldest
// waiting upload, for the ceiling. Last in the transaction: the row is shared
// by every upload into the folder, so its lock is held as briefly as can be.
func (s *Service) bumpDeferredFolder(ctx context.Context, tx pgx.Tx, folder uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO deferred_folders (folder_id, quiet_until, waiting_since)
		VALUES ($1, now() + make_interval(secs => $2), now())
		ON CONFLICT (folder_id) DO UPDATE SET quiet_until = greatest(deferred_folders.quiet_until, EXCLUDED.quiet_until),
			waiting_since = coalesce(deferred_folders.waiting_since, EXCLUDED.waiting_since)`,
		folder, s.deferredQuiet().Seconds())
	return err
}

var errOnDemandFull = errf(ErrRateLimited, fmt.Sprintf("the drive is already preparing %d files on request; try again in a minute", OnDemandCap))

// viewed is the on-demand hook of a read that asks for a version's
// pictures: a person (never a service, a share-link visitor or an
// integration's token of a service) gets its waiting work moved up. Best
// effort: a full cap or an error leaves the read as it was.
func (s *Service) viewed(ctx context.Context, a Actor, vid uuid.UUID) {
	if a.LinkID != nil || a.User == nil || a.User.IsService() {
		return
	}
	if _, err := s.processOnDemand(ctx, vid); err != nil && !errors.Is(err, ErrRateLimited) && s.Log != nil {
		s.Log.Warn("on-demand processing", "version_id", vid, "err", err)
	}
}

// processOnDemand moves a version's waiting work to normal priority: a none
// version is queued once (and becomes normal), a deferred one's queued jobs
// are promoted. Reports whether anything changed; ErrRateLimited when
// OnDemandCap jobs already wait.
func (s *Service) processOnDemand(ctx context.Context, vid uuid.UUID) (bool, error) {
	// The common case (a normal file, or one already processed) is one
	// indexed look, no lock and no write.
	var none, waiting bool
	if err := s.DB.QueryRow(ctx, `SELECT coalesce((SELECT processing = 'none' FROM versions WHERE id = $1 AND status = 'ready'), false),
		EXISTS (SELECT 1 FROM jobs WHERE payload->>'version_id' = $2 AND status = 'queued' AND payload->>'priority' = 'deferred')`,
		vid, vid.String()).Scan(&none, &waiting); err != nil {
		return false, err
	}
	if !none && !waiting {
		return false, nil
	}
	changed := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, onDemandLock); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE status = 'queued' AND payload->>'priority' = 'promoted'`).Scan(&n); err != nil {
			return err
		}
		if n >= OnDemandCap {
			return errOnDemandFull
		}
		if none {
			var folder uuid.UUID
			err := tx.QueryRow(ctx, `UPDATE versions v SET processing = NULL FROM nodes n
				WHERE v.id = $1 AND v.processing = 'none' AND v.status = 'ready' AND n.id = v.node_id
				RETURNING coalesce(n.parent_id, n.id)`, vid).Scan(&folder)
			if err == nil {
				changed = true
				return enqueue(ctx, tx, "extract", map[string]any{"version_id": vid, "priority": priorityPromoted})
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		promoted, _ := json.Marshal(map[string]string{"priority": priorityPromoted})
		tag, err := tx.Exec(ctx, `UPDATE jobs SET payload = payload || $2::jsonb
			WHERE payload->>'version_id' = $1 AND status = 'queued' AND payload->>'priority' = 'deferred'`, vid.String(), promoted)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			changed = true
			_, err = tx.Exec(ctx, `SELECT pg_notify('drive_jobs', 'extract')`)
		}
		return err
	})
	return changed, err
}

// DeferredQueue is the low-priority backlog, for admins.
type DeferredQueue struct {
	// Queued deferred jobs, and how many of them the worker runs now.
	Waiting int `json:"waiting"`
	Running int `json:"running"`
	// Folders whose deferred work waits for their uploads to go quiet, and
	// folders whose deferred work may run (when the worker is idle).
	FoldersWaitingForUploads int `json:"folders_waiting_for_uploads"`
	FoldersReady             int `json:"folders_ready"`
	// QuietMinutes and CeilingHours are the rules in force.
	QuietMinutes float64 `json:"quiet_minutes"`
	CeilingHours float64 `json:"ceiling_hours"`
}

func (s *Service) deferredQueue(ctx context.Context) (*DeferredQueue, error) {
	q := &DeferredQueue{QuietMinutes: s.deferredQuiet().Minutes(), CeilingHours: DeferredCeiling.Hours()}
	err := s.DB.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM jobs WHERE status = 'queued' AND payload->>'priority' = 'deferred'),
		(SELECT count(*) FROM jobs WHERE status = 'running' AND payload->>'priority' = 'deferred'),
		(SELECT count(*) FROM deferred_folders WHERE waiting_since IS NOT NULL AND quiet_until > now() AND waiting_since > now() - make_interval(secs => $1)),
		(SELECT count(*) FROM deferred_folders WHERE waiting_since IS NOT NULL AND (quiet_until <= now() OR waiting_since <= now() - make_interval(secs => $1)))`,
		DeferredCeiling.Seconds()).Scan(&q.Waiting, &q.Running, &q.FoldersWaitingForUploads, &q.FoldersReady)
	return q, err
}

// ProcessNow has a file's waiting work done now, for someone who can edit
// it: a none file is queued once, a deferred one is moved up. Nothing to do
// is not an error. Refused with rate_limited while OnDemandCap jobs wait.
func (s *Service) ProcessNow(ctx context.Context, a Actor, id uuid.UUID) (*IndexStateItem, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" || n.CurrentVersion == nil {
		return nil, errf(ErrInvalid, "only a file can be processed")
	}
	if !n.Can.Write {
		return nil, Forbidden(a)
	}
	if _, err := s.processOnDemand(ctx, n.CurrentVersion.ID); err != nil {
		return nil, err
	}
	states, err := s.IndexStates(ctx, a, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	if len(states) == 0 {
		return &IndexStateItem{ID: id}, nil
	}
	return &states[0], nil
}
