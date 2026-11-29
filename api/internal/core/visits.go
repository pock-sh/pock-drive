package core

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// "Recently opened by me": each person's own history of what they opened in
// the drive's web app, newest first, with a frecency score for ranking. It
// is private (only the person reads it, through a web session), records
// nothing it can't name to them, and emits no events. Pausing stops
// recording; clearing removes it.

// Opens closer together than 30 minutes are one visit (refreshes, back and
// forth): only the time moves. Within 60 seconds a repeat open writes
// nothing at all. A visit counts half as much a week later (frecencySQL).
const (
	// maxVisitRows is how many items a person's history keeps (the best by
	// frecency).
	maxVisitRows = 200
	// visitSeedDays is how far back the one-off fill from the person's own
	// web activity looks; visitSeedScan bounds the events it reads.
	visitSeedDays = 90
	visitSeedScan = 50000
)

// frecencySQL is a row's score (alias v) decayed to now with a 7-day half-life: its frecency.
const frecencySQL = `v.score * power(0.5, greatest(extract(epoch FROM now() - v.scored_at), 0) / 604800.0)`

// VisitedNode is one item in the person's history.
type VisitedNode struct {
	*Node
	Path      []PathSegment `json:"path"`
	Location  *PathSegment  `json:"location"`
	VisitedAt time.Time     `json:"visited_at"`
	Visits    int           `json:"visits"`
	Frecency  float64       `json:"frecency"`
}

// VisitList is GET /me/visits.
type VisitList struct {
	Items  []*VisitedNode `json:"items"`
	Paused bool           `json:"paused"`
}

// visitsAllowed: the history is the person's own and only the web app reads
// or writes it, never a token (folder-limited or not) or another channel.
func visitsAllowed(a Actor) error {
	if a.User == nil {
		return ErrUnauthorized
	}
	if a.Channel != "web" || a.Scope != nil {
		return errf(ErrForbidden, "recently opened is only available in the drive's web app")
	}
	return nil
}

// RecordVisit notes that the person opened id in the web app. It says
// nothing about the item: whether it exists, can be read or was recorded,
// the answer is the same, and an item they can't open (or reach only
// through an admin override), the root, a generated folder and a shortcut
// are never recorded. Paused: nothing is recorded.
func (s *Service) RecordVisit(ctx context.Context, a Actor, id uuid.UUID) error {
	if err := visitsAllowed(a); err != nil {
		return err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil
	}
	if n.overrideFor(RankViewer) || n.ParentID == nil || n.Generated != nil || n.Kind == "shortcut" {
		return nil
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockVisits(ctx, tx, a.User.ID); err != nil {
			return err
		}
		paused, err := s.seedVisits(ctx, tx, a.User.ID)
		if err != nil || paused {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO recent_visits AS v (user_id, node_id) VALUES ($1, $2)
			ON CONFLICT (user_id, node_id) DO UPDATE SET
				visits = CASE WHEN now() - v.visited_at < interval '30 minutes' THEN v.visits ELSE v.visits + 1 END,
				score = CASE WHEN now() - v.visited_at < interval '30 minutes' THEN v.score ELSE `+frecencySQL+` + 1 END,
				scored_at = CASE WHEN now() - v.visited_at < interval '30 minutes' THEN v.scored_at ELSE now() END,
				visited_at = now()
			WHERE now() - v.visited_at >= interval '60 seconds'`, a.User.ID, id); err != nil {
			return err
		}
		return pruneVisits(ctx, tx, a.User.ID)
	})
}

// Visits is the person's history, newest first: only items they can open
// now (not trashed, not through an admin override). kind is folder, file or
// all; limit 1–100 (default 20).
func (s *Service) Visits(ctx context.Context, a Actor, kind string, limit int) (*VisitList, error) {
	if err := visitsAllowed(a); err != nil {
		return nil, err
	}
	switch kind {
	case "", "all":
		kind = ""
	case "folder", "file":
	default:
		return nil, errf(ErrInvalid, "kind is folder, file or all")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		return nil, errf(ErrInvalid, "limit is at most 100")
	}
	out := &VisitList{Items: []*VisitedNode{}}
	type row struct {
		at       time.Time
		visits   int
		frecency float64
	}
	byID := map[uuid.UUID]row{}
	var ids []uuid.UUID
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockVisits(ctx, tx, a.User.ID); err != nil {
			return err
		}
		paused, err := s.seedVisits(ctx, tx, a.User.ID)
		if err != nil {
			return err
		}
		out.Paused = paused
		rows, err := tx.Query(ctx, `SELECT v.node_id, v.visited_at, v.visits, `+frecencySQL+`
			FROM recent_visits v WHERE v.user_id = $1 ORDER BY v.visited_at DESC`, a.User.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var r row
			if err := rows.Scan(&id, &r.at, &r.visits, &r.frecency); err != nil {
				return err
			}
			ids = append(ids, id)
			byID[id] = r
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	nodes, err := s.openableNodes(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	listed := make([]*Node, 0, limit)
	for _, n := range nodes {
		if (kind == "" || n.Kind == kind) && n.Generated == nil && len(listed) < limit {
			listed = append(listed, n)
		}
	}
	// Folders show the same picture of what's inside as in their parent's listing.
	if err := s.addPreviews(ctx, a, listed); err != nil {
		return nil, err
	}
	if err := s.addThumbnailFallbacks(ctx, a, listed); err != nil {
		return nil, err
	}
	listedIDs := make([]uuid.UUID, 0, len(listed))
	for _, n := range listed {
		listedIDs = append(listedIDs, n.ID)
	}
	paths, err := s.readablePaths(ctx, a, listedIDs)
	if err != nil {
		return nil, err
	}
	for _, n := range listed {
		r := byID[n.ID]
		v := &VisitedNode{Node: n, Path: paths[n.ID], VisitedAt: r.at, Visits: r.visits, Frecency: r.frecency}
		if v.Path == nil {
			v.Path = []PathSegment{}
		}
		if n.ParentID != nil {
			for i := range v.Path {
				if seg := v.Path[i]; seg.ID != nil && *seg.ID == *n.ParentID {
					v.Location = &seg
				}
			}
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}

// ForgetVisits removes one item from the person's history, or all of it
// (id nil). The one-off fill from past activity doesn't run again.
func (s *Service) ForgetVisits(ctx context.Context, a Actor, id *uuid.UUID) error {
	if err := visitsAllowed(a); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockVisits(ctx, tx, a.User.ID); err != nil {
			return err
		}
		// Mark it filled first, so clearing a history never brings the past back.
		if _, err := tx.Exec(ctx, `INSERT INTO recent_visit_prefs (user_id, seeded_at) VALUES ($1, now())
			ON CONFLICT (user_id) DO UPDATE SET seeded_at = coalesce(recent_visit_prefs.seeded_at, now())`, a.User.ID); err != nil {
			return err
		}
		if id != nil {
			_, err := tx.Exec(ctx, `DELETE FROM recent_visits WHERE user_id = $1 AND node_id = $2`, a.User.ID, *id)
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM recent_visits WHERE user_id = $1`, a.User.ID)
		return err
	})
}

// PauseVisits stops (or restarts) recording what the person opens. What is
// already there stays until they clear it.
func (s *Service) PauseVisits(ctx context.Context, a Actor, paused bool) error {
	if err := visitsAllowed(a); err != nil {
		return err
	}
	_, err := s.DB.Exec(ctx, `INSERT INTO recent_visit_prefs (user_id, paused) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET paused = EXCLUDED.paused`, a.User.ID, paused)
	return err
}

// Frecency is the person's own frecency for each of ids they have opened
// (others are absent): one indexed read, for ranking (search's folders
// group). It does no access checks, so use it only to order items already
// checked for the caller, never to list or name anything.
func (s *Service) Frecency(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID]float64, error) {
	out := map[uuid.UUID]float64{}
	if a.User == nil || len(ids) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT v.node_id, `+frecencySQL+` FROM recent_visits v
		WHERE v.user_id = $1 AND v.node_id = ANY($2)`, a.User.ID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var f float64
		if err := rows.Scan(&id, &f); err != nil {
			return nil, err
		}
		out[id] = f
	}
	return out, rows.Err()
}

func lockVisits(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('visits:' || $1::text, 0))`, user)
	return err
}

// seedVisits fills the person's history once, the first time it is used,
// from their own last 90 days in the web app (folders listed, files
// previewed; never through an admin override or another channel), one
// visit per item per day. It says whether they paused it.
func (s *Service) seedVisits(ctx context.Context, tx pgx.Tx, user uuid.UUID) (bool, error) {
	var first, paused bool
	if err := tx.QueryRow(ctx, `INSERT INTO recent_visit_prefs (user_id, seeded_at) VALUES ($1, now())
		ON CONFLICT (user_id) DO UPDATE SET seeded_at = coalesce(recent_visit_prefs.seeded_at, now())
		RETURNING (xmax = 0 OR recent_visit_prefs.seeded_at = now()), paused`, user).Scan(&first, &paused); err != nil {
		return false, err
	}
	if !first || paused {
		return paused, nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO recent_visits (user_id, node_id, visited_at, visits, score, scored_at)
		SELECT $1, d.node_id, max(d.last_at), count(*)::int,
			sum(power(0.5, greatest(extract(epoch FROM now() - d.last_at), 0) / 604800.0)), now()
		FROM (
			SELECT e.node_id, date_trunc('day', e.at) AS day, max(e.at) AS last_at
			FROM (SELECT node_id, at, type, channel, actor_kind FROM events
				WHERE actor_id = $1 ORDER BY seq DESC LIMIT $2) e
			WHERE e.channel = 'web' AND e.actor_kind = 'user' AND e.node_id IS NOT NULL
			  AND e.type IN ('folder.listed', 'file.previewed') AND e.at > now() - make_interval(days => $3)
			GROUP BY e.node_id, date_trunc('day', e.at)
		) d
		JOIN nodes n ON n.id = d.node_id AND n.parent_id IS NOT NULL AND n.trashed_at IS NULL AND n.kind <> 'shortcut'
		GROUP BY d.node_id
		ORDER BY 5 DESC
		LIMIT $4
		ON CONFLICT DO NOTHING`, user, visitSeedScan, visitSeedDays, maxVisitRows)
	return false, err
}

// pruneVisits keeps the person's best maxVisitRows by frecency.
func pruneVisits(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM recent_visits WHERE user_id = $1 AND node_id IN (
		SELECT v.node_id FROM recent_visits v WHERE v.user_id = $1
		ORDER BY `+frecencySQL+` DESC, v.visited_at DESC OFFSET $2)`, user, maxVisitRows)
	return err
}
