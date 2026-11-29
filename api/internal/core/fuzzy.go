package core

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// fuzzyNameMinRunes: shorter words have too few trigrams to tell a typo
	// from another word.
	fuzzyNameMinRunes = 5
	// fuzzyNameSimilarity is pg_trgm's word similarity a name needs for each
	// long word ("melborne" ~ "Melbourne office", "kitchn" ~ "Kitchen_set").
	fuzzyNameSimilarity = 0.6
)

// fuzzyNames is typo tolerance for filenames: when no name holds every
// telling word (as written or by stem), names that nearly hold each word of
// fuzzyNameMinRunes or more letters (trigram word similarity) join the
// filename list after the exact ones, best first. Those long words must be
// at least minCoverage of the telling words, as for any partial match. They
// count as a partial name match: shown, but ranked and scored below
// whole-word matches.
func fuzzyNames(ctx context.Context, tx pgx.Tx, rank *int, pats []string, minCoverage float64,
	base func(*sqlArgs) (string, func(string) string), get func(uuid.UUID) *hit, pool, limit int, hits map[uuid.UUID]*hit) error {
	if *rank >= limit {
		return nil
	}
	for _, h := range hits {
		if h.exactName {
			return nil
		}
	}
	var words []string
	for _, p := range pats {
		if len([]rune(p)) >= fuzzyNameMinRunes {
			words = append(words, p)
		}
	}
	if len(words) == 0 || len(words) < need(len(pats), minCoverage) {
		return nil
	}
	if _, err := tx.Exec(ctx, `SET LOCAL pg_trgm.word_similarity_threshold = `+strconv.FormatFloat(fuzzyNameSimilarity, 'f', 2, 64)); err != nil {
		return err
	}
	var b sqlArgs
	where, readable := base(&b)
	var match, score []string
	for _, w := range words {
		p := b.add(w)
		match = append(match, p+` <% n.name`) // the name trigram index
		score = append(score, `word_similarity(`+p+`, n.name)`)
	}
	order := `(` + strings.Join(score, ` + `) + `) DESC, length(n.name), n.id`
	rows, err := tx.Query(ctx, `SELECT n.id, n.kind = 'folder' FROM nodes n WHERE `+
		readable(`SELECT n.id FROM nodes n WHERE `+where+` AND `+strings.Join(match, ` AND `)+` LIMIT `+itoa(maxCandidates))+
		` ORDER BY `+order+` LIMIT `+itoa(pool-*rank), b...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var folder bool
		if err := rows.Scan(&id, &folder); err != nil {
			return err
		}
		if h := get(id); h.nameRank == 0 {
			h.folder = folder
			*rank++
			h.nameRank = *rank
			h.nameClass, h.nameHow = namePartial, "typo"
		}
	}
	return rows.Err()
}
