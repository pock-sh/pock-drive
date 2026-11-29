package core

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/pock-sh/pock-drive/api/internal/embed"
)

// Snippet is where a hit matched. Text is an excerpt of the passage; it is
// empty for a video shot or an audio window (Modality "video" / "audio"),
// which hold pictures and sound, not words: their Locator says when (start,
// end, in seconds) and, for a shot, which still shows it (frame: the
// frame-<S> derivative).
type Snippet struct {
	Text     string         `json:"text"`
	Modality string         `json:"modality"` // text | video | audio
	Locator  map[string]any `json:"locator"`
}

type SearchHit struct {
	Node *Node `json:"node"`
	// Score is relative to the first hit of this search (1 = the first) and
	// never increases down the list.
	Score float64 `json:"score"`
	// Relevance is absolute, 0-1: the reranker's judgement when it ran,
	// else calibrated from similarity and keyword coverage. 0 for browsing
	// and the live box.
	Relevance float64   `json:"relevance"`
	Match        string    `json:"match"`
	DisplayTitle string    `json:"display_title,omitempty"`
	SiblingCount int       `json:"sibling_count,omitempty"`
	Snippets     []Snippet `json:"snippets"`
	MatchedMoment *MatchedMoment `json:"matched_moment,omitempty"`
	// Location is the folder the item is in, when the caller can open it.
	Location *PathSegment `json:"location,omitempty"`
	// NameMatch says how the name matched the words (search_names.go):
	// exact, prefix, words, contains, partial, typo or tag. Absent when the
	// name didn't match.
	NameMatch string `json:"name_match,omitempty"`
	// Path is the item's folders from the top, as breadcrumbs show them:
	// folders the caller can't open have no id and read "…".
	Path []PathSegment `json:"path,omitempty"`
}

// FolderHit is a folder in the Folders group of a search (group=folders).
type FolderHit struct {
	SearchHit
	// Pinned: the caller pinned it.
	Pinned bool `json:"pinned,omitempty"`
}

type SearchResult struct {
	Semantic bool `json:"semantic"`
	// Reranked says the order and relevance come from the reranker.
	Reranked bool `json:"reranked"`
	// Hidden counts candidates left out as too weakly related (see
	// SearchIn.All); 0 when nothing was held back.
	Hidden int         `json:"hidden"`
	Items  []SearchHit `json:"items"`
	// Folders is the Folders group (SearchIn.GroupFolders): folders whose
	// name matches, best first, never repeated in Items. MoreFolders counts
	// the further matching folders it left out.
	Folders     []FolderHit `json:"folders,omitempty"`
	MoreFolders int         `json:"more_folders,omitempty"`
	// NextCursor pages a browse (no words); null when this was the last page.
	NextCursor *string `json:"next_cursor"`
	// Capped says a browse looked at only the first maxCandidates matches
	// (before access checks): later pages can't reach past them.
	Capped bool `json:"capped,omitempty"`
}

const (
	rrfK            = 60.0
	candidatePool   = 200
	maxCosineDist   = 0.75 // candidates only: the relevance floor comes later
	snippetsPerNode = 2
)

type hit struct {
	nodeID   uuid.UUID
	kwRank   int
	vecRank  int
	nameRank int
	snippets []Snippet
	chunks   []int64 // the chunk behind each snippet
	// exactText: a passage holds every word as written; exactName: the
	// name holds every telling word.
	exactText, exactName bool
	// nameClass is how the name matched (search_names.go); nameHow names a
	// partial class's source (partial, typo, tag). folder: a folder.
	nameClass int
	nameHow   string
	folder    bool
	sim       float64 // best passage's cosine similarity (0: none)
	// unread: the best passage is a picture, a video shot or a sound, whose
	// text is only the file name: a reranker can't read what matched.
	unread           bool
	passages         []string // best keyword and best semantic passage, for the reranker
	order, relevance float64
}

func (h *hit) literal() bool { return h.exactText || h.exactName }

// plausible: a hit held back by the floor that still has some evidence (a
// keyword or name match, or similarity in the band where answers start). Only
// these count as hidden and come back with all=1; the rest of the vector
// neighbourhood is noise.
func (t SearchTuning) plausible(h *hit) bool {
	return h.kwRank > 0 || h.nameRank > 0 || h.sim >= t.SimLow
}

// addSnippet keeps up to snippetsPerNode passages, each chunk once: the
// keyword side runs first, so a chunk found by both keeps its keyword
// excerpt. The same text at another chunk (a repeated header) is skipped too.
//
// Only text says something of its own. Video shots and audio windows carry
// the file name as content (their vector is the pictures or the sound), so
// they become a snippet with no text, just their time. Picture chunks and a
// file's filename stand-in carry nothing but the name, which the hit shows
// already: no snippet.
func (h *hit) addSnippet(chunk int64, modality, content string, loc map[string]any, q string) {
	if len(h.snippets) >= snippetsPerNode {
		return
	}
	text := ""
	switch {
	case mediaChunk(modality):
	case modality == "image" || content == "":
		return
	default:
		if _, ok := loc["filename"]; ok {
			return
		}
		text = excerpt(content, q)
	}
	for i, c := range h.chunks {
		if c == chunk || (text != "" && h.snippets[i].Text == text) {
			return
		}
	}
	h.chunks = append(h.chunks, chunk)
	h.snippets = append(h.snippets, Snippet{Text: text, Modality: modality, Locator: loc})
}

// mediaChunk: a video shot or audio window, whose content is the file name.
func mediaChunk(modality string) bool { return modality == "video" || modality == "audio" }

func (h *hit) addPassage(content string) {
	if content != "" && len(h.passages) < 2 && (len(h.passages) == 0 || h.passages[0] != content) {
		h.passages = append(h.passages, content)
	}
}

// fallbackRelevance is a hit's 0-1 relevance without a reranker: its
// similarity mapped through the calibration, or what its keywords say.
func (t SearchTuning) fallbackRelevance(h *hit) float64 {
	rel := math.Max(t.simRelevance(h.sim), classRelevance(h.nameClass))
	switch {
	case h.exactName:
		rel = math.Max(rel, 0.8)
	case h.exactText:
		rel = math.Max(rel, 0.7)
	case h.kwRank > 0 || h.nameRank > 0:
		// A partial match of at least MinCoverage of the telling words.
		rel = math.Max(rel, 0.35)
	}
	return rel
}

// SearchIn is one search: words and/or filters. With no words the filters
// alone list matching items, newest first.
type SearchIn struct {
	Q      string
	Folder *uuid.UUID
	Limit  int
	Types  []string   // keys of typeFilters, any of
	After  *time.Time // modified at or after
	Before *time.Time // modified before
	Owner  *uuid.UUID // created by
	// All keeps weak matches the relevance floor would hold back.
	All bool
	// Quick is the live search box: filenames only, no embedding call and no
	// audit event, so it can run on every keystroke.
	Quick bool
	// Lite is the search box looking inside files once typing pauses: the
	// ranked search, at most 5 hits (default 3), no reranker, no audit event,
	// and the query embedding waits at most interactiveEmbedWait.
	Lite bool
	// GroupFolders returns matching folders as their own group
	// (SearchResult.Folders) instead of in Items. Ranked searches only.
	GroupFolders bool
	// NoEvent leaves no search.performed event: the eval harness
	// (internal/searcheval) runs read-only.
	NoEvent bool
	// Mode controls matching strategy: "" / "hybrid" (exact prioritized + semantic),
	// "exact" (filenames + FTS keywords only), or "semantic" (AI embeddings only).
	Mode string
	// Tags filter by effective tags (see tagConds). `tag:` tokens in Q are
	// added to them.
	Tags []TagFilter
	// Sort "tag:<name>" orders a browse by that property (Desc reverses);
	// "" is newest first. Cursor pages a browse.
	Sort   string
	Desc   bool
	Cursor string

	// embedded: queryVec is q's embedding, worked out once by a caller
	// that searches the same words several times (facets); nil when there
	// is none.
	embedded bool
	queryVec *pgvector.Vector
}

// typeFilters are the "type" filter values as SQL over nodes n. Fixed
// strings: no user input reaches them. Extensions count as well as MIME
// types because browsers often upload CAD and 3D files as octet-stream.
var typeFilters = map[string]string{
	"folder":       `n.kind = 'folder'`,
	"image":        fileType(`n.mime LIKE 'image/%' AND n.mime NOT IN ('image/vnd.dwg', 'image/vnd.dxf', 'image/x-dwg')`, "jpe?g|png|gif|webp|heic|heif|tiff?|bmp|svg|avif"),
	"pdf":          fileType(`n.mime = 'application/pdf'`, "pdf"),
	"document":     fileType(`n.mime IN ('application/msword', 'application/rtf', 'text/plain', 'text/markdown') OR n.mime LIKE 'application/vnd.openxmlformats-officedocument.wordprocessingml%'`, "docx?|odt|rtf|pages|txt|md"),
	"spreadsheet":  fileType(`n.mime IN ('application/vnd.ms-excel', 'text/csv') OR n.mime LIKE 'application/vnd.openxmlformats-officedocument.spreadsheetml%'`, "xlsx?|xlsm|csv|ods|numbers"),
	"presentation": fileType(`n.mime = 'application/vnd.ms-powerpoint' OR n.mime LIKE 'application/vnd.openxmlformats-officedocument.presentationml%'`, "pptx?|key|odp"),
	"drawing":      fileType(`n.mime IN ('image/vnd.dwg', 'image/vnd.dxf', 'image/x-dwg')`, "dwg|dxf|dwf|rvt|rfa|ifc|skp|pln|3dm"),
	"model":        fileType(`n.mime LIKE 'model/%'`, "usd[acz]?|glb|gltf|obj|fbx|stl|e57|las|laz|ply|blend|c4d|max"),
	"video":        fileType(`n.mime LIKE 'video/%'`, "mp4|mov|avi|mkv|webm|m4v"),
	"audio":        fileType(`n.mime LIKE 'audio/%'`, "mp3|wav|m4a|aac|flac|ogg"),
	"archive":      fileType(`n.mime IN ('application/zip', 'application/x-7z-compressed', 'application/vnd.rar', 'application/gzip', 'application/x-tar')`, "zip|7z|rar|tar|gz|tgz"),
}

func fileType(mime, exts string) string {
	return `(n.kind = 'file' AND (` + mime + ` OR lower(n.name) ~ '\.(` + exts + `)$'))`
}

// TypeFilters lists the valid "type" values.
func TypeFilters() []string {
	out := make([]string, 0, len(typeFilters))
	for k := range typeFilters {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// sqlArgs numbers placeholders as a query is built.
type sqlArgs []any

func (b *sqlArgs) add(v any) string {
	*b = append(*b, v)
	return "$" + strconv.Itoa(len(*b))
}

const (
	quickLimit     = 8
	maxBrowseLimit = 200   // a browse page; ranked results stop at 100
	maxCandidates  = 20000 // name or filter matches considered before access checks
	// The live box looks at the best 3,000 name matches only: a one- or
	// two-letter query can match most of the drive, and the next keystroke
	// narrows it anyway. Enter runs the full search.
	quickCandidates = 3000
	// partialNameCandidates caps names holding only some of the words.
	partialNameCandidates = 2000
	// Lite searches (the box looking inside files) return a few hits.
	liteLimit, liteMaxLimit = 3, 5
	// How long a search waits for its query's embedding before going on
	// with words and names alone: the results page, and the search box.
	pageEmbedWait        = 3 * time.Second
	interactiveEmbedWait = 400 * time.Millisecond
)

// Search is hybrid: keyword (Postgres full text, literal and English, plus
// filenames) and semantic (EmbeddingGemma 2 vectors), fused with reciprocal
// rank fusion; then, when configured, a cross-encoder reranks the best
// candidates. Weak matches are held back (a similarity or reranker floor),
// so a query about nothing in the drive finds nothing. Permission is part of
// every candidate query, so unreadable items are never even ranked.
func (s *Service) Search(ctx context.Context, a Actor, in SearchIn) (*SearchResult, error) {
	q := strings.TrimSpace(in.Q)
	if len(q) > 500 {
		return nil, errf(ErrInvalid, "query is too long")
	}
	q, tags, err := liftQueryTags(q, in.Tags, in.Quick)
	if err != nil {
		return nil, err
	}
	in.Tags = tags
	browse := q == ""
	sortTag := ""
	if in.Sort != "" {
		name, ok := strings.CutPrefix(in.Sort, "tag:")
		if !ok {
			return nil, errf(ErrInvalid, "sort must be tag:<name>")
		}
		var err error
		if sortTag, err = parseTagName(name); err != nil {
			return nil, err
		}
		if !browse {
			return nil, errf(ErrInvalid, "sort applies to a browse (no q): ranked results keep their order")
		}
	}
	if in.Cursor != "" && !browse {
		return nil, errf(ErrInvalid, "cursor pages a browse (no q): ranked results are one page")
	}
	for _, t := range in.Types {
		if typeFilters[t] == "" {
			return nil, errf(ErrInvalid, "type must be one of "+strings.Join(TypeFilters(), ", "))
		}
	}
	// A folder on its own browses everything under it, newest first.
	filtered := len(in.Types) > 0 || in.After != nil || in.Before != nil || in.Owner != nil || in.Folder != nil || len(in.Tags) > 0
	if q == "" && !filtered {
		return nil, errf(ErrInvalid, "query is empty")
	}
	if in.Quick || browse {
		in.Lite = false
	}
	if in.Quick || in.Lite || browse {
		in.GroupFolders = false
	}
	limit := in.Limit
	switch {
	case in.Quick && (limit <= 0 || limit > 20):
		limit = quickLimit
	case in.Lite && (limit <= 0 || limit > liteMaxLimit):
		limit = liteLimit
	case browse && limit > 100 && limit <= maxBrowseLimit:
	case limit <= 0 || limit > 100:
		limit = 30
	}
	if err := s.folderInScope(ctx, a, in.Folder); err != nil {
		return nil, err
	}
	folder := in.Folder
	if folder == nil && a.Scope != nil && a.Scope.Root != nil {
		folder = a.Scope.Root
	}
	if s.DB.IsSQLite() {
		return s.sqliteSearch(ctx, a, in, q, limit)
	}
	uid, staff := userArgs(a)
	tune := s.tuning()

	// base adds the caller and filters to a query's args and returns the
	// WHERE conditions plus a wrapper that keeps only readable candidates.
	base := func(b *sqlArgs) (string, func(candidates string) string) {
		return searchWhere(b, a, in, folder)
	}
	// The same check per row ($1-$3 are always the caller, from base).
	const perRow = `drive_access_rank($1::uuid, $2::boolean, $3, n.id) >= 1`

	hits := map[uuid.UUID]*hit{}
	get := func(id uuid.UUID) *hit {
		h, ok := hits[id]
		if !ok {
			h = &hit{nodeID: id}
			hits[id] = h
		}
		return h
	}
	pool := candidatePool
	if in.Quick {
		pool = limit
	}

	var vec *pgvector.Vector
	switch {
	case in.embedded:
		vec = in.queryVec
	case q != "" && !in.Quick:
		wait := pageEmbedWait
		if in.Lite {
			wait = interactiveEmbedWait
		}
		vec = s.embedQueryWait(ctx, a, q, wait)
	}
	semantic := vec != nil

	nTerms := 0
	offset, more, capped := decodeOffset(in.Cursor), false, false
	window := maxCandidates
	if s.BrowseCandidates > 0 {
		window = s.BrowseCandidates
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		ids := func(sql string, args sqlArgs, set func(*hit, int)) error {
			rows, err := tx.Query(ctx, sql, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			rank := 0
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				rank++
				set(get(id), rank)
			}
			return rows.Err()
		}
		// named is ids for queries that also return each name and kind.
		named := func(sql string, args sqlArgs, set func(h *hit, rank int, name, kind string)) error {
			rows, err := tx.Query(ctx, sql, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			rank := 0
			for rows.Next() {
				var id uuid.UUID
				var name, kind string
				if err := rows.Scan(&id, &name, &kind); err != nil {
					return err
				}
				rank++
				h := get(id)
				h.folder = kind == "folder"
				set(h, rank, name, kind)
			}
			return rows.Err()
		}
		if browse {
			var b sqlArgs
			where, readable := base(&b)
			// The window (newest, or in sort order, with n.id breaking
			// ties so pages never shift) is counted to say when it was
			// full; one row past the page says another follows.
			order := `n.updated_at DESC, n.id`
			if sortTag != "" {
				// Two lookups per candidate before the window is cut:
				// bounded (bounded.go).
				if err := s.setStatementTimeout(ctx, tx); err != nil {
					return err
				}
				order = tagSortOrder(&b, sortTag, in.Desc)
			}
			var total int
			var page []uuid.UUID
			if err := tx.QueryRow(ctx, `WITH cand AS MATERIALIZED (SELECT n.id FROM nodes n WHERE `+where+` ORDER BY `+order+` LIMIT `+itoa(window)+`)
				SELECT (SELECT count(*) FROM cand), ARRAY(SELECT n.id FROM nodes n WHERE `+readable(`SELECT id FROM cand`)+
				` ORDER BY `+order+` LIMIT `+itoa(limit+1)+` OFFSET `+itoa(offset)+`)`, b...).Scan(&total, &page); err != nil {
				return err
			}
			for i, id := range page {
				get(id).nameRank = i + 1
			}
			more, capped = len(page) > limit, total >= window
			return nil
		}
		lq := strings.ToLower(q)
		if in.Quick {
			// The live box: every word must appear in the name (case and
			// accents aside); best name class first (search_names.go), then
			// folders, then short names.
			var b sqlArgs
			where, readable := base(&b)
			words := namePatterns(queryWordsRaw(lq))
			if len(words) == 0 { // nothing but punctuation: as typed
				for _, w := range queryWordsRaw(lq) {
					words = append(words, foldName(w))
				}
			}
			for _, w := range words {
				where += ` AND ` + sqlFoldedName + ` LIKE ` + b.add("%"+likeEscape(w)+"%")
			}
			nq := newNameQuery(q, nil, nil)
			inner := cheapNameOrder(&b, foldName(lq))
			order := nameOrder(&b, `n.nn`, nq) + `, (n.kind = 'folder') DESC, length(n.name), n.updated_at DESC, n.id`
			return named(`SELECT n.id, n.name, n.kind FROM (SELECT n.*, `+sqlNormName+` AS nn FROM nodes n WHERE `+
				readable(`SELECT n.id FROM nodes n WHERE `+where+` ORDER BY `+inner+` LIMIT `+itoa(quickCandidates))+
				`) n ORDER BY `+order+` LIMIT `+itoa(pool), b, func(h *hit, r int, name, kind string) {
				h.nameRank = r
				h.nameClass = max(nq.class(name, kind, true), nameContains)
			})
		}

		tm, err := queryTerms(ctx, tx, q)
		if err != nil {
			return err
		}
		nTerms = len(tm.en)
		minTerms := need(nTerms, tune.MinCoverage)

		// Filenames: names holding every telling word first (a stem counts:
		// "reports" finds "Report"), then the whole query, then a prefix,
		// then short names; with none, every word as written (stop words
		// only). Then, if that leaves room, names holding at least
		// MinCoverage of the words, most first, unless a page of names
		// already holds them all.
		// Name patterns are matched on the folded name, part by part
		// (890-fifth → 890, fifth).
		pats := namePatterns(tm.names)
		if len(pats) == 0 {
			pats = namePatterns(queryWordsRaw(lq))
		}
		if len(pats) == 0 {
			for _, w := range queryWordsRaw(lq) {
				pats = append(pats, foldName(w))
			}
		}
		nq := newNameQuery(q, tm.words, tm.names)
		rank := 0
		pass := func(partial bool) error {
			var b sqlArgs
			where, readable := base(&b)
			var cover, every, anyOf []string
			for _, pat := range pats {
				p := sqlFoldedName + ` LIKE ` + b.add("%"+likeEscape(pat)+"%")
				cover = append(cover, `(`+p+`)::int`)
				every = append(every, p)
				if len([]rune(pat)) >= 3 {
					anyOf = append(anyOf, p)
				}
			}
			covered := `(` + strings.Join(cover, ` + `) + `)`
			match := strings.Join(every, ` AND `) // trigram index (0045)
			inner, most := ``, maxCandidates
			if partial {
				// Any word narrows; the count keeps enough of them. Common
				// words match much of a drive, so take the first few
				// thousand unordered (full matches came from the strict
				// pass) and order only those.
				match = `(` + strings.Join(anyOf, ` OR `) + `) AND ` + covered + ` BETWEEN ` +
					itoa(need(len(pats), tune.MinCoverage)) + ` AND ` + itoa(len(pats)-1)
				most = partialNameCandidates
			}
			// The pool keeps the best name classes: the whole name, then a
			// prefix, then every word at a word start (normalised names),
			// then folders, then short names. Past maxCandidates matches a
			// cheaper order (no normalising) picks which are looked at.
			order := covered + ` DESC, ` + nameOrder(&b, `n.nn`, nq) + `, (n.kind = 'folder') DESC, length(n.name), n.updated_at DESC, n.id`
			if !partial {
				inner = ` ORDER BY ` + covered + ` DESC, ` + cheapNameOrder(&b, foldName(lq))
			}
			return named(`SELECT n.id, n.name, n.kind FROM (SELECT n.*, `+sqlNormName+` AS nn FROM nodes n WHERE `+
				readable(`SELECT n.id FROM nodes n WHERE `+where+` AND `+match+inner+` LIMIT `+itoa(most))+
				`) n ORDER BY `+order+` LIMIT `+itoa(pool-rank), b, func(h *hit, _ int, name, kind string) {
				rank++
				h.nameRank = rank
				if partial {
					h.nameClass, h.nameHow = max(nq.class(name, kind, false), namePartial), "partial"
					return
				}
				h.exactName = true // every pattern is in the name
				h.nameClass = nq.class(name, kind, true)
			})
		}
		if err := pass(false); err != nil {
			return err
		}
		long := 0
		for _, pat := range pats {
			if len([]rune(pat)) >= 3 {
				long++
			}
		}
		if len(tm.names) > 1 && long > 0 && need(len(pats), tune.MinCoverage) < len(pats) && rank < limit {
			if err := pass(true); err != nil {
				return err
			}
		}
		if err := fuzzyNames(ctx, tx, &rank, pats, tune.MinCoverage, base, get, pool, limit, hits); err != nil {
			return err
		}
		// Tags: a query that is a tag's value or the last part of its name
		// (vitra, chair, Herman Miller) finds the node as surely as its name
		// would. With several words, a node counts as a name match (not an
		// exact one) only when its tags hold every word ("vitra chair":
		// maker vitra, category chair). Tags holding some of the words add
		// nothing: in "model invoice" under a folder tagged model, the
		// inherited tag would otherwise lift every file below past the
		// relevance floor.
		{
			tagged := func(nodes func(b *sqlArgs) string, exact bool) error {
				var b sqlArgs
				where, readable := base(&b)
				in := nodes(&b)
				return ids(`SELECT n.id FROM nodes n WHERE `+readable(`SELECT n.id FROM nodes n WHERE `+where+` AND n.id IN (`+in+`)
					ORDER BY n.updated_at DESC LIMIT `+itoa(maxCandidates))+` ORDER BY n.updated_at DESC, n.id LIMIT `+itoa(pool), b,
					func(h *hit, _ int) {
						if h.nameRank == 0 {
							rank++
							h.nameRank = rank
						}
						// A tag never lifts into a name tier: a tagged folder
						// would lift every file below it.
						if h.nameClass == nameNone {
							h.nameClass, h.nameHow = namePartial, "tag"
						}
						h.exactName = h.exactName || exact
					})
			}
			if err := tagged(func(b *sqlArgs) string { return tagWordNodes(b, []string{lq}) }, true); err != nil {
				return err
			}
			if raw := queryWordsRaw(lq); len(raw) > 1 {
				if err := tagged(func(b *sqlArgs) string { return tagCoverNodes(b, raw) }, false); err != nil {
					return err
				}
			}
		}

		// Keyword over extracted text: passages holding every word as
		// written (the 'simple' index: codes, names, exact phrases) first,
		// then those covering the most telling words in any form
		// (English stems), best ranked first.
		var b sqlArgs
		where, readable := base(&b)
		pq := b.add(q)
		cond := `c.tsv @@ websearch_to_tsquery('simple', ` + pq + `)`
		coverage := `0`
		rankBy := `ts_rank_cd(c.tsv, websearch_to_tsquery('simple', ` + pq + `))`
		if or := tm.orQuery(); or != "" {
			po := b.add(or)
			coverage = tm.coverage(&b)
			cond = `(` + cond + ` OR (c.tsv_en @@ ` + po + `::tsquery AND ` + coverage + ` >= ` + itoa(minTerms) + `))`
			rankBy += ` + ts_rank_cd(c.tsv_en, ` + po + `::tsquery)`
		}
		rows, err := tx.Query(ctx, `SELECT c.id, c.node_id, c.modality, c.content, c.locator, c.tsv @@ websearch_to_tsquery('simple', `+pq+`) AS exact
			FROM chunks c JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id
			WHERE `+cond+` AND `+where+` AND `+
			readable(`SELECT DISTINCT c.node_id FROM chunks c WHERE `+cond)+`
			ORDER BY 6 DESC, `+coverage+` DESC, `+rankBy+` DESC, c.id
			LIMIT `+itoa(candidatePool), b...)
		if err != nil {
			return err
		}
		rank = 0
		for rows.Next() {
			var (
				id                uuid.UUID
				modality, content string
				loc               map[string]any
				exact             bool
				chunk             int64
			)
			if err := rows.Scan(&chunk, &id, &modality, &content, &loc, &exact); err != nil {
				rows.Close()
				return err
			}
			h := get(id)
			if h.kwRank == 0 {
				rank++
				h.kwRank = rank
				h.addPassage(content)
			}
			h.exactText = h.exactText || exact
			// A shot or sound window found by words matched its file name,
			// which the hit shows: it is no evidence of when.
			if !mediaChunk(modality) {
				h.addSnippet(chunk, modality, content, loc, q)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if vec == nil {
			return nil
		}

		// Semantic neighbours. The HNSW scan yields rows nearest first and
		// stops at the limit, so a per-row access check costs little here.
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
			return err
		}
		b = nil
		where, _ = base(&b)
		vp := b.add(*vec)
		rows, err = tx.Query(ctx, `SELECT c.id, c.node_id, c.modality, c.content, c.locator, c.embedding <=> `+vp+`
			FROM chunks c JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id
			WHERE c.embedding IS NOT NULL AND `+where+` AND `+perRow+`
			ORDER BY c.embedding <=> `+vp+` LIMIT `+itoa(candidatePool), b...)
		if err != nil {
			return err
		}
		rank = 0
		for rows.Next() {
			var (
				id                uuid.UUID
				modality, content string
				loc               map[string]any
				dist              float64
				chunk             int64
			)
			if err := rows.Scan(&chunk, &id, &modality, &content, &loc, &dist); err != nil {
				rows.Close()
				return err
			}
			if dist > maxCosineDist {
				continue
			}
			h := get(id)
			if h.vecRank == 0 {
				rank++
				h.vecRank = rank
				h.sim = 1 - dist
				h.unread = modality != "text"
				h.addPassage(content)
			}
			h.addSnippet(chunk, modality, content, loc, q)
		}
		rows.Close()
		return rows.Err()
	})
	if err != nil {
		if sortTag != "" {
			err = tooHeavy(ctx, err)
		}
		return nil, err
	}

	// Fuse: reciprocal rank over the three lists.
	list := make([]*hit, 0, len(hits))
	topSim := 0.0
	for _, h := range hits {
		for _, r := range []int{h.kwRank, h.vecRank, h.nameRank} {
			if r > 0 {
				h.order += 1 / (rrfK + float64(r))
			}
		}
		topSim = math.Max(topSim, h.sim)
		list = append(list, h)
	}
	// Name tiers first (a name that is, starts with, or has every word of
	// what was typed ranks above anything found only inside files; folders
	// before files within a tier), then fusion. Ties are common (one hit top
	// of the keyword list, another top of the vector list): prefer literal
	// evidence, then a stable order.
	tiers := !tune.NoNameTiers && !browse
	lit := func(h *hit) bool { return h.kwRank > 0 || h.nameRank > 0 }
	byOrder := func(l []*hit) {
		sort.Slice(l, func(i, j int) bool {
			a, b := l[i], l[j]
			if tiers {
				if c := cmpTier(a, b); c != 0 {
					return c < 0
				}
			}
			if a.order != b.order {
				return a.order > b.order
			}
			if lit(a) != lit(b) {
				return lit(a)
			}
			return a.nodeID.String() < b.nodeID.String()
		})
	}
	byOrder(list)

	reranked, hidden := false, 0
	if !browse && !in.Quick {
		var kept []*hit
		if s.Rerank.Enabled() && len(list) > 0 && !in.Lite {
			kept, hidden, reranked = s.rerankHits(ctx, q, list, tune, in.All)
		}
		if !reranked {
			// Without a reranker: a meaning-only hit needs the similarity
			// floor and to be near the best; keyword hits got their
			// coverage floor in SQL.
			for _, h := range list {
				h.relevance = tune.fallbackRelevance(h)
				semOK := h.sim >= tune.SimFloor && h.sim >= topSim-tune.SimDrop
				switch {
				case semOK || h.kwRank > 0 || h.nameRank > 0:
					kept = append(kept, h)
				case !tune.plausible(h):
				case in.All:
					kept = append(kept, h)
				default:
					hidden++
				}
			}
			if tune.ByRelevance {
				sort.SliceStable(kept, func(i, j int) bool { return kept[i].relevance > kept[j].relevance })
			}
		}
		// The reranker and ByRelevance order by relevance: names keep
		// their tier above them.
		if tiers {
			sort.SliceStable(kept, func(i, j int) bool { return cmpTier(kept[i], kept[j]) < 0 })
		}
		list = kept
	}
	var group []*hit
	moreFolders := 0
	var pinned map[uuid.UUID]bool
	if in.GroupFolders {
		var err error
		if group, moreFolders, pinned, err = s.folderGroup(ctx, a, list); err != nil {
			return nil, err
		}
		if len(group) > 0 {
			inGroup := map[uuid.UUID]bool{}
			for _, h := range group {
				inGroup[h.nodeID] = true
			}
			rest := list[:0:0]
			for _, h := range list {
				if !inGroup[h.nodeID] {
					rest = append(rest, h)
				}
			}
			list = rest
		}
	}
	if len(list) > limit {
		list = list[:limit]
	}
	ids := make([]uuid.UUID, 0, len(list)+len(group))
	for _, h := range list {
		ids = append(ids, h.nodeID)
	}
	for _, h := range group {
		ids = append(ids, h.nodeID)
	}
	nodes := map[uuid.UUID]*Node{}
	if len(ids) > 0 {
		rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3)`, uid, staff, ids)
		if err != nil {
			return nil, err
		}
		got, err := s.collect(ctx, a, rows)
		if err != nil {
			return nil, err
		}
		for _, n := range got {
			nodes[n.ID] = n
		}
	}
	out := &SearchResult{Semantic: semantic, Reranked: reranked, Hidden: hidden, Items: []SearchHit{}}
	if browse && more {
		out.NextCursor = encodeOffset(offset + limit)
	}
	out.Capped = capped
	toHit := func(h *hit) (SearchHit, bool) {
		n, ok := nodes[h.nodeID]
		if !ok {
			return SearchHit{}, false
		}
		match := "keyword"
		switch {
		case browse:
			match = "filter"
		case h.vecRank > 0 && (h.kwRank > 0 || h.nameRank > 0):
			match = "both"
		case h.vecRank > 0:
			match = "semantic"
		}
		snips := h.snippets
		if snips == nil {
			snips = []Snippet{}
		}
		nm := ""
		if !browse {
			nm = nameMatchLabel(h.nameClass, h.nameHow)
		}
		return SearchHit{Node: n, Relevance: round3(h.relevance), Match: match, Snippets: snips, NameMatch: nm}, true
	}
	scoreSrc := make([]float64, 0, len(list))
	for _, h := range list {
		sh, ok := toHit(h)
		if !ok {
			continue
		}
		out.Items = append(out.Items, sh)
		if reranked {
			scoreSrc = append(scoreSrc, h.relevance)
		} else {
			scoreSrc = append(scoreSrc, h.order)
		}
	}
	monotonicScores(out.Items, scoreSrc)
	for _, h := range group {
		if sh, ok := toHit(h); ok {
			sh.Score = 1
			out.Folders = append(out.Folders, FolderHit{SearchHit: sh, Pinned: pinned[h.nodeID]})
		}
	}
	out.MoreFolders = moreFolders
	all := make([]SearchHit, 0, len(out.Items)+len(out.Folders))
	all = append(all, out.Items...)
	for _, f := range out.Folders {
		all = append(all, f.SearchHit)
	}
	if err := s.addLocations(ctx, a, all); err != nil {
		return nil, err
	}
	if err := s.addPaths(ctx, a, all); err != nil {
		return nil, err
	}
	hitNodes := make([]*Node, len(all))
	for i, h := range all {
		hitNodes[i] = h.Node
	}
	if err := s.addTags(ctx, a, hitNodes); err != nil {
		return nil, err
	}
	copy(out.Items, all[:len(out.Items)])
	for i := range out.Folders {
		out.Folders[i].SearchHit = all[len(out.Items)+i]
	}
	// Lite (the box looking inside files) returns what files say, so it is
	// audited too, but the box asks on every pause in typing: once per
	// distinct query, at most 30 a minute per person (liteAuditRate).
	if in.Lite && !in.NoEvent && liteAuditRate.allowNew(queryVecWho(a), strings.Join(strings.Fields(strings.ToLower(q)), " ")) {
		s.emitNow(ctx, a, EventIn{Type: "search.performed", Routine: true, Data: map[string]any{
			"q": q, "results": len(out.Items), "semantic": semantic, "lite": true}})
	}
	if !in.Quick && !in.Lite && !in.NoEvent {
		data := map[string]any{"q": q, "results": len(out.Items), "semantic": semantic,
			"reranked": reranked, "hidden": hidden, "filters": filtered}
		if in.GroupFolders {
			data["folders"] = len(out.Folders)
		}
		s.emitNow(ctx, a, EventIn{Type: "search.performed", Routine: true, Data: data})
	}
	if hHits := s.hostSearch(ctx, a, in); len(hHits) > 0 {
		seen := map[uuid.UUID]bool{}
		for _, it := range out.Items {
			if it.Node != nil {
				seen[it.Node.ID] = true
			}
		}
		for _, hh := range hHits {
			if hh.Node != nil && !seen[hh.Node.ID] {
				out.Items = append(out.Items, hh)
			}
		}
	}
	return out, nil
}

// liteAuditRate bounds lite searches' audit events per person.
var liteAuditRate = newPersonRate(30, time.Minute)

// cmpTier orders two hits by name tier (higher first) and, within a tier,
// folders first: -1 when a goes first, 1 when b does, 0 to fall through.
func cmpTier(a, b *hit) int {
	ta, tb := nameTier(a.nameClass), nameTier(b.nameClass)
	switch {
	case ta != tb && ta > tb:
		return -1
	case ta != tb:
		return 1
	case ta > 0 && a.folder != b.folder && a.folder:
		return -1
	case ta > 0 && a.folder != b.folder:
		return 1
	}
	return 0
}

// monotonicScores sets each hit's score: its fusion order (or reranker
// relevance) relative to the strongest of the list, capped by the score
// above it, so scores read 1 for the first hit and never increase down the
// list, even where name tiers lift a hit over others with more fusion
// evidence.
func monotonicScores(items []SearchHit, src []float64) {
	top := 0.0
	for _, v := range src {
		top = math.Max(top, v)
	}
	prev := 1.0
	for i := range items {
		s := 1.0
		if i > 0 && top > 0 {
			s = math.Min(prev, src[i]/top)
		}
		items[i].Score = s
		prev = s
	}
}

// searchWhere adds the caller and in's filters (not its words) to a query's
// args and returns the WHERE conditions on nodes n, plus a wrapper that keeps
// only readable candidates. The caller's user, staff and admin flags are
// always $1-$3.
func searchWhere(b *sqlArgs, a Actor, in SearchIn, folder *uuid.UUID) (string, func(candidates string) string) {
	uid, staff := userArgs(a)
	admin := a.User.IsAdmin()
	pu, ps, pa := b.add(uid), b.add(staff), b.add(admin)
	conds := []string{"n.trashed_at IS NULL", "n.parent_id IS NOT NULL", "(n.kind = 'folder' OR n.current_version_id IS NOT NULL)", sqlNotMacNoise}
	if folder != nil {
		f := b.add(*folder)
		conds = append(conds, `n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = `+f+`)`, `n.id <> `+f)
	}
	if len(in.Types) > 0 {
		var ors []string
		for _, t := range in.Types {
			ors = append(ors, typeFilters[t])
		}
		conds = append(conds, "("+strings.Join(ors, " OR ")+")")
	}
	if in.After != nil {
		conds = append(conds, `n.updated_at >= `+b.add(*in.After))
	}
	if in.Before != nil {
		conds = append(conds, `n.updated_at < `+b.add(*in.Before))
	}
	if in.Owner != nil {
		conds = append(conds, `n.created_by = `+b.add(*in.Owner))
	}
	conds = append(conds, tagConds(b, in.Tags)...)
	readable := func(candidates string) string {
		return `n.id IN (SELECT drive_readable(` + pu + `::uuid, ` + ps + `::boolean, ` + pa + `, ARRAY(` + candidates + `)))`
	}
	return strings.Join(conds, " AND "), readable
}

// liftQueryTags moves `tag:` tokens typed in q into the filters. The live
// box (quick) runs while a token is half typed (tag:status:): until it
// parses it is a word.
func liftQueryTags(q string, filters []TagFilter, quick bool) (string, []TagFilter, error) {
	if strings.Contains(q, "tag:") {
		rest, toks := SplitQueryTags(q)
		tags := append([]TagFilter(nil), filters...)
		var words []string
		for _, tok := range toks {
			f, err := ParseTagFilter(tok)
			switch {
			case err == nil:
				tags = append(tags, f)
			case quick:
				words = append(words, "tag:"+tok)
			default:
				return "", nil, err
			}
		}
		q, filters = strings.TrimSpace(rest+" "+strings.Join(words, " ")), tags
	}
	if len(filters) > maxTagFilters {
		return "", nil, errf(ErrInvalid, "at most 20 tag filters")
	}
	return q, filters, nil
}

// rerankHits scores the best fused candidates with the cross-encoder and
// keeps those above its floor (and all literal matches of every word),
// best first. ok is false when the reranker failed: the caller falls back.
func (s *Service) rerankHits(ctx context.Context, q string, list []*hit, tune SearchTuning, all bool) (kept []*hit, hidden int, ok bool) {
	pool := list
	if len(pool) > tune.RerankPool {
		pool = pool[:tune.RerankPool]
	}
	ids := make([]uuid.UUID, len(pool))
	for i, h := range pool {
		ids[i] = h.nodeID
	}
	names := map[uuid.UUID]string{}
	rows, err := s.DB.Query(ctx, `SELECT id, name FROM nodes WHERE id = ANY($1)`, ids)
	if err != nil {
		s.Log.Warn("rerank: names", "err", err)
		return nil, 0, false
	}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err == nil {
			names[id] = name
		}
	}
	rows.Close()
	docs := make([]string, len(pool))
	for i, h := range pool {
		docs[i] = rerankDoc(names[h.nodeID], h.passages, tune.RerankChars)
	}
	t0 := time.Now()
	scores, err := s.Rerank.Rerank(ctx, q, docs)
	if err != nil {
		s.Log.Warn("rerank failed; fusion order", "err", err, "after", time.Since(t0).Round(time.Millisecond))
		return nil, 0, false
	}
	top, topSim := 0.0, 0.0
	for _, h := range list {
		topSim = math.Max(topSim, h.sim)
	}
	judged := make([]float64, len(pool)) // the reranker's own verdict
	for i, h := range pool {
		judged[i] = tune.rerankRelevance(scores[i])
		// A name that is what was typed reads as strong whatever the
		// reranker makes of a bare name.
		h.relevance = math.Max(judged[i], classRelevance(h.nameClass))
		if h.unread {
			// The reranker read only the file's name; its picture, shot or
			// sound is what matched. Similarity judges it, as without a
			// reranker, unless the reranker thinks better of it.
			h.relevance = math.Max(h.relevance, tune.fallbackRelevance(h))
		}
		top = math.Max(top, judged[i])
	}
	var weak []*hit
	for i, h := range pool {
		floor := tune.RerankFloor
		if h.sim >= tune.SimFloor || h.kwRank > 0 || h.nameRank > 0 {
			floor = tune.RerankSupported
		}
		seen := h.unread && h.sim >= tune.SimFloor && h.sim >= topSim-tune.SimDrop
		switch {
		case h.literal() || seen || (judged[i] >= floor && judged[i] >= tune.RerankRatio*top):
			kept = append(kept, h)
		case tune.plausible(h):
			weak = append(weak, h)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].relevance > kept[j].relevance })
	sort.SliceStable(weak, func(i, j int) bool { return weak[i].relevance > weak[j].relevance })
	// Past the pool only literal matches stay, in fusion order.
	for _, h := range list[len(pool):] {
		h.relevance = tune.fallbackRelevance(h)
		switch {
		case h.literal():
			kept = append(kept, h)
		case tune.plausible(h):
			weak = append(weak, h)
		}
	}
	if all {
		return append(kept, weak...), 0, true
	}
	return kept, len(weak), true
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// queryWordsRaw splits a lower-cased query on spaces, as typed (at most 8
// distinct words): the live box matches each literally.
// embedQuery embeds a search's words; nil when embedding is off or fails
// (the search runs on keywords alone).
// A query the same person searched lately is answered from their own
// cache (search_embedcache.go) without asking the embedder.
func (s *Service) embedQuery(ctx context.Context, a Actor, q string) *pgvector.Vector {
	return s.embedQueryWait(ctx, a, q, pageEmbedWait)
}

// embedQueryWait is embedQuery waiting at most wait for a new embedding.
func (s *Service) embedQueryWait(ctx context.Context, a Actor, q string, wait time.Duration) *pgvector.Vector {
	if !s.Embed.Enabled() {
		return nil
	}
	input := embed.QueryPrefix(q)
	key := queryVecKey(s.Embed.Model(), input)
	cache := s.queryVecs(queryVecWho(a)) // per person: search_embedcache.go
	if v, ok := cache.get(key); ok {
		return &v
	}
	ectx, cancel := context.WithTimeout(ctx, wait)
	vs, err := s.Embed.Embed(ectx, []string{input})
	cancel()
	if err != nil {
		s.Log.Warn("query embedding failed; keyword search only", "err", err, "wait", wait)
		return nil
	}
	v := pgvector.NewVector(vs[0])
	cache.put(key, v)
	return &v
}

func queryWordsRaw(lq string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.Fields(lq) {
		if !seen[w] && len(seen) < 8 {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// folderInScope refuses a folder outside a token's root as not found, as
// if it didn't exist: drive_readable knows nothing of scopes, so a search or
// count inside it would reach past the root.
func (s *Service) folderInScope(ctx context.Context, a Actor, folder *uuid.UUID) error {
	if r := scopeRoot(a); r != nil && folder != nil && *folder != *r && !s.isWithin(ctx, *r, *folder) {
		return errf(ErrNotFound, "folder not found")
	}
	return nil
}

func scopeRoot(a Actor) *uuid.UUID {
	if a.Scope != nil {
		return a.Scope.Root
	}
	return nil
}

// addLocations names each hit's folder, the way breadcrumbs do: folders the
// caller can't open stay anonymous.
func (s *Service) addLocations(ctx context.Context, a Actor, hits []SearchHit) error {
	var parents []uuid.UUID
	for _, h := range hits {
		if h.Node.ParentID != nil {
			parents = append(parents, *h.Node.ParentID)
		}
	}
	names, err := s.folderNames(ctx, a, parents)
	if err != nil {
		return err
	}
	for i := range hits {
		if p := hits[i].Node.ParentID; p != nil {
			if name, ok := names[*p]; ok {
				id := *p
				hits[i].Location = &PathSegment{ID: &id, Name: name}
			}
		}
	}
	return nil
}

// folderNames names the folders the caller can open, within the token's
// scope (the root is "Drive"). Others are left out.
func (s *Service) folderNames(ctx context.Context, a Actor, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return folderNamesIn(ctx, s.DB, a, ids)
}

// folderNamesIn is folderNames on q (a transaction's own connection).
func folderNamesIn(ctx context.Context, q querier, a Actor, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	names := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return names, nil
	}
	uid, staff := userArgs(a)
	rows, err := q.Query(ctx, `SELECT n.id, CASE WHEN n.parent_id IS NULL THEN 'Drive' ELSE n.name END FROM nodes n
		WHERE n.id = ANY($4) AND n.id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, $4))
		  AND ($5::uuid IS NULL OR n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $5))`,
		uid, staff, a.User.IsAdmin(), ids, scopeRoot(a))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}

// excerpt returns ~240 characters centered on the exact phrase or densest cluster of meaningful query terms.
func excerpt(content, q string) string {
	content = strings.Join(strings.Fields(content), " ")
	const width = 240
	if len(content) <= width {
		return content
	}
	lc := strings.ToLower(content)
	pq := parseRichSearchQuery(q)

	pos := -1
	// 1) Prefer explicit quoted phrases, then the full natural multi-word phrase
	for _, ph := range pq.Phrases {
		if i := findWordBoundaryIndex(lc, ph); i >= 0 {
			pos = i
			break
		}
	}
	if pos < 0 && pq.FullPhrase != "" {
		if i := findWordBoundaryIndex(lc, pq.FullPhrase); i >= 0 {
			pos = i
		}
	}
	// 2) Otherwise find the densest cluster of meaningful (non-stopword) terms within a 180-char window
	if pos < 0 && len(pq.ContentWords) > 0 {
		type hitPos struct {
			idx int
			w   int
		}
		var occ []hitPos
		for wi, term := range pq.ContentWords {
			if len(term) < 2 {
				continue
			}
			scan := 0
			foundForTerm := 0
			for foundForTerm < 12 && scan < len(lc) {
				rel := findWordBoundaryIndex(lc[scan:], term)
				if rel < 0 {
					break
				}
				abs := scan + rel
				occ = append(occ, hitPos{idx: abs, w: wi})
				scan = abs + len(term)
				foundForTerm++
			}
		}
		if len(occ) > 0 {
			bestCount := 0
			bestPos := occ[0].idx
			for _, a := range occ {
				seen := map[int]bool{}
				for _, b := range occ {
					if b.idx >= a.idx && b.idx <= a.idx+180 {
						seen[b.w] = true
					}
				}
				if len(seen) > bestCount || (len(seen) == bestCount && a.idx < bestPos) {
					bestCount = len(seen)
					bestPos = a.idx
				}
			}
			pos = bestPos
		}
	}
	// 3) Last fallback: first occurrence of any raw word
	if pos < 0 {
		for _, term := range strings.Fields(strings.ToLower(q)) {
			if i := strings.Index(lc, term); i >= 0 && (pos < 0 || i < pos) {
				pos = i
			}
		}
	}
	if pos < 0 {
		pos = 0
	}
	start := pos - width/3
	if start < 0 {
		start = 0
	}
	end := start + width
	if end > len(content) {
		end = len(content)
		start = max(0, end-width)
	}
	// Snap to UTF-8 and clean word boundaries so words aren't sliced mid-letter
	for start > 0 && start < len(content) && content[start]&0xC0 == 0x80 {
		start--
	}
	if start > 0 {
		if sp := strings.IndexByte(content[start:], ' '); sp > 0 && sp < 24 && start+sp+1 < end {
			start += sp + 1
		}
	}
	for end < len(content) && content[end]&0xC0 == 0x80 {
		end++
	}
	if end < len(content) {
		if sp := strings.LastIndexByte(content[start:end], ' '); sp > width/2 {
			end = start + sp
		}
	}
	out := strings.TrimSpace(content[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(content) {
		out += "…"
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

// sqliteSearch handles filename search cleanly on SQLite (avoiding Postgres-only
// pg_trgm/tsvector/SET LOCAL queries) and merges live host-mount filename hits.
func (s *Service) sqliteSearch(ctx context.Context, a Actor, in SearchIn, q string, limit int) (*SearchResult, error) {
	in.Q = q
	out := &SearchResult{Items: make([]SearchHit, 0, limit)}
	seen := map[uuid.UUID]bool{}

	if q != "" && len(in.Tags) == 0 && in.Folder == nil {
		uid, staff := userArgs(a)
		lq := strings.ToLower(q)
		pat := "%" + likeEscape(lq) + "%"
		rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.trashed_at IS NULL AND n.parent_id IS NOT NULL
			AND lower(n.name) LIKE $3 ESCAPE '\'
			AND drive_access_rank($1::uuid, $2::boolean, $4, n.id) >= 1
			ORDER BY (n.kind = 'folder') DESC, lower(n.name) LIMIT $5`,
			uid, staff, pat, a.User.IsAdmin(), limit)
		if err != nil {
			return nil, err
		}
		nodes, err := s.collect(ctx, a, rows)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			score := 0.85
			ln := strings.ToLower(n.Name)
			if ln == lq {
				score = 1.0
			} else if strings.HasPrefix(ln, lq) {
				score = 0.95
			}
			out.Items = append(out.Items, SearchHit{Node: n, Score: score, Match: "name"})
			seen[n.ID] = true
		}
	}

	if hHits, usedSem := s.hostSearchWithSemantic(ctx, a, in); len(hHits) > 0 || usedSem {
		out.Semantic = usedSem
		for _, hh := range hHits {
			if hh.Node != nil && !seen[hh.Node.ID] {
				out.Items = append(out.Items, hh)
				seen[hh.Node.ID] = true
			}
		}
	}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
	}
	return out, nil
}
