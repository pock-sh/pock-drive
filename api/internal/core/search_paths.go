package core

import (
	"context"

	"github.com/google/uuid"
)

// addPaths gives every hit its path from the top: the folders above it,
// outermost first, the way breadcrumbs show them. A folder the caller can't
// open has no id and reads "…" (so a guest invited to Tower/Drawings never
// learns the name Tower from a hit's path); a token scoped to a folder sees
// paths from that folder down; the top reads "Drive". One query for all hits.
func (s *Service) addPaths(ctx context.Context, a Actor, hits []SearchHit) error {
	if len(hits) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(hits))
	for i, h := range hits {
		ids[i] = h.Node.ID
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `WITH anc AS (
			SELECT np.descendant_id AS d, np.ancestor_id AS id, np.depth FROM node_paths np
			WHERE np.descendant_id = ANY($1) AND np.depth > 0
		), ok AS (
			SELECT r.id FROM drive_readable($2::uuid, $3::boolean, $4, ARRAY(SELECT DISTINCT id FROM anc)) AS r(id)
		)
		SELECT anc.d, n.id, n.name, n.parent_id IS NULL, n.id IN (SELECT id FROM ok)
		FROM anc JOIN nodes n ON n.id = anc.id
		WHERE ($5::uuid IS NULL OR n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $5))
		ORDER BY anc.d, anc.depth DESC`, ids, uid, staff, a.User.IsAdmin(), scopeRoot(a))
	if err != nil {
		return err
	}
	defer rows.Close()
	paths := map[uuid.UUID][]PathSegment{}
	for rows.Next() {
		var (
			d, id          uuid.UUID
			name           string
			isRoot, canSee bool
		)
		if err := rows.Scan(&d, &id, &name, &isRoot, &canSee); err != nil {
			return err
		}
		seg := PathSegment{Name: "…"}
		if canSee {
			if isRoot {
				name = "Drive"
			}
			sid := id
			seg.ID, seg.Name = &sid, name
		}
		paths[d] = append(paths[d], seg)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range hits {
		p := paths[hits[i].Node.ID]
		if p == nil {
			p = []PathSegment{}
		}
		hits[i].Path = p
	}
	return nil
}
