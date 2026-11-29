package core

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// MaxIndexStates is how many files one IndexStates call answers for: one
// listing page.
const MaxIndexStates = 500

// IndexStateItem is one file's index state, as listings show it.
type IndexStateItem struct {
	ID         uuid.UUID `json:"id"`
	IndexState string    `json:"index_state"`
	Indexed    string    `json:"indexed"`
}

// IndexStates answers how far search has got with each of these files: what
// a listing polls for the rows still being read, instead of listing the
// whole folder again. Ids the caller can't read, folders and trashed items
// are left out, so it says nothing a listing wouldn't.
func (s *Service) IndexStates(ctx context.Context, a Actor, ids []uuid.UUID) ([]IndexStateItem, error) {
	if len(ids) > MaxIndexStates {
		return nil, errf(ErrInvalid, fmt.Sprintf("ask for at most %d files at a time", MaxIndexStates))
	}
	out := []IndexStateItem{}
	if len(ids) == 0 || a.User == nil {
		return out, nil
	}
	readable, err := s.readableIDs(ctx, s.DB, a, ids)
	if err != nil {
		return nil, err
	}
	var want []uuid.UUID
	for id := range readable {
		want = append(want, id)
	}
	if len(want) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.current_version_id, `+indexSQL+` FROM nodes n
		WHERE n.id = ANY($1) AND n.kind = 'file' AND n.trashed_at IS NULL`, want)
	if err != nil {
		return nil, err
	}
	var nodes []*Node
	for rows.Next() {
		var n Node
		var vid *uuid.UUID
		var raw string
		if err := rows.Scan(&n.ID, &vid, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if vid != nil {
			n.CurrentVersion = &VersionInfo{ID: *vid}
		}
		n.IndexState, n.Indexed = indexStates(raw)
		nodes = append(nodes, &n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.markFailedExtracts(ctx, nodes); err != nil {
		return nil, err
	}
	for _, n := range nodes {
		out = append(out, IndexStateItem{ID: n.ID, IndexState: n.IndexState, Indexed: n.Indexed})
	}
	return out, nil
}
