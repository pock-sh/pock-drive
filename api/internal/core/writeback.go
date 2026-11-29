package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/transform"
)

// Write-backs (docs/transforms.md, "Write-backs"): a binding can let people
// who may write to an item send writes into its generated folders. The
// generated files never change: a write is refused as before ("refuse"),
// refused but recorded ("signal"), or accepted into a holding area and
// recorded ("capture"). A consumer reads the record, changes the sources
// if it wants to, and resolves it. The drive never interprets the bytes.

const (
	WriteBackRefuse  = "refuse"
	WriteBackSignal  = "signal"
	WriteBackCapture = "capture"

	defaultWriteBackMaxBytes = 16 << 20
	MaxWriteBackBytes        = 256 << 20
	defaultWriteBackKeepDays = 30
	maxWriteBackKeepDays     = 365
	defaultWriteBackQuota    = 1 << 30
	maxWriteBackQuota        = 64 << 30
	maxWriteBackAccept       = 32
	maxWriteBackPath         = 1024
	// The upload API hands out one signed PUT for a write-back.
	maxWriteBackUpload = singleUploadMax
)

// Limits are variables so tests can lower them.
var (
	// A repeat of the same write (same person, path, operation and bytes)
	// within this window only bumps the first event's repeats.
	WriteBackCollapse = 2 * time.Minute
	// Recorded write-backs per person, and per binding, in a rolling minute.
	WriteBackActorPerMinute   = 60
	WriteBackBindingPerMinute = 600
	// Unhandled (new or claimed) events a binding may hold.
	WriteBackPendingPerBinding = 10000
	// Bodies a person may have on their way in at once, across all rules:
	// WebDAV PUTs being read, and upload tickets started in the last
	// WriteBackTicketActive (a ticket abandoned in a closed browser stops
	// counting then, though its bytes hold quota until its URL expires).
	WriteBackInFlightPerActor = 4
	WriteBackTicketActive     = 10 * time.Minute
	// How long held entries last: a temporary file waiting for its rename,
	// a name just written (so the writer's client finds it; a lock refresh
	// keeps it, up to heldGhostMax), a generated name renamed or deleted
	// away, a new folder, bytes on their way in. An upload ticket lasts as
	// long as its signed URL.
	heldTempAge  = 15 * time.Minute
	heldGhostAge = 10 * time.Minute
	heldGhostMax = 8 * time.Hour
	heldGoneAge  = 10 * time.Minute
	// A generated name an app renamed away mid-save: back soon if the save
	// never finishes.
	heldAwayAge   = 2 * time.Minute
	heldDirAge    = 15 * time.Minute
	heldStreamAge = time.Hour
	heldUploadAge = uploadURLTTL
)

// writeBackSlots bounds the bodies being read into the holding area at once
// per process, apart from streamSlots so a flood of write-backs never holds
// up real saves. Each holds at most one part (maxStreamPart, and no more
// than has arrived) in memory: 192 MiB at most, whatever clients send.
// There are more slots than one writer may have bodies in flight, so one
// stalled client can't hold up everyone else's.
var writeBackSlots = make(chan struct{}, 6)

// Locks, always taken in this order within a transaction: one path of one
// writer (recordWriteBack), one writer's bodies in flight
// (reserveWriteBack), one binding's room (its quota and rate checks with
// what they admit), then the feed (writeBackSeq).

func lockWriteBackActor(ctx context.Context, tx pgx.Tx, actor uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('writeback-actor:'||$1::text, 0))`, actor)
	return err
}

func lockWriteBackRoom(ctx context.Context, tx pgx.Tx, binding uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('writeback-room:'||$1::text, 0))`, binding)
	return err
}

func lockWriteBackFeed(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('writeback-feed', 0))`)
	return err
}

// writeBackSeq takes the next feed position. The lock is held until the
// transaction ends, so positions commit in the order they are taken and a
// reader that has seen one has seen every smaller one (docs/api.md,
// "Write-backs", the feed's guarantee).
func writeBackSeq(ctx context.Context, tx pgx.Tx) (int64, error) {
	if err := lockWriteBackFeed(ctx, tx); err != nil {
		return 0, err
	}
	var seq int64
	err := tx.QueryRow(ctx, `SELECT nextval('transform_writeback_seq')`).Scan(&seq)
	return seq, err
}

// ErrGeneratedWriteRecorded refuses a write to a generated folder whose
// binding records it ("signal"): 403, but the owners have been told.
var ErrGeneratedWriteRecorded = errors.New("generated_write_recorded")

// ErrGeneratedNoVersions refuses a version on a generated file's content
// read (422): it has none. Read it without one and validate with its result
// ETag.
var ErrGeneratedNoVersions = errors.New("generated_no_versions")

// GeneratedNoVersions is the refusal with its message.
func GeneratedNoVersions() error {
	return &Error{Code: ErrGeneratedNoVersions, Msg: "generated files have no versions: read without version and validate with the result ETag"}
}

// WriteBackPolicy is a binding's answer to writes into its folders.
type WriteBackPolicy struct {
	Mode string `json:"mode"` // refuse | signal | capture
	// Accept: globs relative to the generated folder; others are refused.
	Accept []string `json:"accept"`
	// MaxBytes per write; KeepDays after which events and bytes are
	// reaped; QuotaBytes of captured bytes the binding may hold.
	MaxBytes   int64 `json:"max_bytes"`
	KeepDays   int   `json:"keep_days"`
	QuotaBytes int64 `json:"quota_bytes"`
	// ServiceID: a service account that may read and resolve this
	// binding's write-backs with its token.
	ServiceID *uuid.UUID `json:"service_id"`
}

func (p WriteBackPolicy) normalized() WriteBackPolicy {
	if p.Mode == "" {
		p.Mode = WriteBackRefuse
	}
	if len(p.Accept) == 0 {
		p.Accept = []string{"**"}
	}
	if p.MaxBytes == 0 {
		p.MaxBytes = defaultWriteBackMaxBytes
	}
	if p.KeepDays == 0 {
		p.KeepDays = defaultWriteBackKeepDays
	}
	if p.QuotaBytes == 0 {
		p.QuotaBytes = defaultWriteBackQuota
	}
	return p
}

// cleanWriteBack fills defaults and reports every problem with a policy,
// each at write_back.<field>.
func cleanWriteBack(in *WriteBackPolicy) (WriteBackPolicy, []transform.Problem) {
	var p WriteBackPolicy
	if in != nil {
		p = *in
	}
	p = p.normalized()
	var problems []transform.Problem
	add := func(path, msg string) {
		problems = append(problems, transform.Problem{Path: "write_back." + path, Message: msg})
	}
	switch p.Mode {
	case WriteBackRefuse, WriteBackSignal, WriteBackCapture:
	default:
		add("mode", "must be refuse, signal or capture")
	}
	if len(p.Accept) > maxWriteBackAccept {
		add("accept", fmt.Sprintf("at most %d patterns", maxWriteBackAccept))
	}
	for i, g := range p.Accept {
		if len(g) > 256 {
			add(fmt.Sprintf("accept[%d]", i), "a pattern is at most 256 bytes")
		} else if _, err := transform.PathRegex(g, true); err != nil {
			add(fmt.Sprintf("accept[%d]", i), "a glob relative to the generated folder: * within a name, ** any depth, {a,b}")
		}
	}
	if p.MaxBytes < 1 || p.MaxBytes > MaxWriteBackBytes {
		add("max_bytes", fmt.Sprintf("must be 1 to %d (256 MiB)", MaxWriteBackBytes))
	}
	if p.KeepDays < 1 || p.KeepDays > maxWriteBackKeepDays {
		add("keep_days", fmt.Sprintf("must be 1 to %d", maxWriteBackKeepDays))
	}
	if p.QuotaBytes < p.MaxBytes || p.QuotaBytes > maxWriteBackQuota {
		add("quota_bytes", "must be at least max_bytes and at most 64 GiB")
	}
	return p, problems
}

// checkWriteBackService: naming or changing the service that may read a
// binding's write-backs is for admins (it hands people's writes to a
// token), and it must be a service account.
func checkWriteBackService(ctx context.Context, tx pgx.Tx, a Actor, old, service *uuid.UUID) error {
	if service == nil || (old != nil && *old == *service) {
		if service == nil && old != nil && !a.User.IsAdmin() {
			return errf(ErrForbidden, "only an admin can change the service that reads this rule's write-backs")
		}
		return nil
	}
	if !a.User.IsAdmin() {
		return errf(ErrForbidden, "only an admin can name the service that reads this rule's write-backs")
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND kind = 'service')`, *service).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return problemsError("Check the write-back policy", []transform.Problem{{Path: "write_back.service_id", Message: "not a service account"}})
	}
	return nil
}

func (p WriteBackPolicy) accepts(rel string) bool {
	for _, g := range p.Accept {
		re, err := transform.PathRegex(g, true)
		if err != nil {
			continue
		}
		if ok, _ := regexp.MatchString(re, rel+"/"); ok {
			return true
		}
	}
	return false
}

// WriteBackTarget is a path inside one generated folder that a write-back
// may name: an existing generated file or folder, or a new name.
type WriteBackTarget struct {
	Mode      string
	BindingID uuid.UUID
	ItemID    uuid.UUID
	Folder    string // the generated folder's name
	Path      string // inside it, never ""
	Exists    bool   // a generated file or folder is there
	Dir       bool
	// Temp: a new temporary or lock name (WriteBackTemp), held for its
	// writer over WebDAV and never recorded. The API refuses it as before.
	Temp    bool
	BaseSHA string // the built generated file's bytes at Path, if built
	Size    int64
	policy  WriteBackPolicy
}

// WriteBackTo is the target for a write to the generated node n, or to rel
// (a path below n) when that names nothing yet. nil means the write is
// refused exactly as before: the binding refuses, the actor can't write to
// the item (or writes through a link, a read-only token, or with writes
// paused), the path is the folder itself, a name is junk or invalid, the
// binding's accept patterns leave it out, or n is a frozen copy.
func (s *Service) WriteBackTo(ctx context.Context, a Actor, n *Node, rel string) (*WriteBackTarget, error) {
	if n == nil || n.Generated == nil || rel != "" && n.Kind != "folder" {
		return nil, nil
	}
	g := n.Generated
	folder, inner, _ := strings.Cut(g.Path, "/")
	switch {
	case inner == "":
		inner = rel
	case rel != "":
		inner += "/" + rel
	}
	if inner == "" || len(inner) > maxWriteBackPath {
		return nil, nil
	}
	segs := strings.Split(inner, "/")
	for _, seg := range segs {
		if _, err := ValidateName(seg); err != nil || WriteBackJunk(seg) {
			return nil, nil
		}
	}
	p, err := s.writeBackPolicy(ctx, a, n)
	if err != nil || p == nil {
		return nil, err
	}
	t := &WriteBackTarget{Mode: p.Mode, BindingID: g.BindingID, ItemID: g.ItemID, Folder: folder, Path: inner,
		Exists: rel == "", Dir: rel == "" && n.Kind == "folder", policy: *p}
	// A temporary name, or anything inside a macOS safe-save folder.
	t.Temp = !t.Exists && (WriteBackTemp(segs[len(segs)-1]) || slices.ContainsFunc(segs[:len(segs)-1], MacSafeSaveFolder))
	if !t.Temp && !p.accepts(inner) {
		return nil, nil
	}
	if t.Exists && n.Kind == "file" && g.Built {
		t.BaseSHA, t.Size = g.objectSHA, n.Size
	}
	return t, nil
}

// TakesWriteBacks reports whether the actor may send writes into the
// generated folder n at all (WebDAV answers junk there as if stored).
func (s *Service) TakesWriteBacks(ctx context.Context, a Actor, n *Node) (bool, error) {
	if n == nil || n.Generated == nil || n.Kind != "folder" {
		return false, nil
	}
	p, err := s.writeBackPolicy(ctx, a, n)
	return p != nil, err
}

// writeBackPolicy is n's binding's policy when it takes write-backs from a,
// else nil.
func (s *Service) writeBackPolicy(ctx context.Context, a Actor, n *Node) (*WriteBackPolicy, error) {
	if n.Frozen || a.User == nil || a.LinkID != nil || (a.Scope != nil && a.Scope.ReadOnly) || a.User.WritesPausedAt != nil {
		return nil, nil
	}
	b, err := s.getBinding(ctx, n.Generated.BindingID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := b.WriteBack.normalized()
	if p.Mode == WriteBackRefuse || b.State != "on" {
		return nil, nil
	}
	item, err := s.loadNode(ctx, s.DB, a, n.Generated.ItemID, false)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if item.TrashedAt != nil || !item.OwnCan(a).Upload {
		return nil, nil
	}
	return &p, nil
}

// MaxBytes is the rule's max_bytes.
func (t *WriteBackTarget) MaxBytes() int64 { return t.policy.MaxBytes }

// Accepts reports whether the binding's accept patterns take the path p
// inside the same generated folder (the destination of a rename).
func (t *WriteBackTarget) Accepts(p string) bool { return t.policy.accepts(p) }

// SameFolder: o is inside the same generated folder as t.
func (t *WriteBackTarget) SameFolder(o *WriteBackTarget) bool {
	return o != nil && o.BindingID == t.BindingID && o.ItemID == t.ItemID && strings.EqualFold(o.Folder, t.Folder)
}

// GeneratedID is the id a generated file at the target's path has (or
// would have).
func (t *WriteBackTarget) GeneratedID() uuid.UUID {
	return generatedID(t.ItemID, t.BindingID, t.Folder+"/"+t.Path)
}

func (t *WriteBackTarget) folderID() uuid.UUID { return generatedID(t.ItemID, t.BindingID, t.Folder) }

// WriteBackOutcome says what became of a write-back; it is the
// "write_back" marker in responses.
type WriteBackOutcome struct {
	ID       *uuid.UUID `json:"id,omitempty"`
	Mode     string     `json:"mode"`
	Recorded bool       `json:"recorded"`
	State    string     `json:"state,omitempty"`
	// Reason when nothing new was recorded: "unchanged" (the bytes are the
	// generated file's), "repeat" (the same write moments ago: ID is that
	// event), or "held" (a temporary or placeholder name, held for the
	// writer and never recorded).
	Reason string `json:"reason,omitempty"`
}

// WriteBackResult is nil for a capture and the refusal for a signal, which
// says whether anything was recorded.
func WriteBackResult(out WriteBackOutcome) error {
	if out.Mode != WriteBackSignal {
		return nil
	}
	if out.ID == nil {
		return errf(ErrForbidden, "generated items are read-only")
	}
	return &Error{Code: ErrGeneratedWriteRecorded, Msg: "generated items are read-only; your change was recorded for this folder's owners, not saved",
		Extra: map[string]any{"write_back": out}}
}

// WriteBackWrite is one write to record.
type WriteBackWrite struct {
	Op          string // put | delete | mkdir | move
	Destination string // move: the path inside the folder it goes to
	Surface     string // api | upload | webdav | mount
	Size        int64  // put: bytes; -1 unknown
	SHA256      string
	Mime        string
	held        *uuid.UUID // the held row whose bytes the event takes over
	eventID     *uuid.UUID // use this id (an upload's), so a retried completion finds it
}

// UploadSurface is "mount" for the drive app's token, else "upload".
func UploadSurface(a Actor) string {
	if a.Scope != nil && a.Scope.Kind == "mount" {
		return "mount"
	}
	return "upload"
}

// RecordWriteBack records a write without bytes (delete, mkdir, move, or a
// signal put).
func (s *Service) RecordWriteBack(ctx context.Context, a Actor, t *WriteBackTarget, w WriteBackWrite) (WriteBackOutcome, error) {
	if w.Op != "put" {
		w.Size = -1
	}
	return s.recordWriteBack(ctx, a, t, w)
}

func (s *Service) recordWriteBack(ctx context.Context, a Actor, t *WriteBackTarget, w WriteBackWrite) (WriteBackOutcome, error) {
	out := WriteBackOutcome{Mode: t.Mode}
	if w.Op == "put" && t.BaseSHA != "" && w.SHA256 == t.BaseSHA {
		// Saving the generated file back unchanged.
		out.Reason = "unchanged"
		return out, s.dropHeld(ctx, w.held)
	}
	id := newID()
	if w.eventID != nil {
		id = *w.eventID
	}
	var dropKeys []string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		dropKeys = dropKeys[:0]
		out = WriteBackOutcome{Mode: t.Mode}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('writeback:'||$1::text||$2::text||$3::text||lower($4)||'/'||lower($5), 0))`,
			t.BindingID, t.ItemID, a.User.ID, t.Folder, t.Path); err != nil {
			return err
		}
		var key *string
		if w.held != nil {
			err := tx.QueryRow(ctx, `DELETE FROM transform_writeback_held WHERE id = $1 RETURNING object_key`, *w.held).Scan(&key)
			if errors.Is(err, pgx.ErrNoRows) {
				return errf(ErrGone, "the write-back expired before it finished; send it again")
			}
			if err != nil {
				return err
			}
		}
		// The writer's latest event at this path: the same write again within
		// the window is one event.
		var lastID uuid.UUID
		var lastOp, lastSHA, lastDest, lastState string
		var recent bool
		err := tx.QueryRow(ctx, `SELECT id, op, coalesce(sha256,''), coalesce(destination,''), state,
				last_seen_at > now() - make_interval(secs => $6)
			FROM transform_writebacks WHERE binding_id = $1 AND item_id = $2 AND actor_id = $3
				AND lower(folder_name) = lower($4) AND lower(path) = lower($5) AND state <> 'superseded'
			ORDER BY seq DESC LIMIT 1`, t.BindingID, t.ItemID, a.User.ID, t.Folder, t.Path, WriteBackCollapse.Seconds()).
			Scan(&lastID, &lastOp, &lastSHA, &lastDest, &lastState, &recent)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && recent && lastOp == w.Op && lastSHA == w.SHA256 && lastDest == w.Destination && lastState != "expired" {
			if _, err := tx.Exec(ctx, `UPDATE transform_writebacks SET repeats = repeats + 1, last_seen_at = now() WHERE id = $1`, lastID); err != nil {
				return err
			}
			if key != nil {
				dropKeys = append(dropKeys, *key)
			}
			out.ID, out.State, out.Reason = &lastID, lastState, "repeat"
			return nil
		}
		size := int64(0)
		if key != nil {
			size = w.Size
		}
		if err := lockWriteBackRoom(ctx, tx, t.BindingID); err != nil {
			return err
		}
		if err := s.writeBackRoom(ctx, tx, a, t, size, w.held, false); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE transform_writebacks SET state = 'superseded', superseded_by = $6, updated_at = now(),
				expires_at = now() + interval '1 day'
			WHERE binding_id = $1 AND item_id = $2 AND actor_id = $3 AND lower(folder_name) = lower($4) AND lower(path) = lower($5)
				AND state = 'new' RETURNING object_key`, t.BindingID, t.ItemID, a.User.ID, t.Folder, t.Path, id)
		if err != nil {
			return err
		}
		old, err := pgx.CollectRows(rows, pgx.RowTo[*string])
		if err != nil {
			return err
		}
		for _, k := range old {
			if k != nil {
				dropKeys = append(dropKeys, *k)
			}
		}
		var tokenID *uuid.UUID
		if a.Scope != nil {
			tokenID = &a.Scope.TokenID
		}
		var sizeArg, shaArg, mimeArg, destArg, baseArg any
		if w.Size >= 0 {
			sizeArg = w.Size
		}
		if w.SHA256 != "" {
			shaArg = w.SHA256
		}
		if w.Op == "put" {
			mimeArg = normMime(w.Mime)
		}
		if w.Op == "move" {
			destArg = w.Destination
		}
		if t.BaseSHA != "" {
			baseArg = t.BaseSHA
		}
		seq, err := writeBackSeq(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO transform_writebacks (id, seq, binding_id, item_id, folder_name, path, op, destination,
				actor_id, token_id, surface, mode, size, sha256, mime, object_key, base_sha256, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17, now() + make_interval(days => $18))`,
			id, seq, t.BindingID, t.ItemID, t.Folder, t.Path, w.Op, destArg, a.User.ID, tokenID, w.Surface, t.Mode,
			sizeArg, shaArg, mimeArg, key, baseArg, t.policy.KeepDays); err != nil {
			return err
		}
		data := map[string]any{"write_back_id": id, "binding_id": t.BindingID, "generated_id": t.folderID(),
			"op": w.Op, "surface": w.Surface, "mode": t.Mode}
		if w.Size >= 0 {
			data["bytes"] = w.Size
		}
		out.ID, out.State, out.Recorded = &id, "new", true
		return s.emit(ctx, tx, a, EventIn{Type: "transform.write_back", NodeID: &t.ItemID, Data: data})
	})
	if err != nil {
		_ = s.dropHeld(context.WithoutCancel(ctx), w.held)
		return WriteBackOutcome{}, err
	}
	s.deleteWriteBackObjects(context.WithoutCancel(ctx), dropKeys)
	if out.Recorded {
		writeBackWake.wake()
	}
	return out, nil
}

// writeBackRoom refuses a write past the rate limits or the binding's
// quota: size more captured bytes (not counting the held row they come
// from, which is already counted). Bytes on their way in count from the
// moment they are admitted (reserveWriteBack), at their announced size, so
// writes in flight can't overshoot; held rows past their time don't count.
// With reserve, it also refuses a body past the writer's in-flight limit.
// Callers hold the binding's room lock (lockWriteBackRoom), and with
// reserve the writer's lock (lockWriteBackActor), so two checks never both
// admit the last room or the last body in flight.
func (s *Service) writeBackRoom(ctx context.Context, q querier, a Actor, t *WriteBackTarget, size int64, held *uuid.UUID, reserve bool) error {
	var mine, inFlight int
	if err := q.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM transform_writebacks WHERE actor_id = $1 AND created_at > now() - interval '1 minute')
				+ (SELECT count(*) FROM transform_writeback_held WHERE actor_id = $1 AND object_key IS NOT NULL
					AND created_at > now() - interval '1 minute' AND id IS DISTINCT FROM $2),
			(SELECT count(*) FROM transform_writeback_held WHERE actor_id = $1 AND object_key IS NOT NULL AND sha256 IS NULL
				AND expires_at > now() AND id IS DISTINCT FROM $2
				AND (kind <> 'upload' OR surface = 'webdav' OR created_at > now() - make_interval(secs => $3)))`,
		a.User.ID, held, WriteBackTicketActive.Seconds()).Scan(&mine, &inFlight); err != nil {
		return err
	}
	if mine >= WriteBackActorPerMinute {
		return errf(ErrRateLimited, "too many changes sent to generated folders in the last minute; try again in a minute")
	}
	if reserve && inFlight >= WriteBackInFlightPerActor {
		return errf(ErrRateLimited, "too many changes on their way to generated folders at once; finish or cancel one first")
	}
	var recent, pending int
	var bytes int64
	if err := q.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > now() - interval '1 minute'),
			count(*) FILTER (WHERE state IN ('new','claimed')),
			coalesce(sum(size) FILTER (WHERE object_key IS NOT NULL), 0)
				+ (SELECT coalesce(sum(size), 0) FROM transform_writeback_held h WHERE h.binding_id = $1 AND h.object_key IS NOT NULL
					AND h.expires_at > now() AND h.id IS DISTINCT FROM $2)
		FROM transform_writebacks WHERE binding_id = $1`, t.BindingID, held).Scan(&recent, &pending, &bytes); err != nil {
		return err
	}
	switch {
	case recent >= WriteBackBindingPerMinute:
		return errf(ErrRateLimited, "this folder's rule received too many changes in the last minute; try again in a minute")
	case pending >= WriteBackPendingPerBinding:
		return errf(ErrQuota, "this folder's rule holds too many changes nobody has handled yet; ask its owners")
	case t.Mode == WriteBackCapture && bytes+max(size, 0) > t.policy.QuotaBytes:
		return errf(ErrQuota, "this folder's rule holds as many sent changes as it can; ask its owners")
	}
	return nil
}

// reserveWriteBack admits bytes on their way in: under the binding's room
// lock it checks the limits and inserts the held row (kind, at t's path)
// that counts size of the quota until the bytes are in. The row is written
// before any byte is stored, so the reaper finds what a stopped process
// leaves. Returns the row's id and object key.
func (s *Service) reserveWriteBack(ctx context.Context, a Actor, t *WriteBackTarget, kind, surface, mime string, size int64, age time.Duration) (uuid.UUID, string, error) {
	id := newID()
	key := "writebacks/" + id.String()
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockWriteBackActor(ctx, tx, a.User.ID); err != nil {
			return err
		}
		if err := lockWriteBackRoom(ctx, tx, t.BindingID); err != nil {
			return err
		}
		if err := s.writeBackRoom(ctx, tx, a, t, size, nil, true); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO transform_writeback_held (id, actor_id, binding_id, item_id, folder_name, path, kind, surface,
				object_key, size, mime, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11, now() + make_interval(secs => $12))`,
			id, a.User.ID, t.BindingID, t.ItemID, t.Folder, t.Path, kind, surface, key, size, normMime(mime), age.Seconds())
		return err
	})
	return id, key, err
}

func tooLargeForWriteBack(max int64) error {
	return errf(ErrQuota, fmt.Sprintf("too large to send to this generated folder (at most %s)", humanBytes(max)))
}

// CaptureWriteBack takes a put's body: for a signal it is hashed and
// dropped, for a capture kept. expected is its declared length (-1 when
// unknown). A body over the rule's max_bytes is refused, never recorded,
// whether or not its length was declared. Check the outcome with
// WriteBackResult.
func (s *Service) CaptureWriteBack(ctx context.Context, a Actor, t *WriteBackTarget, surface, mime string, expected int64, body io.Reader) (WriteBackOutcome, error) {
	limit := t.policy.MaxBytes
	if expected > limit {
		return WriteBackOutcome{}, tooLargeForWriteBack(limit)
	}
	w := WriteBackWrite{Op: "put", Surface: surface, Mime: mime}
	if t.Mode == WriteBackSignal {
		if err := s.writeBackRoom(ctx, s.DB, a, t, 0, nil, false); err != nil {
			return WriteBackOutcome{}, err
		}
		n, sum, err := hashCapped(body, limit)
		if err != nil {
			return WriteBackOutcome{}, err
		}
		w.Size, w.SHA256 = n, sum
		return s.recordWriteBack(ctx, a, t, w)
	}
	held, err := s.receive(ctx, a, t, "upload", surface, mime, heldStreamAge, limit, expected, body)
	if err != nil {
		return WriteBackOutcome{}, err
	}
	w.Size, w.SHA256, w.held = held.Size, held.SHA256, &held.ID
	return s.recordWriteBack(ctx, a, t, w)
}

// hashCapped hashes body, refusing it past limit bytes.
func hashCapped(body io.Reader, limit int64) (int64, string, error) {
	h := sha256.New()
	n, err := io.Copy(h, &capReader{r: body, left: limit, limit: limit})
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// capReader reads at most limit bytes of r and fails, rather than ending,
// when r has more.
type capReader struct {
	r           io.Reader
	left, limit int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, tooLargeForWriteBack(c.limit)
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// receive stores body (at most limit bytes) as a held row of kind at t's
// path. The row is reserved first, at the declared length (limit when
// unknown), so quota and rate checks count it while it streams; then the
// body streams to storage, a part at a time, in one of writeBackSlots. A
// multipart upload's id is kept on the row so the reaper aborts it should
// this process stop mid-way.
func (s *Service) receive(ctx context.Context, a Actor, t *WriteBackTarget, kind, surface, mime string, age time.Duration, limit, expected int64, body io.Reader) (*WriteBackHeld, error) {
	reserve := limit
	if expected >= 0 {
		reserve = expected
	}
	mime = normMime(mime)
	id, key, err := s.reserveWriteBack(ctx, a, t, kind, surface, mime, reserve, age)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*WriteBackHeld, error) {
		_ = s.dropHeld(context.WithoutCancel(ctx), &id)
		return nil, err
	}
	h := sha256.New()
	in := io.TeeReader(&capReader{r: body, left: limit, limit: limit}, h)
	size, err := s.streamWriteBack(ctx, id, key, mime, expected, in)
	if err != nil {
		return fail(err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	tag, err := s.DB.Exec(ctx, `UPDATE transform_writeback_held SET size = $2, sha256 = $3, upload_id = NULL WHERE id = $1`, id, size, sum)
	if err == nil && tag.RowsAffected() == 0 {
		// Reaped while it streamed: its bytes have no owner.
		s.deleteWriteBackObjects(context.WithoutCancel(ctx), []string{key})
		err = errf(ErrGone, "the write-back expired before it finished; send it again")
	}
	if err != nil {
		return fail(err)
	}
	return &WriteBackHeld{ID: id, Kind: kind, Path: t.Path, Size: size, SHA256: sum, Mime: mime, Modified: time.Now(), hasBytes: true}, nil
}

// streamWriteBack copies a body to key in one of writeBackSlots, keeping a
// multipart upload's id on the held row id. The caller bounds how long the
// body may take (dav: an idle and an overall deadline).
func (s *Service) streamWriteBack(ctx context.Context, id uuid.UUID, key, mime string, expected int64, body io.Reader) (int64, error) {
	select {
	case writeBackSlots <- struct{}{}:
		defer func() { <-writeBackSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return s.streamTo(ctx, key, mime, expected, body, func(uploadID string) error {
		_, err := s.DB.Exec(ctx, `UPDATE transform_writeback_held SET upload_id = $2 WHERE id = $1`, id, uploadID)
		return err
	})
}

// dropHeld deletes a held row and its bytes.
func (s *Service) dropHeld(ctx context.Context, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	var key *string
	err := s.DB.QueryRow(ctx, `DELETE FROM transform_writeback_held WHERE id = $1 RETURNING object_key`, *id).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if key != nil {
		s.deleteWriteBackObjects(ctx, []string{*key})
	}
	return nil
}

func (s *Service) deleteWriteBackObjects(ctx context.Context, keys []string) {
	for _, k := range keys {
		if !strings.HasPrefix(k, "writebacks/") {
			continue
		}
		if err := s.Blob.Delete(ctx, k); err != nil {
			s.Log.Warn("delete write-back bytes", "err", err)
			continue
		}
		// An event whose bytes are gone (superseded) no longer names them.
		_, _ = s.DB.Exec(ctx, `UPDATE transform_writebacks SET object_key = NULL WHERE object_key = $1`, k)
	}
}

// ---- Held entries (WebDAV) ----

// WriteBackHeld is something only its writer sees inside a generated
// folder for a short while: a temporary file waiting for its rename
// ("temp"), a name just written or locked ("ghost"), a new folder ("dir").
type WriteBackHeld struct {
	ID       uuid.UUID
	Kind     string
	Path     string
	Size     int64
	SHA256   string
	Mime     string
	Modified time.Time
	EventID  *uuid.UUID
	hasBytes bool
}

// HeldWriteBack is the actor's held entry at t's path, if any.
func (s *Service) HeldWriteBack(ctx context.Context, a Actor, t *WriteBackTarget) (*WriteBackHeld, error) {
	heldLookups.Add(1)
	var h WriteBackHeld
	var sha, mime *string
	err := s.DB.QueryRow(ctx, `SELECT id, kind, path, size, sha256, mime, created_at, event_id, object_key IS NOT NULL
		FROM transform_writeback_held WHERE actor_id = $1 AND item_id = $2 AND binding_id = $3 AND lower(folder_name) = lower($4)
			AND lower(path) = lower($5) AND kind <> 'upload' AND expires_at > now()
		ORDER BY created_at DESC LIMIT 1`, a.User.ID, t.ItemID, t.BindingID, t.Folder, t.Path).
		Scan(&h.ID, &h.Kind, &h.Path, &h.Size, &sha, &mime, &h.Modified, &h.EventID, &h.hasBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sha != nil {
		h.SHA256 = *sha
	}
	if mime != nil {
		h.Mime = *mime
	}
	return &h, nil
}

// HoldWriteBack holds a temporary file (kind "temp"; its bytes for a
// capture, only its length and hash for a signal), a placeholder for a
// name just locked or created empty ("ghost", body nil), or a new folder
// ("dir"), replacing whatever the actor held at that path.
func (s *Service) HoldWriteBack(ctx context.Context, a Actor, t *WriteBackTarget, kind, mime string, expected int64, body io.Reader) (*WriteBackHeld, error) {
	if err := s.clearHeld(ctx, a, t); err != nil {
		return nil, err
	}
	age := map[string]time.Duration{"temp": heldTempAge, "ghost": heldGhostAge, "dir": heldDirAge, "gone": heldGoneAge}[kind]
	if kind == "temp" && body != nil {
		if expected > t.policy.MaxBytes {
			return nil, tooLargeForWriteBack(t.policy.MaxBytes)
		}
		if t.Mode == WriteBackCapture {
			return s.receive(ctx, a, t, "temp", "webdav", mime, age, t.policy.MaxBytes, expected, body)
		}
		n, sum, err := hashCapped(body, t.policy.MaxBytes)
		if err != nil {
			return nil, err
		}
		return s.holdRow(ctx, a, t, kind, mime, n, sum, nil, age)
	}
	return s.holdRow(ctx, a, t, kind, mime, max(expected, 0), "", nil, age)
}

// HoldGhost keeps what the actor just wrote (event) at its name for them
// for a while, so their client reads back the length, ETag and bytes it
// saved: of a new name, or over a generated file. nil when nothing was
// recorded.
func (s *Service) HoldGhost(ctx context.Context, a Actor, t *WriteBackTarget, out WriteBackOutcome, size int64, mime string) (*WriteBackHeld, error) {
	if out.ID == nil {
		return nil, nil
	}
	if err := s.clearHeld(ctx, a, t); err != nil {
		return nil, err
	}
	if size < 0 {
		if err := s.DB.QueryRow(ctx, `SELECT coalesce(size, 0) FROM transform_writebacks WHERE id = $1`, *out.ID).Scan(&size); err != nil {
			return nil, err
		}
	}
	return s.holdRow(ctx, a, t, "ghost", mime, size, "", out.ID, heldGhostAge)
}

// HoldGone hides the generated entry at t from the actor for a while: their
// delete or rename of it was recorded (away false), or their app renamed it
// away mid-save (away: only briefly, so a save that never finishes leaves
// it hidden for little time). Only a capture hides anything: under a signal
// nothing is ever accepted, so nothing may look changed.
func (s *Service) HoldGone(ctx context.Context, a Actor, t *WriteBackTarget, away bool) error {
	if !t.Exists || t.Mode != WriteBackCapture {
		return nil
	}
	if err := s.clearHeld(ctx, a, t); err != nil {
		return err
	}
	age := heldGoneAge
	if away {
		age = heldAwayAge
	}
	_, err := s.holdRow(ctx, a, t, "gone", "", 0, "", nil, age)
	return err
}

// TouchHeld keeps a placeholder alive while its writer's client keeps it
// locked (an open document refreshes its lock), up to heldGhostMax.
func (s *Service) TouchHeld(ctx context.Context, a Actor, h *WriteBackHeld) error {
	if h == nil || h.Kind != "ghost" {
		return nil
	}
	_, err := s.DB.Exec(ctx, `UPDATE transform_writeback_held SET expires_at = least(created_at + make_interval(secs => $3),
			greatest(expires_at, now() + make_interval(secs => $4))) WHERE id = $1 AND actor_id = $2`,
		h.ID, a.User.ID, heldGhostMax.Seconds(), heldGhostAge.Seconds())
	return err
}

// HeldAt is what the actor holds over the generated entry n in the
// generated folder parent: their saved
// bytes ("ghost", files only) or its absence ("gone"). nil when nothing,
// when the rule no longer takes their write-backs, or on any failure (the
// entry then reads as before).
func (s *Service) HeldAt(ctx context.Context, a Actor, parent, n *Node) *WriteBackHeld {
	if !hintsWriteBack(parent) || n == nil || n.Generated == nil || a.User == nil || a.LinkID != nil {
		return nil
	}
	g := n.Generated
	folder, inner, _ := strings.Cut(g.Path, "/")
	if inner == "" {
		return nil
	}
	rows, err := s.heldRows(ctx, a, g.BindingID, g.ItemID, folder, `lower(path) = lower($5)`, inner)
	if err != nil || len(rows) == 0 {
		return nil
	}
	h := rows[0]
	if h.Kind != "gone" && (h.Kind != "ghost" || n.Kind != "file") {
		return nil
	}
	if t, err := s.WriteBackTo(ctx, a, n, ""); err != nil || t == nil {
		return nil
	}
	return h
}

// HeldUnder is what the actor holds directly inside the generated folder
// base (at rel below it: "" for base itself, else a held folder), for a
// listing: names they saved or made there, and generated names they
// renamed or deleted away. nil on any failure.
func (s *Service) HeldUnder(ctx context.Context, a Actor, base *Node, rel string) []*WriteBackHeld {
	if !hintsWriteBack(base) || base.Kind != "folder" || a.User == nil || a.LinkID != nil {
		return nil
	}
	g := base.Generated
	folder, inner, _ := strings.Cut(g.Path, "/")
	switch {
	case inner == "":
		inner = rel
	case rel != "":
		inner += "/" + rel
	}
	prefix := ""
	if inner != "" {
		prefix = inner + "/"
	}
	rows, err := s.heldRows(ctx, a, g.BindingID, g.ItemID, folder,
		`left(lower(path), length($5)) = lower($5) AND strpos(substr(path, length($5) + 1), '/') = 0`, prefix)
	if err != nil || len(rows) == 0 {
		return nil
	}
	if ok, err := s.TakesWriteBacks(ctx, a, base); err != nil || !ok {
		return nil
	}
	return rows
}

// hintsWriteBack: the generated folder n, as listed for its reader, says its
// rule takes their write-backs (writeBackHint: the mode is not refuse and
// they may write to the item). Anything else never holds anything for
// them, so no lookup is made: a refusing rule costs nothing.
func hintsWriteBack(n *Node) bool {
	return n != nil && n.Generated != nil && n.Generated.WriteBack != ""
}

// heldLookups counts heldRows queries, so tests can check that folders
// whose rule takes no write-backs from the reader never pay for one.
var heldLookups atomic.Int64

// HeldLookups is the number of held-entry lookups so far (tests).
func HeldLookups() int64 { return heldLookups.Load() }

// heldRows: the actor's live held entries (not upload tickets) of one
// generated folder matching cond ($5 is arg), newest first.
func (s *Service) heldRows(ctx context.Context, a Actor, binding, item uuid.UUID, folder, cond, arg string) ([]*WriteBackHeld, error) {
	heldLookups.Add(1)
	rows, err := s.DB.Query(ctx, `SELECT id, kind, path, size, coalesce(sha256,''), coalesce(mime,''), created_at, event_id, object_key IS NOT NULL
		FROM transform_writeback_held WHERE actor_id = $1 AND item_id = $2 AND binding_id = $3 AND lower(folder_name) = lower($4)
			AND kind <> 'upload' AND expires_at > now() AND `+cond+`
		ORDER BY created_at DESC LIMIT 1000`, a.User.ID, item, binding, folder, arg)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*WriteBackHeld, error) {
		var h WriteBackHeld
		err := r.Scan(&h.ID, &h.Kind, &h.Path, &h.Size, &h.SHA256, &h.Mime, &h.Modified, &h.EventID, &h.hasBytes)
		return &h, err
	})
}

func (s *Service) holdRow(ctx context.Context, a Actor, t *WriteBackTarget, kind, mime string, size int64, sha string, event *uuid.UUID, age time.Duration) (*WriteBackHeld, error) {
	h := &WriteBackHeld{ID: newID(), Kind: kind, Path: t.Path, Size: size, SHA256: sha, Mime: normMime(mime), Modified: time.Now(), EventID: event}
	var shaArg any
	if sha != "" {
		shaArg = sha
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO transform_writeback_held (id, actor_id, binding_id, item_id, folder_name, path, kind, surface,
			event_id, size, sha256, mime, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,'webdav',$8,$9,$10,$11, now() + make_interval(secs => $12))`,
		h.ID, a.User.ID, t.BindingID, t.ItemID, t.Folder, t.Path, kind, event, size, shaArg, h.Mime, age.Seconds())
	return h, err
}

// clearHeld drops what the actor held at t's path (and below it).
func (s *Service) clearHeld(ctx context.Context, a Actor, t *WriteBackTarget) error {
	rows, err := s.DB.Query(ctx, `DELETE FROM transform_writeback_held WHERE actor_id = $1 AND item_id = $2 AND binding_id = $3
			AND lower(folder_name) = lower($4) AND (lower(path) = lower($5) OR lower(path) LIKE lower($5) || '/%') AND kind <> 'upload'
		RETURNING object_key`, a.User.ID, t.ItemID, t.BindingID, t.Folder, t.Path)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[*string])
	if err != nil {
		return err
	}
	var drop []string
	for _, k := range keys {
		if k != nil {
			drop = append(drop, *k)
		}
	}
	s.deleteWriteBackObjects(ctx, drop)
	return nil
}

// DropHeldWriteBack forgets a held entry (and anything held below it).
func (s *Service) DropHeldWriteBack(ctx context.Context, a Actor, t *WriteBackTarget) error {
	return s.clearHeld(ctx, a, t)
}

// RenameHeldWriteBack moves a held entry from src to dst in the same
// folder (an app renaming its temporary file to another temporary name),
// replacing what was held at dst.
func (s *Service) RenameHeldWriteBack(ctx context.Context, a Actor, h *WriteBackHeld, src, dst *WriteBackTarget) error {
	if err := s.clearHeld(ctx, a, dst); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `UPDATE transform_writeback_held SET path = $2, expires_at = greatest(expires_at, now() + interval '2 minutes')
		WHERE id = $1 AND actor_id = $3`, h.ID, dst.Path, a.User.ID)
	return err
}

// PromoteHeldWriteBack records a held temporary file renamed to a real
// name dst (an app's save: write a temporary file, rename it over the
// original) as one put of dst with its bytes. Check the outcome with
// WriteBackResult.
func (s *Service) PromoteHeldWriteBack(ctx context.Context, a Actor, h *WriteBackHeld, dst *WriteBackTarget) (WriteBackOutcome, error) {
	w := WriteBackWrite{Op: "put", Surface: "webdav", Size: h.Size, SHA256: h.SHA256, Mime: h.Mime, held: &h.ID}
	if !h.hasBytes {
		// A signal's temporary file kept only its length and hash. One that
		// stood for a generated file renamed away (and now renamed back, as
		// an app does when a save fails) kept nothing: nothing to record.
		if _, err := s.DB.Exec(ctx, `DELETE FROM transform_writeback_held WHERE id = $1`, h.ID); err != nil {
			return WriteBackOutcome{}, err
		}
		if h.SHA256 == "" {
			return WriteBackOutcome{Mode: dst.Mode, Reason: "held"}, nil
		}
		w.held = nil
	}
	return s.recordWriteBack(ctx, a, dst, w)
}

// HeldContent serves what a held entry holds back to its writer: a
// capture's temporary file, or the bytes of the event a ghost stands for.
func (s *Service) HeldContent(ctx context.Context, a Actor, h *WriteBackHeld) (*Content, error) {
	if h.Kind == "dir" {
		return nil, ErrNotFound
	}
	var key, sha *string
	var size int64
	var mime string
	var err error
	if h.EventID != nil {
		err = s.DB.QueryRow(ctx, `SELECT object_key, sha256, coalesce(size, 0), coalesce(mime, '') FROM transform_writebacks WHERE id = $1 AND actor_id = $2`,
			*h.EventID, a.User.ID).Scan(&key, &sha, &size, &mime)
	} else {
		err = s.DB.QueryRow(ctx, `SELECT object_key, sha256, size, coalesce(mime, '') FROM transform_writeback_held WHERE id = $1 AND actor_id = $2`,
			h.ID, a.User.ID).Scan(&key, &sha, &size, &mime)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if key == nil {
		if size == 0 {
			empty := sha256.Sum256(nil)
			e := hex.EncodeToString(empty[:])
			return &Content{ResultKey: "held", Name: pathBase(h.Path), Mime: normMime(mime), SHA256: &e, Tag: h.ETag()}, nil
		}
		return nil, ErrNotFound
	}
	return &Content{ResultKey: "held", Key: *key, Name: pathBase(h.Path), Mime: normMime(mime), Size: size, SHA256: sha, Tag: h.ETag()}, nil
}

// ETag is the one ETag a held entry has everywhere: PROPFIND, GET, HEAD,
// conditional requests, and the answer to the write that made it.
func (h *WriteBackHeld) ETag() string { return `"wb-` + h.ID.String() + `"` }

func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// EmptyBody reports whether a request body has no bytes, without losing
// any: it returns a reader to use instead.
func EmptyBody(body io.Reader) (bool, io.Reader) {
	br := bufio.NewReader(body)
	_, err := br.Peek(1)
	return errors.Is(err, io.EOF), br
}

// ---- Wake-ups for the feed's long poll ----

type wakeup struct {
	mu sync.Mutex
	ch chan struct{}
}

var writeBackWake = &wakeup{ch: make(chan struct{})}

func (w *wakeup) wait() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}

func (w *wakeup) wake() {
	w.mu.Lock()
	defer w.mu.Unlock()
	close(w.ch)
	w.ch = make(chan struct{})
}

// writeBackHint is the mode a reader of item's generated entries sees: the
// rule's, when they may write back there (WriteBackTo's checks that need no
// query), else "".
func writeBackHint(p WriteBackPolicy, item *Node, a Actor) string {
	mode := p.normalized().Mode
	if mode == WriteBackRefuse || a.User == nil || a.LinkID != nil || (a.Scope != nil && a.Scope.ReadOnly) ||
		a.User.WritesPausedAt != nil || item.TrashedAt != nil || !item.OwnCan(a).Upload {
		return ""
	}
	return mode
}
