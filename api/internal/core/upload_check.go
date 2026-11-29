package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

// MaxUploadCheck is how many files one CheckUploads call answers for.
const MaxUploadCheck = 1000

// MaxUploadCheckFolders is how many distinct destination folders one call may
// name. The answer costs a fixed handful of queries whatever the number of
// folders (one to load them, one for the names, one for who can read what);
// the cap bounds how large those queries get.
const MaxUploadCheckFolders = 200

// UploadCheckIn is one local file about to be uploaded.
type UploadCheckIn struct {
	ParentID uuid.UUID `json:"parent_id"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	// Fingerprint as given to POST /uploads: a file uploaded from the same
	// local file carries the same one.
	Fingerprint string `json:"fingerprint,omitempty"`
	// SHA256 of the local file (hex), when the client computed it.
	SHA256 string `json:"sha256,omitempty"`
	// ModifiedAt is the local file's modified time (modtime.go), compared
	// only when the request asks for the hint (mtime_hint).
	ModifiedAt string `json:"modified_at,omitempty"`
	modTime    *time.Time
}

// UploadCheckOut says whether that file is already there.
type UploadCheckOut struct {
	// "present": a file by that name whose current version is this file
	// (same size and the same fingerprint or SHA-256): nothing to send.
	// "different": something by that name that isn't known to be this file
	// (uploading it asks what to do). "absent": nothing by that name.
	State string     `json:"state"`
	ID    *uuid.UUID `json:"id,omitempty"`
	// SameSize: for "different", the existing file has this size but
	// nothing proves the bytes match (no fingerprint or checksum to compare).
	SameSize bool `json:"same_size,omitempty"`
	// Evidence says what made it "present": "sha256" or "fingerprint".
	Evidence string `json:"evidence,omitempty"`
	// Probable: for "different" with mtime_hint, the size and the client
	// modified time match. A hint, not proof: identical means a checksum.
	Probable bool `json:"probable,omitempty"`
}

// CheckUploads answers, before anything is sent, which of these files are
// already in their destination: dropping the same folder again uploads only
// what is missing. Only names in folders the caller may upload to are
// looked at, and only items they can read count (one they can't read says
// "absent", exactly as a listing would); identical bytes elsewhere are not
// reported. Answers are in the order asked.
func (s *Service) CheckUploads(ctx context.Context, a Actor, files []UploadCheckIn) ([]UploadCheckOut, error) {
	return s.CheckUploadsHinted(ctx, a, files, false)
}

// CheckUploadsHinted is CheckUploads where mtimeHint also marks a same-size
// file whose client modified time equals the one given as probable.
func (s *Service) CheckUploadsHinted(ctx context.Context, a Actor, files []UploadCheckIn, mtimeHint bool) ([]UploadCheckOut, error) {
	if len(files) > MaxUploadCheck {
		return nil, errf(ErrInvalid, fmt.Sprintf("check at most %d files at a time", MaxUploadCheck))
	}
	var parents []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for i := range files {
		f := &files[i]
		if len(f.Fingerprint) > 200 || len(f.SHA256) > 64 || len(f.Name) > 1024 || f.Size < 0 {
			return nil, errf(ErrInvalid, "a file in the check is malformed")
		}
		if f.ModifiedAt != "" {
			t, err := time.Parse(time.RFC3339Nano, f.ModifiedAt)
			if err != nil {
				return nil, modTimeErr("modified_at must be an RFC 3339 time such as 2026-11-24T03:15:07.123Z")
			}
			f.modTime = &t
		}
		if !seen[f.ParentID] {
			seen[f.ParentID] = true
			parents = append(parents, f.ParentID)
		}
	}
	if len(parents) > MaxUploadCheckFolders {
		return nil, errf(ErrInvalid, fmt.Sprintf("check files in at most %d folders at a time", MaxUploadCheckFolders))
	}
	out := make([]UploadCheckOut, len(files))
	for i := range out {
		out[i].State = "absent"
	}
	if len(files) == 0 {
		return out, nil
	}
	if err := s.requireUploadable(ctx, a, parents); err != nil {
		return nil, err
	}

	// Every (folder, name) asked about, in both normal forms, in one query.
	var wantParent []uuid.UUID
	var wantName []string
	for _, f := range files {
		n := norm.NFC.String(f.Name)
		for _, v := range []string{strings.ToLower(n), strings.ToLower(norm.NFD.String(n))} {
			wantParent, wantName = append(wantParent, f.ParentID), append(wantName, v)
		}
	}
	type found struct {
		id          uuid.UUID
		kind        string
		size        int64
		sha256, fp  *string
		exact, name string
		mod         *time.Time
	}
	type slot struct {
		parent uuid.UUID
		name   string
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT n.id, n.parent_id, n.kind, n.name, coalesce(v.size, 0), v.sha256, v.fingerprint, v.modified_at
		FROM unnest($1::uuid[], $2::text[]) AS w(parent_id, name)
		JOIN nodes n ON n.parent_id = w.parent_id AND lower(n.name) = w.name AND n.trashed_at IS NULL
		LEFT JOIN versions v ON v.id = n.current_version_id`, wantParent, wantName)
	if err != nil {
		return nil, err
	}
	byName := map[slot][]found{}
	var ids []uuid.UUID
	for rows.Next() {
		var f found
		var parent uuid.UUID
		if err := rows.Scan(&f.id, &parent, &f.kind, &f.exact, &f.size, &f.sha256, &f.fp, &f.mod); err != nil {
			rows.Close()
			return nil, err
		}
		f.name = strings.ToLower(norm.NFC.String(f.exact))
		byName[slot{parent, f.name}] = append(byName[slot{parent, f.name}], f)
		ids = append(ids, f.id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	readable, err := s.readableIDs(ctx, s.DB, a, ids)
	if err != nil {
		return nil, err
	}
	for i, in := range files {
		var hit *found
		items := byName[slot{in.ParentID, strings.ToLower(norm.NFC.String(in.Name))}]
		for k := range items {
			if readable[items[k].id] {
				if hit == nil || items[k].exact == norm.NFC.String(in.Name) {
					hit = &items[k]
				}
			}
		}
		if hit == nil {
			continue
		}
		id := hit.id
		out[i] = UploadCheckOut{State: "different", ID: &id}
		if hit.kind != "file" || hit.size != in.Size {
			continue
		}
		// sha256 here is the server's: computed from the bytes, or the
		// client's verified at complete. A claim not yet checked is kept
		// elsewhere and never counts.
		byFP := in.Fingerprint != "" && !strings.Contains(in.Fingerprint, "|task:") && hit.fp != nil && *hit.fp == in.Fingerprint
		bySHA := in.SHA256 != "" && hit.sha256 != nil && strings.EqualFold(*hit.sha256, in.SHA256)
		switch {
		case bySHA:
			out[i].State, out[i].Evidence = "present", "sha256"
		case byFP:
			out[i].State, out[i].Evidence = "present", "fingerprint"
		default:
			out[i].SameSize = true
			// Asked for: same size and the same client modified time
			// is "probably the same", never "present".
			if mtimeHint && in.modTime != nil && hit.mod != nil && in.modTime.Equal(*hit.mod) {
				out[i].Probable = true
			}
		}
	}
	return out, nil
}

// requireUploadable is require(…, Can.Upload) for many folders at once: one
// query loads them all with the caller's access. Only a folder that fails
// goes through require on its own, which gives the precise refusal (not
// found, forbidden, sealed, generated).
func (s *Service) requireUploadable(ctx context.Context, a Actor, ids []uuid.UUID) error {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3) AND n.trashed_at IS NULL AND n.kind = 'folder'`, uid, staff, ids)
	if err != nil {
		return err
	}
	type pending struct {
		n   *Node
		inR bool
	}
	var ps []pending
	for rows.Next() {
		n, inR, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return err
		}
		ps = append(ps, pending{n, inR})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	checked := a
	var inScope map[uuid.UUID]bool
	if scopeRoot(a) != nil {
		if inScope, err = s.readableIDs(ctx, s.DB, a, ids); err != nil {
			return err
		}
		checked = afterScopeCheck(a)
	}
	ok := map[uuid.UUID]bool{}
	for _, p := range ps {
		if inScope != nil && !inScope[p.n.ID] {
			continue
		}
		if err := s.finish(ctx, s.DB, checked, p.n, p.inR); err != nil {
			return err
		}
		ok[p.n.ID] = p.n.rank >= RankViewer && p.n.Can.Upload
	}
	for _, id := range ids {
		if ok[id] {
			continue
		}
		if _, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Upload }); err != nil {
			return err
		}
	}
	return nil
}
