package core

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Name classes: how a node's name matches the words typed. Search puts
// names that match as a whole (exact, a prefix, every word at a word start)
// above anything found only inside files (docs/search.md, "Name classes").
// Classes compare normalised names: case and accents folded, a file's last
// extension dropped, every run of punctuation and spaces one space, so
// "stark residences" is the folder stark-residences, "890
// fifth" starts "890 Fifth Avenue" and "cafe" is "Café".
const (
	nameNone     = 0
	namePartial  = 1 // some of the words, a near spelling, or a tag
	nameContains = 2 // every telling word somewhere inside the name
	nameWords    = 3 // every telling word starts a word of the name, any order
	namePrefix   = 4 // the name starts with what was typed
	nameExact    = 5 // the name is what was typed
)

// nameTier is the class a hit is ranked by when name tiers are on: classes
// below nameWords rank by fusion alone.
func nameTier(class int) int {
	if class >= nameWords {
		return class
	}
	return 0
}

// nameMatchLabel is a class as the API reports it (name_match).
func nameMatchLabel(class int, how string) string {
	switch class {
	case nameExact:
		return "exact"
	case namePrefix:
		return "prefix"
	case nameWords:
		return "words"
	case nameContains:
		return "contains"
	case namePartial:
		if how != "" {
			return how // partial | typo | tag
		}
		return "partial"
	}
	return ""
}

// classRelevance is the 0-1 relevance a name class reads as, so the label
// agrees with the order names rank in.
func classRelevance(class int) float64 {
	switch class {
	case nameExact:
		return 1
	case namePrefix:
		return 0.95
	case nameWords:
		return 0.9
	case nameContains:
		return 0.8 // as "every telling word in the name" always read
	}
	return 0
}

// foldFrom and foldTo fold accented Latin letters onto their base letter,
// one for one. The same two strings are the SQL function drive_fold
// (migration 0044), so Go and Postgres fold alike; TestFoldMatchesMigration
// holds them together.
const (
	foldFrom = "àáâãäåçèéêëìíîïñòóôõöùúûüýÿāăąćĉċčďēĕėęěĝğġģĥĩīĭįĵķĺļľńņňōŏőŕŗřśŝşšţťũūŭůűųŵŷźżžơưǎǐǒǔǖǘǚǜǟǡǧǩǫǭǰǵǹǻȁȃȅȇȉȋȍȏȑȓȕȗșțȟȧȩȫȭȯȱȳøđłħŧı"
	foldTo   = "aaaaaaceeeeiiiinooooouuuuyyaaaccccdeeeeegggghiiiijklllnnnooorrrssssttuuuuuuwyzzzouaiouuuuuaagkoojgnaaaeeiioorruusthaeooooyodlhti"
)

var foldMap = func() map[rune]rune {
	from, to := []rune(foldFrom), []rune(foldTo)
	m := make(map[rune]rune, len(from))
	for i, r := range from {
		m[r] = to[i]
	}
	return m
}()

// foldName puts s in NFC, lower-cases it and folds its accents (drive_fold
// in SQL). NFC first: a name or query typed on macOS may be decomposed ("e"
// + U+0301), which the table, built of composed letters, would not fold.
func foldName(s string) string {
	return strings.Map(func(r rune) rune {
		r = unicode.ToLower(r)
		if f, ok := foldMap[r]; ok {
			return f
		}
		return r
	}, norm.NFC.String(s))
}

// normText folds s and turns every run of anything but letters and digits
// into one space, trimmed.
func normText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range foldName(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}

// normName is a node's name as classes compare it: a file loses its last
// extension (sqlNormName is the same in SQL).
func normName(name, kind string) string {
	if kind == "file" {
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[:i]
		}
	}
	return normText(name)
}

// nameQuery is a search's words, prepared once for classing names.
type nameQuery struct {
	norm  string     // the whole query, normalised
	words [][]string // per telling word: the forms that count (word, stem)
}

// newNameQuery prepares q. telling holds the telling words and their stem
// patterns (terms.words, terms.names); with none, every word of q counts.
func newNameQuery(q string, telling, stems []string) nameQuery {
	nq := nameQuery{norm: normText(q)}
	if len(telling) == 0 {
		for _, w := range strings.Fields(nq.norm) {
			nq.words = append(nq.words, []string{w})
		}
		return nq
	}
	for i, w := range telling {
		// A telling word may hold punctuation (rfi-042): each part counts.
		for j, part := range strings.Fields(normText(w)) {
			forms := []string{part}
			if j == 0 && i < len(stems) {
				if st := normText(stems[i]); st != "" && st != part && !strings.Contains(st, " ") {
					forms = append(forms, st)
				}
			}
			nq.words = append(nq.words, forms)
		}
	}
	return nq
}

// class is how name (of kind) matches the query; all says SQL found every
// telling word inside it, which is at least nameContains.
func (nq nameQuery) class(name, kind string, all bool) int {
	if nq.norm == "" {
		return nameNone
	}
	n := normName(name, kind)
	switch {
	case n == nq.norm:
		return nameExact
	case strings.HasPrefix(n, nq.norm):
		return namePrefix
	}
	if len(nq.words) > 0 {
		padded := " " + n
		every := true
		for _, forms := range nq.words {
			ok := false
			for _, f := range forms {
				if strings.Contains(padded, " "+f) {
					ok = true
					break
				}
			}
			if !ok {
				every = false
				break
			}
		}
		if every {
			return nameWords
		}
	}
	if all {
		return nameContains
	}
	return nameNone
}

// namePatterns splits name patterns on punctuation (890-fifth → 890,
// fifth) and folds them, so names are matched part by part, as normalised.
func namePatterns(pats []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range pats {
		for _, part := range strings.Fields(normText(p)) {
			if !seen[part] {
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return out
}

// macNoiseNames are the fixed names MacNoise reports (besides ._ files),
// kept out of search; TestMacNoiseSQL holds the two lists together.
var macNoiseNames = []string{".DS_Store", ".localized", ".Spotlight-V100", ".Trashes", ".fseventsd",
	".metadata_never_index", ".metadata_never_index_unless_rootfs", ".metadata_direct_scope_only",
	".ql_disablethumbnails", ".ql_disablecache", ".com.apple.timemachine.donotpresent", ".VolumeIcon.icns"}

// sqlNotMacNoise keeps macOS bookkeeping (AppleDouble ._ files, .DS_Store
// and the rest of MacNoise) out of search: a 212-byte ._photo.jpg is never
// what anyone is looking for. Fixed text: no user input.
var sqlNotMacNoise = func() string {
	q := make([]string, len(macNoiseNames))
	for i, n := range macNoiseNames {
		q[i] = "'" + n + "'"
	}
	return `n.name NOT LIKE '.\_%' AND n.name NOT IN (` + strings.Join(q, ", ") + `)`
}()

// lateralNorm adds x.nn, the normalised name (sqlNormName), to a query over
// nodes n.
const lateralNorm = ` CROSS JOIN LATERAL (SELECT ` + sqlNormName + ` AS nn) x`

// cheapNameOrder ranks names by the folded name alone (no normalising), for
// picking which of very many matches are looked at: the folded query, then
// names starting with it, then folders, then short names.
func cheapNameOrder(b *sqlArgs, folded string) string {
	return `(` + sqlFoldedName + ` = ` + b.add(folded) + `) DESC, (` + sqlFoldedName + ` LIKE ` + b.add(likeEscape(folded)+"%") +
		`) DESC, (n.kind = 'folder') DESC, length(n.name), n.updated_at DESC, n.id`
}

// sqlNormName is normName as SQL over nodes n. Fixed text: no user input.
const sqlNormName = `btrim(regexp_replace(drive_fold(CASE WHEN n.kind = 'file' THEN regexp_replace(n.name, '\.[^.]*$', '') ELSE n.name END), '[^[:alnum:]]+', ' ', 'g'))`

// sqlFoldedName is the folded name, the expression the name trigram index
// of migration 0045 covers: LIKE on it finds names whatever their case and
// accents.
const sqlFoldedName = `drive_fold(n.name)`

// nameOrder is SQL ranking candidate names by class (best first), for the
// queries that cap how many names they keep; nn is the normalised name
// (sqlNormName). Words are matched at word starts on the padded name.
func nameOrder(b *sqlArgs, nn string, nq nameQuery) string {
	exact := `(` + nn + ` = ` + b.add(nq.norm) + `)`
	prefix := `(` + nn + ` LIKE ` + b.add(likeEscape(nq.norm)+"%") + `)`
	var starts []string
	for _, forms := range nq.words {
		var any []string
		for _, f := range forms {
			any = append(any, `(' ' || `+nn+`) LIKE `+b.add("% "+likeEscape(f)+"%"))
		}
		starts = append(starts, `(`+strings.Join(any, ` OR `)+`)`)
	}
	order := exact + ` DESC, ` + prefix + ` DESC`
	if len(starts) > 0 {
		order += `, (` + strings.Join(starts, ` AND `) + `) DESC`
	}
	return order
}
