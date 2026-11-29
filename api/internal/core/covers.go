package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CoverMaxBytes caps an uploaded cover. The web app scales images down to
// 1024 px before sending, so real covers are a few hundred KB.
const CoverMaxBytes = 8 << 20

// coverTypes are the formats a cover may be, judged by its bytes, not the
// Content-Type the client claims. SVG is out: it can carry script.
var coverTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}

func coverKey(folder, cover uuid.UUID) string {
	return "covers/" + folder.String() + "/" + cover.String()
}

// coverFolder loads a folder whose cover the caller may change (editors, and
// contributors on folders they made — the same rule as renaming).
func (s *Service) coverFolder(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "only folders have covers")
	}
	if !n.Can.Write {
		return nil, ErrForbidden
	}
	if err := checkUnsealed(ctx, s.DB, id, false); err != nil {
		return nil, err
	}
	return n, nil
}

// SetCover stores an uploaded image as the folder's cover.
func (s *Service) SetCover(ctx context.Context, a Actor, id uuid.UUID, body []byte) (*Node, error) {
	n, err := s.coverFolder(ctx, a, id)
	if err != nil {
		return nil, err
	}
	return s.putCover(ctx, a, n, body, nil)
}

// SetCoverFrom uses an image file's thumbnail as the folder's cover. The
// bytes are copied, so the cover stays if the file moves, changes or goes;
// and the caller needs their own access to the file, because the cover will
// be seen by everyone who can see the folder.
func (s *Service) SetCoverFrom(ctx context.Context, a Actor, id, fileID uuid.UUID) (*Node, error) {
	n, err := s.coverFolder(ctx, a, id)
	if err != nil {
		return nil, err
	}
	f, err := s.loadNode(ctx, s.DB, a, fileID, false)
	if err != nil {
		return nil, err
	}
	if f.Kind == "shortcut" && f.Target != nil {
		f = f.Target
	}
	if f.overrideFor(RankViewer) {
		return nil, ErrNotFound
	}
	if f.Kind != "file" || !f.Thumbnail {
		return nil, errf(ErrInvalid, "that file has no picture to use yet")
	}
	var key string
	if err := s.DB.QueryRow(ctx, `SELECT object_key FROM derivatives WHERE version_id = $1 AND kind = 'thumbnail'`,
		f.CurrentVersion.ID).Scan(&key); err != nil {
		return nil, errf(ErrInvalid, "that file has no picture to use yet")
	}
	r, err := s.Blob.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	body, err := io.ReadAll(io.LimitReader(r, CoverMaxBytes+1))
	if err != nil {
		return nil, err
	}
	return s.putCover(ctx, a, n, body, &f.ID)
}

func (s *Service) putCover(ctx context.Context, a Actor, n *Node, body []byte, from *uuid.UUID) (*Node, error) {
	if len(body) == 0 {
		return nil, errf(ErrInvalid, "the image is empty")
	}
	if len(body) > CoverMaxBytes {
		return nil, errf(ErrInvalid, fmt.Sprintf("a cover can be at most %d MB", CoverMaxBytes>>20))
	}
	mime := http.DetectContentType(body)
	if !coverTypes[mime] {
		return nil, errf(ErrInvalid, "a cover must be a JPEG, PNG, WebP or GIF image")
	}
	cover := newID()
	if err := s.Blob.PutSmall(ctx, coverKey(n.ID, cover), mime, body); err != nil {
		return nil, err
	}
	data := map[string]any{"cover_id": cover}
	if from != nil {
		data["from_id"] = *from
	}
	var old *uuid.UUID
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, n.ID, false); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT cover_id FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, n.ID).Scan(&old); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET cover_id = $2, cover_mime = $3, updated_at = now() WHERE id = $1`, n.ID, cover, mime); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "folder.cover_set", NodeID: &n.ID, Data: data, Override: n.overrideFor(RankEditor)})
	})
	if err != nil {
		_ = s.Blob.Delete(ctx, coverKey(n.ID, cover))
		return nil, err
	}
	s.dropCover(ctx, n.ID, old)
	return s.loadTagged(ctx, a, n.ID)
}

// RemoveCover goes back to the automatic preview.
func (s *Service) RemoveCover(ctx context.Context, a Actor, id uuid.UUID) error {
	n, err := s.coverFolder(ctx, a, id)
	if err != nil {
		return err
	}
	var old *uuid.UUID
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT cover_id FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&old); err != nil {
			return err
		}
		if old == nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET cover_id = NULL, cover_mime = NULL, updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "folder.cover_removed", NodeID: &id, Override: n.overrideFor(RankEditor)})
	})
	if err != nil {
		return err
	}
	s.dropCover(ctx, id, old)
	return nil
}

func (s *Service) dropCover(ctx context.Context, folder uuid.UUID, cover *uuid.UUID) {
	if cover == nil {
		return
	}
	if err := s.Blob.Delete(ctx, coverKey(folder, *cover)); err != nil {
		s.Log.Warn("delete old cover", "err", err)
	}
}

// CoverURL signs a short-lived URL for a folder's cover. Anyone who can see
// the folder can see its cover.
func (s *Service) CoverURL(ctx context.Context, a Actor, id uuid.UUID) (string, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return "", err
	}
	var mime *string
	if err := s.DB.QueryRow(ctx, `SELECT cover_mime FROM nodes WHERE id = $1`, id).Scan(&mime); err != nil {
		return "", err
	}
	if n.CoverID == nil || mime == nil {
		return "", ErrNotFound
	}
	return s.Blob.PresignGet(ctx, coverKey(id, *n.CoverID), "cover", *mime, "inline", time.Hour)
}

// SetAutoThumbnail turns a folder's thumbnail.png fallback on or off: whether
// a thumbnail.png inside it stands in for its cover and for its files'
// missing previews. Same right as changing the cover.
func (s *Service) SetAutoThumbnail(ctx context.Context, a Actor, id uuid.UUID, enabled bool) (*Node, error) {
	n, err := s.coverFolder(ctx, a, id)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE nodes SET auto_thumbnail = $2, updated_at = now() WHERE id = $1 AND auto_thumbnail <> $2`, id, enabled)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "folder.auto_thumbnail_set", NodeID: &id, Data: map[string]any{"enabled": enabled},
			Override: n.overrideFor(RankEditor)})
	})
	if err != nil {
		return nil, err
	}
	out, _, err := s.Get(ctx, a, id)
	return out, err
}
