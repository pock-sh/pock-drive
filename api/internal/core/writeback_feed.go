package core

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The consumers' side of write-backs (docs/api.md, "Write-backs"): an
// ordered feed, the captured bytes, claim and resolve. Admins see every
// event; transform managers those of bindings whose anchor they can read
// (as runs) on items they can read; a service account those of bindings
// whose write_back names it.

const (
	writeBackClaimDefault = 5 * time.Minute
	writeBackClaimMax     = time.Hour
	MaxWriteBackWait      = 25 * time.Second
	maxWriteBackNote      = 2000
	maxWriteBackResult    = 16 << 10
)

// WriteBackEvent is one recorded write-back as the API shows it.
type WriteBackEvent struct {
	ID             uuid.UUID       `json:"id"`
	Seq            int64           `json:"seq"`
	BindingID      *uuid.UUID      `json:"binding_id"`
	ItemID         uuid.UUID       `json:"item_id"`
	ItemPath       string          `json:"item_path,omitempty"`
	FolderName     string          `json:"folder_name"`
	Path           string          `json:"path"`
	GeneratedID    *uuid.UUID      `json:"generated_id"`
	Op             string          `json:"op"`
	Destination    *string         `json:"destination"`
	Actor          *UserRef        `json:"actor"`
	Surface        string          `json:"surface"`
	Mode           string          `json:"mode"`
	Size           *int64          `json:"size"`
	SHA256         *string         `json:"sha256"`
	Mime           *string         `json:"mime"`
	HasContent     bool            `json:"has_content"`
	BaseSHA256     *string         `json:"base_sha256"`
	State          string          `json:"state"`
	Repeats        int             `json:"repeats"`
	SupersededBy   *uuid.UUID      `json:"superseded_by"`
	ClaimedBy      *UserRef        `json:"claimed_by"`
	ClaimedAt      *time.Time      `json:"claimed_at"`
	ClaimExpiresAt *time.Time      `json:"claim_expires_at"`
	ResolvedBy     *UserRef        `json:"resolved_by"`
	ResolvedAt     *time.Time      `json:"resolved_at"`
	Note           *string         `json:"note"`
	Result         json.RawMessage `json:"result"`
	CreatedAt      time.Time       `json:"created_at"`
	LastSeenAt     time.Time       `json:"last_seen_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	ExpiresAt      time.Time       `json:"expires_at"`
	objectKey      *string
}

const writeBackCols = `w.id, w.seq, w.binding_id, w.item_id, w.folder_name, w.path, w.op, w.destination,
	w.actor_id, au.name, w.surface, w.mode, w.size, w.sha256, w.mime, w.object_key, w.base_sha256, w.state, w.repeats, w.superseded_by,
	w.claimed_by, cu.name, w.claimed_at, w.claim_expires_at, w.resolved_by, ru.name, w.resolved_at, w.note, w.result,
	w.created_at, w.last_seen_at, w.updated_at, w.expires_at
	FROM transform_writebacks w LEFT JOIN transform_bindings b ON b.id = w.binding_id
	LEFT JOIN users au ON au.id = w.actor_id LEFT JOIN users cu ON cu.id = w.claimed_by LEFT JOIN users ru ON ru.id = w.resolved_by `

// writeBackVisible: $1 user, $2 staff, $3 admin, $4 transform manager,
// $5 service account, $6 a folder-scoped token's root. A manager sees
// nothing of an event (path, actor, bytes) on an item they can't read, even
// under an anchor they can. A service's folder-scoped token sees only
// events of its rules whose anchor and item are both inside its folder.
const writeBackVisible = `($3::boolean OR (w.binding_id IS NOT NULL AND (
	($4::boolean AND b.anchor_id IN (SELECT drive_readable($1::uuid, $2::boolean, false, ARRAY(SELECT DISTINCT anchor_id FROM transform_bindings)))
		AND w.item_id IN (SELECT drive_readable($1::uuid, $2::boolean, false, ARRAY(SELECT DISTINCT item_id FROM transform_writebacks))))
	OR ($5::boolean AND b.write_back->>'service_id' = $1::text))))
	AND ($6::uuid IS NULL OR (EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $6::uuid AND descendant_id = b.anchor_id)
		AND EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $6::uuid AND descendant_id = w.item_id)))`

func scanWriteBack(r scanner) (WriteBackEvent, error) {
	var e WriteBackEvent
	var actorID, claimID, resolveID *uuid.UUID
	var actorName, claimName, resolveName *string
	var result []byte
	err := r.Scan(&e.ID, &e.Seq, &e.BindingID, &e.ItemID, &e.FolderName, &e.Path, &e.Op, &e.Destination,
		&actorID, &actorName, &e.Surface, &e.Mode, &e.Size, &e.SHA256, &e.Mime, &e.objectKey, &e.BaseSHA256, &e.State, &e.Repeats, &e.SupersededBy,
		&claimID, &claimName, &e.ClaimedAt, &e.ClaimExpiresAt, &resolveID, &resolveName, &e.ResolvedAt, &e.Note, &result,
		&e.CreatedAt, &e.LastSeenAt, &e.UpdatedAt, &e.ExpiresAt)
	if err != nil {
		return e, err
	}
	ref := func(id *uuid.UUID, name *string) *UserRef {
		if id == nil {
			return nil
		}
		r := &UserRef{ID: *id}
		if name != nil {
			r.Name = *name
		}
		return r
	}
	e.Actor, e.ClaimedBy, e.ResolvedBy = ref(actorID, actorName), ref(claimID, claimName), ref(resolveID, resolveName)
	if len(result) > 0 {
		e.Result = result
	}
	e.HasContent = e.objectKey != nil
	if e.BindingID != nil {
		g := generatedID(e.ItemID, *e.BindingID, e.FolderName+"/"+e.Path)
		e.GeneratedID = &g
	}
	return e, nil
}

type writeBackReader struct {
	admin, manager, service, writer bool
	scope                           *uuid.UUID
}

// writeBackAccess: who may read the feed, and whether they may claim and
// resolve (not with a read-only token, not with writes paused). A token
// limited to a folder reads only as the service a rule names, and only
// rules anchored (and items) inside that folder: an admin's or manager's
// scoped token is refused, as for managing transforms.
func (s *Service) writeBackAccess(a Actor) (writeBackReader, error) {
	var r writeBackReader
	if a.User == nil || a.LinkID != nil {
		return r, ErrForbidden
	}
	if root := scopeRoot(a); root != nil {
		if !a.User.IsService() {
			return r, errf(ErrForbidden, "a token limited to a folder can't read write-backs")
		}
		r.service, r.scope = true, root
		r.writer = !a.Scope.ReadOnly && a.User.WritesPausedAt == nil
		return r, nil
	}
	// Managers as for runs: admins or manage_transforms, never through a
	// read-only token. A service reads with any of its tokens.
	r.manager = s.requireTransforms(a) == nil
	r.admin = r.manager && a.User.IsAdmin()
	r.service = a.User.IsService()
	if !r.manager && !r.service {
		return r, ErrForbidden
	}
	r.writer = !(a.Scope != nil && a.Scope.ReadOnly) && a.User.WritesPausedAt == nil
	return r, nil
}

func (r writeBackReader) args(a Actor) []any {
	uid, staff := userArgs(a)
	return []any{uid, staff, r.admin, r.manager, r.service, r.scope}
}

// WriteBackFilter narrows the feed. After is a seq cursor; Wait long-polls
// for the first event after it.
type WriteBackFilter struct {
	BindingID *uuid.UUID
	ItemID    *uuid.UUID
	State     string // "", open (new and claimed), new, claimed, applied, rejected, expired, superseded
	After     int64
	Limit     int
	Wait      time.Duration
	Desc      bool
}

type WriteBackPage struct {
	Items []WriteBackEvent `json:"items"`
	// Next is the cursor to pass as after: the last seq returned, or after
	// itself when nothing was.
	Next int64 `json:"next"`
}

// releaseClaims puts events whose claim ran out back to new, so a consumer
// that stopped doesn't strand them. Each takes a new feed position, so a
// reader following the feed's cursor sees it again.
func (s *Service) releaseClaims(ctx context.Context) error {
	var due bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transform_writebacks WHERE state = 'claimed' AND claim_expires_at < now())`).
		Scan(&due); err != nil || !due {
		return err
	}
	reopened := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockWriteBackFeed(ctx, tx); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE transform_writebacks w SET state = 'new', claimed_by = NULL, claimed_at = NULL, claim_expires_at = NULL,
			seq = nextval('transform_writeback_seq'), updated_at = now()
			FROM (SELECT id FROM transform_writebacks WHERE state = 'claimed' AND claim_expires_at < now() ORDER BY seq FOR UPDATE SKIP LOCKED) due
			WHERE w.id = due.id`)
		reopened = tag.RowsAffected() > 0
		return err
	})
	if reopened {
		writeBackWake.wake()
	}
	return err
}

func (s *Service) WriteBacks(ctx context.Context, a Actor, f WriteBackFilter) (WriteBackPage, error) {
	r, err := s.writeBackAccess(a)
	if err != nil {
		return WriteBackPage{}, err
	}
	switch f.State {
	case "", "open", "new", "claimed", "applied", "rejected", "expired", "superseded":
	default:
		return WriteBackPage{}, errf(ErrInvalid, "state must be open, new, claimed, applied, rejected, expired or superseded")
	}
	if f.Limit <= 0 {
		f.Limit = 100
	}
	f.Limit = min(f.Limit, 500)
	f.Wait = min(max(f.Wait, 0), MaxWriteBackWait)
	if f.Desc {
		f.Wait = 0
	}
	deadline := time.Now().Add(f.Wait)
	for {
		wake := writeBackWake.wait()
		page, err := s.writeBackPage(ctx, a, r, f)
		if err != nil || len(page.Items) > 0 || !time.Now().Before(deadline) {
			return page, err
		}
		// Another replica's writes wake us within a second.
		timer := time.NewTimer(min(time.Second, time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return page, nil
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (s *Service) writeBackPage(ctx context.Context, a Actor, r writeBackReader, f WriteBackFilter) (WriteBackPage, error) {
	if err := s.releaseClaims(ctx); err != nil {
		return WriteBackPage{}, err
	}
	order, cursor := "w.seq", "w.seq > $9"
	if f.Desc {
		order, cursor = "w.seq DESC", "($9 = 0 OR w.seq < $9)"
	}
	args := append(r.args(a), f.BindingID, f.ItemID, f.After, f.State, f.Limit)
	rows, err := s.DB.Query(ctx, `SELECT `+writeBackCols+` WHERE `+writeBackVisible+`
		AND ($7::uuid IS NULL OR w.binding_id = $7) AND ($8::uuid IS NULL OR w.item_id = $8) AND `+cursor+`
		AND ($10 = '' OR w.state = $10 OR ($10 = 'open' AND w.state IN ('new','claimed')))
		ORDER BY `+order+` LIMIT $11`, args...)
	if err != nil {
		return WriteBackPage{}, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (WriteBackEvent, error) { return scanWriteBack(row) })
	if err != nil {
		return WriteBackPage{}, err
	}
	page := WriteBackPage{Items: items, Next: f.After}
	if len(items) > 0 {
		page.Next = items[len(items)-1].Seq
	}
	return page, s.writeBackPaths(ctx, a, page.Items)
}

func (s *Service) writeBackPaths(ctx context.Context, a Actor, items []WriteBackEvent) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(items))
	for i := range items {
		ids[i] = items[i].ItemID
	}
	paths, err := transformPaths(ctx, s.DB, a, ids, false)
	for i := range items {
		items[i].ItemPath = paths[items[i].ItemID]
	}
	return err
}

func (s *Service) GetWriteBack(ctx context.Context, a Actor, id uuid.UUID) (WriteBackEvent, error) {
	r, err := s.writeBackAccess(a)
	if err != nil {
		return WriteBackEvent{}, err
	}
	if err := s.releaseClaims(ctx); err != nil {
		return WriteBackEvent{}, err
	}
	return s.getWriteBack(ctx, s.DB, a, r, id, "")
}

func (s *Service) getWriteBack(ctx context.Context, q querier, a Actor, r writeBackReader, id uuid.UUID, lock string) (WriteBackEvent, error) {
	e, err := scanWriteBack(q.QueryRow(ctx, `SELECT `+writeBackCols+` WHERE w.id = $7 AND `+writeBackVisible+lock, append(r.args(a), id)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	items := []WriteBackEvent{e}
	err = s.writeBackPaths(ctx, a, items)
	return items[0], err
}

// WriteBackContent serves an event's captured bytes.
func (s *Service) WriteBackContent(ctx context.Context, a Actor, id uuid.UUID) (*Content, error) {
	e, err := s.GetWriteBack(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if e.objectKey == nil {
		return nil, errf(ErrNotFound, "this write-back has no bytes (a signal, an operation without content, or bytes already reaped)")
	}
	c := &Content{ResultKey: "writeback", Key: *e.objectKey, Name: pathBase(e.Path), Mime: "application/octet-stream", SHA256: e.SHA256}
	if e.Mime != nil {
		c.Mime = *e.Mime
	}
	if e.Size != nil {
		c.Size = *e.Size
	}
	return c, nil
}

// ClaimWriteBack marks an event as being handled by the caller for d (5
// minutes by default, at most an hour). Claiming again extends one's own
// claim; an expired claim can be taken.
func (s *Service) ClaimWriteBack(ctx context.Context, a Actor, id uuid.UUID, d time.Duration) (WriteBackEvent, error) {
	r, err := s.writeBackAccess(a)
	if err != nil {
		return WriteBackEvent{}, err
	}
	if !r.writer {
		return WriteBackEvent{}, Forbidden(a)
	}
	if d <= 0 {
		d = writeBackClaimDefault
	}
	if d > writeBackClaimMax {
		return WriteBackEvent{}, errf(ErrInvalid, "a claim lasts at most 3600 seconds")
	}
	var e WriteBackEvent
	if err := s.releaseClaims(ctx); err != nil {
		return WriteBackEvent{}, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		cur, err := s.getWriteBack(ctx, tx, a, r, id, ` FOR UPDATE OF w`)
		if err != nil {
			return err
		}
		switch {
		case cur.State == "claimed" && cur.ClaimedBy != nil && cur.ClaimedBy.ID != a.User.ID && cur.ClaimExpiresAt.After(time.Now()):
			return &Error{Code: ErrConflict, Msg: "someone else is handling this write-back until " + cur.ClaimExpiresAt.UTC().Format(time.RFC3339),
				Extra: map[string]any{"write_back": cur}}
		case cur.State != "new" && cur.State != "claimed":
			return &Error{Code: ErrConflict, Msg: "this write-back is " + cur.State, Extra: map[string]any{"write_back": cur}}
		}
		if _, err := tx.Exec(ctx, `UPDATE transform_writebacks SET state = 'claimed', claimed_by = $2, claimed_at = CASE WHEN claimed_by = $2 THEN coalesce(claimed_at, now()) ELSE now() END,
			claim_expires_at = now() + make_interval(secs => $3), updated_at = now() WHERE id = $1`, id, a.User.ID, d.Seconds()); err != nil {
			return err
		}
		e, err = s.getWriteBack(ctx, tx, a, r, id, "")
		return err
	})
	return e, err
}

// WriteBackResolution ends an event: applied (the consumer changed the
// sources) or rejected, with an optional note and a small JSON result.
type WriteBackResolution struct {
	State  string          `json:"state"`
	Note   string          `json:"note"`
	Result json.RawMessage `json:"result"`
}

func (s *Service) ResolveWriteBack(ctx context.Context, a Actor, id uuid.UUID, in WriteBackResolution) (WriteBackEvent, error) {
	r, err := s.writeBackAccess(a)
	if err != nil {
		return WriteBackEvent{}, err
	}
	if !r.writer {
		return WriteBackEvent{}, Forbidden(a)
	}
	if in.State != "applied" && in.State != "rejected" {
		return WriteBackEvent{}, errf(ErrInvalid, "state must be applied or rejected")
	}
	if len(in.Note) > maxWriteBackNote {
		return WriteBackEvent{}, errf(ErrInvalid, "note is at most "+strconv.Itoa(maxWriteBackNote)+" bytes")
	}
	var result any
	if len(in.Result) > 0 && string(in.Result) != "null" {
		if len(in.Result) > maxWriteBackResult || !json.Valid(in.Result) {
			return WriteBackEvent{}, errf(ErrInvalid, "result is JSON of at most 16 KiB")
		}
		result = []byte(in.Result)
	}
	var note any
	if in.Note != "" {
		note = in.Note
	}
	var e WriteBackEvent
	if err := s.releaseClaims(ctx); err != nil {
		return WriteBackEvent{}, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		cur, err := s.getWriteBack(ctx, tx, a, r, id, ` FOR UPDATE OF w`)
		if err != nil {
			return err
		}
		switch {
		case cur.State == in.State && cur.ResolvedBy != nil && cur.ResolvedBy.ID == a.User.ID:
			e = cur // a retry
			return nil
		case cur.State == "claimed" && cur.ClaimedBy != nil && cur.ClaimedBy.ID != a.User.ID && cur.ClaimExpiresAt.After(time.Now()):
			return &Error{Code: ErrConflict, Msg: "someone else is handling this write-back", Extra: map[string]any{"write_back": cur}}
		case cur.State != "new" && cur.State != "claimed":
			return &Error{Code: ErrConflict, Msg: "this write-back is " + cur.State, Extra: map[string]any{"write_back": cur}}
		}
		if _, err := tx.Exec(ctx, `UPDATE transform_writebacks w SET state = $2, resolved_by = $3, resolved_at = now(), note = $4, result = $5,
				claim_expires_at = NULL, updated_at = now(),
				expires_at = now() + make_interval(days => coalesce((SELECT (b.write_back->>'keep_days')::int FROM transform_bindings b
					WHERE b.id = w.binding_id), 30))
			WHERE id = $1`, id, in.State, a.User.ID, note, result); err != nil {
			return err
		}
		e, err = s.getWriteBack(ctx, tx, a, r, id, "")
		return err
	})
	return e, err
}

// ReapWriteBacks is housekeeping: claims that ran out go back to new;
// held entries past their time (aborting an upload a stopped process
// left), unhandled events past keep_days (they become expired), bytes of
// superseded and expired events, and events of deleted rules or purged
// items are deleted. Nothing of an event under a live claim is touched
// until the claim ends: its consumer may be reading the bytes. Returns the
// objects deleted.
func (s *Service) ReapWriteBacks(ctx context.Context) (int, error) {
	if err := s.releaseClaims(ctx); err != nil {
		return 0, err
	}
	n := 0
	// Held rows and their bytes.
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, object_key, upload_id FROM transform_writeback_held
			WHERE expires_at < now() OR binding_id IS NULL ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type row struct {
			id     uuid.UUID
			key    *string
			upload *string
		}
		var found []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.key, &r.upload); err != nil {
				rows.Close()
				return err
			}
			found = append(found, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var gone []uuid.UUID
		for _, r := range found {
			if r.key != nil && r.upload != nil {
				if err := s.Blob.AbortMultipart(ctx, *r.key, *r.upload); err != nil {
					s.Log.Warn("abort held write-back upload", "err", err)
				}
			}
			if r.key != nil {
				if err := s.Blob.Delete(ctx, *r.key); err != nil {
					s.Log.Warn("delete held write-back bytes", "err", err)
					continue
				}
				n++
			}
			gone = append(gone, r.id)
		}
		_, err = tx.Exec(ctx, `DELETE FROM transform_writeback_held WHERE id = ANY($1)`, gone)
		return err
	})
	if err != nil {
		return n, err
	}
	// Bytes nobody may need any more.
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT w.id, w.object_key FROM transform_writebacks w WHERE w.object_key IS NOT NULL
			AND w.state <> 'claimed'
			AND (w.binding_id IS NULL OR w.state = 'superseded' OR w.expires_at < now()
				OR NOT EXISTS (SELECT 1 FROM nodes x WHERE x.id = w.item_id))
			LIMIT 500 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type row struct {
			id  uuid.UUID
			key string
		}
		var found []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.key); err != nil {
				rows.Close()
				return err
			}
			found = append(found, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var done []uuid.UUID
		for _, r := range found {
			if err := s.Blob.Delete(ctx, r.key); err != nil {
				s.Log.Warn("delete write-back bytes", "err", err)
				continue
			}
			n++
			done = append(done, r.id)
		}
		_, err = tx.Exec(ctx, `UPDATE transform_writebacks SET object_key = NULL WHERE id = ANY($1)`, done)
		return err
	})
	if err != nil {
		return n, err
	}
	// Unhandled past keep_days: expired, kept keep_days more as a record.
	if _, err := s.DB.Exec(ctx, `UPDATE transform_writebacks SET state = 'expired', claimed_by = NULL, claimed_at = NULL,
			claim_expires_at = NULL, updated_at = now(),
			expires_at = now() + make_interval(days => coalesce((SELECT (b.write_back->>'keep_days')::int FROM transform_bindings b
				WHERE b.id = transform_writebacks.binding_id), 30))
		WHERE state = 'new' AND expires_at < now() AND object_key IS NULL`); err != nil {
		return n, err
	}
	// Rows with no bytes left that nobody needs.
	_, err = s.DB.Exec(ctx, `DELETE FROM transform_writebacks WHERE object_key IS NULL AND state <> 'claimed'
		AND (binding_id IS NULL OR (state IN ('applied','rejected','expired','superseded') AND expires_at < now())
			OR NOT EXISTS (SELECT 1 FROM nodes x WHERE x.id = transform_writebacks.item_id))`)
	return n, err
}
