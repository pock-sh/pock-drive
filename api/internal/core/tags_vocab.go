package core

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The vocabulary (tree and autocomplete), a property's values, facets for a
// result set, and suggestions for a file. Every count is of distinct nodes
// the caller can read that carry the tag effectively (own or inherited,
// with the nearest level's values shadowing a folder's), so a tag set only
// on nodes the caller can't read, with nothing readable below, never shows.
//
// The tree, autocomplete and values run while people type, so they are
// bounded: a few candidates are picked from the tags table by index, and
// each is counted by walking its carriers a page at a time (walkTags) until
// more than tagCountCap readable ones are found. Past the cap a count says
// 1000 with more: true. Each of these requests is a bounded read
// (bounded.go): out of time, it is ErrBusy.

const (
	maxFacetNodes   = 5000 // a browse's facets look at the newest this many
	facetValues     = 20   // values per property in facets
	suggestSimilar  = 12   // Similar files taken as evidence
	suggestSiblings = 50   // siblings taken as evidence
	maxSuggestions  = 20
	// Each filter group re-counted is one more result set: a ranked search
	// with words, a browse without.
	maxFacetRecounts = 6
	// suggestSiblingPool: the newest siblings access-checked for evidence.
	suggestSiblingPool = 500
	// tagMatchSimilarity is the trigram similarity a typo needs to match
	// in autocomplete (substrings always match).
	tagMatchSimilarity = 0.4
	tagCountCap        = 1000 // carriers counted per tag
	valueCandidates    = 500  // values of one property counted
	walkPages          = 8    // pages of carriers walked per tag at most
	maxCandidatePages  = 4    // pages of candidates tried when many are unreadable
)

// TagNode is one name in the vocabulary tree.
type TagNode struct {
	Name        string `json:"name"`
	Segment     string `json:"segment"` // its last part
	Count       int    `json:"count"`
	More        bool   `json:"more,omitempty"` // Count is the cap; there are more
	HasChildren bool   `json:"has_children"`
	HasValues   bool   `json:"has_values"`
	// Rule is the namespace rule that governs writing the name, if any.
	Rule *TagRule `json:"rule,omitempty"`
}

type TagValue struct {
	Value string `json:"value"` // the first spelling in use
	Count int    `json:"count"`
	More  bool   `json:"more,omitempty"`
}

// TagValues is a property's values, most used first. Count, Numeric, Min
// and Max cover the values that were counted, as far as the caller can
// read them: in facets every value in the result set; in TagValuesOf the
// 500 most tagged values (Capped when there were more), each counted up to
// the cap, so Count is then a lower bound.
type TagValues struct {
	Name    string     `json:"name"`
	Count   int        `json:"count"` // nodes with any value
	Values  []TagValue `json:"values"`
	Numeric bool       `json:"numeric"` // every counted value is a number
	Min     *float64   `json:"min,omitempty"`
	Max     *float64   `json:"max,omitempty"`
	Capped  bool       `json:"capped,omitempty"`
}

// TagMatch is one autocomplete answer: a name, or name:value.
type TagMatch struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
	More  bool   `json:"more,omitempty"`
}

// Facets describe a result set: each property with its top values, and the
// label tree two levels deep. Total is the size of the set looked at;
// Capped says a set counted over was cut short (5,000 browsed, or 100 search
// hits); TotalCapped says so of the fully filtered set Total counts, which
// with a filter on is often whole while a group's wider set is not.
type Facets struct {
	Properties  []TagValues `json:"properties"`
	Labels      []TagNode   `json:"labels"`
	Total       int         `json:"total"`
	Capped      bool        `json:"capped"`
	TotalCapped bool        `json:"total_capped"`
}

// TagSuggestion is a tag the evidence files share: Support of Of carry it.
type TagSuggestion struct {
	Tag     string `json:"tag"`
	Support int    `json:"support"`
	Of      int    `json:"of"`
	From    string `json:"from"` // similar | folder
}

// liveNode: a node that shows in the drive and carries tags.
const liveNode = `n.trashed_at IS NULL AND n.parent_id IS NOT NULL AND n.kind <> 'shortcut' AND (n.kind = 'folder' OR n.current_version_id IS NOT NULL)`

func (s *Service) tagCap() int {
	if s.TagCountCap > 0 {
		return s.TagCountCap
	}
	return tagCountCap
}

// capped is a count as reported: at most the cap, and whether it was more.
func (s *Service) capped(n int) (int, bool) {
	if c := s.tagCap(); n > c {
		return c, true
	}
	return n, false
}

// tagCand is one candidate walkTags counts; branch conditions see its two
// columns as c.a and c.b.
type tagCand struct{ a, b string }

// carrier is a readable node carrying a candidate's tag, from branch br.
type carrier struct {
	br    int
	id    uuid.UUID
	value string
	num   *float64
	at    time.Time
}

// walkTags finds, for each candidate, the readable nodes that carry it.
// Each branch is a condition on tags t for candidate c (base holds the
// args it uses). A carrier is the tag row's node or one below it, live,
// inside folder and the token's scope, where the tag is effective. Carriers
// are walked in pages of cap+1, ordered by (tag row's node, carrier) so a
// page is an index range, and each page is access-checked as a whole. A
// candidate stops once it has more than cap readable carriers (then its
// count is "more"), when its branches run out, or after walkPages pages:
// unreadable carriers can't hide readable ones behind them, and can't make
// a count look bigger than what the caller can read.
func (s *Service) walkTags(ctx context.Context, db txBeginner, a Actor, folder *uuid.UUID, cands []tagCand, base sqlArgs, branches ...string) ([][]carrier, error) {
	out := make([][]carrier, len(cands))
	if len(cands) == 0 {
		return out, nil
	}
	b := append(sqlArgs{}, base...)
	uid, staff := userArgs(a)
	pu, ps, pa := b.add(uid), b.add(staff), b.add(a.User.IsAdmin())
	where := []string{liveNode, tagEffective("p", "t")}
	for _, root := range []*uuid.UUID{folder, scopeRoot(a)} {
		if root != nil {
			r := b.add(*root)
			where = append(where, `p.descendant_id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = `+r+`)`, `p.descendant_id <> `+r)
		}
	}
	page := s.tagCap() + 1
	// The arrays are filled per page; their placeholders stay put.
	at := len(b)
	pI, pBr, pA, pB, pAnc, pID := b.add(nil), b.add(nil), b.add(nil), b.add(nil), b.add(nil), b.add(nil)
	var walks []string
	for k, br := range branches {
		// Tag rows in node order, each walking its subtree in id order
		// (node_paths' primary key) and stopping at a page: the page is
		// the first rows of an ordered merge, never a sort of everything.
		walks = append(walks, `(SELECT t.node_id AS anc, p.descendant_id AS id, t.value, t.num, t.created_at
			FROM (SELECT t.node_id, t.name, t.value, t.num, t.created_at FROM tags t
				WHERE c.br = `+itoa(k)+` AND (`+br+`) AND t.node_id >= c.after_anc) t
			CROSS JOIN LATERAL (SELECT p.descendant_id, p.depth FROM node_paths p JOIN nodes n ON n.id = p.descendant_id
				WHERE p.ancestor_id = t.node_id AND p.descendant_id > (CASE WHEN t.node_id = c.after_anc THEN c.after_id ELSE `+zeroUUID+` END)
					AND `+strings.Join(where, " AND ")+`
				ORDER BY p.descendant_id LIMIT `+itoa(page)+`) p
			ORDER BY t.node_id, p.descendant_id LIMIT `+itoa(page)+`)`)
	}
	sql := `WITH walk AS MATERIALIZED (
			SELECT c.i, c.br, w.* FROM unnest(` + pI + `::int[], ` + pBr + `::int[], ` + pA + `::text[], ` + pB + `::text[], ` + pAnc + `::uuid[], ` + pID + `::uuid[])
				AS c(i, br, a, b, after_anc, after_id)
			CROSS JOIN LATERAL (` + strings.Join(walks, ` UNION ALL `) + `) w)
		SELECT i, br, anc, id, value, num, created_at,
			id IN (SELECT drive_readable(` + pu + `::uuid, ` + ps + `::boolean, ` + pa + `, ARRAY(SELECT DISTINCT id FROM walk)))
		FROM walk`

	type walker struct {
		i, br   int
		anc, id uuid.UUID
	}
	var active []walker
	for i := range cands {
		for k := range branches {
			active = append(active, walker{i: i, br: k})
		}
	}
	readable := make([]map[uuid.UUID]bool, len(cands))
	for i := range readable {
		readable[i] = map[uuid.UUID]bool{}
	}
	// The planner guesses a few carriers per tag row and would read a
	// whole subtree to sort it; with bitmap scans off it walks node_paths'
	// primary key in order and stops at the page. Inside the caller's
	// transaction this is a savepoint, rolled back: the setting ends here.
	q, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer q.Rollback(ctx) //nolint:errcheck
	if _, err := q.Exec(ctx, `SET LOCAL enable_bitmapscan = off`); err != nil {
		return nil, err
	}
	for p := 0; p < walkPages && len(active) > 0; p++ {
		is, brs := make([]int32, len(active)), make([]int32, len(active))
		as, bs := make([]string, len(active)), make([]string, len(active))
		ancs, ids := make([]uuid.UUID, len(active)), make([]uuid.UUID, len(active))
		for j, w := range active {
			is[j], brs[j], as[j], bs[j], ancs[j], ids[j] = int32(w.i), int32(w.br), cands[w.i].a, cands[w.i].b, w.anc, w.id
		}
		b[at], b[at+1], b[at+2], b[at+3], b[at+4], b[at+5] = is, brs, as, bs, ancs, ids
		rows, err := q.Query(ctx, sql, b...)
		if err != nil {
			return nil, err
		}
		type key struct{ i, br int }
		got := map[key]int{}
		last := map[key][2]uuid.UUID{}
		for rows.Next() {
			var (
				i, br   int
				anc     uuid.UUID
				c       carrier
				canRead bool
			)
			if err := rows.Scan(&i, &br, &anc, &c.id, &c.value, &c.num, &c.at, &canRead); err != nil {
				rows.Close()
				return nil, err
			}
			k := key{i, br}
			got[k]++
			if l, ok := last[k]; !ok || afterKey(anc, c.id, l[0], l[1]) {
				last[k] = [2]uuid.UUID{anc, c.id}
			}
			if canRead {
				c.br = br
				readable[i][c.id] = true
				out[i] = append(out[i], c)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// Go on where a page was full and the cap isn't reached yet.
		next := active[:0]
		for _, w := range active {
			k := key{w.i, w.br}
			if got[k] == page && len(readable[w.i]) <= s.tagCap() {
				l := last[k]
				w.anc, w.id = l[0], l[1]
				next = append(next, w)
			}
		}
		active = next
	}
	return out, nil
}

// zeroUUID sorts before every id: where a walk starts.
const zeroUUID = `'00000000-0000-0000-0000-000000000000'::uuid`

// afterKey: (anc, id) sorts after (lanc, lid), as Postgres orders uuids.
func afterKey(anc, id, lanc, lid uuid.UUID) bool {
	if c := bytes.Compare(anc[:], lanc[:]); c != 0 {
		return c > 0
	}
	return bytes.Compare(id[:], lid[:]) > 0
}

// distinctCarriers counts the distinct nodes among carriers.
func distinctCarriers(cs []carrier) int {
	seen := map[uuid.UUID]bool{}
	for _, c := range cs {
		seen[c.id] = true
	}
	return len(seen)
}

// firstSpelling is a value's first spelling among readable carriers.
func firstSpelling(cs []carrier) string {
	var best *carrier
	for i := range cs {
		c := &cs[i]
		if best == nil || c.at.Before(best.at) || (c.at.Equal(best.at) && c.value < best.value) {
			best = c
		}
	}
	if best == nil {
		return ""
	}
	return best.value
}

func clampLimit(n, def, most int) int {
	if n <= 0 {
		return def
	}
	return min(n, most)
}

func lastSegment(name string) string {
	return name[strings.LastIndexByte(name, '.')+1:]
}

// lastSegmentSQL is a tag name's last segment, the expression the
// tags_last_segment indexes serve.
const lastSegmentSQL = `regexp_replace(t.name, '^.*\.', '')`

// candidatePages pages through candidates (most promising first, ranked
// before access checks) until enough survive the walk: when many come
// back unreadable, up to candidatePages pages are tried in all.
func candidatePages(limit int, page func(offset, n int) (int, int, error)) error {
	n := limit * 3
	for p := 0; p < maxCandidatePages; p++ {
		got, kept, err := page(p*n, n)
		if err != nil {
			return err
		}
		if kept >= limit || got < n {
			return nil
		}
	}
	return nil
}

// queryCands reads candidate rows (a, b, rank).
func queryCands(ctx context.Context, q querier, sql string, args sqlArgs) ([]tagCand, []int, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var cands []tagCand
	var ranks []int
	for rows.Next() {
		var c tagCand
		var r int
		if err := rows.Scan(&c.a, &c.b, &r); err != nil {
			return nil, nil, err
		}
		cands, ranks = append(cands, c), append(ranks, r)
	}
	return cands, ranks, rows.Err()
}

// TagTree lists the names directly below prefix (the top level when it is
// empty), most used first.
func (s *Service) TagTree(ctx context.Context, a Actor, prefix string, folder *uuid.UUID, limit int) ([]TagNode, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	if s.DB != nil && s.DB.IsSQLite() {
		nodes := s.hostTagNodesSQLite(ctx, a, prefix)
		if nodes == nil {
			nodes = []TagNode{}
		}
		return nodes, nil
	}
	if err := s.folderInScope(ctx, a, folder); err != nil {
		return nil, err
	}
	limit = clampLimit(limit, 100, 500)
	var b sqlArgs
	cond, child := `true`, `split_part(t.name, '.', 1)`
	if prefix != "" {
		p, err := parseTagName(prefix)
		if err != nil {
			return nil, errf(ErrInvalid, "prefix: "+err.Error())
		}
		cond = `t.name LIKE ` + b.add(likeEscape(p)+".%")
		child = b.add(p+".") + `::text || split_part(substr(t.name, ` + itoa(len(p)+2) + `), '.', 1)`
	}
	// Candidates: the children most tagged first (rows, not access-checked:
	// a cheap guess at the counts).
	cand := `SELECT child, '', 0 FROM (SELECT ` + child + ` AS child FROM tags t WHERE ` + cond + `) x
		GROUP BY child ORDER BY count(*) DESC, child`
	out := []TagNode{}
	var rules []TagRule
	err := s.boundedRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out, err = s.tagTree(ctx, tx, a, b, cand, folder, limit); err != nil {
			return err
		}
		rules, err = loadTagRules(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Rule = ruleFor(rules, out[i].Name)
	}
	return out, nil
}

// tagTree counts the candidates cand gives, a page at a time, in tx.
func (s *Service) tagTree(ctx context.Context, tx pgx.Tx, a Actor, b sqlArgs, cand string, folder *uuid.UUID, limit int) ([]TagNode, error) {
	out := []TagNode{}
	err := candidatePages(limit, func(offset, n int) (int, int, error) {
		cands, _, err := queryCands(ctx, tx, cand+` OFFSET `+itoa(offset)+` LIMIT `+itoa(n), b)
		if err != nil {
			return 0, 0, err
		}
		// Two branches: the name itself, and names below it (the
		// bytewise range `.`..`/`, served by tags_name).
		found, err := s.walkTags(ctx, tx, a, folder, cands, nil,
			`t.name = c.a`, `t.name ~>=~ (c.a || '.') AND t.name ~<~ (c.a || '/')`)
		if err != nil {
			return 0, 0, err
		}
		for i, cs := range found {
			if len(cs) == 0 {
				continue
			}
			t := TagNode{Name: cands[i].a, Segment: lastSegment(cands[i].a)}
			t.Count, t.More = s.capped(distinctCarriers(cs))
			for _, c := range cs {
				t.HasChildren = t.HasChildren || c.br == 1
				t.HasValues = t.HasValues || (c.br == 0 && c.value != "")
			}
			out = append(out, t)
		}
		return len(cands), len(out), nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// TagSearch is autocomplete: names holding q (from three characters or
// with a dot; shorter, names starting with it or whose last part holds
// it), and values holding it; from three characters also near misses by
// trigrams. Exact, then starting with q, then the most used. `name:val`
// looks for values of the properties whose name or last part is name.
func (s *Service) TagSearch(ctx context.Context, a Actor, q string, folder *uuid.UUID, limit int) ([]TagMatch, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil, errf(ErrInvalid, "q is empty")
	}
	if len(q) > 200 {
		return nil, errf(ErrInvalid, "q is too long")
	}
	if err := s.folderInScope(ctx, a, folder); err != nil {
		return nil, err
	}
	limit = clampLimit(limit, 20, 100)
	var b sqlArgs
	nameQ, valQ, pair := q, q, false
	if i := strings.IndexByte(q, ':'); i >= 0 {
		nameQ, valQ, pair = q[:i], strings.TrimSpace(q[i+1:]), q[:i] != ""
	}
	long := func(w string) bool { return utf8.RuneCountInString(w) >= 3 }
	// Every predicate here is served by an index: tags_name (prefix),
	// tags_name_trgm, tags_last_segment(_trgm) and tags_value_trgm (LIKE
	// and %).
	holds := func(col, w string) string {
		m := col + ` LIKE ` + b.add("%"+likeEscape(w)+"%")
		if long(w) {
			m += ` OR ` + col + ` % ` + b.add(w)
		}
		return `(` + m + `)`
	}
	rank := func(col, w string) string {
		pw := b.add(w)
		return `CASE WHEN ` + col + ` = ` + pw + ` THEN 0 WHEN starts_with(` + col + `, ` + pw + `) THEN 1 ELSE 2 END`
	}
	var parts []string
	switch {
	case pair:
		pn := b.add(nameQ)
		m := `(t.name = ` + pn + ` OR ` + lastSegmentSQL + ` = ` + pn + `) AND t.value_key <> ''`
		if valQ != "" {
			m += ` AND ` + holds(`t.value_key`, valQ)
		}
		parts = append(parts, `SELECT t.name, t.value_key, `+rank(`t.value_key`, valQ)+` AS r FROM tags t WHERE `+m)
	default:
		if nameQ != "" && !strings.HasPrefix(q, ":") {
			// A middle segment (`furniture`, `category.furniture`) needs
			// three characters or a dot; shorter, a prefix or the last part.
			var m string
			if long(q) || strings.Contains(q, ".") {
				m = `t.name LIKE ` + b.add("%"+likeEscape(q)+"%")
			} else {
				m = `t.name LIKE ` + b.add(likeEscape(q)+"%") + ` OR ` + lastSegmentSQL + ` LIKE ` + b.add("%"+likeEscape(q)+"%")
			}
			if long(q) {
				m += ` OR ` + lastSegmentSQL + ` % ` + b.add(q)
			}
			parts = append(parts, `SELECT t.name, '' AS value_key, least(`+rank(lastSegmentSQL, q)+`, `+rank(`t.name`, q)+`) AS r
				FROM tags t WHERE (`+m+`)`)
		}
		if valQ != "" {
			parts = append(parts, `SELECT t.name, t.value_key, `+rank(`t.value_key`, valQ)+` AS r FROM tags t
				WHERE t.value_key <> '' AND `+holds(`t.value_key`, valQ))
		}
	}
	if len(parts) == 0 {
		return []TagMatch{}, nil
	}
	cand := `SELECT name, value_key, min(r) FROM (` + strings.Join(parts, ` UNION ALL `) + `) x
		GROUP BY name, value_key ORDER BY min(r), count(*) DESC, name, value_key`
	type match struct {
		TagMatch
		name, key string
		r         int
	}
	var got []match
	err := s.boundedRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// The % operator's threshold, for this transaction.
		if _, err := tx.Exec(ctx, `SELECT set_config('pg_trgm.similarity_threshold', $1, true)`, strconv.FormatFloat(tagMatchSimilarity, 'f', -1, 64)); err != nil {
			return err
		}
		return candidatePages(limit, func(offset, n int) (int, int, error) {
			cands, ranks, err := queryCands(ctx, tx, cand+` OFFSET `+itoa(offset)+` LIMIT `+itoa(n), b)
			if err != nil {
				return 0, 0, err
			}
			found, err := s.walkTags(ctx, tx, a, folder, cands, nil, `t.name = c.a AND (c.b = '' OR t.value_key = c.b)`)
			if err != nil {
				return 0, 0, err
			}
			for i, cs := range found {
				if len(cs) == 0 {
					continue
				}
				m := match{name: cands[i].a, key: cands[i].b, r: ranks[i]}
				value := ""
				if m.key != "" {
					value = firstSpelling(cs)
				}
				m.Tag = TagRef{Name: m.name, Value: value}.String()
				m.Count, m.More = s.capped(distinctCarriers(cs))
				got = append(got, m)
			}
			return len(cands), len(got), nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(got, func(i, j int) bool {
		x, y := got[i], got[j]
		if x.r != y.r {
			return x.r < y.r
		}
		if x.Count != y.Count {
			return x.Count > y.Count
		}
		if x.name != y.name {
			return x.name < y.name
		}
		return x.key < y.key
	})
	out := []TagMatch{}
	for _, m := range got {
		if len(out) == limit {
			break
		}
		out = append(out, m.TagMatch)
	}
	return out, nil
}

// valueRow is one value of a property with the nodes that carry it.
type valueRow struct {
	key, value string
	count      int
	more       bool
	num        *float64
	numeric    bool
}

// tagValues orders a property's values (most used first), keeps those
// holding q and at most limit; numeric, min and max span every row given.
func tagValues(name string, nodes int, rows []valueRow, q string, limit int) TagValues {
	out := TagValues{Name: name, Count: nodes, Values: []TagValue{}, Numeric: len(rows) > 0}
	for _, r := range rows {
		if !r.numeric || r.num == nil {
			out.Numeric = false
			continue
		}
		if out.Min == nil || *r.num < *out.Min {
			out.Min = r.num
		}
		if out.Max == nil || *r.num > *out.Max {
			out.Max = r.num
		}
	}
	if !out.Numeric {
		out.Min, out.Max = nil, nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].count != rows[j].count {
			return rows[i].count > rows[j].count
		}
		return rows[i].key < rows[j].key
	})
	q = strings.ToLower(q)
	for _, r := range rows {
		if len(out.Values) >= limit {
			break
		}
		if q == "" || strings.Contains(r.key, q) {
			out.Values = append(out.Values, TagValue{Value: r.value, Count: r.count, More: r.more})
		}
	}
	return out
}

// TagValuesOf lists a property's values with counts; q narrows the list
// (not the numeric range). The 500 most tagged values are counted (Capped
// when there were more).
func (s *Service) TagValuesOf(ctx context.Context, a Actor, name, q string, folder *uuid.UUID, limit int) (*TagValues, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	if strings.TrimSpace(name) == "" {
		return nil, errf(ErrInvalid, "name is required")
	}
	name, err := parseTagName(name)
	if err != nil {
		return nil, errf(ErrInvalid, "name: "+err.Error())
	}
	if err := s.folderInScope(ctx, a, folder); err != nil {
		return nil, err
	}
	limit = clampLimit(limit, 100, 500)
	var b sqlArgs
	pn := b.add(name)
	var (
		cands  []tagCand
		found  [][]carrier
		capped bool
	)
	err = s.boundedRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		cands, _, err = queryCands(ctx, tx, `SELECT value_key, '', 0 FROM tags t WHERE t.name = `+pn+` AND t.value <> ''
			GROUP BY value_key ORDER BY count(*) DESC, value_key LIMIT `+itoa(valueCandidates+1), b)
		if err != nil {
			return err
		}
		if capped = len(cands) > valueCandidates; capped {
			cands = cands[:valueCandidates]
		}
		found, err = s.walkTags(ctx, tx, a, folder, cands, b, `t.name = `+pn+` AND t.value_key = c.a`)
		return err
	})
	if err != nil {
		return nil, err
	}
	var vals []valueRow
	all := map[uuid.UUID]bool{}
	for i, cs := range found {
		if len(cs) == 0 {
			continue
		}
		r := valueRow{key: cands[i].a, value: firstSpelling(cs), numeric: true}
		r.count, r.more = s.capped(distinctCarriers(cs))
		for _, c := range cs {
			all[c.id] = true
			if c.num == nil {
				r.numeric = false
			} else if r.num == nil || *c.num < *r.num {
				r.num = c.num
			}
		}
		vals = append(vals, r)
	}
	out := tagValues(name, len(all), vals, strings.TrimSpace(q), limit)
	out.Capped = capped
	return &out, nil
}

// TagFacets counts the tags of the result set a search with the same
// parameters gives: with words, the hits it returns (at most 100); without,
// the 5,000 most recently updated readable matches. Each facet group (a
// property's name; for labels, the top-level name) is counted over the
// set its own filters would give without them, so other values stay
// selectable: one more result set per group that has filters, for at most
// maxFacetRecounts groups. The whole request has one time budget.
func (s *Service) TagFacets(ctx context.Context, a Actor, in SearchIn) (*Facets, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	if s.DB != nil && s.DB.IsSQLite() {
		labels := s.hostTagNodesSQLite(ctx, a, "")
		if labels == nil {
			labels = []TagNode{}
		}
		total := 0
		for _, l := range labels {
			total += l.Count
		}
		return &Facets{Properties: []TagValues{}, Labels: labels, Total: total}, nil
	}
	if err := s.folderInScope(ctx, a, in.Folder); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(in.Q)
	if len(q) > 500 {
		return nil, errf(ErrInvalid, "query is too long")
	}
	q, filters, err := liftQueryTags(q, in.Tags, false)
	if err != nil {
		return nil, err
	}
	for _, t := range in.Types {
		if typeFilters[t] == "" {
			return nil, errf(ErrInvalid, "type must be one of "+strings.Join(TypeFilters(), ", "))
		}
	}
	in.Q, in.Tags = q, filters
	in.Quick, in.NoEvent, in.Cursor, in.Sort, in.Desc = false, true, "", "", false

	var keys []string
	for _, f := range filters {
		if g := TagFilterGroup(f); !slices.Contains(keys, g) {
			keys = append(keys, g)
		}
	}
	// Each set below is another result set (with words a full ranked
	// search): re-count at most maxFacetRecounts groups. Groups past those
	// are counted over the fully filtered set (set 0), so they list only the
	// values already chosen.
	if len(keys) > maxFacetRecounts {
		keys = keys[:maxFacetRecounts]
	}
	parent := ctx
	ctx, cancel := s.budget(parent)
	defer cancel()
	if q != "" {
		// Embed the words once for all the searches.
		in.queryVec, in.embedded = s.embedQuery(ctx, a, q), true
	}
	out := &Facets{Properties: []TagValues{}, Labels: []TagNode{}}
	sets := make([][]uuid.UUID, len(keys)+1)
	fill := func(tx pgx.Tx) error {
		for i := range sets {
			fs := filters
			if i > 0 {
				fs = nil
				for _, f := range filters {
					if TagFilterGroup(f) != keys[i-1] {
						fs = append(fs, f)
					}
				}
			}
			ids, capped, err := s.facetSet(ctx, tx, a, in, fs)
			if err != nil {
				return err
			}
			sets[i], out.Capped = ids, out.Capped || capped
			if i == 0 {
				out.TotalCapped = capped
			}
		}
		return nil
	}
	if q != "" {
		// Ranked searches run their own transactions.
		err = fill(nil)
	} else {
		err = s.inTimeout(ctx, fill)
	}
	if err != nil {
		return nil, tooHeavy(parent, err)
	}
	out.Total = len(sets[0])

	var ids []uuid.UUID
	var ks []int32
	for k, set := range sets {
		for _, id := range set {
			ids, ks = append(ids, id), append(ks, int32(k))
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	if keys == nil {
		keys = []string{}
	}
	if err := s.inTimeout(ctx, func(tx pgx.Tx) error { return facetCounts(ctx, tx, out, ids, ks, keys) }); err != nil {
		return nil, tooHeavy(parent, err)
	}
	return out, nil
}

// facetCounts fills out's properties and labels from the sets: m says which
// set each node is in (0: all filters; k: without group keys[k-1]); each tag
// is counted over its group's set.
func facetCounts(ctx context.Context, q querier, out *Facets, ids []uuid.UUID, ks []int32, keys []string) error {
	rows, err := q.Query(ctx, `WITH m AS MATERIALIZED (SELECT * FROM unnest($1::uuid[], $2::int[]) AS m(id, k)),
		eff AS MATERIALIZED (
			SELECT p.descendant_id AS id, t.name, t.value, t.value_key, t.num, t.created_at
			FROM node_paths p JOIN tags t ON t.node_id = p.ancestor_id JOIN nodes n ON n.id = p.descendant_id
			WHERE p.descendant_id IN (SELECT id FROM m) AND n.kind <> 'shortcut' AND `+tagEffective("p", "t")+`
		), pv AS (
			SELECT e.* FROM eff e JOIN m ON m.id = e.id AND m.k = coalesce(array_position($3::text[], e.name), 0) WHERE e.value <> ''
		), lb AS (
			SELECT e.id, e.name FROM eff e JOIN m ON m.id = e.id AND m.k = coalesce(array_position($3::text[], split_part(e.name, '.', 1)), 0)
			WHERE e.value = ''
		)
		SELECT 'p', name, GROUPING(value_key) = 1, coalesce(value_key, ''), coalesce((array_agg(value ORDER BY created_at, value))[1], ''),
			count(DISTINCT id), min(num), coalesce(bool_and(num IS NOT NULL), false)
		FROM pv GROUP BY GROUPING SETS ((name, value_key), (name))
		UNION ALL
		SELECT 'l', x.entry, false, '', '', count(DISTINCT x.id), NULL::double precision, bool_or(x.deeper) FROM (
			SELECT id, split_part(name, '.', 1) AS entry, strpos(name, '.') > 0 AS deeper FROM lb
			UNION ALL
			SELECT id, substring(name from '^[^.]+\.[^.]+'), name ~ '^[^.]+\.[^.]+\.' FROM lb WHERE strpos(name, '.') > 0
		) x GROUP BY x.entry`, ids, ks, keys)
	if err != nil {
		return err
	}
	defer rows.Close()
	props := map[string][]valueRow{}
	nodes := map[string]int{}
	var names []string
	for rows.Next() {
		var (
			kind, name string
			all        bool
			r          valueRow
			// The last column: every value numeric (a property), or
			// deeper labels below (a label).
			numericOrDeeper bool
		)
		if err := rows.Scan(&kind, &name, &all, &r.key, &r.value, &r.count, &r.num, &numericOrDeeper); err != nil {
			return err
		}
		r.numeric = numericOrDeeper
		switch {
		case kind == "l":
			out.Labels = append(out.Labels, TagNode{Name: name, Segment: lastSegment(name), Count: r.count, HasChildren: numericOrDeeper})
		case all:
			nodes[name] = r.count
			names = append(names, name)
		default:
			props[name] = append(props[name], r)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range names {
		out.Properties = append(out.Properties, tagValues(name, nodes[name], props[name], "", facetValues))
	}
	sort.Slice(out.Properties, func(i, j int) bool {
		if out.Properties[i].Count != out.Properties[j].Count {
			return out.Properties[i].Count > out.Properties[j].Count
		}
		return out.Properties[i].Name < out.Properties[j].Name
	})
	sort.Slice(out.Labels, func(i, j int) bool { return out.Labels[i].Name < out.Labels[j].Name })
	return nil
}

// facetSet is the result set facets count over, for one set of filters: a
// ranked search with words, else a browse in tx.
func (s *Service) facetSet(ctx context.Context, tx pgx.Tx, a Actor, in SearchIn, filters []TagFilter) ([]uuid.UUID, bool, error) {
	in.Tags = filters
	if in.Q != "" {
		in.Limit = 100
		res, err := s.Search(ctx, a, in)
		if err != nil {
			return nil, false, err
		}
		ids := make([]uuid.UUID, len(res.Items))
		for i, h := range res.Items {
			ids[i] = h.Node.ID
		}
		return ids, len(ids) >= 100, nil
	}
	folder := in.Folder
	if folder == nil {
		folder = scopeRoot(a)
	}
	var b sqlArgs
	where, readable := searchWhere(&b, a, in, folder)
	if r := scopeRoot(a); r != nil {
		where += ` AND n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = ` + b.add(*r) + `)`
	}
	window := maxCandidates
	if s.BrowseCandidates > 0 {
		window = s.BrowseCandidates
	}
	var total int
	var ids []uuid.UUID
	if err := tx.QueryRow(ctx, `WITH cand AS MATERIALIZED (SELECT n.id FROM nodes n WHERE `+where+` ORDER BY n.updated_at DESC, n.id LIMIT `+itoa(window)+`)
		SELECT (SELECT count(*) FROM cand), ARRAY(SELECT n.id FROM nodes n WHERE `+readable(`SELECT id FROM cand`)+`
		ORDER BY n.updated_at DESC, n.id LIMIT `+itoa(maxFacetNodes+1)+`)`, b...).Scan(&total, &ids); err != nil {
		return nil, false, err
	}
	capped := total >= window || len(ids) > maxFacetNodes
	if len(ids) > maxFacetNodes {
		ids = ids[:maxFacetNodes]
	}
	return ids, capped, nil
}

// SuggestTags proposes tags for a node from two kinds of evidence, counted
// separately: its similar files and its siblings. A tag qualifies from one
// when at least 2 of that evidence and at least 40% of it carry it; the
// stronger kind is reported. Tags the node has and names the caller may
// not write are left out. Nothing is applied.
func (s *Service) SuggestTags(ctx context.Context, a Actor, id uuid.UUID) ([]TagSuggestion, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	out := []TagSuggestion{}
	if n.Kind == "shortcut" {
		return out, nil
	}
	var similar, siblings []uuid.UUID
	if n.Kind == "file" && n.CurrentVersion != nil {
		sim, err := s.Similar(ctx, a, id, suggestSimilar)
		if err != nil {
			return nil, err
		}
		for _, it := range sim.Items {
			similar = append(similar, it.Node.ID)
		}
	}
	err = s.boundedRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if n.ParentID != nil {
			uid, staff := userArgs(a)
			// The newest siblings only are access-checked: a folder of a
			// million files costs the same as one of five hundred.
			rows, err := tx.Query(ctx, `WITH sib AS MATERIALIZED (
				SELECT n.id, n.updated_at FROM nodes n
				WHERE n.parent_id = $4 AND n.id <> $5 AND `+liveNode+`
				  AND ($6::uuid IS NULL OR n.id IN (SELECT descendant_id FROM node_paths WHERE ancestor_id = $6))
				ORDER BY n.updated_at DESC, n.id LIMIT `+itoa(suggestSiblingPool)+`)
			SELECT id FROM sib
			WHERE id IN (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT id FROM sib)))
			ORDER BY updated_at DESC, id LIMIT `+itoa(suggestSiblings),
				uid, staff, a.User.IsAdmin(), *n.ParentID, id, scopeRoot(a))
			if err != nil {
				return err
			}
			for rows.Next() {
				var sid uuid.UUID
				if err := rows.Scan(&sid); err != nil {
					rows.Close()
					return err
				}
				siblings = append(siblings, sid)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if len(similar)+len(siblings) < 2 {
			return nil
		}
		all := append(append([]uuid.UUID{id}, similar...), siblings...)
		rows, err := tx.Query(ctx, `SELECT p.descendant_id, t.name, t.value, t.value_key
		FROM node_paths p JOIN tags t ON t.node_id = p.ancestor_id
		WHERE p.descendant_id = ANY($1) AND `+tagEffective("p", "t")+`
		ORDER BY p.descendant_id, p.depth, t.created_at`, all)
		if err != nil {
			return err
		}
		defer rows.Close()
		type key struct{ name, value string }
		effective := map[uuid.UUID]map[key]bool{}
		spelling := map[key]string{}
		for rows.Next() {
			var nid uuid.UUID
			var name, value, vkey string
			if err := rows.Scan(&nid, &name, &value, &vkey); err != nil {
				return err
			}
			k := key{name, vkey}
			if effective[nid] == nil {
				effective[nid] = map[key]bool{}
			}
			effective[nid][k] = true
			if _, ok := spelling[k]; !ok {
				spelling[k] = value
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		support := func(ids []uuid.UUID) map[key]int {
			c := map[key]int{}
			for _, nid := range ids {
				for k := range effective[nid] {
					c[k]++
				}
			}
			return c
		}
		bySim, byFolder := support(similar), support(siblings)
		rules, err := loadTagRules(ctx, tx)
		if err != nil {
			return err
		}
		qualifies := func(sup, of int) bool { return sup >= 2 && sup*10 >= of*4 }
		// A single name the node already has a value for holds that one.
		hasValue := map[string]bool{}
		for k := range effective[id] {
			if k.value != "" {
				hasValue[k.name] = true
			}
		}
		for k := range spelling {
			if effective[id][k] || !mayWriteTag(rules, a, k.name) {
				continue
			}
			if k.value != "" && hasValue[k.name] && singleName(rules, k.name) {
				continue
			}
			var best *TagSuggestion
			for _, ev := range []struct {
				from string
				sup  int
				of   int
			}{{"similar", bySim[k], len(similar)}, {"folder", byFolder[k], len(siblings)}} {
				if !qualifies(ev.sup, ev.of) {
					continue
				}
				// Stronger: the larger share, then more files.
				if best == nil || ev.sup*best.Of > best.Support*ev.of || (ev.sup*best.Of == best.Support*ev.of && ev.sup > best.Support) {
					best = &TagSuggestion{Tag: TagRef{Name: k.name, Value: spelling[k]}.String(), Support: ev.sup, Of: ev.of, From: ev.from}
				}
			}
			if best != nil {
				out = append(out, *best)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Support*y.Of != y.Support*x.Of {
			return x.Support*y.Of > y.Support*x.Of
		}
		if x.Support != y.Support {
			return x.Support > y.Support
		}
		return x.Tag < y.Tag
	})
	if len(out) > maxSuggestions {
		out = out[:maxSuggestions]
	}
	return out, nil
}
