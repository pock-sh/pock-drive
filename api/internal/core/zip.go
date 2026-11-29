package core

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/zipx"
)

const (
	zipMaxFiles = 20000
	zipMaxBytes = 1 << 40
)

// ZipPlan is what a zip download will contain, decided (and authorised)
// before any bytes are streamed.
type ZipPlan struct {
	Name    string
	Entries []ZipEntry
	Bytes   int64
	files   int
	actor   Actor
	node    *uuid.UUID // single folder download, for the event
	link    *PublicLink
	audit   bool // an admin read inside a restricted area
}

type ZipEntry struct {
	Path     string // inside the zip; folders end in "/"
	Key      string // object key; empty for folders
	Size     int64
	Modified time.Time
	CRC32    *int64 // from the worker; nil until the file is checksummed
}

// Exact reports whether every file's CRC-32 is known, so the archive can be
// laid out in advance: exact length, byte ranges, resumable downloads.
func (p *ZipPlan) Exact() bool {
	for _, e := range p.Entries {
		if e.Key != "" && e.CRC32 == nil {
			return false
		}
	}
	return true
}

// Layout plans the exact archive (only when Exact).
func (p *ZipPlan) Layout() *zipx.Layout {
	es := make([]zipx.Entry, len(p.Entries))
	for i, e := range p.Entries {
		es[i] = zipx.Entry{Name: e.Path, Dir: e.Key == "", Size: e.Size, Modified: e.Modified, Key: e.Key}
		if e.CRC32 != nil {
			es[i].CRC32 = uint32(*e.CRC32)
		}
	}
	return zipx.Build(es)
}

// ETag identifies the archive's exact contents, so a resumed download
// (If-Range) never splices two different archives together.
func (p *ZipPlan) ETag() string {
	h := sha256.New()
	fmt.Fprintf(h, "zipx1\x00%d\x00", len(p.Entries))
	for _, e := range p.Entries {
		var crc int64 = -1
		if e.CRC32 != nil {
			crc = *e.CRC32
		}
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00%d\x00", e.Path, e.Key, e.Size, crc, e.Modified.UTC().Unix())
	}
	return `"z-` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
}

// PlanZip collects the readable files under the given items. A folder the
// caller can't open is left out with everything below it, so its name never
// appears in the archive.
func (s *Service) PlanZip(ctx context.Context, a Actor, ids []uuid.UUID, name string) (*ZipPlan, error) {
	if len(ids) == 0 {
		return nil, errf(ErrInvalid, "nothing to download")
	}
	if len(ids) > 1000 {
		return nil, errf(ErrInvalid, "too many items")
	}
	p := &ZipPlan{actor: a}
	used := map[string]bool{}
	for _, id := range ids {
		if m, rel, ok := s.resolveHostNode(ctx, id); ok {
			if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
				continue
			}
			itemName := m.Name
			if rel != "" {
				itemName = path.Base(rel)
			}
			top := uniqueName(used, itemName)
			if err := s.hostAddZipTree(m, rel, top, p); err != nil {
				return nil, err
			}
			if len(ids) == 1 && name == "" {
				name = itemName
			}
			continue
		}
		n, err := s.loadNode(ctx, s.DB, a, id, false)
		if err != nil {
			continue // unreadable: silently skipped
		}
		if n.Kind == "shortcut" {
			continue // a shortcut isn't content; zip its target instead
		}
		p.audit = p.audit || n.overrideFor(RankViewer)
		top := uniqueName(used, n.Name)
		if n.Kind == "file" {
			if n.CurrentVersion == nil {
				continue
			}
			if err := p.addFile(ctx, s.DB, top, n.ID, n.UpdatedAt); err != nil {
				return nil, err
			}
			continue
		}
		uid, staff := userArgs(a)
		if err := p.addTree(ctx, s.DB, n.ID, top+"/", n.UpdatedAt, uid, staff, a.User.IsAdmin(), false); err != nil {
			return nil, err
		}
		if len(ids) == 1 {
			nid := n.ID
			p.node = &nid
			if name == "" {
				name = n.Name
			}
		}
	}
	if len(p.Entries) == 0 {
		return nil, ErrNotFound
	}
	p.Name = zipName(name)
	if err := p.check(); err != nil {
		return nil, err
	}
	// Refused before any byte: a zip with holes in it would look like a
	// finished download.
	if err := s.refuseArchived(ctx, a, p.Entries); err != nil {
		return nil, err
	}
	return p, nil
}

// PlanLinkZip plans a "download all" through a download-mode folder link.
func (s *Service) PlanLinkZip(ctx context.Context, l *PublicLink, folder *uuid.UUID, ip, agent string) (*ZipPlan, error) {
	if l.Mode != "download" {
		return nil, ErrForbidden
	}
	if m, rel, pn, isHost, err := s.hostLinkTarget(ctx, l, folder); isHost {
		if err != nil {
			return nil, err
		}
		if pn.Kind != "folder" {
			return nil, errf(ErrInvalid, "only folders download as a zip")
		}
		p := &ZipPlan{actor: s.linkActor(l, ip, agent), link: l}
		if err := s.hostAddZipTree(m, rel, pn.Name, p); err != nil {
			return nil, err
		}
		p.Name = zipName(pn.Name)
		return p, nil
	}
	pn, err := s.linkTarget(ctx, l, folder)
	if err != nil {
		return nil, err
	}
	if pn.Kind != "folder" {
		return nil, errf(ErrInvalid, "only folders download as a zip")
	}
	p := &ZipPlan{actor: s.linkActor(l, ip, agent), link: l}
	id := pn.ID
	p.node = &id
	// The link acts with its creator's access, and like every link it stops
	// at restricted folders.
	if err := p.addTree(ctx, s.DB, pn.ID, pn.Name+"/", pn.UpdatedAt, l.creator.ID, l.creator.IsStaff, l.creator.IsAdmin(), true); err != nil {
		return nil, err
	}
	p.Name = zipName(pn.Name)
	if err := p.check(); err != nil {
		return nil, err
	}
	if err := s.refuseArchived(ctx, p.actor, p.Entries); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *ZipPlan) check() error {
	if p.files > zipMaxFiles {
		return errf(ErrInvalid, fmt.Sprintf("too many files for one zip (%d; the limit is %d)", p.files, zipMaxFiles))
	}
	if p.Bytes > zipMaxBytes {
		return errf(ErrInvalid, fmt.Sprintf("too large for one zip (%d GiB; the limit is %d GiB)", p.Bytes>>30, zipMaxBytes>>30))
	}
	return nil
}

func (p *ZipPlan) addFile(ctx context.Context, q querier, name string, id uuid.UUID, mod time.Time) error {
	var key string
	var size int64
	var crc *int64
	if err := q.QueryRow(ctx, `SELECT v.object_key, v.size, v.crc32 FROM nodes n JOIN versions v ON v.id = n.current_version_id WHERE n.id = $1`, id).
		Scan(&key, &size, &crc); err != nil {
		return err
	}
	p.Entries = append(p.Entries, ZipEntry{Path: name, Key: key, Size: size, Modified: mod, CRC32: crc})
	p.files++
	p.Bytes += size
	return nil
}

// addTree walks a folder's subtree top-down, keeping only nodes whose whole
// chain back to the folder is readable.
func (p *ZipPlan) addTree(ctx context.Context, q querier, root uuid.UUID, prefix string, rootMod time.Time, uid any, staff, admin, stopAtRestricted bool) error {
	rows, err := q.Query(ctx, `SELECT n.id, n.parent_id, n.kind, n.name, n.restricted, n.updated_at, coalesce(v.object_key, ''), coalesce(v.size, 0), v.crc32,
			CASE WHEN $2::uuid IS NULL THEN 0 ELSE drive_access_rank($2::uuid, $3, $4, n.id) END
		FROM node_paths np JOIN nodes n ON n.id = np.descendant_id
		LEFT JOIN versions v ON v.id = n.current_version_id
		WHERE np.ancestor_id = $1 AND np.depth > 0 AND n.trashed_at IS NULL
		ORDER BY np.depth, lower(n.name)`, root, uid, staff, admin)
	if err != nil {
		return err
	}
	defer rows.Close()
	paths := map[uuid.UUID]string{root: prefix}
	p.Entries = append(p.Entries, ZipEntry{Path: prefix, Modified: rootMod})
	for rows.Next() {
		var (
			id         uuid.UUID
			parent     uuid.UUID
			kind, name string
			restricted bool
			mod        time.Time
			key        string
			size       int64
			crc        *int64
			rank       int
		)
		if err := rows.Scan(&id, &parent, &kind, &name, &restricted, &mod, &key, &size, &crc, &rank); err != nil {
			return err
		}
		base, ok := paths[parent]
		if !ok || rank < RankViewer || (stopAtRestricted && restricted) {
			continue // parent excluded, unreadable, or a link boundary
		}
		if kind == "folder" {
			paths[id] = base + name + "/"
			p.Entries = append(p.Entries, ZipEntry{Path: paths[id], Modified: mod})
			continue
		}
		if key == "" {
			continue // upload still in flight
		}
		p.Entries = append(p.Entries, ZipEntry{Path: base + name, Key: key, Size: size, Modified: mod, CRC32: crc})
		p.files++
		p.Bytes += size
		if p.files > zipMaxFiles {
			break
		}
	}
	return rows.Err()
}

// RecordZip audits a zip download (and counts a link use). Called once per
// download, not for each resumed range.
func (s *Service) RecordZip(ctx context.Context, p *ZipPlan) error {
	if p.link != nil && p.link.HostMount != "" {
		return nil
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if p.link != nil {
			if err := takeLinkUse(ctx, tx, p.link.ID); err != nil {
				return err
			}
		}
		return s.emit(ctx, tx, p.actor, EventIn{Type: "download.zip", NodeID: p.node, Override: p.audit,
			Data: map[string]any{"name": p.Name, "files": p.files, "bytes": p.Bytes}})
	})
}

// WriteZipRange writes bytes [start, end] of an exact archive.
func (s *Service) WriteZipRange(ctx context.Context, w io.Writer, l *zipx.Layout, start, end int64) error {
	return l.WriteRange(ctx, w, start, end, func(ctx context.Context, key string, off, n int64) (io.ReadCloser, error) {
		r, err := s.Blob.OpenRange(ctx, key, fmt.Sprintf("bytes=%d-%d", off, off+n-1))
		if err != nil {
			return nil, err
		}
		return r.Body, nil
	})
}

// WriteZip streams an archive whose CRCs aren't all known yet (files the
// worker hasn't checksummed): no length, so it can't resume. Entries are
// stored, not compressed: most drive content (PDF, images, video, office
// files) is already compressed.
func (s *Service) WriteZip(ctx context.Context, w io.Writer, p *ZipPlan) error {
	zw := zip.NewWriter(w)
	for _, e := range p.Entries {
		h := &zip.FileHeader{Name: e.Path, Method: zip.Store, Modified: e.Modified.UTC()}
		if e.Key == "" {
			if _, err := zw.CreateHeader(h); err != nil {
				return err
			}
			continue
		}
		h.UncompressedSize64 = uint64(e.Size)
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		r, err := s.Blob.Open(ctx, e.Key)
		if err != nil {
			return fmt.Errorf("open %s: %w", e.Key, err)
		}
		_, err = io.Copy(fw, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

func uniqueName(used map[string]bool, name string) string {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	candidate := name
	for i := 1; used[strings.ToLower(candidate)]; i++ {
		candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	used[strings.ToLower(candidate)] = true
	return candidate
}

func zipName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Pock Drive"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".zip") {
		name += ".zip"
	}
	return name
}
