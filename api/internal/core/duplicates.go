package core

import (
	"bytes"
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
)

// Duplicates come in two kinds. Exact: current versions with the same
// sha256. Near: files whose content vectors (the mean of their chunk
// vectors, version_vectors) are almost the same, such as a revision of a
// spec or a re-exported drawing. Near pairs are found once per vector by an
// HNSW lookup in the background (IndexSimilar), so listing them is a join.

const (
	// Calibrated on EmbeddingGemma 2 mean vectors: a lightly edited
	// revision of a spec scores ~0.986, two invoices off one template
	// ~0.94, two different specs ~0.84.
	nearDefault    = 0.96
	nearStored     = 0.92 // pairs kept; the lowest min_similarity allowed
	nearNeighbours = 20   // nearest vectors looked at per version
	maxNearPairs   = 100000
)

// vectorSQL is a version's content vector from its chunks ($1 = version):
// filename-only chunks are left out, or every IMG_0001.jpg would be a near
// copy of IMG_0002.jpg.
const vectorSQL = `SELECT l2_normalize(avg(c.embedding)) FROM chunks c
	WHERE c.version_id = $1 AND c.embedding IS NOT NULL AND NOT (c.locator ? 'filename')`

type DuplicateItem struct {
	Node *Node `json:"node"`
	// Location is the folder it's in, when the caller can open it.
	Location *PathSegment `json:"location,omitempty"`
	// Similarity (0-1) to the file asked about; near matches only.
	Similarity *float64 `json:"similarity,omitempty"`
}

type DuplicateGroup struct {
	SHA256      string `json:"sha256,omitempty"`
	Size        int64  `json:"size,omitempty"`        // bytes per copy (exact)
	Reclaimable int64  `json:"reclaimable,omitempty"` // size × (copies - 1)
	// Similarity is the weakest link that joins the group (near).
	Similarity *float64        `json:"similarity,omitempty"`
	Items      []DuplicateItem `json:"items"`
}

type DuplicatesResult struct {
	Kind             string           `json:"kind"`
	MinSimilarity    *float64         `json:"min_similarity,omitempty"`
	Groups           []DuplicateGroup `json:"groups"`
	TotalGroups      int              `json:"total_groups"`
	TotalFiles       int              `json:"total_files"`
	TotalReclaimable int64            `json:"total_reclaimable"`
	NextCursor       *string          `json:"next_cursor"`
}

type DuplicatesIn struct {
	Folder        *uuid.UUID
	Kind          string // exact (default) | near
	MinSimilarity float64
	Cursor        string
	Limit         int
}

// group is a duplicate set before its nodes are loaded.
type group struct {
	sha  string
	size int64
	sim  float64
	ids  []uuid.UUID
}

// Duplicates lists duplicate sets under a folder, or across the whole drive
// for admins. Only files the caller can read count, so a set never shows
// (or counts) a copy they couldn't open.
func (s *Service) Duplicates(ctx context.Context, a Actor, in DuplicatesIn) (*DuplicatesResult, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	switch in.Kind {
	case "", "exact":
		in.Kind = "exact"
	case "near":
	default:
		return nil, errf(ErrInvalid, "kind must be exact or near")
	}
	minSim, err := checkSimilarity(in.MinSimilarity)
	if err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 50
	}
	folder := in.Folder
	if folder == nil {
		folder = scopeRoot(a)
	}
	if folder == nil && !a.User.IsAdmin() {
		return nil, errf(ErrForbidden, "only admins can look across the whole drive; pick a folder")
	}
	if folder != nil {
		n, err := s.loadNode(ctx, s.DB, a, *folder, false)
		if err != nil {
			return nil, err
		}
		if n.Kind != "folder" {
			return nil, errf(ErrInvalid, "not a folder")
		}
	}
	uid, staff := userArgs(a)
	b := sqlArgs{uid, staff, a.User.IsAdmin()}
	var groups []group
	if in.Kind == "exact" {
		groups, err = s.exactGroups(ctx, &b, folder)
	} else {
		groups, err = s.nearGroups(ctx, &b, folder, minSim)
	}
	if err != nil {
		return nil, err
	}

	out := &DuplicatesResult{Kind: in.Kind, Groups: []DuplicateGroup{}, TotalGroups: len(groups)}
	if in.Kind == "near" {
		out.MinSimilarity = &minSim
	}
	for _, g := range groups {
		out.TotalFiles += len(g.ids)
		out.TotalReclaimable += g.size * int64(len(g.ids)-1)
	}
	offset := decodeOffset(in.Cursor)
	page := groups[min(offset, len(groups)):min(offset+in.Limit, len(groups))]
	if offset+in.Limit < len(groups) {
		out.NextCursor = encodeOffset(offset + in.Limit)
	}
	var ids []uuid.UUID
	for _, g := range page {
		ids = append(ids, g.ids...)
	}
	items, err := s.duplicateItems(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	for _, g := range page {
		dg := DuplicateGroup{Items: []DuplicateItem{}}
		if in.Kind == "exact" {
			dg.SHA256, dg.Size = g.sha, g.size
		} else {
			dg.Similarity = &g.sim
		}
		for _, id := range g.ids {
			if it, ok := items[id]; ok {
				dg.Items = append(dg.Items, it)
			}
		}
		if len(dg.Items) < 2 {
			continue // a token scope hid the rest
		}
		// Oldest first: usually the original.
		sort.Slice(dg.Items, func(i, j int) bool {
			x, y := dg.Items[i].Node, dg.Items[j].Node
			if !x.CreatedAt.Equal(y.CreatedAt) {
				return x.CreatedAt.Before(y.CreatedAt)
			}
			return x.ID.String() < y.ID.String()
		})
		if in.Kind == "exact" {
			dg.Reclaimable = dg.Size * int64(len(dg.Items)-1)
		}
		out.Groups = append(out.Groups, dg)
	}
	s.emitNow(ctx, a, EventIn{Type: "search.performed", Routine: true, NodeID: folder,
		Data: map[string]any{"duplicates": in.Kind, "results": out.TotalGroups}})
	return out, nil
}

func checkSimilarity(v float64) (float64, error) {
	if v == 0 {
		return nearDefault, nil
	}
	if v < nearStored || v > 1 {
		return 0, errf(ErrInvalid, "min_similarity must be between 0.92 and 1")
	}
	return v, nil
}

// inFolder is the condition that keeps nodes n under folder, if any.
func inFolder(b *sqlArgs, alias string, folder *uuid.UUID) string {
	if folder == nil {
		return ""
	}
	return ` AND ` + alias + `.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = ` + b.add(*folder) + `)`
}

// exactGroups: hash groups first (cheap, no access checks), then the
// readable members of just those, regrouped. Biggest savings first.
func (s *Service) exactGroups(ctx context.Context, b *sqlArgs, folder *uuid.UUID) ([]group, error) {
	// The SQL is built before *b is read: it adds the folder argument.
	sql := `WITH f AS MATERIALIZED (
			SELECT n.id, v.sha256, v.size FROM nodes n JOIN versions v ON v.id = n.current_version_id
			WHERE n.kind = 'file' AND n.trashed_at IS NULL AND v.sha256 IS NOT NULL AND v.size > 0` + inFolder(b, "n", folder) + `
		), d AS MATERIALIZED (
			SELECT f.* FROM f WHERE f.sha256 IN (SELECT sha256 FROM f GROUP BY sha256 HAVING count(*) > 1)
		)
		SELECT d.sha256, max(d.size), array_agg(d.id ORDER BY d.id) FROM d
		WHERE d.id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT id FROM d)))
		GROUP BY d.sha256 HAVING count(*) > 1
		ORDER BY max(d.size) * (count(*) - 1) DESC, d.sha256`
	rows, err := s.DB.Query(ctx, sql, *b...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []group
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.sha, &g.size, &g.ids); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// nearGroups joins the stored pairs to current, untrashed versions in
// scope that the caller can read, then merges pairs into sets (union-find:
// linear in the pairs). Exact copies are left to the exact listing.
func (s *Service) nearGroups(ctx context.Context, b *sqlArgs, folder *uuid.UUID, minSim float64) ([]group, error) {
	ps := b.add(minSim)
	sql := `WITH p AS MATERIALIZED (
			SELECT na.id AS a, nb.id AS b, nd.similarity
			FROM near_duplicates nd
			JOIN versions va ON va.id = nd.a JOIN nodes na ON na.id = va.node_id AND na.current_version_id = va.id
			JOIN versions vb ON vb.id = nd.b JOIN nodes nb ON nb.id = vb.node_id AND nb.current_version_id = vb.id
			WHERE nd.similarity >= ` + ps + ` AND na.trashed_at IS NULL AND nb.trashed_at IS NULL
			  AND coalesce(va.sha256 <> vb.sha256, true)` + inFolder(b, "na", folder) + inFolder(b, "nb", folder) + `
		), r AS MATERIALIZED (
			SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT a FROM p UNION SELECT b FROM p)) AS id
		)
		SELECT p.a, p.b, p.similarity FROM p
		WHERE p.a IN (SELECT id FROM r) AND p.b IN (SELECT id FROM r)
		ORDER BY p.similarity DESC LIMIT ` + itoa(maxNearPairs)
	rows, err := s.DB.Query(ctx, sql, *b...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parent := map[uuid.UUID]uuid.UUID{}
	var find func(uuid.UUID) uuid.UUID
	find = func(x uuid.UUID) uuid.UUID {
		p, ok := parent[x]
		if !ok || p == x {
			parent[x] = x
			return x
		}
		root := find(p)
		parent[x] = root
		return root
	}
	type edge struct {
		a   uuid.UUID
		sim float64
	}
	var edges []edge
	for rows.Next() {
		var x, y uuid.UUID
		var sim float32
		if err := rows.Scan(&x, &y, &sim); err != nil {
			return nil, err
		}
		if rx, ry := find(x), find(y); rx != ry {
			parent[ry] = rx
		}
		edges = append(edges, edge{x, float64(sim)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sets := map[uuid.UUID]*group{}
	for id := range parent {
		r := find(id)
		g := sets[r]
		if g == nil {
			g = &group{sim: 1}
			sets[r] = g
		}
		g.ids = append(g.ids, id)
	}
	for _, e := range edges {
		g := sets[find(e.a)]
		g.sim = min(g.sim, e.sim)
	}
	out := make([]group, 0, len(sets))
	for _, g := range sets {
		sort.Slice(g.ids, func(i, j int) bool { return bytes.Compare(g.ids[i][:], g.ids[j][:]) < 0 })
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].sim != out[j].sim {
			return out[i].sim > out[j].sim
		}
		return bytes.Compare(out[i].ids[0][:], out[j].ids[0][:]) < 0
	})
	return out, nil
}

// duplicateItems loads nodes with the caller's access and names their folders.
func (s *Service) duplicateItems(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID]DuplicateItem, error) {
	out := map[uuid.UUID]DuplicateItem{}
	if len(ids) == 0 {
		return out, nil
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3)`, uid, staff, ids)
	if err != nil {
		return nil, err
	}
	nodes, err := s.collect(ctx, a, rows)
	if err != nil {
		return nil, err
	}
	var parents []uuid.UUID
	for _, n := range nodes {
		if n.ParentID != nil {
			parents = append(parents, *n.ParentID)
		}
	}
	names, err := s.folderNames(ctx, a, parents)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		it := DuplicateItem{Node: n}
		if n.ParentID != nil {
			if name, ok := names[*n.ParentID]; ok {
				id := *n.ParentID
				it.Location = &PathSegment{ID: &id, Name: name}
			}
		}
		out[n.ID] = it
	}
	return out, nil
}

type FileDuplicates struct {
	// Exact are other files with the same bytes; Reclaimable is what
	// removing them would free.
	Exact       []DuplicateItem `json:"exact"`
	Reclaimable int64           `json:"reclaimable"`
	// Near are files with almost the same content, most similar first.
	// Semantic is false when this file has no content vector (not
	// embedded yet, or nothing but a filename to go on).
	Near          []DuplicateItem `json:"near"`
	Semantic      bool            `json:"semantic"`
	MinSimilarity float64         `json:"min_similarity"`
}

// DuplicatesOf finds copies of one file anywhere the caller can read (the
// preview pane). Near matches come from a live HNSW lookup, so a file
// embedded a moment ago already has them.
func (s *Service) DuplicatesOf(ctx context.Context, a Actor, id uuid.UUID, minSim float64) (*FileDuplicates, error) {
	minSim, err := checkSimilarity(minSim)
	if err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" || n.CurrentVersion == nil {
		return nil, errf(ErrInvalid, "only files have duplicates")
	}
	uid, staff := userArgs(a)
	admin := a.User.IsAdmin()
	out := &FileDuplicates{Exact: []DuplicateItem{}, Near: []DuplicateItem{}, MinSimilarity: minSim}
	var exact []uuid.UUID
	if sha := n.CurrentVersion.SHA256; sha != nil && n.CurrentVersion.Size > 0 {
		rows, err := s.DB.Query(ctx, `WITH d AS MATERIALIZED (
				SELECT n.id FROM versions v JOIN nodes n ON n.id = v.node_id AND n.current_version_id = v.id
				WHERE v.sha256 = $4 AND n.id <> $5 AND n.kind = 'file' AND n.trashed_at IS NULL
			)
			SELECT d.id FROM d WHERE d.id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT id FROM d))) LIMIT 100`,
			uid, staff, admin, *sha, id)
		if err != nil {
			return nil, err
		}
		if exact, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return nil, err
		}
	}

	type near struct {
		id  uuid.UUID
		sim float64
	}
	var nears []near
	var vec *pgvector.Vector
	if err := s.DB.QueryRow(ctx, vectorSQL, n.CurrentVersion.ID).Scan(&vec); err != nil {
		return nil, err
	}
	if vec != nil {
		out.Semantic = true
		// A bare index scan for the nearest vectors (nothing joined, so the
		// planner keeps the HNSW index), then the checks on those few.
		rows, err := s.DB.Query(ctx, `WITH k AS MATERIALIZED (
				SELECT vv.version_id, vv.node_id, 1 - (vv.embedding <=> $4) AS sim FROM version_vectors vv
				ORDER BY vv.embedding <=> $4 LIMIT `+itoa(2*nearNeighbours)+`
			), c AS MATERIALIZED (
				SELECT n.id, k.sim FROM k
				JOIN nodes n ON n.id = k.node_id AND n.current_version_id = k.version_id
				JOIN versions v ON v.id = k.version_id
				WHERE n.id <> $5 AND n.trashed_at IS NULL AND k.sim >= $7 AND coalesce(v.sha256 <> $6::text, true)
			)
			SELECT c.id, c.sim FROM c WHERE c.id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT id FROM c)))
			ORDER BY c.sim DESC, c.id LIMIT `+itoa(nearNeighbours), uid, staff, admin, *vec, id, n.CurrentVersion.SHA256, minSim)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var x near
			if err := rows.Scan(&x.id, &x.sim); err != nil {
				return nil, err
			}
			nears = append(nears, x)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	ids := append([]uuid.UUID(nil), exact...)
	for _, x := range nears {
		ids = append(ids, x.id)
	}
	items, err := s.duplicateItems(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	for _, x := range exact {
		if it, ok := items[x]; ok {
			out.Exact = append(out.Exact, it)
			out.Reclaimable += n.CurrentVersion.Size
		}
	}
	for _, x := range nears {
		if it, ok := items[x.id]; ok {
			sim := x.sim
			it.Similarity = &sim
			out.Near = append(out.Near, it)
		}
	}
	return out, nil
}

// IndexSimilar keeps content vectors and near-duplicate pairs current. It
// follows the event log from its own cursor: each file.indexed event at the
// "embedded" stage (re)builds that version's vector and drops its node's
// older ones. Then it pairs new vectors with their nearest neighbours. It
// stops after about budget, so other background work isn't held up; call
// it again to continue. Returns how many vectors it built and paired.
// It reads only up to the event horizon (eventHorizon), so an event that
// commits after a later one is still read.
func (s *Service) IndexSimilar(ctx context.Context, budget time.Duration) (built, paired int, err error) {
	deadline := time.Now().Add(budget)
	horizon, settled, err := s.eventHorizon(ctx, "similar", min(budget, 2*time.Second))
	if err != nil {
		return 0, 0, err
	}
	for settled && time.Now().Before(deadline) {
		n, more, err := s.buildVectors(ctx, horizon)
		built += n
		if err != nil || !more {
			if err != nil {
				return built, paired, err
			}
			break
		}
	}
	for time.Now().Before(deadline) {
		n, err := s.pairVectors(ctx)
		paired += n
		if err != nil || n == 0 {
			return built, paired, err
		}
	}
	return built, paired, nil
}

func (s *Service) buildVectors(ctx context.Context, horizon int64) (built int, more bool, err error) {
	const batch = 500
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO outbox_cursors (name, seq) VALUES ('similar', 0) ON CONFLICT DO NOTHING`); err != nil {
			return err
		}
		var cursor int64
		if err := tx.QueryRow(ctx, `SELECT seq FROM outbox_cursors WHERE name = 'similar' FOR UPDATE`).Scan(&cursor); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT seq, CASE WHEN type = 'file.indexed' AND data->>'stage' = 'embedded'
			THEN data->>'version_id' END FROM events WHERE seq > $1 AND seq <= $2 ORDER BY seq LIMIT `+itoa(batch), cursor, horizon)
		if err != nil {
			return err
		}
		var versions []uuid.UUID
		seen := 0
		for rows.Next() {
			var vid *string
			if err := rows.Scan(&cursor, &vid); err != nil {
				rows.Close()
				return err
			}
			seen++
			if vid != nil {
				if id, err := uuid.Parse(*vid); err == nil {
					versions = append(versions, id)
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		more = seen == batch
		if len(versions) > 0 {
			tag, err := tx.Exec(ctx, `WITH v AS (
					SELECT c.version_id, c.node_id, l2_normalize(avg(c.embedding)) AS e
					FROM chunks c JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id
					WHERE c.version_id = ANY($1) AND c.embedding IS NOT NULL AND NOT (c.locator ? 'filename')
					GROUP BY c.version_id, c.node_id
				), old AS (
					DELETE FROM version_vectors vv USING v WHERE vv.node_id = v.node_id AND vv.version_id <> v.version_id
				), stale AS (
					DELETE FROM near_duplicates WHERE a = ANY($1) OR b = ANY($1)
				)
				INSERT INTO version_vectors (version_id, node_id, embedding) SELECT version_id, node_id, e FROM v
				ON CONFLICT (version_id) DO UPDATE SET embedding = EXCLUDED.embedding, paired = false, created_at = now()`, versions)
			if err != nil {
				return err
			}
			built = int(tag.RowsAffected())
		}
		_, err = tx.Exec(ctx, `UPDATE outbox_cursors SET seq = $1 WHERE name = 'similar'`, cursor)
		return err
	})
	return built, more, err
}

// pairVectors finds the nearest neighbours of up to 100 unpaired vectors
// (one HNSW lookup each, in one statement) and keeps the close ones.
func (s *Service) pairVectors(ctx context.Context) (int, error) {
	if s.DB.IsSQLite() {
		rows, err := s.DB.Query(ctx, `SELECT version_id, embedding FROM version_vectors WHERE NOT paired ORDER BY version_id LIMIT 100`)
		if err != nil {
			return 0, err
		}
		type vecRow struct {
			id  uuid.UUID
			emb string
		}
		var batch []vecRow
		for rows.Next() {
			var r vecRow
			if err := rows.Scan(&r.id, &r.emb); err != nil {
				rows.Close()
				return 0, err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(batch) == 0 {
			return 0, err
		}
		for _, b := range batch {
			nrows, err := s.DB.Query(ctx, `SELECT version_id, (1.0 - cos_dist(embedding, $1)) AS sim FROM version_vectors WHERE version_id <> $2 ORDER BY cos_dist(embedding, $1) LIMIT `+itoa(nearNeighbours), b.emb, b.id)
			if err != nil {
				return 0, err
			}
			type pair struct {
				id  uuid.UUID
				sim float32
			}
			var pairs []pair
			for nrows.Next() {
				var p pair
				if err := nrows.Scan(&p.id, &p.sim); err != nil {
					nrows.Close()
					return 0, err
				}
				if float64(p.sim) >= nearStored {
					pairs = append(pairs, p)
				}
			}
			nrows.Close()
			for _, p := range pairs {
				aID, bID := b.id, p.id
				if aID.String() > bID.String() {
					aID, bID = bID, aID
				}
				if _, err := s.DB.Exec(ctx, `INSERT INTO near_duplicates (a, b, similarity) VALUES ($1, $2, $3) ON CONFLICT (a, b) DO UPDATE SET similarity = EXCLUDED.similarity`, aID, bID, p.sim); err != nil {
					return 0, err
				}
			}
			if _, err := s.DB.Exec(ctx, `UPDATE version_vectors SET paired = true WHERE version_id = $1`, b.id); err != nil {
				return 0, err
			}
		}
		return len(batch), nil
	}
	tag, err := s.DB.Exec(ctx, `WITH batch AS (
			SELECT version_id, embedding FROM version_vectors WHERE NOT paired
			ORDER BY version_id LIMIT 100 FOR UPDATE SKIP LOCKED
		), near AS (
			SELECT DISTINCT ON (least(b.version_id, x.version_id), greatest(b.version_id, x.version_id))
				least(b.version_id, x.version_id) AS a, greatest(b.version_id, x.version_id) AS b, x.sim
			FROM batch b CROSS JOIN LATERAL (
				SELECT vv.version_id, (1 - (vv.embedding <=> b.embedding))::real AS sim FROM version_vectors vv
				WHERE vv.version_id <> b.version_id
				ORDER BY vv.embedding <=> b.embedding LIMIT `+itoa(nearNeighbours)+`) x
			WHERE x.sim >= $1
			ORDER BY least(b.version_id, x.version_id), greatest(b.version_id, x.version_id), x.sim DESC
		), ins AS (
			INSERT INTO near_duplicates (a, b, similarity) SELECT a, b, sim FROM near
			ON CONFLICT (a, b) DO UPDATE SET similarity = EXCLUDED.similarity
		)
		UPDATE version_vectors SET paired = true WHERE version_id IN (SELECT version_id FROM batch)`, nearStored)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
