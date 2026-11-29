package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
)

// Write-backs through the JSON API (docs/api.md, "Write-backs"): creating a
// folder in, renaming within, trashing from, and uploading into a generated
// folder. Each returns handled=false when the id isn't a generated entry
// whose binding takes the write; the caller then refuses as before.

// generatedChild is the generated entry named name inside the generated
// folder parent, if any.
func (s *Service) generatedChild(ctx context.Context, a Actor, parent *Node, name string) (*Node, error) {
	n, ok, err := s.findGeneratedNamed(ctx, s.DB, a, *parent, name)
	if err != nil || !ok {
		return nil, err
	}
	return &n, nil
}

// apiTarget: the target for name inside the generated folder parentID (or,
// with name "", the generated entry id itself).
func (s *Service) apiTarget(ctx context.Context, a Actor, id uuid.UUID, name string) (*Node, *WriteBackTarget, error) {
	// Any failure here leaves the request to the code that answered it
	// before write-backs, which reports it exactly as it always has.
	n, found, err := s.loadGenerated(ctx, s.DB, a, id)
	if err != nil || !found {
		return nil, nil, nil
	}
	// A refusing rule (every rule before write-backs) costs one lookup and
	// does nothing else.
	if refuse, err := s.refusesWriteBack(ctx, n.Generated.BindingID); err != nil || refuse {
		return nil, nil, nil
	}
	if name == "" {
		t, err := s.WriteBackTo(ctx, a, &n, "")
		return &n, t, err
	}
	if n.Kind != "folder" {
		return nil, nil, nil
	}
	name = norm.NFC.String(name)
	if c, err := s.generatedChild(ctx, a, &n, name); err != nil {
		return nil, nil, err
	} else if c != nil {
		t, err := s.WriteBackTo(ctx, a, c, "")
		return c, t, err
	}
	t, err := s.WriteBackTo(ctx, a, &n, name)
	return &n, t, err
}

// WriteBackMkdir is POST /nodes/{parent}/folders into a generated folder.
func (s *Service) WriteBackMkdir(ctx context.Context, a Actor, parent uuid.UUID, name string) (*WriteBackOutcome, error) {
	if _, err := ValidateName(name); err != nil {
		return nil, nil
	}
	_, t, err := s.apiTarget(ctx, a, parent, name)
	if err != nil || t == nil || t.Exists || t.Temp {
		return nil, err
	}
	out, err := s.RecordWriteBack(ctx, a, t, WriteBackWrite{Op: "mkdir", Surface: "api"})
	if err != nil {
		return nil, err
	}
	return &out, WriteBackResult(out)
}

// WriteBackDelete is DELETE /nodes/{id} of a generated file or sub-folder.
func (s *Service) WriteBackDelete(ctx context.Context, a Actor, id uuid.UUID) (*WriteBackOutcome, error) {
	_, t, err := s.apiTarget(ctx, a, id, "")
	if err != nil || t == nil {
		return nil, err
	}
	out, err := s.RecordWriteBack(ctx, a, t, WriteBackWrite{Op: "delete", Surface: "api"})
	if err != nil {
		return nil, err
	}
	return &out, WriteBackResult(out)
}

// WriteBackMove is PATCH /nodes/{id} renaming a generated entry, or moving
// it to another folder inside the same generated folder. Anything else
// (other fields, a destination outside) is refused as before.
func (s *Service) WriteBackMove(ctx context.Context, a Actor, id uuid.UUID, in UpdateIn) (*WriteBackOutcome, error) {
	if in.Name == nil && in.ParentID == nil {
		return nil, nil
	}
	probe := in
	probe.Name, probe.ParentID, probe.Force = nil, nil, false
	if probe != (UpdateIn{}) {
		return nil, nil
	}
	n, t, err := s.apiTarget(ctx, a, id, "")
	if err != nil || t == nil {
		return nil, err
	}
	parent := *n.ParentID
	if in.ParentID != nil {
		parent = *in.ParentID
	}
	name := n.Name
	if in.Name != nil {
		name = *in.Name
	}
	if _, err := ValidateName(name); err != nil {
		return nil, nil
	}
	var dst *WriteBackTarget
	if parent == t.ItemID {
		return nil, nil // out of the generated folder
	}
	_, dst, err = s.apiTarget(ctx, a, parent, name)
	if err != nil || dst == nil || dst.Temp || !t.SameFolder(dst) {
		return nil, err
	}
	if strings.EqualFold(dst.Path, t.Path) && dst.Path == t.Path {
		out := WriteBackOutcome{Mode: t.Mode}
		return &out, nil
	}
	if dst.Exists && !strings.EqualFold(dst.Path, t.Path) {
		return nil, errf(ErrConflict, "an item with that name already exists")
	}
	out, err := s.RecordWriteBack(ctx, a, t, WriteBackWrite{Op: "move", Destination: dst.Path, Surface: "api"})
	if err != nil {
		return nil, err
	}
	return &out, WriteBackResult(out)
}

// startWriteBackUpload is StartUpload into a generated folder whose binding
// takes the write: a signal is recorded and refused, a capture gets a
// ticket whose bytes go to the holding area. handled=false otherwise.
func (s *Service) startWriteBackUpload(ctx context.Context, a Actor, in UploadIn) (*UploadTicket, bool, error) {
	if in.Size <= 0 {
		return nil, false, nil // an empty file is never recorded: refused as before
	}
	n, t, err := s.apiTarget(ctx, a, in.ParentID, in.Name)
	if err != nil || t == nil || t.Temp || t.Dir {
		return nil, false, err
	}
	if t.Exists && in.Conflict != "new_version" && in.Conflict != "rename" {
		return nil, true, errf(ErrConflict, "an item with that name already exists")
	}
	surface := UploadSurface(a)
	if t.Mode == WriteBackSignal {
		out, err := s.RecordWriteBack(ctx, a, t, WriteBackWrite{Op: "put", Surface: surface, Size: in.Size, Mime: in.Mime})
		if err != nil {
			return nil, true, err
		}
		return nil, true, WriteBackResult(out)
	}
	limit := min(t.policy.MaxBytes, maxWriteBackUpload)
	if in.Size > limit {
		return nil, true, tooLargeForWriteBack(limit)
	}
	// The ticket's bytes count against the rule's quota and the writer's
	// in-flight limit until it completes, is cancelled, or its URL expires.
	mime := normMime(in.Mime)
	id, key, err := s.reserveWriteBack(ctx, a, t, "upload", surface, mime, in.Size, heldUploadAge)
	if err != nil {
		return nil, true, err
	}
	url, err := s.Blob.PresignPut(ctx, key, mime, in.Size, uploadURLTTL)
	if err != nil {
		_ = s.dropHeld(ctx, &id)
		return nil, true, err
	}
	name := pathBase(t.Path)
	if n != nil && t.Exists {
		name = n.Name
	}
	pending := WriteBackOutcome{Mode: t.Mode, State: "uploading"}
	return &UploadTicket{UploadID: id, NodeID: t.GeneratedID(), VersionID: id, Method: "single", URL: url,
		Headers: map[string]string{"Content-Type": mime, "If-None-Match": "*"}, Name: name,
		ExpiresAt: time.Now().Add(heldUploadAge).UTC(), WriteBack: &pending, objectKey: key}, true, nil
}

// WriteBackUpload is a completed upload into a generated folder: what was
// recorded, and the entry it was written to.
type WriteBackUpload struct {
	Outcome WriteBackOutcome
	NodeID  uuid.UUID // the generated id of the path written
	Name    string
	Parent  uuid.UUID
	Size    int64
	Mime    string
}

// CompleteWriteBackUpload finishes an upload ticket from a write-back:
// nil when id isn't one of this actor's. A completion repeated after its
// event was recorded returns that event.
func (s *Service) CompleteWriteBackUpload(ctx context.Context, a Actor, id uuid.UUID) (*WriteBackUpload, error) {
	if a.User == nil || a.LinkID != nil {
		return nil, nil
	}
	var bindingID, itemID uuid.UUID
	var folder, rel, mime, key string
	var size int64
	var live bool
	err := s.DB.QueryRow(ctx, `SELECT binding_id, item_id, folder_name, path, coalesce(mime,''), object_key, size, expires_at > now()
		FROM transform_writeback_held WHERE id = $1 AND actor_id = $2 AND kind = 'upload' AND binding_id IS NOT NULL`, id, a.User.ID).
		Scan(&bindingID, &itemID, &folder, &rel, &mime, &key, &size, &live)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.completedWriteBackUpload(ctx, a, id)
	}
	if err != nil {
		return nil, err
	}
	if !live {
		// Its room was given back when its URL expired.
		_ = s.dropHeld(ctx, &id)
		return nil, errf(ErrGone, "the write-back expired before it finished; send it again")
	}
	up := &WriteBackUpload{NodeID: generatedID(itemID, bindingID, folder+"/"+rel), Name: pathBase(rel),
		Parent: generatedID(itemID, bindingID, parentPath(folder, rel)), Size: size, Mime: mime}
	// Checked again now: access, policy and path may have changed since the
	// ticket was given.
	t, err := s.writeBackPathTarget(ctx, a, bindingID, itemID, folder, rel)
	if err != nil {
		return nil, err
	}
	if t == nil || t.Mode != WriteBackCapture {
		_ = s.dropHeld(ctx, &id)
		return nil, errf(ErrForbidden, "generated items are read-only")
	}
	got, err := s.Blob.Size(ctx, key)
	if err != nil {
		return nil, errf(ErrInvalid, "the file hasn't been uploaded yet")
	}
	if got != size {
		return nil, errf(ErrInvalid, "uploaded a different number of bytes than announced")
	}
	sum, err := s.hashObject(ctx, key)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE transform_writeback_held SET sha256 = $2 WHERE id = $1`, id, sum); err != nil {
		return nil, err
	}
	up.Outcome, err = s.recordWriteBack(ctx, a, t, WriteBackWrite{Op: "put", Surface: UploadSurface(a), Size: size, SHA256: sum,
		Mime: mime, held: &id, eventID: &id})
	return up, err
}

func (s *Service) completedWriteBackUpload(ctx context.Context, a Actor, id uuid.UUID) (*WriteBackUpload, error) {
	var bindingID *uuid.UUID
	var itemID uuid.UUID
	var folder, rel, mime, state string
	var size *int64
	err := s.DB.QueryRow(ctx, `SELECT binding_id, item_id, folder_name, path, coalesce(mime,''), size, state FROM transform_writebacks
		WHERE id = $1 AND actor_id = $2 AND surface IN ('upload','mount')`, id, a.User.ID).
		Scan(&bindingID, &itemID, &folder, &rel, &mime, &size, &state)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && bindingID == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	up := &WriteBackUpload{NodeID: generatedID(itemID, *bindingID, folder+"/"+rel), Name: pathBase(rel),
		Parent: generatedID(itemID, *bindingID, parentPath(folder, rel)), Mime: mime,
		Outcome: WriteBackOutcome{ID: &id, Mode: WriteBackCapture, Recorded: true, State: state}}
	if size != nil {
		up.Size = *size
	}
	return up, nil
}

func parentPath(folder, rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return folder + "/" + rel[:i]
	}
	return folder
}

// writeBackPathTarget resolves a recorded path again for actor a.
func (s *Service) writeBackPathTarget(ctx context.Context, a Actor, bindingID, itemID uuid.UUID, folder, rel string) (*WriteBackTarget, error) {
	fid := generatedID(itemID, bindingID, folder)
	n, found, err := s.loadGenerated(ctx, s.DB, a, fid)
	if err != nil || !found {
		return nil, err
	}
	parts := strings.Split(rel, "/")
	cur := &n
	for i, name := range parts {
		c, err := s.generatedChild(ctx, a, cur, name)
		if err != nil {
			return nil, err
		}
		if c == nil {
			return s.WriteBackTo(ctx, a, cur, strings.Join(parts[i:], "/"))
		}
		if i == len(parts)-1 {
			return s.WriteBackTo(ctx, a, c, "")
		}
		if c.Kind != "folder" {
			return nil, nil
		}
		cur = c
	}
	return nil, nil
}

func (s *Service) hashObject(ctx context.Context, key string) (string, error) {
	r, err := s.Blob.Open(ctx, key)
	if err != nil {
		return "", err
	}
	defer r.Close()
	return sha256Hex(r)
}

// abortWriteBackUpload drops an unfinished write-back upload of this actor's;
// false when id isn't one.
func (s *Service) abortWriteBackUpload(ctx context.Context, a Actor, id uuid.UUID) (bool, error) {
	if a.User == nil {
		return false, nil
	}
	var mine bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transform_writeback_held WHERE id = $1 AND actor_id = $2 AND kind = 'upload')`,
		id, a.User.ID).Scan(&mine); err != nil || !mine {
		return false, err
	}
	return true, s.dropHeld(ctx, &id)
}

func sha256Hex(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Service) refusesWriteBack(ctx context.Context, binding uuid.UUID) (bool, error) {
	var mode *string
	err := s.DB.QueryRow(ctx, `SELECT write_back->>'mode' FROM transform_bindings WHERE id = $1`, binding).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	return err == nil && (mode == nil || *mode == WriteBackRefuse), err
}
