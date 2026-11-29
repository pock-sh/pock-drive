package core

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
)

// Similar files are a lower bar than near duplicates: files about the same
// thing (another spec for the same building, the next issue of a report),
// by the same content vectors. Exact and near duplicates are left to
// /duplicates, which the preview pane shows next to them.
const (
	// Calibrated like nearDefault: two different specs score ~0.84; unrelated
	// documents (a spec and a tenancy schedule) mostly 0.65-0.75.
	similarFloor   = 0.80
	similarDefault = 8
	similarMax     = 30
)

type SimilarItem struct {
	Node *Node `json:"node"`
	// Location is the folder it's in, when the caller can open it; Path is
	// from the top, with folders they can't open as "…".
	Location   *PathSegment `json:"location,omitempty"`
	Path       string       `json:"path"`
	Similarity float64      `json:"similarity"` // 0-1, cosine of the content vectors
}

type SimilarFiles struct {
	// Semantic is false when this file has no content vector (not embedded
	// yet, or nothing but a filename to go on): there's nothing to compare.
	Semantic      bool          `json:"semantic"`
	MinSimilarity float64       `json:"min_similarity"`
	Items         []SimilarItem `json:"items"`
}

// Similar finds the k files nearest one file by content, among those the
// caller can read, most similar first. Like DuplicatesOf: a bare HNSW scan
// first (anything joined to it and the planner drops the index), then the
// checks on those few, then one access check for all of them.
func (s *Service) Similar(ctx context.Context, a Actor, id uuid.UUID, k int) (*SimilarFiles, error) {
	if k <= 0 {
		k = similarDefault
	}
	k = min(k, similarMax)
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" || n.CurrentVersion == nil {
		return nil, errf(ErrInvalid, "only files have similar files")
	}
	out := &SimilarFiles{Items: []SimilarItem{}, MinSimilarity: similarFloor}
	var vec *pgvector.Vector
	if err := s.DB.QueryRow(ctx, vectorSQL, n.CurrentVersion.ID).Scan(&vec); err != nil {
		return nil, err
	}
	if vec == nil {
		return out, nil
	}
	out.Semantic = true

	type match struct {
		id  uuid.UUID
		sim float64
	}
	var matches []match
	// The pool leaves room for the duplicates, other versions' leftovers and
	// files the caller can't read; an HNSW scan returns at most ef_search rows.
	pool := 4*k + nearNeighbours
	uid, staff := userArgs(a)
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.ef_search = `+itoa(max(pool, 40))); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH k AS MATERIALIZED (
				SELECT vv.version_id, vv.node_id, 1 - (vv.embedding <=> $4) AS sim FROM version_vectors vv
				ORDER BY vv.embedding <=> $4 LIMIT `+itoa(pool)+`
			), c AS MATERIALIZED (
				SELECT n.id, k.sim FROM k
				JOIN nodes n ON n.id = k.node_id AND n.current_version_id = k.version_id
				JOIN versions v ON v.id = k.version_id
				WHERE n.id <> $5 AND n.trashed_at IS NULL AND k.sim >= $7 AND k.sim < $8
				  AND coalesce(v.sha256 <> $6::text, true)
			)
			SELECT c.id, c.sim FROM c WHERE c.id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT id FROM c)))
			ORDER BY c.sim DESC, c.id LIMIT `+itoa(k),
			uid, staff, a.User.IsAdmin(), *vec, id, n.CurrentVersion.SHA256, similarFloor, nearDefault)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m match
			if err := rows.Scan(&m.id, &m.sim); err != nil {
				return err
			}
			matches = append(matches, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(matches))
	for i, m := range matches {
		ids[i] = m.id
	}
	items, err := s.duplicateItems(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	paths, err := s.filePaths(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	for _, m := range matches {
		it, ok := items[m.id]
		if !ok {
			continue // a token scope hides it
		}
		out.Items = append(out.Items, SimilarItem{Node: it.Node, Location: it.Location, Path: paths[m.id].path, Similarity: m.sim})
	}
	return out, nil
}
