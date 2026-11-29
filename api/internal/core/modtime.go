package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A client-supplied modified time (modified_at): the file's own date on the
// machine it came from, as a sync client or a desktop drive sees it. It is
// the client's claim, nothing more: never used for ordering, change feeds,
// retention, holds, trash expiry or any access decision; updated_at stays
// the server's own clock.
//
// On the wire it is RFC 3339 in UTC with exactly three fractional digits
// ("2026-11-24T03:15:07.123Z"); what a client sends is what every read
// returns. Input may carry an offset (the same instant is kept) but at most
// millisecond precision: finer is refused, never rounded.
//
// Files keep it per version (versions.modified_at; a node's is its current
// version's), folders on the node.

// ModTimeLayout is the one output format.
const ModTimeLayout = "2006-01-02T15:04:05.000Z"

// ModTimeSkew is how far into the future (by the server's clock) a modified
// time may be. Any past back to 1601-01-01 (the Windows file time epoch) is
// accepted: real folders hold files dated 1601 or 1980.
const ModTimeSkew = 10 * time.Minute

var modTimeMin = time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)

// ClientTime is a stored modified time, written in ModTimeLayout.
type ClientTime struct{ time.Time }

func (t ClientTime) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format(ModTimeLayout) + `"`), nil
}

func clientTime(t *time.Time) *ClientTime {
	if t == nil {
		return nil
	}
	return &ClientTime{t.UTC()}
}

// ModTime is a modified_at in a request body: absent, null (clear) or a
// value. It is checked by Resolve, so the refusal carries its own code.
type ModTime struct {
	Present bool
	raw     *string
	bad     bool
}

func (m *ModTime) UnmarshalJSON(b []byte) error {
	m.Present = true
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		m.bad = true
		return nil
	}
	m.raw = &s
	return nil
}

// ModTimeOf is a ModTime holding s (DAV and tests).
func ModTimeOf(s string) ModTime { return ModTime{Present: true, raw: &s} }

// ModTimeAt is a ModTime holding t, already checked for range by the caller
// (whole seconds from DAV clients).
func ModTimeAt(t time.Time) ModTime {
	s := t.UTC().Truncate(time.Millisecond).Format(ModTimeLayout)
	return ModTime{Present: true, raw: &s}
}

func modTimeErr(msg string) error {
	return &Error{Code: ErrModifiedAt, Msg: msg, Extra: map[string]any{"field": "modified_at"}}
}

// Resolve checks the value: nil with a nil error for absent or null.
func (m ModTime) Resolve() (*time.Time, error) {
	if !m.Present || (m.raw == nil && !m.bad) {
		return nil, nil
	}
	if m.bad {
		return nil, modTimeErr("modified_at must be an RFC 3339 time such as 2026-11-24T03:15:07.123Z")
	}
	return ParseModTime(*m.raw)
}

// ParseModTime parses and range-checks a client modified time.
func ParseModTime(s string) (*time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil, modTimeErr("modified_at must be an RFC 3339 time such as 2026-11-24T03:15:07.123Z")
	}
	if frac := fractionDigits(s); frac > 3 {
		return nil, modTimeErr("modified_at has at most millisecond precision (3 fractional digits)")
	}
	t = t.UTC()
	if t.Before(modTimeMin) {
		return nil, modTimeErr("modified_at can't be before 1601-01-01")
	}
	if t.After(time.Now().Add(ModTimeSkew)) {
		return nil, modTimeErr("modified_at is in the future (more than 10 minutes ahead of the server's clock)")
	}
	return &t, nil
}

// fractionDigits counts the digits after the seconds' decimal point.
func fractionDigits(s string) int {
	i := strings.IndexByte(s, 'T')
	if i < 0 {
		return 0
	}
	dot := strings.IndexByte(s[i:], '.')
	if dot < 0 {
		return 0
	}
	n := 0
	for _, r := range s[i+dot+1:] {
		if r < '0' || r > '9' {
			break
		}
		n++
	}
	return n
}

// SetUploadModifiedAt records a modified time on an upload in progress (its
// pending version), for the caller who started it.
func (s *Service) SetUploadModifiedAt(ctx context.Context, a Actor, uploadID uuid.UUID, t time.Time) error {
	if _, _, err := s.loadUpload(ctx, s.DB, a, uploadID); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `UPDATE versions SET modified_at = $2 WHERE id = $1 AND status = 'pending'`, uploadID, t)
	return err
}

// copyModifiedTimes carries the client modified times over to a copy: each
// file's current version's onto the new version, each folder's own.
func copyModifiedTimes(ctx context.Context, tx pgx.Tx, items []copyItem) error {
	var folders, folderSrc, versions, versionSrc []uuid.UUID
	for _, it := range items {
		switch {
		case it.kind == "folder":
			folders, folderSrc = append(folders, it.newID), append(folderSrc, it.id)
		case it.kind == "file" && it.srcVersion != nil:
			versions, versionSrc = append(versions, it.versionID), append(versionSrc, *it.srcVersion)
		}
	}
	if len(folders) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE nodes c SET modified_at = s.modified_at
			FROM unnest($1::uuid[], $2::uuid[]) AS t(c, s) JOIN nodes s ON s.id = t.s
			WHERE c.id = t.c AND s.modified_at IS NOT NULL`, folders, folderSrc); err != nil {
			return err
		}
	}
	if len(versions) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE versions c SET modified_at = s.modified_at
			FROM unnest($1::uuid[], $2::uuid[]) AS t(c, s) JOIN versions s ON s.id = t.s
			WHERE c.id = t.c AND s.modified_at IS NOT NULL`, versions, versionSrc); err != nil {
			return err
		}
	}
	return nil
}

// setModifiedAt sets (or clears, t nil) a node's modified time inside
// update: a file's current version, a folder's own. Editors only, like a
// rename; refused in a sealed folder and on a file an integration manages.
func (s *Service) setModifiedAt(ctx context.Context, tx pgx.Tx, a Actor, n *Node, t *time.Time) error {
	if !n.Can.Write {
		return Forbidden(a)
	}
	if err := checkUnsealed(ctx, tx, n.ID, false); err != nil {
		return err
	}
	if err := s.guardManaged(ctx, tx, a, n, "changed"); err != nil {
		return err
	}
	if n.Kind == "file" {
		if n.CurrentVersion == nil {
			return errf(ErrInvalid, "a shortcut has no modified time")
		}
		if _, err := tx.Exec(ctx, `UPDATE versions SET modified_at = $2 WHERE id = $1`, n.CurrentVersion.ID, t); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, `UPDATE nodes SET modified_at = $2 WHERE id = $1`, n.ID, t); err != nil {
		return err
	}
	var v any
	if t != nil {
		v = t.UTC().Format(ModTimeLayout)
	}
	return s.emit(ctx, tx, a, EventIn{Type: "node.modified_at_set", NodeID: &n.ID, Data: map[string]any{"modified_at": v},
		Override: n.overrideFor(RankEditor)})
}
