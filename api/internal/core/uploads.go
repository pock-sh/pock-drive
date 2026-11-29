package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

type blobPart = blob.Part

const (
	singleUploadMax = 32 << 20
	minPartSize     = 16 << 20
	maxParts        = 10000   // S3's limit per multipart upload
	MaxUploadSize   = 5 << 40 // S3's limit per object
	uploadURLTTL    = time.Hour
	// Part URLs are handed out in batches and refreshed on demand, so a
	// slow upload never outlives its signatures.
	firstPartBatch = 32
	maxPartBatch   = 100
	// Interrupted uploads stay resumable this long, then are reaped. The
	// bucket's AbortIncompleteMultipartUpload rule (deploy/prod) is a day
	// longer as a backstop.
	uploadMaxAge = 7 * 24 * time.Hour
)

// PartSizeFor is the multipart part size for a file: 16 MiB, or larger in
// whole MiB so the file fits in 10,000 parts.
func PartSizeFor(size int64) int64 {
	p := (size + maxParts - 1) / maxParts
	p = (p + 1<<20 - 1) &^ (1<<20 - 1)
	return max(p, minPartSize)
}

type UploadIn struct {
	ParentID uuid.UUID `json:"parent_id"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Mime     string    `json:"mime"`
	Conflict string    `json:"conflict"` // fail | rename | new_version
	// BaseVersionID makes a new_version save conditional: it fails with
	// version_conflict when the file changed since the client read it.
	BaseVersionID *uuid.UUID `json:"base_version_id"`
	// Fingerprint is the client's opaque identity of the local file (say
	// name, size and modified time). Starting again with the same parent,
	// size and fingerprint resumes the unfinished upload instead.
	Fingerprint string `json:"fingerprint"`
	// Managed makes the uploading API token the file's manager (managed.go):
	// from then on only it may replace, rename, move or trash the file.
	Managed bool `json:"managed"`
	// Force confirms replacing a file another integration manages.
	Force bool `json:"force"`
	// Tags are added to the file when the upload completes (new file or new
	// version); they are checked here, before any bytes move.
	Tags []string `json:"tags"`
	// Processing is how soon the drive processes the file (deferred.go):
	// "normal" (or empty), "deferred" or "none"; the last two need the
	// defer_processing capability. Kept on the version; a resume keeps the
	// choice of the upload it resumes.
	Processing string `json:"processing"`
}

type UploadPart struct {
	Number int32  `json:"number"`
	URL    string `json:"url"`
}

// UploadTicket starts (or resumes) an upload. For multipart, Parts holds
// signed URLs for the first missing parts only; ask for more with
// UploadPartURLs. Uploaded lists parts storage already holds (a resume).
type UploadTicket struct {
	UploadID  uuid.UUID         `json:"upload_id"`
	NodeID    uuid.UUID         `json:"node_id"`
	VersionID uuid.UUID         `json:"version_id"`
	Method    string            `json:"method"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	PartSize  int64             `json:"part_size,omitempty"`
	PartCount int32             `json:"part_count,omitempty"`
	Parts     []UploadPart      `json:"parts,omitempty"`
	Uploaded  []blob.Part       `json:"uploaded,omitempty"`
	Resumed   bool              `json:"resumed"`
	Name      string            `json:"name"`
	ExpiresAt time.Time         `json:"expires_at"`
	// SessionID is the link upload session the file joined (uploads
	// through an upload link, notifications on): send it back with the next.
	SessionID *uuid.UUID `json:"session_id,omitempty"`
	// WriteBack marks an upload into a generated folder whose rule captures
	// writes (docs/transforms.md, "Write-backs"): the bytes go to a holding
	// area, never into the folder. node_id is the generated id of the path.
	WriteBack *WriteBackOutcome `json:"write_back,omitempty"`
	// Processing is the upload's processing class: normal, deferred or
	// none (on a resume, the one the upload was started with).
	Processing string `json:"processing,omitempty"`
	objectKey  string
}

// UploadStatus is an unfinished upload, for resuming after a reload.
type UploadStatus struct {
	UploadID  uuid.UUID   `json:"upload_id"`
	NodeID    uuid.UUID   `json:"node_id,omitzero"`
	ParentID  uuid.UUID   `json:"parent_id,omitzero"`
	Name      string      `json:"name"`
	Size      int64       `json:"size"`
	Mime      string      `json:"mime"`
	Method    string      `json:"method"`
	PartSize  int64       `json:"part_size,omitempty"`
	PartCount int32       `json:"part_count,omitempty"`
	Uploaded  []blob.Part `json:"uploaded,omitempty"`
	// UploadedBytes counts only parts that are already in storage.
	UploadedBytes int64     `json:"uploaded_bytes"`
	Fingerprint   string    `json:"fingerprint,omitempty"`
	Processing    string    `json:"processing,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

func normMime(m string) string {
	m = strings.TrimSpace(m)
	if m == "" || len(m) > 200 || strings.ContainsAny(m, "\r\n") {
		return "application/octet-stream"
	}
	return m
}

// StartUpload reserves the name, creates a pending version and hands back
// signed URLs for the bytes. Nothing is visible in listings until Complete.
func (s *Service) StartUpload(ctx context.Context, a Actor, in UploadIn) (*UploadTicket, error) {
	if m, rel, ok := s.resolveHostNode(ctx, in.ParentID); ok {
		return s.hostStartUpload(ctx, a, m, rel, in)
	}
	name, err := ValidateName(in.Name)
	if err != nil {
		return nil, err
	}
	if err := checkUploadSize(in.Size); err != nil {
		return nil, err
	}
	if len(in.Fingerprint) > 200 {
		return nil, errf(ErrInvalid, "fingerprint is too long")
	}
	if in.Processing, err = parseProcessing(in.Processing); err != nil {
		return nil, err
	}
	if err := checkProcessing(a, in.Processing); err != nil {
		return nil, err
	}
	in.Name = name
	if t, handled, err := s.startWriteBackUpload(ctx, a, in); handled || err != nil {
		return t, err
	}
	parent, err := s.require(ctx, s.DB, a, in.ParentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, err
	}
	return s.startUpload(ctx, a, parent, in)
}

func checkUploadSize(size int64) error {
	if size < 0 || size > MaxUploadSize {
		return errf(ErrInvalid, fmt.Sprintf("files can be at most %d TiB", MaxUploadSize>>40))
	}
	return nil
}

func (s *Service) startUpload(ctx context.Context, a Actor, parent *Node, in UploadIn) (*UploadTicket, error) {
	if err := checkUnsealed(ctx, s.DB, parent.ID, false); err != nil {
		return nil, err
	}
	a.ForceManaged = a.ForceManaged || in.Force
	if in.Managed {
		if _, ok := managerToken(a); !ok {
			return nil, errf(ErrInvalid, "only an API token can manage a file: upload it with the integration's token")
		}
	}
	if len(in.Tags) > 0 && !sharesTags(a) {
		return nil, errf(ErrInvalid, "uploads through a share link can't carry tags")
	}
	tags, names, err := uploadTags(in.Tags)
	if err != nil {
		return nil, err
	}
	if err := s.tagWriteAllowed(ctx, s.DB, a, names); err != nil {
		return nil, err
	}
	in.Tags = tags
	if in.Fingerprint != "" {
		t, err := s.resumeUpload(ctx, a, parent.ID, in)
		if err != nil || t != nil {
			return t, err
		}
	}
	name, size, mime, conflict, base := in.Name, in.Size, normMime(in.Mime), in.Conflict, in.BaseVersionID
	t := &UploadTicket{VersionID: newID(), ExpiresAt: time.Now().Add(uploadMaxAge).UTC()}
	t.UploadID = t.VersionID
	key := "objects/" + t.VersionID.String()
	var multipartID *string
	var ps *int64
	if size > singleUploadMax {
		v := PartSizeFor(size)
		ps = &v
		id, err := s.Blob.CreateMultipart(ctx, key, mime)
		if err != nil {
			return nil, fmt.Errorf("start multipart: %w", err)
		}
		multipartID = &id
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var existing *uuid.UUID
		var existingKind string
		var eid uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id, kind FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL`,
			parent.ID, name).Scan(&eid, &existingKind)
		if err == nil {
			existing = &eid
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		number := 1
		var condition *uuid.UUID // checked again on complete
		switch {
		case existing == nil:
		case conflict == "rename":
			if name, err = freeName(ctx, tx, parent.ID, name); err != nil {
				return err
			}
			existing = nil
		case conflict == "new_version" && existingKind == "file" && a.LinkID == nil:
			if err := checkUnsealed(ctx, tx, *existing, false); err != nil {
				return err
			}
			target, err := s.loadNode(ctx, tx, a, *existing, false)
			if err != nil || target.ParentID == nil || *target.ParentID != parent.ID {
				return errf(ErrConflict, "an item with that name already exists")
			}
			if !target.Can.Write {
				return Forbidden(a)
			}
			if base != nil && (target.CurrentVersion == nil || target.CurrentVersion.ID != *base) {
				return errf(ErrStale, "the file changed since you opened it; your copy was not saved over it")
			}
			condition = base
			if in.Managed {
				// Claiming checks the lock itself (a dead token of the same
				// person is taken over; anyone else's needs force).
				if err := s.claimManaged(ctx, tx, a, target); err != nil {
					return err
				}
			} else if err := s.guardManaged(ctx, tx, a, target, "replaced"); err != nil {
				return err
			}
			if err := s.guardProtected(ctx, tx, a, target, target.Can); err != nil {
				return err
			}
			// The cap, before any bytes (a new file starts with none).
			if err := checkTagCap(ctx, tx, target, in.Tags); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM versions WHERE node_id = $1`, *existing).Scan(&number); err != nil {
				return err
			}
		default:
			return errf(ErrConflict, "an item with that name already exists")
		}
		// Checked in the transaction that reserves the bytes (a pending
		// version counts), under a lock per quota folder, so concurrent
		// uploads can't each squeeze in.
		if err := s.checkQuota(ctx, tx, parent.ID, size); err != nil {
			return err
		}
		if existing == nil {
			// A new file in the folder (a new version of one already
			// there is no new placement).
			if err := s.inheritWriteAllowed(ctx, tx, a, parent.ID, nil, nil); err != nil {
				return err
			}
			t.NodeID = newID()
			if err := s.insertNode(ctx, tx, a, t.NodeID, parent.ID, "file", name, mime); err != nil {
				if isUnique(err) {
					return errf(ErrConflict, "an item with that name already exists")
				}
				return err
			}
			if in.Managed {
				if err := s.claimManaged(ctx, tx, a, &Node{ID: t.NodeID, Kind: "file", Name: name}); err != nil {
					return err
				}
			}
		} else {
			t.NodeID = *existing
		}
		_, err = tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, status, upload_id, created_by, link_id, part_size, fingerprint, upload_tags, immutable_object, base_version_id, processing)
			VALUES ($1,$2,$3,$4,$5,$6,'pending',$7,$8,$9,$10,nullif($11,''),$12,true,$13,nullif($14,''))`,
			t.VersionID, t.NodeID, number, key, size, mime, multipartID, a.userID(), a.LinkID, ps, in.Fingerprint, in.Tags, condition, in.Processing)
		return err
	})
	if err != nil {
		if multipartID != nil {
			_ = s.Blob.AbortMultipart(ctx, key, *multipartID)
		}
		return nil, err
	}
	t.Name = name
	t.Processing = processingName(in.Processing)
	p := &pendingVersion{nodeID: t.NodeID, key: key, size: size, mime: mime, multipartID: multipartID, partSize: ps}
	if err := s.fillTicket(ctx, t, p, nil); err != nil {
		return nil, err
	}
	return t, nil
}

// fillTicket adds the signed URLs: the single PUT, or the first batch of
// parts not yet in storage.
func (s *Service) fillTicket(ctx context.Context, t *UploadTicket, p *pendingVersion, have []blob.Part) error {
	if p.multipartID == nil {
		t.Method = "single"
		url, err := s.Blob.PresignPut(ctx, p.key, p.mime, p.size, uploadURLTTL)
		if err != nil {
			return err
		}
		t.URL = url
		t.Headers = map[string]string{"Content-Type": p.mime, "If-None-Match": "*"}
		return nil
	}
	t.Method = "multipart"
	t.PartSize, t.PartCount = p.layout()
	t.Uploaded = have
	done := map[int32]bool{}
	for _, x := range have {
		done[x.Number] = true
	}
	var want []int32
	for i := int32(1); i <= t.PartCount && len(want) < firstPartBatch; i++ {
		if !done[i] {
			want = append(want, i)
		}
	}
	var err error
	t.Parts, err = s.presignParts(ctx, p, want)
	return err
}

func (s *Service) presignParts(ctx context.Context, p *pendingVersion, numbers []int32) ([]UploadPart, error) {
	out := make([]UploadPart, 0, len(numbers))
	for _, n := range numbers {
		url, err := s.Blob.PresignPart(ctx, p.key, *p.multipartID, n, uploadURLTTL)
		if err != nil {
			return nil, err
		}
		out = append(out, UploadPart{Number: n, URL: url})
	}
	return out, nil
}

// resumeUpload finds this actor's unfinished upload of the same local file
// into the same folder and hands it back with what's already stored.
// Returns nil when there is nothing to resume.
func (s *Service) resumeUpload(ctx context.Context, a Actor, parentID uuid.UUID, in UploadIn) (*UploadTicket, error) {
	var id uuid.UUID
	// Only an upload made with the same condition: one based on another
	// version (or on none) would complete under the wrong one, so this
	// start begins afresh instead (the other is reaped unfinished).
	var base *uuid.UUID
	if in.Conflict == "new_version" {
		base = in.BaseVersionID
	}
	var cond *uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT v.id, v.base_version_id FROM versions v JOIN nodes n ON n.id = v.node_id
		WHERE v.status = 'pending' AND v.fingerprint = $1 AND v.size = $2 AND n.parent_id = $3
		  AND v.created_at > now() - make_interval(secs => $4)
		  AND (($5::uuid IS NOT NULL AND v.link_id = $5) OR ($5::uuid IS NULL AND v.link_id IS NULL AND v.created_by = $6))
		  AND (v.base_version_id IS NOT DISTINCT FROM $7::uuid OR (v.base_version_id IS NULL AND n.current_version_id IS NULL)) -- a new file has no base
		ORDER BY v.created_at DESC LIMIT 1`,
		in.Fingerprint, in.Size, parentID, uploadMaxAge.Seconds(), a.LinkID, a.userID(), base).Scan(&id, &cond)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := s.loadPending(ctx, s.DB, a, id)
	if err != nil {
		return nil, err
	}
	// The latest start's tags are the ones that apply, none included.
	if in.Tags == nil {
		in.Tags = []string{}
	}
	if _, err := s.DB.Exec(ctx, `UPDATE versions SET upload_tags = $2 WHERE id = $1`, id, in.Tags); err != nil {
		return nil, err
	}
	if cond != nil { // as a fresh start: only a save over an existing file has a condition
		var cur *uuid.UUID
		if err := s.DB.QueryRow(ctx, `SELECT current_version_id FROM nodes WHERE id = $1`, p.nodeID).Scan(&cur); err != nil {
			return nil, err
		}
		if cur == nil || *cur != *cond {
			return nil, errf(ErrStale, "the file changed since you opened it; your copy was not saved over it")
		}
	}
	var have []blob.Part
	if p.multipartID != nil {
		have, err = s.Blob.ListParts(ctx, p.key, *p.multipartID)
		if errors.Is(err, blob.ErrNoUpload) {
			// Storage lost it (lifecycle rule, manual abort): start over.
			_ = s.dropPending(ctx, id, p)
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		have = p.goodParts(have)
	}
	// The choice made when the upload started stands: a resume can't change
	// it (the capability was checked for this start all the same).
	t := &UploadTicket{UploadID: id, VersionID: id, NodeID: p.nodeID, Name: p.name, Resumed: true, ExpiresAt: p.createdAt.Add(uploadMaxAge).UTC(),
		Processing: processingName(p.mode())}
	if err := s.fillTicket(ctx, t, p, have); err != nil {
		return nil, err
	}
	return t, nil
}

// UploadPartURLs signs fresh URLs for the given parts (at most 100), for
// parts not yet sent or whose URL expired.
func (s *Service) UploadPartURLs(ctx context.Context, a Actor, id uuid.UUID, numbers []int32) ([]UploadPart, error) {
	if pu, ok := s.hostGetUpload(a, id); ok {
		return s.hostUploadPartURLs(ctx, pu, numbers)
	}
	p, err := s.loadPending(ctx, s.DB, a, id)
	if err != nil {
		return nil, err
	}
	if err := checkUnsealed(ctx, s.DB, p.nodeID, false); err != nil {
		return nil, err
	}
	if p.multipartID == nil {
		return nil, errf(ErrInvalid, "this upload is a single PUT; start it again for a fresh URL")
	}
	if len(numbers) == 0 || len(numbers) > maxPartBatch {
		return nil, errf(ErrInvalid, fmt.Sprintf("ask for 1 to %d parts at a time", maxPartBatch))
	}
	_, count := p.layout()
	seen := map[int32]bool{}
	var want []int32
	for _, n := range numbers {
		if n < 1 || n > count {
			return nil, errf(ErrInvalid, fmt.Sprintf("part %d is out of range (1-%d)", n, count))
		}
		if !seen[n] {
			seen[n] = true
			want = append(want, n)
		}
	}
	return s.presignParts(ctx, p, want)
}

// UploadState reports an unfinished upload and the parts storage holds.
func (s *Service) UploadState(ctx context.Context, a Actor, id uuid.UUID) (*UploadStatus, error) {
	if pu, ok := s.hostGetUpload(a, id); ok {
		return s.hostUploadState(ctx, a, pu)
	}
	p, err := s.loadPending(ctx, s.DB, a, id)
	if err != nil {
		return nil, err
	}
	st := p.status(id)
	if p.multipartID != nil {
		have, err := s.Blob.ListParts(ctx, p.key, *p.multipartID)
		if errors.Is(err, blob.ErrNoUpload) {
			return nil, errf(ErrGone, "this upload expired; start it again")
		}
		if err != nil {
			return nil, err
		}
		st.Uploaded = p.goodParts(have)
		for _, x := range st.Uploaded {
			st.UploadedBytes += x.Size
		}
	} else if n, err := s.Blob.Size(ctx, p.key); err == nil && n == p.size {
		st.UploadedBytes = n
	}
	return st, nil
}

// PendingUploads lists the person's unfinished uploads, newest first.
func (s *Service) PendingUploads(ctx context.Context, a Actor) ([]UploadStatus, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	rows, err := s.DB.Query(ctx, `SELECT v.id, `+pendingCols+` FROM versions v JOIN nodes n ON n.id = v.node_id
		WHERE v.status = 'pending' AND v.created_by = $1 AND v.link_id IS NULL
		  AND v.created_at > now() - make_interval(secs => $2)
		ORDER BY v.created_at DESC LIMIT 100`, a.User.ID, uploadMaxAge.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UploadStatus{}
	for rows.Next() {
		var id uuid.UUID
		var p pendingVersion
		var status string
		if err := rows.Scan(append([]any{&id}, p.dest(&status)...)...); err != nil {
			return nil, err
		}
		out = append(out, *p.status(id))
	}
	return out, rows.Err()
}

type pendingVersion struct {
	nodeID      uuid.UUID
	parentID    uuid.UUID
	name        string
	number      int
	key         string
	size        int64
	mime        string
	multipartID *string
	partSize    *int64
	fingerprint *string
	createdBy   *uuid.UUID
	linkID      *uuid.UUID
	createdAt   time.Time
	processing  *string // deferred.go: deferred | none | nil (normal)
}

const pendingCols = `v.node_id, n.parent_id, n.name, v.number, v.object_key, v.size, v.mime, v.upload_id, v.part_size,
	v.fingerprint, v.created_by, v.link_id, v.created_at, v.processing, v.status`

func (p *pendingVersion) dest(status *string) []any {
	return []any{&p.nodeID, &p.parentID, &p.name, &p.number, &p.key, &p.size, &p.mime, &p.multipartID, &p.partSize,
		&p.fingerprint, &p.createdBy, &p.linkID, &p.createdAt, &p.processing, status}
}

// mode is the upload's processing class ("" for normal).
func (p *pendingVersion) mode() string {
	if p.processing == nil {
		return ""
	}
	return *p.processing
}

// layout is the upload's part size and count. Uploads started before
// part_size was stored used 16 MiB parts.
func (p *pendingVersion) layout() (int64, int32) {
	ps := int64(minPartSize)
	if p.partSize != nil {
		ps = *p.partSize
	}
	if p.size == 0 {
		return ps, 1
	}
	return ps, int32((p.size + ps - 1) / ps)
}

// partLen is the exact length part n must have.
func (p *pendingVersion) partLen(n int32) int64 {
	ps, count := p.layout()
	if n < count {
		return ps
	}
	return p.size - ps*int64(count-1)
}

// goodParts keeps the stored parts that belong to the layout with the
// right length; anything else gets re-sent.
func (p *pendingVersion) goodParts(have []blob.Part) []blob.Part {
	_, count := p.layout()
	out := []blob.Part{}
	for _, x := range have {
		if x.Number >= 1 && x.Number <= count && x.Size == p.partLen(x.Number) {
			out = append(out, x)
		}
	}
	return out
}

func (p *pendingVersion) status(id uuid.UUID) *UploadStatus {
	st := &UploadStatus{UploadID: id, NodeID: p.nodeID, ParentID: p.parentID, Name: p.name, Size: p.size, Mime: p.mime,
		Method: "single", CreatedAt: p.createdAt, ExpiresAt: p.createdAt.Add(uploadMaxAge).UTC()}
	if p.fingerprint != nil {
		st.Fingerprint = *p.fingerprint
	}
	st.Processing = processingName(p.mode())
	if p.multipartID != nil {
		st.Method = "multipart"
		st.PartSize, st.PartCount = p.layout()
	}
	return st
}

// loadUpload loads an upload this actor started, pending or not.
func (s *Service) loadUpload(ctx context.Context, q querier, a Actor, id uuid.UUID) (*pendingVersion, string, error) {
	var p pendingVersion
	var status string
	err := q.QueryRow(ctx, `SELECT `+pendingCols+` FROM versions v JOIN nodes n ON n.id = v.node_id WHERE v.id = $1`, id).
		Scan(p.dest(&status)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	mine := (a.LinkID != nil && p.linkID != nil && *a.LinkID == *p.linkID) ||
		(a.LinkID == nil && a.User != nil && p.createdBy != nil && *p.createdBy == a.User.ID)
	if !mine {
		return nil, "", ErrNotFound
	}
	return &p, status, nil
}

func (s *Service) loadPending(ctx context.Context, q querier, a Actor, id uuid.UUID) (*pendingVersion, error) {
	p, status, err := s.loadUpload(ctx, q, a, id)
	if err != nil {
		return nil, err
	}
	if status != "pending" {
		return nil, ErrNotFound
	}
	return p, nil
}

// CompleteUpload verifies the bytes landed, publishes the version and queues
// indexing. Returns the node id. For multipart, storage's own part list is
// the source of truth (parts from the client are optional and only
// cross-checked). Completing twice is safe: a retry after a lost response
// gets the same node back.
func (s *Service) CompleteUpload(ctx context.Context, a Actor, id uuid.UUID, parts []blob.Part) (uuid.UUID, error) {
	nodeID, _, err := s.CompleteUploadTagged(ctx, a, id, parts)
	return nodeID, err
}

// CompleteUploadTagged is CompleteUpload that also says why the upload's
// tags weren't applied, when they weren't: a rule or the cap that tightened
// since the start refuses the tags, never the file (a refusal here would
// fail every retry and the bytes would never publish). "" when all applied.
func (s *Service) CompleteUploadTagged(ctx context.Context, a Actor, id uuid.UUID, parts []blob.Part) (uuid.UUID, string, error) {
	if pu, ok := s.hostGetUpload(a, id); ok {
		n, err := s.hostCompleteUpload(ctx, a, pu)
		if err != nil {
			return uuid.Nil, "", err
		}
		return n.ID, "", nil
	}
	if wb, err := s.CompleteWriteBackUpload(ctx, a, id); err != nil || wb != nil {
		if err != nil {
			return uuid.Nil, "", err
		}
		return wb.NodeID, "", nil
	}
	p, status, err := s.loadUpload(ctx, s.DB, a, id)
	if err != nil {
		return uuid.Nil, "", err
	}
	if status == "ready" {
		return p.nodeID, "", nil
	}
	if status != "pending" {
		return uuid.Nil, "", ErrNotFound
	}
	if err := checkUnsealed(ctx, s.DB, p.nodeID, false); err != nil {
		return uuid.Nil, "", err
	}
	if a.LinkID == nil && a.User != nil && a.User.WritesPausedAt != nil {
		return uuid.Nil, "", Forbidden(a) // paused mid-upload: the bytes wait, unpublished
	}
	if p.multipartID != nil {
		if err := s.completeParts(ctx, p, parts); err != nil {
			return uuid.Nil, "", err
		}
	}
	size, err := s.Blob.Size(ctx, p.key)
	if errors.Is(err, blob.ErrNotFound) {
		return uuid.Nil, "", errf(ErrInvalid, "the file hasn't been uploaded yet")
	}
	if err != nil {
		return uuid.Nil, "", err
	}
	if size != p.size {
		return uuid.Nil, "", errf(ErrInvalid, fmt.Sprintf("uploaded %d bytes, expected %d", size, p.size))
	}
	var refused string
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, p.nodeID, false); err != nil {
			return err
		}
		refused = ""
		var tags []string
		var base *uuid.UUID
		// Locks: the version row, then the file's (as before, and as an
		// abort's dropPending takes them), never the other way round; and
		// the file's as FOR NO KEY UPDATE, the lock the UPDATE below takes
		// anyway: FOR UPDATE would also wait on the KEY SHARE locks other
		// transactions' foreign-key checks hold on it, and deadlock.
		err := tx.QueryRow(ctx, `UPDATE versions SET status = 'ready', ready_at = now(), upload_id = NULL WHERE id = $1 AND status = 'pending'
			RETURNING upload_tags, base_version_id`, id).Scan(&tags, &base)
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyDone // a concurrent complete won
		}
		if err != nil {
			return err
		}
		if a.LinkID != nil {
			// Through an upload link: the file is one use, counted with
			// its publishing and refused past the link's max_uses.
			if err := takeLinkUse(ctx, tx, *a.LinkID); err != nil {
				return err
			}
		}
		// A conditional save publishes only over the version it was based
		// on: another save that completed since it started wins, and this
		// one stays pending (the transaction rolls back; abort it, or start
		// again from the new version).
		if base != nil {
			var cur *uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT current_version_id FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, p.nodeID).Scan(&cur); err != nil {
				return err
			}
			if cur == nil || *cur != *base {
				return errf(ErrStale, "the file changed since your upload started; your copy was not saved over it")
			}
		}
		if p.number > 1 {
			// A new version of an existing file: a protected database's
			// bytes may have become protected since the upload started.
			target, err := s.loadNode(ctx, tx, a, p.nodeID, false)
			if err != nil {
				return err
			}
			if err := s.guardProtected(ctx, tx, a, target, target.Can); err != nil {
				return err
			}
		}
		if err := s.dbHeadReplaced(ctx, tx, a, p.nodeID, id, "upload"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = $2, size = $3, mime = $4, updated_at = now() WHERE id = $1`,
			p.nodeID, id, p.size, p.mime); err != nil {
			return err
		}
		var name string
		var parent uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT name, parent_id FROM nodes WHERE id = $1`, p.nodeID).Scan(&name, &parent); err != nil {
			return err
		}
		typ := "file.created"
		if p.number > 1 {
			typ = "file.updated"
		} else if err := s.inheritWriteAllowed(ctx, tx, a, parent, nil, nil); err != nil {
			// A new file becomes visible here: the folder may have been
			// given a protected tag since the upload started.
			return err
		}
		data := map[string]any{"name": name, "parent_id": parent, "version_id": id, "version": p.number, "size": p.size, "mime": p.mime}
		if a.LinkID != nil {
			data["via_link"] = a.LinkID
			// The file joins its link upload session (link_sessions.go).
			if sid, err := linkUploadFileDone(ctx, tx, id, p.size); err != nil {
				return err
			} else if sid != nil {
				data["session_id"] = *sid
			}
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &p.nodeID, Data: data}); err != nil {
			return err
		}
		if len(tags) > 0 {
			// In a savepoint: a refused set leaves nothing behind and the
			// version still publishes.
			sp, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			terr := s.applyTagsTx(ctx, sp, a, &Node{ID: p.nodeID, Kind: "file", Name: name}, TagsIn{Add: tags})
			switch {
			case terr == nil:
				if err := sp.Commit(ctx); err != nil {
					return err
				}
			case errors.Is(terr, ErrInvalid) || errors.Is(terr, ErrForbidden):
				if err := sp.Rollback(ctx); err != nil {
					return err
				}
				refused = terr.Error()
			default:
				return terr
			}
		}
		// A claimed SHA-256 (too large to check at complete) gets its own
		// job, which the worker takes ahead of the indexing queue: a sync
		// client keeps its local copy until it is settled (checksum.go).
		// Whatever the processing class: settling it is a client's promise,
		// and it is queued only when there is a claim to settle (a
		// single-PUT upload was hashed above, before publishing).
		var claimed bool
		if err := tx.QueryRow(ctx, `SELECT coalesce(checksum_state = 'claimed', false) FROM versions WHERE id = $1`, id).Scan(&claimed); err != nil {
			return err
		}
		if claimed {
			if err := enqueue(ctx, tx, "checksum", map[string]any{"version_id": id}); err != nil {
				return err
			}
		}
		// Then its processing, by class (deferred.go): normal now, deferred
		// at low priority once its folder goes quiet, none not at all.
		return s.enqueueProcessing(ctx, tx, id, parent, p.mode())
	})
	if errors.Is(err, errAlreadyDone) {
		if _, st, lerr := s.loadUpload(ctx, s.DB, a, id); lerr == nil && st == "ready" {
			return p.nodeID, "", nil
		}
		return uuid.Nil, "", ErrNotFound
	}
	if err != nil {
		return uuid.Nil, "", err
	}
	return p.nodeID, refused, nil
}

var errAlreadyDone = errors.New("upload already completed")

// completeParts checks storage holds every part at the right length and
// assembles the object.
func (s *Service) completeParts(ctx context.Context, p *pendingVersion, sent []blob.Part) error {
	have, err := s.Blob.ListParts(ctx, p.key, *p.multipartID)
	if errors.Is(err, blob.ErrNoUpload) {
		// Already assembled by an earlier attempt whose publish failed?
		if n, serr := s.Blob.Size(ctx, p.key); serr == nil && n == p.size {
			return nil
		}
		return errf(ErrGone, "this upload expired; start it again")
	}
	if err != nil {
		return err
	}
	_, count := p.layout()
	good := p.goodParts(have)
	if int32(len(good)) != count {
		var missing []int32
		got := map[int32]bool{}
		for _, x := range good {
			got[x.Number] = true
		}
		for i := int32(1); i <= count && len(missing) < 5; i++ {
			if !got[i] {
				missing = append(missing, i)
			}
		}
		return errf(ErrIncomplete, fmt.Sprintf("%d of %d parts are missing or the wrong size (first: %v); send them and complete again",
			int(count)-len(good), count, missing))
	}
	want := map[int32]string{}
	for _, x := range sent {
		want[x.Number] = strings.Trim(x.ETag, `"`)
	}
	for _, x := range good {
		if e, ok := want[x.Number]; ok && e != "" && e != strings.Trim(x.ETag, `"`) {
			return errf(ErrIncomplete, fmt.Sprintf("part %d in storage isn't the one you sent; send it again", x.Number))
		}
	}
	if err := s.Blob.CompleteMultipart(ctx, p.key, *p.multipartID, good); err != nil {
		if n, serr := s.Blob.Size(ctx, p.key); serr == nil && n == p.size {
			return nil // a concurrent complete assembled it
		}
		return errf(ErrInvalid, "storage rejected the parts: "+err.Error())
	}
	return nil
}

// AbortUpload drops a pending version (and its node if it was new).
func (s *Service) AbortUpload(ctx context.Context, a Actor, id uuid.UUID) error {
	if pu, ok := s.hostGetUpload(a, id); ok {
		return s.hostAbortUpload(ctx, pu)
	}
	if done, err := s.abortWriteBackUpload(ctx, a, id); done || err != nil {
		return err
	}
	p, err := s.loadPending(ctx, s.DB, a, id)
	if err != nil {
		return err
	}
	return s.dropPending(ctx, id, p)
}

func (s *Service) dropPending(ctx context.Context, id uuid.UUID, p *pendingVersion) error {
	// First claim the pending row. A concurrent completion that already
	// published this version owns its object, including after a seal.
	var dropped bool
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM versions WHERE id = $1 AND status = 'pending'`, id)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		dropped = true
		_, err = tx.Exec(ctx, `DELETE FROM nodes WHERE id = $1 AND current_version_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM versions WHERE node_id = $1)`, p.nodeID)
		return err
	})
	if err != nil || !dropped {
		return err
	}
	if p.multipartID != nil {
		_ = s.Blob.AbortMultipart(ctx, p.key, *p.multipartID)
	}
	return s.Blob.Delete(ctx, p.key)
}

// ReapUploads drops uploads left unfinished for longer than they stay
// resumable (7 days).
func (s *Service) ReapUploads(ctx context.Context) (int, error) {
	rows, err := s.DB.Query(ctx, `SELECT v.id, `+pendingCols+` FROM versions v JOIN nodes n ON n.id = v.node_id
		WHERE v.status = 'pending' AND v.created_at < now() - make_interval(secs => $1) LIMIT 200`, uploadMaxAge.Seconds())
	if err != nil {
		return 0, err
	}
	type item struct {
		id uuid.UUID
		p  pendingVersion
	}
	var items []item
	for rows.Next() {
		var it item
		var status string
		if err := rows.Scan(append([]any{&it.id}, it.p.dest(&status)...)...); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	for _, it := range items {
		if err := s.dropPending(ctx, it.id, &it.p); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

// WriteSmallFile creates or replaces a small file server-side (MCP, agents).
func (s *Service) WriteSmallFile(ctx context.Context, a Actor, parentID uuid.UUID, name, mime string, body []byte, conflict string) (uuid.UUID, error) {
	if len(body) > singleUploadMax {
		return uuid.Nil, errf(ErrInvalid, "use the upload API for files over 32 MiB")
	}
	t, err := s.StartUpload(ctx, a, UploadIn{ParentID: parentID, Name: name, Size: int64(len(body)), Mime: mime, Conflict: conflict})
	if err != nil {
		return uuid.Nil, err
	}
	key := "objects/" + t.VersionID.String()
	if t.objectKey != "" {
		key = t.objectKey // a write-back's holding area
	}
	if err := s.Blob.PutSmall(ctx, key, normMime(mime), body); err != nil {
		_ = s.AbortUpload(ctx, a, t.UploadID)
		return uuid.Nil, err
	}
	return s.CompleteUpload(ctx, a, t.UploadID, nil)
}
