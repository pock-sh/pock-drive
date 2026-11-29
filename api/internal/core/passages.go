package core

import (
	"context"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/embed"
)

// Passage is a piece of a document that may answer a question, with what
// a citation needs: the file, its version, where in it, and a link that
// opens it there.
type Passage struct {
	NodeID    uuid.UUID `json:"node_id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"` // "/Drive/Projects/CBUS/Spec.pdf"; folders you can't open show as "…"
	VersionID uuid.UUID `json:"version_id"`
	Version   int       `json:"version"`
	// Page is the PDF page or slide number, when the format has pages.
	Page *int `json:"page,omitempty"`
	// Locator is the position as extracted: page, slide, sheet + row,
	// paragraph, or char offset.
	Locator map[string]any `json:"locator"`
	Text    string         `json:"text"`
	Score   float64        `json:"score"` // relative to the best passage
	// Relevance is absolute, 0-1: the reranker's judgement when it ran,
	// else calibrated from similarity and keyword coverage.
	Relevance float64 `json:"relevance"`
	Match     string  `json:"match"` // semantic | keyword | both
	Link      string  `json:"link"`  // the drive UI, opened at the page
}

type PassagesResult struct {
	// Semantic is false when the embedder is unreachable (keyword only).
	Semantic bool `json:"semantic"`
	// Reranked says the order and relevance come from the reranker.
	Reranked bool         `json:"reranked"`
	Scope    *PathSegment `json:"scope"`
	Passages []Passage    `json:"passages"`
}

const (
	passagesDefault = 8
	passagesMax     = 30
	passagesPerFile = 3 // so an answer can draw on several documents
	passagePool     = 100
)

// Only text passages: image chunks hold a filename, and filename chunks
// stand in for files with no text.
const passageChunk = `c.modality = 'text' AND NOT (c.locator ? 'filename')`

type passageHit struct {
	chunk           int64
	node, version   uuid.UUID
	text            string
	locator         map[string]any
	kwRank, vecRank int
	// exact: holds every word of the question as written; sim: cosine
	// similarity when it was a vector neighbour.
	exact            bool
	sim              float64
	order, relevance float64
}

// Passages retrieves the passages under a folder (or in one file) that best
// answer a question, for the caller's own model to answer from: ranked by
// meaning and keywords together, keyword only when the embedder is down.
// Only files the caller can read are looked at.
func (s *Service) Passages(ctx context.Context, a Actor, id uuid.UUID, question string, k int) (*PassagesResult, error) {
	q := strings.TrimSpace(question)
	if q == "" {
		return nil, errf(ErrInvalid, "question is empty")
	}
	if len(q) > 1000 {
		return nil, errf(ErrInvalid, "question is too long")
	}
	if k <= 0 {
		k = passagesDefault
	}
	k = min(k, passagesMax)
	// The top level means everything the caller can read, as in search:
	// a contractor can't open the root, but can ask about their project.
	var n *Node
	root, err := s.RootID(ctx)
	if err != nil {
		return nil, err
	}
	whole := id == root && scopeRoot(a) == nil
	if whole {
		n = &Node{ID: root, Kind: "folder", Name: "Drive"}
	} else if n, err = s.loadNode(ctx, s.DB, a, id, false); err != nil {
		return nil, err
	}
	if n.Kind == "shortcut" {
		if n.Target == nil {
			return nil, ErrNotFound
		}
		n = n.Target
	}
	uid, staff := userArgs(a)
	admin := a.User.IsAdmin()
	tune := s.tuning()

	var vec *pgvector.Vector
	semantic := false
	if s.Embed.Enabled() {
		ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
		vs, err := s.Embed.Embed(ectx, []string{embed.QueryPrefix(q)})
		cancel()
		if err == nil {
			v := pgvector.NewVector(vs[0])
			vec, semantic = &v, true
		} else {
			s.Log.Warn("query embedding failed; keyword passages only", "err", err)
		}
	}

	hits := map[int64]*passageHit{}
	// add ranks rows into hits and says how many rows came back.
	add := func(rows pgx.Rows, set func(*passageHit, int)) (int, error) {
		defer rows.Close()
		rank, seen := 0, 0
		for rows.Next() {
			var h passageHit
			var dist float64
			var exact bool
			if err := rows.Scan(&h.chunk, &h.node, &h.version, &h.text, &h.locator, &dist, &exact); err != nil {
				return seen, err
			}
			seen++
			if dist > maxCosineDist {
				continue
			}
			if old, ok := hits[h.chunk]; ok {
				h = *old
			}
			h.exact = h.exact || exact
			if dist >= 0 && h.sim == 0 {
				h.sim = 1 - dist
			}
			rank++
			set(&h, rank)
			hits[h.chunk] = &h
		}
		return seen, rows.Err()
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// scope keeps nodes n under the folder (or the one file), and gives
		// the same filter for chunks c; readable keeps the caller's.
		scope := func(b *sqlArgs) (string, string) {
			if whole {
				return `true`, ``
			}
			f := b.add(n.ID)
			if n.Kind == "file" {
				return `n.id = ` + f, ` AND c.node_id = ` + f
			}
			sub := `(SELECT descendant_id FROM node_paths WHERE ancestor_id = ` + f + `)`
			return `n.id IN ` + sub, ` AND c.node_id IN ` + sub
		}
		const from = ` FROM chunks c JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id `
		const cols = `SELECT c.id, c.node_id, c.version_id, c.content, c.locator, `
		readable := func(ids string) string {
			return `c.node_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(` + ids + `)))`
		}

		// Keywords: passages with every word as written first, then those
		// covering the most of the question's telling words in any form
		// (English stems; at least MinCoverage of them).
		tm, err := queryTerms(ctx, tx, q)
		if err != nil {
			return err
		}
		if or := tm.orQuery(); or != "" {
			b := sqlArgs{uid, staff, admin}
			in, cs := scope(&b)
			pq, po := b.add(q), b.add(or)
			exact := `c.tsv @@ websearch_to_tsquery('simple', ` + pq + `)`
			coverage := tm.coverage(&b)
			cond := `(` + exact + ` OR (c.tsv_en @@ ` + po + `::tsquery AND ` + coverage + ` >= ` + itoa(need(len(tm.en), tune.MinCoverage)) + `))`
			sql := cols + `-1::float8, ` + exact + from + `
				WHERE ` + cond + ` AND ` + passageChunk + ` AND n.trashed_at IS NULL AND ` + in + ` AND ` +
				readable(`SELECT DISTINCT c.node_id FROM chunks c WHERE `+cond+cs) + `
				ORDER BY 7 DESC, ` + coverage + ` DESC, ts_rank_cd(c.tsv_en, ` + po + `::tsquery) DESC, c.id LIMIT ` + itoa(passagePool)
			rows, err := tx.Query(ctx, sql, b...)
			if err != nil {
				return err
			}
			if _, err := add(rows, func(h *passageHit, r int) { h.kwRank = r }); err != nil {
				return err
			}
		}
		if vec == nil {
			return nil
		}

		// Meaning. A folder first takes the nearest chunks drive-wide from
		// the HNSW index (a bare scan: joined, the planner drops the index),
		// then keeps those in scope that the caller can read. If too few
		// survive (a small folder in a big drive, or little the caller can
		// read), an exact scan over what they can read in scope is both
		// complete and cheap.
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
			return err
		}
		got := 0
		rank := func(h *passageHit, r int) { h.vecRank = r }
		if n.Kind == "folder" {
			b := sqlArgs{uid, staff, admin}
			in, _ := scope(&b)
			vp := b.add(*vec)
			sql := `WITH k AS MATERIALIZED (
					SELECT c.id, c.embedding <=> ` + vp + ` AS d FROM chunks c WHERE c.embedding IS NOT NULL AND ` + passageChunk + `
					ORDER BY c.embedding <=> ` + vp + ` LIMIT ` + itoa(4*passagePool) + `
				), m AS MATERIALIZED (
					SELECT c.id, c.node_id, c.version_id, c.content, c.locator, k.d, false AS exact FROM k JOIN chunks c ON c.id = k.id
					JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id
					WHERE n.trashed_at IS NULL AND ` + in + `
				)
				SELECT * FROM m WHERE m.node_id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT DISTINCT node_id FROM m)))
				ORDER BY m.d, m.id LIMIT ` + itoa(passagePool)
			rows, err := tx.Query(ctx, sql, b...)
			if err != nil {
				return err
			}
			if got, err = add(rows, rank); err != nil {
				return err
			}
		}
		// Enough to fill k after the per-file cap; else look exhaustively.
		if got < min(passagePool, 4*k) {
			for _, h := range hits {
				h.vecRank = 0
			}
			b := sqlArgs{uid, staff, admin}
			in, cs := scope(&b)
			vp := b.add(*vec)
			// "+ 0" keeps the planner off the index: this scan is exact.
			sql := cols + `c.embedding <=> ` + vp + `, false` + from + `WHERE c.embedding IS NOT NULL AND ` + passageChunk +
				` AND n.trashed_at IS NULL AND ` + in + ` AND ` +
				readable(`SELECT DISTINCT c.node_id FROM chunks c WHERE c.embedding IS NOT NULL`+cs) + `
				ORDER BY (c.embedding <=> ` + vp + `) + 0 LIMIT ` + itoa(passagePool)
			rows, err := tx.Query(ctx, sql, b...)
			if err != nil {
				return err
			}
			_, err = add(rows, rank)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Fuse the two rankings (reciprocal rank), at most a few per file
	// when looking across a folder.
	var list []*passageHit
	topSim := 0.0
	for _, h := range hits {
		for _, r := range []int{h.kwRank, h.vecRank} {
			if r > 0 {
				h.order += 1 / (rrfK + float64(r))
			}
		}
		if h.order > 0 {
			list = append(list, h)
			topSim = max(topSim, h.sim)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].order != list[j].order {
			return list[i].order > list[j].order
		}
		if (list[i].kwRank > 0) != (list[j].kwRank > 0) {
			return list[i].kwRank > 0
		}
		return list[i].chunk < list[j].chunk
	})
	// Hold back weak passages: the reranker's floor when it runs, else the
	// similarity floor for passages found by meaning alone (keyword ones
	// met their coverage floor in SQL).
	reranked := false
	if s.Rerank.Enabled() && len(list) > 0 {
		list, reranked = s.rerankPassages(ctx, q, list, tune)
	}
	if !reranked {
		kept := list[:0]
		for _, h := range list {
			h.relevance = tune.simRelevance(h.sim)
			switch {
			case h.exact:
				h.relevance = max(h.relevance, 0.7)
			case h.kwRank > 0:
				h.relevance = max(h.relevance, 0.35)
			}
			if h.kwRank > 0 || (h.sim >= tune.SimFloor && h.sim >= topSim-tune.SimDrop) {
				kept = append(kept, h)
			}
		}
		list = kept
	}
	perFile := map[uuid.UUID]int{}
	var picked []*passageHit
	for _, h := range list {
		if len(picked) == k {
			break
		}
		if n.Kind == "file" || perFile[h.node] < passagesPerFile {
			perFile[h.node]++
			picked = append(picked, h)
		}
	}

	out := &PassagesResult{Semantic: semantic, Reranked: reranked, Passages: []Passage{}}
	out.Scope = &PathSegment{ID: &n.ID, Name: n.Name}
	if len(picked) > 0 {
		var nodes, versions []uuid.UUID
		for _, h := range picked {
			nodes = append(nodes, h.node)
			versions = append(versions, h.version)
		}
		paths, err := s.filePaths(ctx, a, nodes)
		if err != nil {
			return nil, err
		}
		numbers := map[uuid.UUID]int{}
		rows, err := s.DB.Query(ctx, `SELECT id, number FROM versions WHERE id = ANY($1)`, versions)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var vid uuid.UUID
			var num int
			if err := rows.Scan(&vid, &num); err != nil {
				rows.Close()
				return nil, err
			}
			numbers[vid] = num
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		best := 1 / (rrfK + 1)
		if semantic {
			best *= 2
		}
		if reranked {
			best = picked[0].relevance
		}
		for _, h := range picked {
			score := h.order / best
			if reranked && best > 0 {
				score = h.relevance / best
			}
			fp, ok := paths[h.node]
			if !ok {
				continue // trashed or moved out of reach since
			}
			p := Passage{NodeID: h.node, Name: fp.name, Path: fp.path, VersionID: h.version, Version: numbers[h.version],
				Locator: h.locator, Text: h.text, Score: score, Relevance: round3(h.relevance), Match: "keyword", Link: s.nodeURI(h.node)}
			switch {
			case h.kwRank > 0 && h.vecRank > 0:
				p.Match = "both"
			case h.vecRank > 0:
				p.Match = "semantic"
			}
			if p.Locator == nil {
				p.Locator = map[string]any{}
			}
			if pg := locatorPage(p.Locator); pg > 0 {
				p.Page = &pg
				p.Link += "?page=" + url.QueryEscape(strconv.Itoa(pg))
			}
			out.Passages = append(out.Passages, p)
		}
	}
	s.emitNow(ctx, a, EventIn{Type: "search.performed", Routine: true, NodeID: &n.ID,
		Data: map[string]any{"q": q, "results": len(out.Passages), "semantic": semantic, "reranked": reranked, "passages": true}})
	return out, nil
}

// locatorPage is the page (PDF) or slide (deck) a chunk came from, or 0.
func locatorPage(loc map[string]any) int {
	for _, key := range []string{"page", "slide"} {
		if v, ok := loc[key].(float64); ok && v >= 1 {
			return int(v)
		}
	}
	return 0
}

// questionStop are words too common in questions to say anything.
var questionStop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an and are as at be by can could do does did for from has have how i if in is it its
		me my of on or our please should show tell that the their there these this to us was we were what when where
		which who why will with would you your about any find give list`) {
		questionStop[w] = true
	}
}

type filePath struct{ name, path string }

// ItemPaths is filePaths for callers outside core (MCP search): each id's
// path, as find_similar and find_passages give it. Ids without one are left out.
func (s *Service) ItemPaths(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	paths, err := s.filePaths(ctx, a, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(paths))
	for id, p := range paths {
		out[id] = p.path
	}
	return out, nil
}

// filePaths gives each readable, untrashed node its path from the top, the
// way breadcrumbs show it: folders the caller can't open read "…", and a
// token scoped to a folder sees paths from there.
func (s *Service) filePaths(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID]filePath, error) {
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, `SELECT np.descendant_id, f.name, np.depth = 0, n.parent_id IS NULL, n.name,
			np.depth = 0 OR drive_access_rank($2::uuid, $3::boolean, $4, n.id) >= 1
		FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id JOIN nodes f ON f.id = np.descendant_id
		WHERE np.descendant_id = ANY($1) AND f.trashed_at IS NULL
		  AND ($5::uuid IS NULL OR n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $5))
		ORDER BY np.descendant_id, np.depth DESC`, ids, uid, staff, a.User.IsAdmin(), scopeRoot(a))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	segs := map[uuid.UUID][]string{}
	out := map[uuid.UUID]filePath{}
	for rows.Next() {
		var (
			id                   uuid.UUID
			fname, name          string
			self, isRoot, canSee bool
		)
		if err := rows.Scan(&id, &fname, &self, &isRoot, &name, &canSee); err != nil {
			return nil, err
		}
		switch {
		case isRoot:
			name = "Drive"
		case !canSee:
			name = "…"
		}
		segs[id] = append(segs[id], name)
		if self {
			out[id] = filePath{name: fname, path: "/" + strings.Join(segs[id], "/")}
		}
	}
	return out, rows.Err()
}

// rerankPassages has the cross-encoder judge the best fused passages and
// keeps those over its floor (a passage with every word of the question,
// or with other evidence, needs less), best first. ok is false when the
// reranker failed: the caller falls back to fusion order.
func (s *Service) rerankPassages(ctx context.Context, q string, list []*passageHit, tune SearchTuning) (kept []*passageHit, ok bool) {
	pool := list
	if len(pool) > tune.RerankPool {
		pool = pool[:tune.RerankPool]
	}
	ids := make([]uuid.UUID, 0, len(pool))
	for _, h := range pool {
		ids = append(ids, h.node)
	}
	names := map[uuid.UUID]string{}
	rows, err := s.DB.Query(ctx, `SELECT id, name FROM nodes WHERE id = ANY($1)`, ids)
	if err != nil {
		s.Log.Warn("rerank: names", "err", err)
		return nil, false
	}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if rows.Scan(&id, &name) == nil {
			names[id] = name
		}
	}
	rows.Close()
	docs := make([]string, len(pool))
	for i, h := range pool {
		docs[i] = rerankDoc(names[h.node], []string{h.text}, tune.RerankChars)
	}
	scores, err := s.Rerank.Rerank(ctx, q, docs)
	if err != nil {
		s.Log.Warn("rerank failed; fusion order", "err", err)
		return nil, false
	}
	top := 0.0
	for i, h := range pool {
		h.relevance = tune.rerankRelevance(scores[i])
		top = max(top, h.relevance)
	}
	for _, h := range pool {
		floor := tune.RerankFloor
		if h.sim >= tune.SimFloor || h.kwRank > 0 {
			floor = tune.RerankSupported
		}
		if h.exact || (h.relevance >= floor && h.relevance >= tune.RerankRatio*top) {
			kept = append(kept, h)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].relevance > kept[j].relevance })
	return kept, true
}
