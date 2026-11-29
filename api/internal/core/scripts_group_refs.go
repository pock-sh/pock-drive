package core

// Group names in who rules, pinned to ids at approval (external review
// 2026-11, item 5; migration 0109). A rule names a group by name, so an
// approver can read it; the approval fixes which group that is, so a
// rename, or a new group given a name a rule uses, never changes who an
// approved version admits.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ruleGroups: every group name a declaration's who rules use.
func ruleGroups(d *scriptdecl.Declaration) []string {
	seen := map[string]bool{}
	var out []string
	for _, act := range d.Actions {
		for _, g := range append(append([]string{}, act.Who.Run.Groups...), act.Who.See.Groups...) {
			if !seen[g] {
				seen[g] = true
				out = append(out, g)
			}
		}
	}
	return out
}

// pinGroupRefs resolves a version's group names to ids and keeps them.
func (s *Service) pinGroupRefs(ctx context.Context, tx pgx.Tx, version uuid.UUID) error {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT declaration FROM script_versions WHERE id = $1`, version).Scan(&raw); err != nil {
		return err
	}
	d, err := scriptdecl.Parse(declJSON(raw))
	if err != nil {
		return err
	}
	refs := map[string]*uuid.UUID{}
	for _, name := range ruleGroups(d) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM groups WHERE lower(name) = $1 ORDER BY id LIMIT 1`, name).Scan(&id)
		switch {
		case err == nil:
			refs[name] = &id
		case errors.Is(err, pgx.ErrNoRows):
			refs[name] = nil // admits nobody, even if a group is given this name later
		default:
			return err
		}
	}
	b, _ := json.Marshal(refs)
	_, err = tx.Exec(ctx, `UPDATE script_versions SET group_refs = $2 WHERE id = $1`, version, b)
	return err
}

// pinnedGroupRefs: a version's pinned groups (nil: not pinned, approved
// before item 5 or not approved yet).
func (s *Service) pinnedGroupRefs(ctx context.Context, q querier, version uuid.UUID) (map[string]*uuid.UUID, error) {
	var raw []byte
	if err := q.QueryRow(ctx, `SELECT group_refs FROM script_versions WHERE id = $1`, version).Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return parseGroupRefs(raw), nil
}

func parseGroupRefs(raw []byte) map[string]*uuid.UUID {
	if len(raw) == 0 {
		return nil
	}
	out := map[string]*uuid.UUID{}
	if json.Unmarshal(raw, &out) != nil {
		return map[string]*uuid.UUID{} // unreadable: admits by no group
	}
	return out
}
