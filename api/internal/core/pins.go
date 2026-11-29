package core

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// maxPins is how many pins a person can see in their sidebar at once.
	maxPins = 50
	// maxPinRows caps the stored rows, pins that are unavailable for now
	// (trashed, access lost) included. Unavailable pins don't count toward
	// maxPins, so this keeps the table bounded.
	maxPinRows = 100
)

// PinnedNode is one pin as GET /pins lists it: the folder as the person
// sees it now (pins are by id, so a rename or move shows at once), with
// where it is. Path names only the folders above it the person can open
// themselves (an admin override names nothing); the others are "…".
type PinnedNode struct {
	*Node
	Path []PathSegment `json:"path"`
	// Location is the folder it is in, when the person can open it.
	Location *PathSegment `json:"location"`
}

// PinList is the person's pins in their order. Hidden counts the pins kept
// but not listed: their folder is in the trash, or the person can no longer
// open it (nothing else about them is said). They don't count toward the
// limit and come back if the folder does.
type PinList struct {
	Items  []*PinnedNode `json:"items"`
	Hidden int           `json:"hidden"`
}

// Pins lists the person's pinned folders in their order. Folders they can no
// longer read (or reach only through an admin override) or that are trashed
// are left out but kept, so they come back if access does.
func (s *Service) Pins(ctx context.Context, a Actor) ([]*Node, error) {
	l, err := s.PinList(ctx, a)
	if err != nil {
		return nil, err
	}
	out := make([]*Node, 0, len(l.Items))
	for _, p := range l.Items {
		out = append(out, p.Node)
	}
	return out, nil
}

// PinList is Pins with each pin's path and the count of hidden pins.
func (s *Service) PinList(ctx context.Context, a Actor) (*PinList, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	ids, err := pinIDs(ctx, s.DB, a.User.ID)
	if err != nil {
		return nil, err
	}
	out := &PinList{Items: []*PinnedNode{}}
	if len(ids) == 0 {
		return out, nil
	}
	// Hidden is about the person, not the token they called with: a pin
	// outside a folder-limited token's folder isn't unavailable.
	visibleDB, err := s.openableNodes(ctx, personOf(a), ids)
	if err != nil {
		return nil, err
	}
	visibleHost, _ := s.openableHostPins(ctx, personOf(a), ids, visibleDB)
	out.Hidden = len(ids) - (len(visibleDB) + len(visibleHost))

	listedDB := visibleDB
	listedHost := visibleHost
	if a.Scope != nil {
		if listedDB, err = s.openableNodes(ctx, a, ids); err != nil {
			return nil, err
		}
		listedHost, _ = s.openableHostPins(ctx, a, ids, listedDB)
	}
	if err := s.addThumbnailFallbacks(ctx, a, listedDB); err != nil {
		return nil, err
	}
	if err := s.addTags(ctx, a, listedDB); err != nil {
		return nil, err
	}
	listedIDs := make([]uuid.UUID, 0, len(listedDB))
	dbByID := make(map[uuid.UUID]*Node, len(listedDB))
	for _, n := range listedDB {
		listedIDs = append(listedIDs, n.ID)
		dbByID[n.ID] = n
	}
	paths, err := s.readablePaths(ctx, a, listedIDs)
	if err != nil {
		return nil, err
	}
	// Preserve the user's exact pin ordering across both managed and host-mounted folders.
	for _, id := range ids {
		if n, ok := dbByID[id]; ok {
			p := &PinnedNode{Node: n, Path: paths[n.ID]}
			if p.Path == nil {
				p.Path = []PathSegment{}
			}
			if n.ParentID != nil {
				for i := range p.Path {
					if seg := p.Path[i]; seg.ID != nil && *seg.ID == *n.ParentID {
						p.Location = &seg
					}
				}
			}
			out.Items = append(out.Items, p)
		} else if hp, ok := listedHost[id]; ok {
			out.Items = append(out.Items, hp)
		}
	}
	return out, nil
}

// PinnedIDs returns the ids the person has pinned, each with its place in
// their order (0 = first). It is one indexed read with no access checks, for
// ranking (search's "Enter opens the pinned match"): it can hold pins that
// are hidden for now, so use it only to order items already checked for the
// caller, never to list or name anything.
func (s *Service) PinnedIDs(ctx context.Context, a Actor) (map[uuid.UUID]int, error) {
	out := map[uuid.UUID]int{}
	if a.User == nil {
		return out, nil
	}
	ids, err := pinIDs(ctx, s.DB, a.User.ID)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		out[id] = i
	}
	return out, nil
}

// Pin adds a folder to the end of the person's pins (again is a no-op).
func (s *Service) Pin(ctx context.Context, a Actor, id uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if m, rel, ok := s.resolveHostNode(ctx, id); ok && rel != "" {
		n, _, err := s.hostGet(ctx, a, m, rel)
		if err != nil {
			return err
		}
		if n.Kind != "folder" {
			return errf(ErrInvalid, "only folders can be pinned")
		}
		if n.overrideFor(RankViewer) {
			return ErrNotFound
		}
		// Ensure the host entry is durably persisted for restarts.
		_, _ = s.DB.Exec(ctx, `INSERT INTO host_mount_entries (id, mount_name, rel_path) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`, id.String(), m.Name, rel)
	} else {
		n, err := s.loadNode(ctx, s.DB, a, id, false)
		if err != nil {
			return err
		}
		if n.Kind != "folder" {
			return errf(ErrInvalid, "only folders can be pinned")
		}
		if n.overrideFor(RankViewer) {
			return ErrNotFound
		}
	}
	// Check pin limits before opening tx so SQLite single-connection pools never deadlock.
	existingIDs, err := pinIDs(ctx, s.DB, a.User.ID)
	if err != nil {
		return err
	}
	for _, x := range existingIDs {
		if x == id {
			return nil
		}
	}
	if len(existingIDs) >= maxPins {
		visibleDB, err := s.openableNodes(ctx, personOf(a), existingIDs)
		if err != nil {
			return err
		}
		visibleHost, _ := s.openableHostPins(ctx, personOf(a), existingIDs, visibleDB)
		if len(visibleDB)+len(visibleHost) >= maxPins {
			return errf(ErrInvalid, "you can pin up to 50 folders")
		}
	}
	if len(existingIDs) >= maxPinRows {
		return errf(ErrInvalid, "remove your unavailable pins first")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Serialise one person's pin changes so the count and positions hold.
		if err := lockPins(ctx, tx, a.User.ID); err != nil {
			return err
		}
		ids, err := pinIDs(ctx, tx, a.User.ID)
		if err != nil {
			return err
		}
		for _, x := range ids {
			if x == id {
				return nil
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO pins (user_id, node_id, position)
			VALUES ($1, $2, (SELECT coalesce(max(position), 0) + 1 FROM pins WHERE user_id = $1))`, a.User.ID, id)
		return err
	})
}

func (s *Service) Unpin(ctx context.Context, a Actor, id uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	_, err := s.DB.Exec(ctx, `DELETE FROM pins WHERE user_id = $1 AND node_id = $2`, a.User.ID, id)
	return err
}

// DropHiddenPins removes the person's pins that are hidden now (see
// PinList.Hidden) and says how many went.
func (s *Service) DropHiddenPins(ctx context.Context, a Actor) (int, error) {
	if a.User == nil {
		return 0, ErrUnauthorized
	}
	ids, err := pinIDs(ctx, s.DB, a.User.ID)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	visible, err := s.openableNodes(ctx, personOf(a), ids)
	if err != nil {
		return 0, err
	}
	visibleHost, _ := s.openableHostPins(ctx, personOf(a), ids, visible)
	keep := make([]uuid.UUID, 0, len(visible)+len(visibleHost))
	for _, n := range visible {
		keep = append(keep, n.ID)
	}
	for id := range visibleHost {
		keep = append(keep, id)
	}
	removed := 0
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockPins(ctx, tx, a.User.ID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM pins WHERE user_id = $1 AND NOT (node_id = ANY($2))
			AND ($3::uuid IS NULL OR node_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $3))`, a.User.ID, keep, scopeRoot(a))
		removed = int(tag.RowsAffected())
		return err
	})
	return removed, err
}

// ReorderPins puts the listed pins first, in that order; the rest keep
// their relative order after them. Unknown ids are ignored.
func (s *Service) ReorderPins(ctx context.Context, a Actor, ids []uuid.UUID) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if len(ids) > maxPinRows {
		return errf(ErrInvalid, "too many ids")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockPins(ctx, tx, a.User.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `WITH wanted AS (SELECT id, ord FROM unnest($2::uuid[]) WITH ORDINALITY AS w(id, ord)),
			ranked AS (
				SELECT p.node_id, row_number() OVER (ORDER BY w.ord NULLS LAST, p.position, p.created_at) AS pos
				FROM pins p LEFT JOIN wanted w ON w.id = p.node_id WHERE p.user_id = $1)
			UPDATE pins p SET position = r.pos FROM ranked r WHERE p.user_id = $1 AND p.node_id = r.node_id`, a.User.ID, ids)
		return err
	})
}

func lockPins(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pins:' || $1::text, 0))`, user)
	return err
}

// pinIDs is the person's pinned node ids in their order, available or not.
func pinIDs(ctx context.Context, q querier, user uuid.UUID) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT node_id FROM pins WHERE user_id = $1 ORDER BY position, created_at`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// personOf is the caller as a person, without a token's folder limit.
func personOf(a Actor) Actor {
	a.Scope = nil
	return a
}

// openableNodes is the items (pinned, visited) a can open, not trashed and not reached
// only through an admin override, in the order of ids.
func (s *Service) openableNodes(ctx context.Context, a Actor, ids []uuid.UUID) ([]*Node, error) {
	out := []*Node{}
	if len(ids) == 0 {
		return out, nil
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3) AND n.trashed_at IS NULL`, uid, staff, ids)
	if err != nil {
		return nil, err
	}
	nodes, err := s.collect(ctx, a, rows)
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]*Node{}
	for _, n := range nodes {
		if !n.overrideFor(RankViewer) {
			byID[n.ID] = n
		}
	}
	for _, id := range ids {
		if n, ok := byID[id]; ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// readablePaths is the folders above each node, from the top, in one query.
// Folders the person can't open themselves are "…" with no id; ones outside
// a folder-limited token's folder are left out. "Themselves" is the rule of
// every personal feature: grants, and an admin's implicit access outside
// restricted folders (drive_access_rank's p_admin), never the override
// inside one. Search paths (addPaths) read alike.
func (s *Service) readablePaths(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID][]PathSegment, error) {
	out := map[uuid.UUID][]PathSegment{}
	if len(ids) == 0 {
		return out, nil
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `WITH anc AS (
			SELECT np.descendant_id AS d, np.depth, np.ancestor_id AS id
			FROM node_paths np WHERE np.descendant_id = ANY($1) AND np.depth > 0
		), readable AS (
			SELECT r.id FROM drive_readable($2::uuid, $3::boolean, $5, (SELECT array_agg(DISTINCT id) FROM anc)) AS r(id)
		)
		SELECT anc.d, anc.id, CASE WHEN n.parent_id IS NULL THEN 'Drive' ELSE n.name END,
			anc.id IN (SELECT id FROM readable)
		FROM anc JOIN nodes n ON n.id = anc.id
		WHERE $4::uuid IS NULL OR anc.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $4)
		ORDER BY anc.d, anc.depth DESC`, ids, uid, staff, scopeRoot(a), a.User.IsAdmin())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			d, id    uuid.UUID
			name     string
			readable bool
		)
		if err := rows.Scan(&d, &id, &name, &readable); err != nil {
			return nil, err
		}
		seg := PathSegment{Name: "…"}
		if readable {
			seg.ID, seg.Name = &id, name
		}
		out[d] = append(out[d], seg)
	}
	return out, rows.Err()
}


// openableHostPins resolves pinned IDs that belong to nested host-mounted
// folders (entries not in the managed nodes table) and builds their PinnedNode
// with full parent breadcrumbs.
func (s *Service) openableHostPins(ctx context.Context, a Actor, ids []uuid.UUID, dbNodes []*Node) (map[uuid.UUID]*PinnedNode, error) {
	out := map[uuid.UUID]*PinnedNode{}
	if s.hostMounts == nil || len(ids) == 0 {
		return out, nil
	}
	inDB := make(map[uuid.UUID]bool, len(dbNodes))
	for _, n := range dbNodes {
		inDB[n.ID] = true
	}
	for _, id := range ids {
		if inDB[id] {
			continue
		}
		m, rel, ok := s.resolveHostNode(ctx, id)
		if !ok || rel == "" {
			continue
		}
		n, crumbs, err := s.hostGet(ctx, a, m, rel)
		if err != nil || n == nil || n.Kind != "folder" || n.overrideFor(RankViewer) {
			continue
		}
		p := &PinnedNode{Node: n, Path: crumbs}
		if p.Path == nil {
			p.Path = []PathSegment{}
		}
		if len(p.Path) > 0 {
			loc := p.Path[len(p.Path)-1]
			p.Location = &loc
		}
		out[id] = p
	}
	return out, nil
}
