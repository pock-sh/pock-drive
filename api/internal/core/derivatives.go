package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The worker's derivatives besides the thumbnail: "preview" (a web-viewable
// image for HEIC, camera raw, TIFF, DXF/DWG and point clouds), "page-N" (PDF
// page thumbnails), "metadata" (JSON: page count, EXIF, layers, storeys,
// point count, ...) and "model" (a GLB the browser's 3D viewer opens, for USD
// and Revit families), "frame-S" (a video shot's still, the shot starting S
// seconds in; search passages point at it with locator.frame). Images are
// image/webp.

// ErrPending means the derivative has been asked for and the worker is on it.
var ErrPending = errors.New("pending")

const (
	// pagesPerJob matches the worker's DRIVE_WORKER_PREVIEW_PAGES default: it
	// draws the first block at upload and later blocks when someone asks.
	pagesPerJob = 24
	maxMetadata = 1 << 20
)

type Derivative struct {
	Kind string `json:"kind"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

type Derivatives struct {
	VersionID uuid.UUID       `json:"version_id"`
	Items     []Derivative    `json:"items"`    // thumbnail, preview, metadata
	Pages     []int           `json:"pages"`    // PDF pages that have a page-N thumbnail
	Frames    []int           `json:"frames"`   // video shots (start second) that have a frame-S still
	Metadata  json.RawMessage `json:"metadata"` // the metadata document inline, or null
}

func pageNumber(kind string) (int, bool) {
	rest, ok := strings.CutPrefix(kind, "page-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0 && strconv.Itoa(n) == rest
}

// frameSecond is S of a "frame-S" kind (a video shot's still).
func frameSecond(kind string) (int, bool) {
	rest, ok := strings.CutPrefix(kind, "frame-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == rest
}

func derivativeKind(kind string) bool {
	switch kind {
	case "thumbnail", "preview", "metadata", "model", "poster":
		return true
	}
	if _, ok := frameSecond(kind); ok {
		return true
	}
	_, ok := pageNumber(kind)
	return ok
}

// Derivatives lists what the worker made for a file version (current unless
// version is given), with the metadata document inlined.
func (s *Service) Derivatives(ctx context.Context, a Actor, id uuid.UUID, version string) (*Derivatives, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return nil, err
	}
	// Someone is looking: its deferred or unprocessed work moves up (deferred.go).
	s.viewed(ctx, a, v.id)
	rows, err := s.DB.Query(ctx, `SELECT kind, object_key, mime, size FROM derivatives WHERE version_id = $1 ORDER BY kind`, v.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &Derivatives{VersionID: v.id, Items: []Derivative{}, Pages: []int{}, Frames: []int{}, Metadata: json.RawMessage("null")}
	var metaKey string
	for rows.Next() {
		var d Derivative
		var key string
		if err := rows.Scan(&d.Kind, &key, &d.Mime, &d.Size); err != nil {
			return nil, err
		}
		if p, ok := pageNumber(d.Kind); ok {
			out.Pages = append(out.Pages, p)
			continue
		}
		if f, ok := frameSecond(d.Kind); ok {
			out.Frames = append(out.Frames, f)
			continue
		}
		if d.Kind == "metadata" {
			metaKey = key
		}
		out.Items = append(out.Items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Sort(out.Pages)
	slices.Sort(out.Frames)
	if metaKey != "" {
		if m, err := s.readMetadata(ctx, metaKey); err == nil {
			out.Metadata = m
		} else {
			s.Log.Warn("read derivative metadata", "version_id", v.id, "err", err)
		}
	}
	return out, nil
}

func (s *Service) readMetadata(ctx context.Context, key string) (json.RawMessage, error) {
	r, err := s.Blob.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxMetadata+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMetadata || !json.Valid(b) {
		return nil, fmt.Errorf("metadata %s is not a small JSON document", key)
	}
	return b, nil
}

// DerivativeURL signs one derivative of a file version. A PDF page beyond the
// ones drawn so far is queued for the worker and reported as ErrPending.
func (s *Service) DerivativeURL(ctx context.Context, a Actor, id uuid.UUID, version, kind string) (string, error) {
	if !derivativeKind(kind) {
		return "", errf(ErrInvalid, "unknown derivative; use thumbnail, preview, poster, metadata, model, page-N or frame-S")
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return "", err
	}
	v, err := s.pickVersion(ctx, n, version)
	if err != nil {
		return "", err
	}
	s.viewed(ctx, a, v.id) // deferred.go
	var key, mime string
	err = s.DB.QueryRow(ctx, `SELECT object_key, mime FROM derivatives WHERE version_id = $1 AND kind = $2`, v.id, kind).Scan(&key, &mime)
	if errors.Is(err, pgx.ErrNoRows) {
		if page, ok := pageNumber(kind); ok {
			return "", s.requestPage(ctx, v.id, page)
		}
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	ext := ".webp"
	switch mime {
	case "application/json":
		ext = ".json"
	case "model/gltf-binary":
		ext = ".glb"
	}
	return s.Blob.PresignGet(ctx, key, kind+ext, mime, "inline", time.Hour)
}

// requestPage queues a pages job for the block holding page, if the PDF has
// that many pages (the worker's metadata says) and that block hasn't been
// tried already: a block that failed, or finished without this page, stays
// "not found" rather than being retried on every request.
func (s *Service) requestPage(ctx context.Context, vid uuid.UUID, page int) error {
	var key string
	if err := s.DB.QueryRow(ctx, `SELECT object_key FROM derivatives WHERE version_id = $1 AND kind = 'metadata'`, vid).Scan(&key); err != nil {
		return ErrNotFound
	}
	raw, err := s.readMetadata(ctx, key)
	if err != nil {
		return ErrNotFound
	}
	var meta struct {
		PageCount int `json:"page_count"`
	}
	if json.Unmarshal(raw, &meta) != nil || page > meta.PageCount {
		return ErrNotFound
	}
	first := (page-1)/pagesPerJob*pagesPerJob + 1
	payload := map[string]any{"version_id": vid, "first": first, "last": min(first+pagesPerJob-1, meta.PageCount)}
	b, _ := json.Marshal(payload)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM jobs WHERE kind = 'pages' AND payload = $1::jsonb ORDER BY id DESC LIMIT 1`, b).Scan(&status)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return enqueue(ctx, tx, "pages", payload)
		case err != nil:
			return err
		case status == "done" || status == "failed":
			return ErrNotFound
		}
		return nil // queued or running
	})
	if err != nil {
		return err
	}
	return ErrPending
}
