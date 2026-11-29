package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The archive setting on a folder: how many days a file may sit unread before
// it moves to Archive, and before it moves on to Deep archive. NULL inherits
// from the nearest folder above that sets one, then the site default; 0 means
// never and stops the inheritance there. Managers set it (admins are managers
// everywhere); it works in every archive mode, with `off` nothing moves.

const (
	maxArchiveDays = 36500
	// deepGapDays is how long Deep archive must trail Archive when both apply.
	deepGapDays = 90
)

// ArchivePolicy is a folder's archive setting and what applies there.
type ArchivePolicy struct {
	Node                          NodeRef `json:"node"`
	ArchiveAfterDays              *int    `json:"archive_after_days"` // set here; nil = inherit; 0 = never
	DeepArchiveAfterDays          *int    `json:"deep_archive_after_days"`
	EffectiveArchiveAfterDays     int     `json:"effective_archive_after_days"` // 0 = never
	EffectiveDeepArchiveAfterDays int     `json:"effective_deep_archive_after_days"`
	// ArchiveFrom is the folder whose value applies; nil = the site default;
	// the zero value = a folder the caller can't read.
	ArchiveFrom     *PathSegment `json:"archive_from"`
	DeepArchiveFrom *PathSegment `json:"deep_archive_from"`
}

// ArchivePolicyIn replaces both values on a folder; absent = null = inherit.
type ArchivePolicyIn struct {
	ArchiveAfterDays     *int `json:"archive_after_days"`
	DeepArchiveAfterDays *int `json:"deep_archive_after_days"`
}

// ArchiveDefaults are the site-wide values for folders that set nothing.
type ArchiveDefaults struct {
	ArchiveAfterDays     int `json:"archive_after_days"`
	DeepArchiveAfterDays int `json:"deep_archive_after_days"`
}

// nearestArchiveSQL is the node id of the folder at or above `id` whose policy
// sets col (NULL when none does: the site default applies).
func nearestArchiveSQL(col, id string) string {
	return `(SELECT fp.node_id FROM node_paths np JOIN folder_policies fp ON fp.node_id = np.ancestor_id
		WHERE np.descendant_id = ` + id + ` AND fp.` + col + ` IS NOT NULL ORDER BY np.depth LIMIT 1)`
}

// effectiveArchiveSQL is the number of days that apply at node `id` for col
// (archive_after_days or deep_archive_after_days): the nearest folder policy at
// or above it that sets one, else the site setting of the same name, else 0.
// The policy chore asks the same question.
func effectiveArchiveSQL(col, id string) string {
	return `coalesce((SELECT fp.` + col + ` FROM node_paths np JOIN folder_policies fp ON fp.node_id = np.ancestor_id
		WHERE np.descendant_id = ` + id + ` AND fp.` + col + ` IS NOT NULL ORDER BY np.depth LIMIT 1),
		(SELECT (st.value #>> '{}')::int FROM settings st WHERE st.key = '` + col + `'), 0)`
}

func checkArchiveDays(name string, v *int) error {
	if v != nil && (*v < 0 || *v > maxArchiveDays) {
		return errf(ErrInvalid, fmt.Sprintf("%s must be between 0 (never) and %d, or null to inherit", name, maxArchiveDays))
	}
	return nil
}

// checkDeepGap: when both stages apply, Deep archive must trail Archive.
func checkDeepGap(archive, deep int) error {
	if archive > 0 && deep > 0 && deep < archive+deepGapDays {
		return errf(ErrInvalid, fmt.Sprintf("Deep archive must come at least %d days after Archive (%d days or more here)", deepGapDays, archive+deepGapDays))
	}
	return nil
}

// ArchivePolicyOf is a folder's archive setting for the people who can read it.
func (s *Service) ArchivePolicyOf(ctx context.Context, a Actor, id uuid.UUID) (*ArchivePolicy, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "archive settings go on folders")
	}
	return s.archivePolicy(ctx, a, NodeRef{ID: n.ID, Name: n.Name}, false)
}

// archivePolicy fills the policy for one folder. withPath adds the folder's
// full path, which names every ancestor whether or not the caller can read it:
// only the admin views ask for it.
func (s *Service) archivePolicy(ctx context.Context, a Actor, ref NodeRef, withPath bool) (*ArchivePolicy, error) {
	p := &ArchivePolicy{Node: ref}
	pathSQL := `''`
	if withPath {
		pathSQL = pathOf("$1::uuid")
	}
	var aFrom, dFrom *uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT `+pathSQL+`, p.archive_after_days, p.deep_archive_after_days,
			`+effectiveArchiveSQL("archive_after_days", "$1::uuid")+`, `+effectiveArchiveSQL("deep_archive_after_days", "$1::uuid")+`,
			`+nearestArchiveSQL("archive_after_days", "$1::uuid")+`, `+nearestArchiveSQL("deep_archive_after_days", "$1::uuid")+`
		FROM (SELECT 1) one LEFT JOIN folder_policies p ON p.node_id = $1`, ref.ID).
		Scan(&p.Node.Path, &p.ArchiveAfterDays, &p.DeepArchiveAfterDays, &p.EffectiveArchiveAfterDays, &p.EffectiveDeepArchiveAfterDays, &aFrom, &dFrom)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, f := range []*uuid.UUID{aFrom, dFrom} {
		if f != nil {
			ids = append(ids, *f)
		}
	}
	if len(ids) == 0 {
		return p, nil
	}
	readable, err := s.readableIDs(ctx, s.DB, a, ids)
	if err != nil {
		return nil, err
	}
	names := map[uuid.UUID]string{}
	rows, err := s.DB.Query(ctx, `SELECT id, CASE WHEN parent_id IS NULL THEN 'Drive' ELSE name END FROM nodes WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			nid  uuid.UUID
			name string
		)
		if err := rows.Scan(&nid, &name); err != nil {
			rows.Close()
			return nil, err
		}
		names[nid] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	seg := func(f *uuid.UUID) *PathSegment {
		switch {
		case f == nil:
			return nil
		case !readable[*f]:
			return &PathSegment{}
		}
		id := *f
		return &PathSegment{ID: &id, Name: names[id]}
	}
	p.ArchiveFrom, p.DeepArchiveFrom = seg(aFrom), seg(dFrom)
	return p, nil
}

// SetArchivePolicy replaces a folder's archive settings (nil inherits).
func (s *Service) SetArchivePolicy(ctx context.Context, a Actor, id uuid.UUID, in ArchivePolicyIn) (*ArchivePolicy, error) {
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Manage })
	if err != nil {
		return nil, err
	}
	if n.Kind != "folder" {
		return nil, errf(ErrInvalid, "archive settings go on folders")
	}
	if err := checkArchiveDays("archive_after_days", in.ArchiveAfterDays); err != nil {
		return nil, err
	}
	if err := checkArchiveDays("deep_archive_after_days", in.DeepArchiveAfterDays); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var pa, pd *int
		if err := tx.QueryRow(ctx, `SELECT archive_after_days, deep_archive_after_days FROM folder_policies WHERE node_id = $1`, id).Scan(&pa, &pd); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO folder_policies (node_id, archive_after_days, deep_archive_after_days, updated_by) VALUES ($1,$2,$3,$4)
			ON CONFLICT (node_id) DO UPDATE SET archive_after_days = EXCLUDED.archive_after_days,
				deep_archive_after_days = EXCLUDED.deep_archive_after_days, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			id, in.ArchiveAfterDays, in.DeepArchiveAfterDays, a.userID()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM folder_policies WHERE node_id = $1 AND `+policyEmpty, id); err != nil {
			return err
		}
		var ea, ed int
		if err := tx.QueryRow(ctx, `SELECT `+effectiveArchiveSQL("archive_after_days", "$1::uuid")+`, `+effectiveArchiveSQL("deep_archive_after_days", "$1::uuid")+``, id).Scan(&ea, &ed); err != nil {
			return err
		}
		if err := checkDeepGap(ea, ed); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "folder.archive_policy_set", NodeID: &id, Data: map[string]any{
			"name": n.Name, "archive_after_days": in.ArchiveAfterDays, "deep_archive_after_days": in.DeepArchiveAfterDays,
			"previous": map[string]any{"archive_after_days": pa, "deep_archive_after_days": pd}}})
	})
	if err != nil {
		return nil, err
	}
	return s.ArchivePolicyOf(ctx, a, id)
}

// archiveDefaults reads the two site values. A missing row means never (0),
// the same as effectiveArchiveSQL.
func (s *Service) archiveDefaults(ctx context.Context) (ArchiveDefaults, error) {
	return readArchiveDefaults(ctx, s.DB)
}

func readArchiveDefaults(ctx context.Context, q querier) (ArchiveDefaults, error) {
	var d ArchiveDefaults
	err := q.QueryRow(ctx, `SELECT coalesce((SELECT (value #>> '{}')::int FROM settings WHERE key = 'archive_after_days'), 0),
		coalesce((SELECT (value #>> '{}')::int FROM settings WHERE key = 'deep_archive_after_days'), 0)`).Scan(&d.ArchiveAfterDays, &d.DeepArchiveAfterDays)
	return d, err
}
