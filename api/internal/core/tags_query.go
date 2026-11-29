package core

import "strings"

// Tag filters, sorting and keyword matching as SQL over nodes n. Everything
// here works on effective tags: a node's own plus its folders', through
// node_paths. For a property the nearest level that sets the name wins
// entirely (a file's own status:done hides its folder's status:draft);
// labels count from every level.

const maxTagFilters = 20

// tagEffective: tag row t, on ancestor p.ancestor_id at p.depth, counts for
// p.descendant_id. A label always does; a property only when no nearer
// level sets a value for the same name.
func tagEffective(p, t string) string {
	return `(` + t + `.value = '' OR NOT EXISTS (SELECT 1 FROM node_paths ep JOIN tags et ON et.node_id = ep.ancestor_id
		WHERE ep.descendant_id = ` + p + `.descendant_id AND ep.depth < ` + p + `.depth AND et.name = ` + t + `.name AND et.value <> ''))`
}

// TagFilterGroup is the group a positive filter ORs with: a label's parent
// name (sibling labels are alternatives), a top-level label's own name, a
// property's name. Groups AND together.
func TagFilterGroup(f TagFilter) string {
	if f.Op == "under" {
		if i := strings.LastIndexByte(f.Name, '.'); i >= 0 {
			return f.Name[:i]
		}
	}
	return f.Name
}

// tagAlt is one filter as a condition on tags t. A name is matched as
// written: LIKE patterns are escaped, so `a_b` never finds `axb`.
func tagAlt(b *sqlArgs, f TagFilter) string {
	n := b.add(f.Name)
	switch f.Op {
	case "under":
		return `(t.name = ` + n + ` OR t.name LIKE ` + b.add(likeEscape(f.Name)+".%") + ` ESCAPE '\')`
	case "eq":
		return `(t.name = ` + n + ` AND t.value_key = ` + b.add(strings.ToLower(f.Value)) + `)`
	case "any":
		return `(t.name = ` + n + ` AND t.value <> '')`
	case "range":
		return `(t.name = ` + n + ` AND t.num BETWEEN ` + b.add(f.A) + ` AND ` + b.add(f.B) + `)`
	}
	op := map[string]string{"gt": ">", "ge": ">=", "lt": "<", "le": "<="}[f.Op]
	return `(t.name = ` + n + ` AND t.num ` + op + ` ` + b.add(f.A) + `)`
}

// tagExists: node n has an effective tag meeting cond (over p and t).
func tagExists(cond string) string {
	return `EXISTS (SELECT 1 FROM node_paths p JOIN tags t ON t.node_id = p.ancestor_id
		WHERE p.descendant_id = n.id AND ` + cond + ` AND ` + tagEffective("p", "t") + `)`
}

// tagConds turns filters into WHERE conditions on n: positives OR within a
// group (TagFilterGroup) and AND across groups; each negative is ANDed.
func tagConds(b *sqlArgs, filters []TagFilter) []string {
	var conds, order []string
	groups := map[string][]string{}
	for _, f := range filters {
		if f.Neg {
			conds = append(conds, `NOT `+tagExists(tagAlt(b, f)))
			continue
		}
		g := TagFilterGroup(f)
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], tagAlt(b, f))
	}
	for _, g := range order {
		conds = append(conds, tagExists(`(`+strings.Join(groups[g], ` OR `)+`)`))
	}
	return conds
}

// tagSortOrder orders nodes by a property's nearest value: numbers by
// number, then text, then nodes without it; newest first among equals.
func tagSortOrder(b *sqlArgs, name string, desc bool) string {
	pn, dir := b.add(name), "ASC"
	if desc {
		dir = "DESC"
	}
	// The first row is the nearest level; within it the first value in
	// the sort direction (a number over text when it has both).
	near := func(col string) string {
		return `(SELECT t.` + col + ` FROM node_paths p JOIN tags t ON t.node_id = p.ancestor_id
			WHERE p.descendant_id = n.id AND t.name = ` + pn + ` AND t.value <> ''
			ORDER BY p.depth, t.` + col + ` ` + dir + ` NULLS LAST LIMIT 1)`
	}
	return near("num") + ` ` + dir + ` NULLS LAST, ` + near("value_key") + ` ` + dir + ` NULLS LAST, n.updated_at DESC, n.id`
}

// tagWordNodes: ids of nodes with an effective tag whose value, or whose
// name's last segment, is one of the words (lower-cased).
func tagWordNodes(b *sqlArgs, words []string) string {
	w := b.add(words)
	// Served by tags_value and tags_last_segment (migration 0022); the
	// words are never empty, so value_key <> '' changes nothing.
	return `SELECT p.descendant_id FROM tags t JOIN node_paths p ON p.ancestor_id = t.node_id
		WHERE ((t.value_key <> '' AND t.value_key = ANY(` + w + `::text[])) OR regexp_replace(t.name, '^.*\.', '') = ANY(` + w + `::text[]))
		AND ` + tagEffective("p", "t")
}

// tagCoverNodes: ids of nodes whose effective tags hold every one of the
// words (lower-cased, distinct), each as a word of a value or as a name's
// last segment: "vitra chair" finds model.maker:vitra with
// model.category.furniture.chair. The LIKE per word narrows the rows by the
// trigram and last-segment indexes before the exact word check.
func tagCoverNodes(b *sqlArgs, words []string) string {
	w := b.add(words)
	var narrow []string
	for _, word := range words {
		narrow = append(narrow, `t.value_key LIKE `+b.add("%"+likeEscape(word)+"%"))
	}
	return `SELECT x.id FROM (
			SELECT p.descendant_id AS id, m.w
			FROM tags t JOIN node_paths p ON p.ancestor_id = t.node_id
			CROSS JOIN LATERAL unnest(regexp_split_to_array(t.value_key, '\s+') || regexp_replace(t.name, '^.*\.', '')) AS m(w)
			WHERE (regexp_replace(t.name, '^.*\.', '') = ANY(` + w + `::text[]) OR ` + strings.Join(narrow, ` OR `) + `)
			  AND m.w = ANY(` + w + `::text[]) AND ` + tagEffective("p", "t") + `
		) x GROUP BY x.id HAVING count(DISTINCT x.w) = cardinality(` + w + `::text[])`
}

// parseTagFilters parses filter strings (as in ?tag= or a saved search).
func parseTagFilters(in []string) ([]TagFilter, error) {
	out := make([]TagFilter, 0, len(in))
	for _, s := range in {
		f, err := ParseTagFilter(s)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}
