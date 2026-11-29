package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// WebDAV (docs/api.md "WebDAV"; the protocol is internal/dav): lookups by
// name, saves streamed from a request body, and locks. WebDAV shows the
// mount's view of the drive, with the caller's own access only: an admin's
// override of a restricted area is deliberate, audited and web-only.

// ErrLocked means someone else holds a WebDAV lock on the item.
var ErrLocked = errors.New("locked")

// errSameBytes: a streamed save matched the current version; nothing changes.
var errSameBytes = errors.New("same bytes as the current version")

const (
	// Finder creates a file empty, then PUTs its bytes. An empty file the
	// same person saved this recently is that placeholder: the bytes
	// replace it instead of becoming a second version (and an overwrite
	// the guard would count).
	placeholderAge = 10 * time.Minute
	maxLockTTL     = time.Hour
)

// OwnCan is what the caller may do with n with their own access: n.Can
// without an admin's override of a restricted area.
func (n *Node) OwnCan(a Actor) Can {
	write := RankEditor
	if a.User != nil && n.createdByID != nil && *n.createdByID == a.User.ID {
		write = RankContributor
	}
	c := n.Can
	c.Read = c.Read && !n.overrideFor(RankViewer)
	c.Upload = c.Upload && !n.overrideFor(RankContributor)
	c.Write = c.Write && !n.overrideFor(write)
	c.Delete = c.Delete && !n.overrideFor(write)
	c.Share = c.Share && !n.overrideFor(RankManager)
	c.Manage = c.Manage && !n.overrideFor(RankManager)
	return c
}

// LoadOwn returns a node the caller can read with their own access.
func (s *Service) LoadOwn(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		n, _, err := s.hostGet(ctx, a, m, rel)
		if err != nil {
			return nil, err
		}
		if !n.OwnCan(a).Read {
			return nil, ErrNotFound
		}
		return n, nil
	}
	n, err := s.listingNode(ctx, s.DB, a, id)
	if err != nil {
		return nil, err
	}
	if n.overrideFor(RankViewer) {
		return nil, ErrNotFound
	}
	return n, nil
}

// ChildNamed finds an item in a folder by name, ignoring case and Unicode
// normalisation: macOS sends names decomposed (NFD), browsers composed
// (NFC). Only what the caller can read with their own access is found.
func (s *Service) ChildNamed(ctx context.Context, a Actor, parent uuid.UUID, name string) (*Node, error) {
	if m, parentRel, ok := s.resolveHostNode(ctx, parent); ok {
		return s.hostChildNamed(ctx, a, m, parentRel, name)
	}
	ctx = s.WithGeneratedListing(ctx, a)
	var id uuid.UUID
	nfc := norm.NFC.String(name)
	err := s.DB.QueryRow(ctx, `SELECT id FROM nodes WHERE parent_id = $1 AND trashed_at IS NULL
		AND lower(name) IN (lower($2), lower($3)) ORDER BY name = $2 DESC LIMIT 1`, parent, nfc, norm.NFD.String(name)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		folder, err := s.LoadOwn(ctx, a, parent)
		if err != nil {
			return nil, err
		}
		n, ok, err := s.generatedNamed(ctx, s.DB, a, *folder, name)
		if err != nil {
			return nil, err
		}
		if !ok || !n.OwnCan(a).Read {
			return nil, ErrNotFound
		}
		return &n, nil
	}
	if err != nil {
		return nil, err
	}
	return s.LoadOwn(ctx, a, id)
}

// NamedNode is an item and the name it has in a listing.
type NamedNode struct {
	Name string
	Node *Node
}

// SharedView is "Shared with me" as a folder: the items shared directly
// with the caller, readable with their own access, each named uniquely
// (same names get " (1)", in name order so the names stay put).
func (s *Service) SharedView(ctx context.Context, a Actor) ([]NamedNode, error) {
	p, err := s.Shared(ctx, a)
	if err != nil {
		return nil, err
	}
	items := slices.Clone(p.Items)
	slices.SortFunc(items, func(x, y *Node) int {
		if c := strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return strings.Compare(x.ID.String(), y.ID.String())
	})
	used := map[string]bool{}
	out := []NamedNode{}
	for _, n := range items {
		if n.overrideFor(RankViewer) {
			continue
		}
		out = append(out, NamedNode{Name: uniqueName(used, n.Name), Node: n})
	}
	return out, nil
}

// SaveStream saves a request body as a new file in a folder, or as a new
// version of the file there with that name (in.Conflict "new_version";
// with in.BaseVersionID only while that is still the current version), or
// next to it under a free name (in.Conflict "rename"). The
// body streams to storage a part at a time, so its length need not be
// known (in.Size -1): Finder sends chunked bodies. A known size is checked
// against quotas before any byte is read, and the final size again before
// the file is published. Returns the node and whether it is new.
func (s *Service) SaveStream(ctx context.Context, a Actor, in UploadIn, body io.Reader) (*Node, bool, error) {
	return s.saveStream(ctx, a, in, body, nil)
}

// For a DAV MOVE onto a file, publish the destination and trash the source
// together. A source sealed while the bytes were streaming refuses both.
func (s *Service) saveStream(ctx context.Context, a Actor, in UploadIn, body io.Reader, trashSource *uuid.UUID) (*Node, bool, error) {
	name, err := ValidateName(norm.NFC.String(in.Name))
	if err != nil {
		return nil, false, err
	}
	if in.Size > MaxStreamSize {
		return nil, false, errStreamTooLarge()
	}
	parent, err := s.require(ctx, s.DB, a, in.ParentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, false, err
	}
	if parent.overrideFor(RankViewer) {
		return nil, false, ErrNotFound
	}
	if !parent.OwnCan(a).Upload {
		return nil, false, Forbidden(a)
	}
	mime, reserve := normMime(in.Mime), max(in.Size, 0)
	vid := newID()
	p := &pendingVersion{key: "objects/" + vid.String(), size: reserve, mime: mime}
	created, number := false, 1
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var eid uuid.UUID
		var kind string
		err := tx.QueryRow(ctx, `SELECT id, kind FROM nodes WHERE parent_id = $1 AND trashed_at IS NULL
			AND lower(name) IN (lower($2), lower($3)) ORDER BY name = $2 DESC LIMIT 1`, parent.ID, name, norm.NFD.String(name)).Scan(&eid, &kind)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if in.BaseVersionID != nil {
				return errf(ErrStale, "the file was deleted since you opened it; your copy was not saved")
			}
			p.nodeID, created = newID(), true
		case err != nil:
			return err
		case in.Conflict == "rename" && in.BaseVersionID == nil:
			// Keep both: the next free "name (n).ext".
			if name, err = freeName(ctx, tx, parent.ID, name); err != nil {
				return err
			}
			p.nodeID, created = newID(), true
		case in.Conflict != "new_version" || kind != "file":
			return errf(ErrConflict, "an item with that name already exists")
		default:
			if err := checkUnsealed(ctx, tx, eid, false); err != nil {
				return err
			}
			target, err := s.loadNode(ctx, tx, a, eid, false)
			if err != nil || target.ParentID == nil || *target.ParentID != parent.ID {
				return errf(ErrConflict, "an item with that name already exists")
			}
			if !target.OwnCan(a).Write {
				return Forbidden(a)
			}
			if err := s.guardManaged(ctx, tx, a, target, "replaced"); err != nil {
				return err
			}
			if err := s.guardProtected(ctx, tx, a, target, target.OwnCan(a)); err != nil {
				return err
			}
			if in.BaseVersionID != nil && (target.CurrentVersion == nil || target.CurrentVersion.ID != *in.BaseVersionID) {
				return errf(ErrStale, "the file changed since you opened it; your copy was not saved over it")
			}
			if err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM versions WHERE node_id = $1`, eid).Scan(&number); err != nil {
				return err
			}
			p.nodeID = eid
		}
		if err := s.checkQuota(ctx, tx, parent.ID, reserve); err != nil {
			return err
		}
		if created {
			if err := s.inheritWriteAllowed(ctx, tx, a, parent.ID, nil, nil); err != nil {
				return err
			}
			if err := s.insertNode(ctx, tx, a, p.nodeID, parent.ID, "file", name, mime); err != nil {
				if isUnique(err) {
					return errf(ErrConflict, "an item with that name already exists")
				}
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, status, created_by, immutable_object)
			VALUES ($1,$2,$3,$4,$5,$6,'pending',$7,true)`, vid, p.nodeID, number, p.key, reserve, mime, a.userID())
		return err
	})
	if err != nil {
		return nil, false, err
	}
	// Cleanup runs even when the client hangs up, which cancels ctx.
	drop := func() { _ = s.dropPending(context.WithoutCancel(ctx), vid, p) }
	sum := sha256.New()
	size, err := s.streamObject(ctx, vid, p.key, mime, in.Size, io.TeeReader(body, sum))
	if err != nil {
		drop()
		return nil, false, err
	}
	if a.User != nil && a.User.WritesPausedAt != nil {
		drop()
		return nil, false, Forbidden(a)
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	var emptyKey string
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, p.nodeID, false); err != nil {
			return err
		}
		if !created {
			// Checked again where the save commits: the database may have
			// become protected while the bytes streamed.
			target, err := s.loadNode(ctx, tx, a, p.nodeID, false)
			if err != nil {
				return err
			}
			if err := s.guardProtected(ctx, tx, a, target, target.OwnCan(a)); err != nil {
				return err
			}
			// The same bytes as the current version (a folder copied over
			// again, "Replace" in Explorer): keep it, make no new version.
			if trashSource == nil && target.CurrentVersion != nil && target.CurrentVersion.Size == size &&
				target.CurrentVersion.SHA256 != nil && *target.CurrentVersion.SHA256 == digest {
				return errSameBytes
			}
		}
		if size != reserve {
			if err := s.checkQuota(ctx, tx, parent.ID, size-reserve); err != nil {
				return err
			}
		}
		// The checksum is known now; the worker keeps it (and checks it).
		tag, err := tx.Exec(ctx, `UPDATE versions SET status = 'ready', ready_at = now(), upload_id = NULL, size = $2, sha256 = $3
			WHERE id = $1 AND status = 'pending'`, vid, size, digest)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errf(ErrGone, "the save was cancelled")
		}
		if err := s.dbHeadReplaced(ctx, tx, a, p.nodeID, vid, "webdav"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = $2, size = $3, mime = $4, updated_at = now() WHERE id = $1`,
			p.nodeID, vid, size, mime); err != nil {
			return err
		}
		typ := "file.created"
		data := map[string]any{"name": name, "parent_id": parent.ID, "version_id": vid, "size": size, "mime": mime}
		if !created {
			typ = "file.updated"
			var empty uuid.UUID
			err := tx.QueryRow(ctx, `SELECT v.id FROM versions v WHERE v.node_id = $1 AND v.id <> $2 AND v.status = 'ready'
				AND v.size = 0 AND v.created_by = $3 AND v.created_at > now() - make_interval(secs => $4) AND NOT drive_held($1)
				AND NOT EXISTS (SELECT 1 FROM versions o WHERE o.node_id = $1 AND o.id NOT IN (v.id, $2))
				AND NOT EXISTS (SELECT 1 FROM folder_policies fp JOIN node_paths np ON np.ancestor_id = fp.node_id
					WHERE np.descendant_id = $1 AND fp.retention_days IS NOT NULL)`,
				p.nodeID, vid, a.userID(), placeholderAge.Seconds()).Scan(&empty)
			if err == nil {
				if err := tx.QueryRow(ctx, `DELETE FROM versions WHERE id = $1 RETURNING object_key`, empty).Scan(&emptyKey); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE versions SET number = 1 WHERE id = $1`, vid); err != nil {
					return err
				}
				typ, number = "file.created", 1
				data["replaced_empty_version"] = empty
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if trashSource != nil {
			if err := s.trashTx(ctx, tx, a, *trashSource); err != nil {
				return err
			}
		}
		data["version"] = number
		if err := s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &p.nodeID, Data: data}); err != nil {
			return err
		}
		return enqueue(ctx, tx, "extract", map[string]any{"version_id": vid})
	})
	if errors.Is(err, errSameBytes) {
		drop()
		n, err := s.loadNode(ctx, s.DB, a, p.nodeID, false)
		return n, false, err
	}
	if err != nil {
		drop()
		return nil, false, err
	}
	if emptyKey != "" {
		if err := s.Blob.Delete(ctx, emptyKey); err != nil {
			s.Log.Warn("delete replaced empty object", "err", err)
		}
	}
	n, err := s.loadNode(ctx, s.DB, a, p.nodeID, false)
	return n, created, err
}

// A streamed save holds one part in memory, so parts are capped and only
// streamSlots saves stream at once per process: about 200 MiB at most,
// whatever sizes clients claim. That still allows ~330 GB per file.
const (
	maxStreamPart = 32 << 20
	MaxStreamSize = int64(maxStreamPart) * maxParts
)

var streamSlots = make(chan struct{}, 4)

func errStreamTooLarge() error {
	return errf(ErrInvalid, "the file is too large to save through WebDAV; upload it in the web app")
}

// streamPartSize is the size of part i (from 1) of a streamed save: what
// the expected size needs, else growing after 1,000 parts so that a body
// of unknown length can reach ~300 GB within S3's 10,000 parts.
func streamPartSize(expected int64, i int32) int64 {
	grown := int64(minPartSize) << min((i-1)/1000, 1)
	if expected > 0 {
		grown = max(PartSizeFor(expected), grown)
	}
	return min(grown, maxStreamPart)
}

// fill reads up to n bytes of body into buf (reusing its storage), growing
// it only as bytes arrive so a small file never costs a whole part. The
// error is io.EOF when body ended first.
func fill(buf []byte, body io.Reader, n int64) ([]byte, error) {
	buf = buf[:0]
	for int64(len(buf)) < n {
		if len(buf) == cap(buf) {
			grown := make([]byte, len(buf), min(n, max(2*int64(cap(buf)), 1<<20)))
			copy(grown, buf)
			buf = grown
		}
		m, err := body.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+m]
		if err != nil {
			return buf, err
		}
	}
	return buf, nil
}

// streamObject copies body to storage at key: one PUT when it fits in a
// part, else a multipart upload whose parts are sent as they fill. Only
// one part is ever held in memory. Returns the length.
func (s *Service) streamObject(ctx context.Context, vid uuid.UUID, key, mime string, expected int64, body io.Reader) (int64, error) {
	select {
	case streamSlots <- struct{}{}:
		defer func() { <-streamSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	// Recorded so the reaper aborts it should this process die mid-way.
	return s.streamTo(ctx, key, mime, expected, body, func(uploadID string) error {
		_, err := s.DB.Exec(ctx, `UPDATE versions SET upload_id = $2 WHERE id = $1`, vid, uploadID)
		return err
	})
}

// streamTo is streamObject's copy, for a caller holding a slot: started
// records a multipart upload's id before any part is sent; the upload is
// aborted when anything fails.
func (s *Service) streamTo(ctx context.Context, key, mime string, expected int64, body io.Reader, started func(uploadID string) error) (int64, error) {
	buf, err := fill(nil, body, streamPartSize(expected, 1))
	if errors.Is(err, io.EOF) {
		return int64(len(buf)), s.Blob.PutSmall(ctx, key, mime, buf)
	}
	if err != nil {
		return 0, err
	}
	uploadID, err := s.Blob.CreateMultipart(ctx, key, mime)
	if err != nil {
		return 0, fmt.Errorf("start multipart: %w", err)
	}
	fail := func(err error) (int64, error) {
		_ = s.Blob.AbortMultipart(context.WithoutCancel(ctx), key, uploadID)
		return 0, err
	}
	if err := started(uploadID); err != nil {
		return fail(err)
	}
	var (
		parts []blob.Part
		total int64
		last  bool
	)
	for number := int32(1); ; number++ {
		etag, err := s.Blob.UploadPart(ctx, key, uploadID, number, buf)
		if err != nil {
			return fail(err)
		}
		parts = append(parts, blob.Part{Number: number, ETag: etag})
		total += int64(len(buf))
		if last {
			break
		}
		buf, err = fill(buf, body, streamPartSize(expected, number+1))
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				break // ended on a part boundary
			}
			last = true
		} else if err != nil {
			return fail(err)
		}
		if number+1 > maxParts {
			return fail(errStreamTooLarge())
		}
	}
	if err := s.Blob.CompleteMultipart(ctx, key, uploadID, parts); err != nil {
		return fail(err)
	}
	return total, nil
}

// TransferDAVFile copies a file's current bytes into a folder (WebDAV COPY, and a
// MOVE over an existing file): as a new file, or with overwrite as a new
// version of the file with that name there.
func (s *Service) TransferDAVFile(ctx context.Context, a Actor, id, parentID uuid.UUID, name string, overwrite, move bool) (*Node, bool, error) {
	n, err := s.LoadOwn(ctx, a, id)
	if err != nil {
		return nil, false, err
	}
	if n.Generated != nil {
		return nil, false, ErrGeneratedTransfer
	}
	v, err := s.pickVersion(ctx, n, "")
	if err != nil {
		return nil, false, err
	}
	if err := s.readableOriginal(ctx, a, n.ID, v.key); err != nil {
		return nil, false, err
	}
	body, err := s.Blob.Open(ctx, v.key)
	if err != nil {
		return nil, false, err
	}
	defer body.Close()
	conflict := "fail"
	if overwrite {
		conflict = "new_version"
	}
	var trashSource *uuid.UUID
	if move {
		trashSource = &id
	}
	return s.saveStream(ctx, a, UploadIn{ParentID: parentID, Name: name, Size: v.size, Mime: v.mime, Conflict: conflict}, body, trashSource)
}

// ---- Locks ----

// DAVLock is a WebDAV write lock. Locks live in the database, so every API
// replica sees them.
type DAVLock struct {
	Token     uuid.UUID
	NodeID    uuid.UUID
	UserID    uuid.UUID
	UserName  string
	Exclusive bool
	Deep      bool // Depth: infinity: covers everything inside a folder
	Owner     string
	ExpiresAt time.Time
}

const lockSelect = `SELECT l.token, l.node_id, l.user_id, u.name, l.exclusive, l.deep, l.owner, l.expires_at
	FROM dav_locks l JOIN users u ON u.id = l.user_id `

func scanLocks(rows pgx.Rows) ([]DAVLock, error) {
	defer rows.Close()
	out := []DAVLock{}
	for rows.Next() {
		var l DAVLock
		if err := rows.Scan(&l.Token, &l.NodeID, &l.UserID, &l.UserName, &l.Exclusive, &l.Deep, &l.Owner, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// otherLock returns someone else's live lock covering id: on it, on a
// folder above it with Depth infinity, or (subtree) on anything inside it.
// With sharedOK only exclusive locks count. Nobody's own locks get in their
// way, whichever of their computers took them.
func otherLock(ctx context.Context, q querier, a Actor, id uuid.UUID, subtree, sharedOK bool) (*DAVLock, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	rows, err := q.Query(ctx, lockSelect+`WHERE l.expires_at > now() AND l.user_id <> $2 AND (NOT $4 OR l.exclusive) AND (
			l.node_id = $1
			OR (l.deep AND l.node_id IN (SELECT ancestor_id FROM node_paths WHERE descendant_id = $1))
			OR ($3 AND l.node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $1)))
		LIMIT 1`, id, a.User.ID, subtree, sharedOK)
	if err != nil {
		return nil, err
	}
	ls, err := scanLocks(rows)
	if err != nil || len(ls) == 0 {
		return nil, err
	}
	return &ls[0], nil
}

func lockedBy(l *DAVLock) error {
	return errf(ErrLocked, fmt.Sprintf("%s has this open in another app (WebDAV lock); try again when they're done", l.UserName))
}

// CheckDAVLocks refuses changing id (with subtree, anything inside it too)
// while someone else holds a WebDAV lock on it.
func (s *Service) CheckDAVLocks(ctx context.Context, a Actor, id uuid.UUID, subtree bool) error {
	l, err := otherLock(ctx, s.DB, a, id, subtree, false)
	if err != nil {
		return err
	}
	if l != nil {
		return lockedBy(l)
	}
	return nil
}

func lockTTL(ttl time.Duration) time.Duration {
	return min(max(ttl, time.Minute), maxLockTTL)
}

// LockDAV locks a node for the caller. A lock someone else holds on it, on
// a folder above it with Depth infinity, or (deep) on anything inside it
// conflicts; shared locks only conflict with exclusive ones.
func (s *Service) LockDAV(ctx context.Context, a Actor, id uuid.UUID, exclusive, deep bool, owner string, ttl time.Duration) (*DAVLock, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	l := &DAVLock{Token: newID(), NodeID: id, UserID: a.User.ID, UserName: a.User.Name, Exclusive: exclusive, Deep: deep, Owner: clean(owner, 256)}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		// One LOCK at a time, so two can't both find the item free.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('drive-dav-lock', 0))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM dav_locks WHERE expires_at < now()`); err != nil {
			return err
		}
		other, err := otherLock(ctx, tx, a, id, deep, !exclusive)
		if err != nil {
			return err
		}
		if other != nil {
			return lockedBy(other)
		}
		return tx.QueryRow(ctx, `INSERT INTO dav_locks (token, node_id, user_id, exclusive, deep, owner, expires_at)
			VALUES ($1,$2,$3,$4,$5,$6, now() + make_interval(secs => $7)) RETURNING expires_at`,
			l.Token, id, a.User.ID, exclusive, deep, l.Owner, lockTTL(ttl).Seconds()).Scan(&l.ExpiresAt)
	})
	if err != nil {
		return nil, err
	}
	return l, nil
}

// RefreshDAVLock extends one of the caller's live locks.
func (s *Service) RefreshDAVLock(ctx context.Context, a Actor, token uuid.UUID, ttl time.Duration) (*DAVLock, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	var lock *DAVLock
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT node_id FROM dav_locks WHERE token = $1 AND user_id = $2`, token, a.User.ID).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH l AS (UPDATE dav_locks SET expires_at = now() + make_interval(secs => $3)
			WHERE token = $1 AND user_id = $2 AND expires_at > now() RETURNING *)
			SELECT l.token, l.node_id, l.user_id, u.name, l.exclusive, l.deep, l.owner, l.expires_at FROM l JOIN users u ON u.id = l.user_id`,
			token, a.User.ID, lockTTL(ttl).Seconds())
		if err != nil {
			return err
		}
		ls, err := scanLocks(rows)
		if err != nil {
			return err
		}
		if len(ls) == 0 {
			return ErrNotFound
		}
		lock = &ls[0]
		return nil
	})
	return lock, err
}

// UnlockDAV releases one of the caller's locks, wherever the item is now.
func (s *Service) UnlockDAV(ctx context.Context, a Actor, token uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM dav_locks WHERE token = $1 AND user_id = $2`, token, a.User.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DAVLocksOn returns the live locks held directly on these nodes.
func (s *Service) DAVLocksOn(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]DAVLock, error) {
	out := map[uuid.UUID][]DAVLock{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, lockSelect+`WHERE l.node_id = ANY($1) AND l.expires_at > now() ORDER BY l.created_at`, ids)
	if err != nil {
		return nil, err
	}
	ls, err := scanLocks(rows)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		out[l.NodeID] = append(out[l.NodeID], l)
	}
	return out, nil
}

// CheckTrash reports whether Trash(id) would be refused, changing nothing.
// A WebDAV MOVE asks before it writes anything, so that a refusal leaves
// both names as they were.
func (s *Service) CheckTrash(ctx context.Context, a Actor, id uuid.UUID) error {
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Delete })
	if err != nil {
		return err
	}
	if err := checkUnsealedTree(ctx, s.DB, a, id); err != nil {
		return err
	}
	if err := checkHold(ctx, s.DB, id, true, "moved to the trash"); err != nil {
		return err
	}
	if err := s.guardTree(ctx, s.DB, a, id, n.Name, "moved to the trash", false); err != nil {
		return err
	}
	return s.guardTreesBelow(ctx, s.DB, a, n, false)
}

// CheckMove reports whether a legal hold, a protected tag the folder
// carries (tags_inherit.go) or a managed folder (managed_tree.go) forbids
// the caller moving id into folder to, changing nothing.
func (s *Service) CheckMove(ctx context.Context, a Actor, id, to uuid.UUID) error {
	if err := checkUnsealed(ctx, s.DB, id, false); err != nil {
		return err
	}
	if err := checkUnsealed(ctx, s.DB, to, false); err != nil {
		return err
	}
	if err := checkHoldMove(ctx, s.DB, id, to); err != nil {
		return err
	}
	var name string
	if err := s.DB.QueryRow(ctx, `SELECT name FROM nodes WHERE id = $1`, id).Scan(&name); err != nil {
		return err
	}
	if err := s.guardTreeMove(ctx, s.DB, a, id, name, to, false); err != nil {
		return err
	}
	return s.inheritWriteAllowed(ctx, s.DB, a, to, &id, nil)
}
