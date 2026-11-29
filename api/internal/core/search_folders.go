package core

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

// folderGroupSize is how many folders the Folders group shows.
const folderGroupSize = 5

// folderGroup picks the Folders group of a ranked search from its kept hits
// (all readable already): folders whose name matches, best name class
// first; within a class the caller's own pins, then the folders they open
// most (recent_visits frecency), then the shallower, the shorter name (the
// closer match), the newer. Folders
// that only nearly match (some of the words, a typo, a tag) are shown only
// when no folder matches better. more counts the matching folders left out.
// pinned says which of the group the caller pinned. Personal signals are
// read for the caller only and order only this group.
func (s *Service) folderGroup(ctx context.Context, a Actor, kept []*hit) (group []*hit, more int, pinned map[uuid.UUID]bool, err error) {
	byID := map[uuid.UUID]*hit{}
	var ids []uuid.UUID
	for _, h := range kept {
		if h.nameRank > 0 && h.nameClass > nameNone {
			byID[h.nodeID] = h
			ids = append(ids, h.nodeID)
		}
	}
	if len(ids) == 0 {
		return nil, 0, nil, nil
	}
	// The caller's own pins and frecency (roadmap1/pins: no access checks,
	// so only ever applied to these hits, which are already readable).
	pins, err := s.PinnedIDs(ctx, a)
	if err != nil {
		return nil, 0, nil, err
	}
	frec, err := s.Frecency(ctx, a, ids)
	if err != nil {
		return nil, 0, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT n.id, n.updated_at, length(n.name),
			(SELECT max(depth) FROM node_paths WHERE descendant_id = n.id)
		FROM nodes n WHERE n.id = ANY($1) AND n.kind = 'folder'`, ids)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	type cand struct {
		h        *hit
		updated  time.Time
		depth    int
		length   int
		pinned   bool
		pinOrder int
		frec     float64
	}
	var cands []cand
	best := nameNone
	for rows.Next() {
		var c cand
		var id uuid.UUID
		if err := rows.Scan(&id, &c.updated, &c.length, &c.depth); err != nil {
			return nil, 0, nil, err
		}
		_, c.pinned = pins[id]
		c.pinOrder = pins[id]
		c.frec = frec[id]
		c.h = byID[id]
		c.h.folder = true
		best = max(best, c.h.nameClass)
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}
	// Near matches only when nothing better exists.
	floor := nameContains
	if best < nameContains {
		floor = namePartial
	}
	kept2 := cands[:0]
	for _, c := range cands {
		if c.h.nameClass >= floor {
			kept2 = append(kept2, c)
		}
	}
	cands = kept2
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		switch {
		case a.h.nameClass != b.h.nameClass:
			return a.h.nameClass > b.h.nameClass
		case a.pinned != b.pinned:
			return a.pinned
		case a.pinned && a.pinOrder != b.pinOrder: // in the person's pin order
			return a.pinOrder < b.pinOrder
		case a.frec != b.frec:
			return a.frec > b.frec
		case a.depth != b.depth:
			return a.depth < b.depth
		case a.length != b.length: // the closer match
			return a.length < b.length
		case !a.updated.Equal(b.updated):
			return a.updated.After(b.updated)
		}
		return a.h.nodeID.String() < b.h.nodeID.String()
	})
	if len(cands) > folderGroupSize {
		more = len(cands) - folderGroupSize
		cands = cands[:folderGroupSize]
	}
	pinned = map[uuid.UUID]bool{}
	for _, c := range cands {
		group = append(group, c.h)
		if c.pinned {
			pinned[c.h.nodeID] = true
		}
	}
	return group, more, pinned, nil
}
