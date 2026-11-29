package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Namespace rules say who may write tags under a prefix and whether a
// property there holds one value. Admins also clean the vocabulary up:
// rename (merging into names already in use) and delete. Those act on every
// node, whatever the admin can read, in one transaction.

// TagRule covers its prefix and everything below it (`prefix`, `prefix.*`,
// not `prefixx`); the longest covering prefix applies.
type TagRule struct {
	Prefix      string     `json:"prefix"`
	Write       string     `json:"write"` // anyone | admins | service
	ServiceID   *uuid.UUID `json:"service_id"`
	Service     *UserRef   `json:"service"`
	Single      bool       `json:"single"`
	Description string     `json:"description"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// loadTagRules is the one way rules are read.
func loadTagRules(ctx context.Context, q querier) ([]TagRule, error) {
	rows, err := q.Query(ctx, `SELECT r.prefix, r.write, r.service_id, u.name, r.single, r.description, r.updated_at
		FROM tag_rules r LEFT JOIN users u ON u.id = r.service_id ORDER BY r.prefix`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TagRule{}
	for rows.Next() {
		var (
			r    TagRule
			name *string
		)
		if err := rows.Scan(&r.Prefix, &r.Write, &r.ServiceID, &name, &r.Single, &r.Description, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if r.ServiceID != nil {
			r.Service = &UserRef{ID: *r.ServiceID, Name: deref(name)}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func covers(prefix, name string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+".")
}

// ruleFor is the rule with the longest prefix covering name, or nil.
func ruleFor(rules []TagRule, name string) *TagRule {
	var best *TagRule
	for i := range rules {
		if covers(rules[i].Prefix, name) && (best == nil || len(rules[i].Prefix) > len(best.Prefix)) {
			best = &rules[i]
		}
	}
	return best
}

// singleName: the rule covering the name says it holds one value.
func singleName(rules []TagRule, name string) bool {
	r := ruleFor(rules, name)
	return r != nil && r.Single
}

// mayWriteTag: the rule covering name lets the caller write it.
func mayWriteTag(rules []TagRule, a Actor, name string) bool {
	r := ruleFor(rules, name)
	switch {
	case r == nil || r.Write == "anyone" || a.User.IsAdmin():
		return true
	case r.Write == "service":
		return r.ServiceID != nil && a.User != nil && a.User.ID == *r.ServiceID
	}
	return false
}

// tagWriteAllowed checks the namespace rules for writing these names: the
// rule with the longest covering prefix says anyone, admins, or one service
// account (admins always may).
func (s *Service) tagWriteAllowed(ctx context.Context, q querier, a Actor, names []string) error {
	rules, err := loadTagRules(ctx, q)
	if err != nil {
		return err
	}
	for _, name := range names {
		if mayWriteTag(rules, a, name) {
			continue
		}
		r := ruleFor(rules, name)
		return &Error{Code: ErrForbidden, Msg: fmt.Sprintf("only %s can write tags under “%s”", ruleWriters(r), r.Prefix),
			Extra: map[string]any{"prefix": r.Prefix}}
	}
	return nil
}

// requireTagAdmin: rules and the vocabulary clean-up act on the whole drive,
// so an admin's token that is limited to a folder can't use them.
func requireTagAdmin(a Actor) error {
	if err := requireAdmin(a); err != nil {
		return err
	}
	if scopeRoot(a) != nil {
		return errf(ErrForbidden, "a token limited to a folder can't change tag rules or rename and delete tags across the drive")
	}
	return nil
}

// TagRules lists the rules; any signed-in user may read them, so the UI can
// explain a refusal.
func (s *Service) TagRules(ctx context.Context, a Actor) ([]TagRule, error) {
	if !sharesTags(a) {
		return nil, ErrForbidden
	}
	return loadTagRules(ctx, s.DB)
}

func (s *Service) PutTagRule(ctx context.Context, a Actor, r TagRule) (*TagRule, error) {
	if err := requireTagAdmin(a); err != nil {
		return nil, err
	}
	prefix, err := parseTagName(r.Prefix)
	if err != nil {
		return nil, errf(ErrInvalid, "prefix: "+err.Error())
	}
	switch r.Write {
	case "":
		r.Write = "anyone"
	case "anyone", "admins", "service":
	default:
		return nil, errf(ErrInvalid, "write is anyone, admins or service")
	}
	if len(r.Description) > 500 {
		return nil, errf(ErrInvalid, "description is too long")
	}
	if r.Write == "service" {
		if r.ServiceID == nil {
			return nil, errf(ErrInvalid, "a service rule needs service_id")
		}
	} else {
		r.ServiceID = nil
	}
	var out TagRule
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if r.ServiceID != nil {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND kind = 'service')`, *r.ServiceID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return errf(ErrInvalid, "service_id is not a service account")
			}
		}
		var svcName *string
		if err := tx.QueryRow(ctx, `WITH r AS (
				INSERT INTO tag_rules (prefix, write, service_id, single, description, updated_by, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6, now())
				ON CONFLICT (prefix) DO UPDATE SET write = EXCLUDED.write, service_id = EXCLUDED.service_id, single = EXCLUDED.single,
					description = EXCLUDED.description, updated_by = EXCLUDED.updated_by, updated_at = now()
				RETURNING prefix, write, service_id, single, description, updated_at)
			SELECT r.prefix, r.write, r.service_id, u.name, r.single, r.description, r.updated_at
			FROM r LEFT JOIN users u ON u.id = r.service_id`,
			prefix, r.Write, r.ServiceID, r.Single, r.Description, a.userID()).
			Scan(&out.Prefix, &out.Write, &out.ServiceID, &svcName, &out.Single, &out.Description, &out.UpdatedAt); err != nil {
			return err
		}
		if out.ServiceID != nil {
			out.Service = &UserRef{ID: *out.ServiceID, Name: deref(svcName)}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "tag_rule.changed", Data: map[string]any{
			"prefix": prefix, "write": r.Write, "service_id": r.ServiceID, "single": r.Single, "deleted": false}})
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Service) DeleteTagRule(ctx context.Context, a Actor, prefix string) error {
	if err := requireTagAdmin(a); err != nil {
		return err
	}
	prefix, err := parseTagName(prefix)
	if err != nil {
		return errf(ErrInvalid, "prefix: "+err.Error())
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM tag_rules WHERE prefix = $1`, prefix)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errf(ErrNotFound, "no rule for that prefix")
		}
		return s.emit(ctx, tx, a, EventIn{Type: "tag_rule.changed", Data: map[string]any{"prefix": prefix, "deleted": true}})
	})
}

// tagInSubtree matches the tag rows named `name` or below it ($1), without
// LIKE so `_` and `%` stay literal.
const tagInSubtree = `(name = $1 OR left(name, length($1) + 1) = $1 || '.')`

// RenameTag renames a tag name and everything below it on every node. Where
// a node already has the target, the rows merge into one. The rules on the
// name and below move with it, so a protected namespace stays protected
// (a rule whose new prefix already has one is left where it was). Returns
// the rows and the rules that moved.
func (s *Service) RenameTag(ctx context.Context, a Actor, from, to string) (changed, rulesMoved int, err error) {
	if err := requireTagAdmin(a); err != nil {
		return 0, 0, err
	}
	from, err = parseTagName(from)
	if err != nil {
		return 0, 0, errf(ErrInvalid, "from: "+err.Error())
	}
	to, err = parseTagName(to)
	if err != nil {
		return 0, 0, errf(ErrInvalid, "to: "+err.Error())
	}
	if from == to {
		return 0, 0, errf(ErrInvalid, "from and to are the same")
	}
	if strings.HasPrefix(to, from+".") {
		return 0, 0, errf(ErrInvalid, "a tag can't be renamed to something below itself")
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Every renamed name must still be a valid name (depth, length).
		rows, err := tx.Query(ctx, `SELECT DISTINCT name FROM tags WHERE `+tagInSubtree, from)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return err
			}
			names = append(names, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, n := range names {
			if _, err := parseTagName(to + n[len(from):]); err != nil {
				return errf(ErrInvalid, fmt.Sprintf("“%s” would become “%s”: %s", n, to+n[len(from):], err.Error()))
			}
		}
		// Only the names checked above move: one added since stays as it is.
		changed, err = moveTags(ctx, tx, `name = ANY($3::text[])`,
			`$2::text || substr(name, length($1::text) + 1), value, value_key, num`, from, to, names)
		if err != nil {
			return err
		}
		if rulesMoved, err = moveTagRules(ctx, tx, a, from, to); err != nil {
			return err
		}
		// A merge can't leave a node with several values of a name that
		// holds one: which to keep is the admin's to decide first.
		news := make([]string, len(names))
		for i, n := range names {
			news[i] = to + n[len(from):]
		}
		if err := checkSingleAfterMerge(ctx, tx, news); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "tags.renamed", Data: map[string]any{"from": from, "to": to, "changed": changed, "rules_moved": rulesMoved}})
	})
	if err != nil {
		return 0, 0, err
	}
	return changed, rulesMoved, nil
}

// checkSingleAfterMerge refuses (409) when a node now holds more than one
// value of one of names that a rule says holds one. Run after the rows and
// the rules moved, in their transaction, which the refusal rolls back.
func checkSingleAfterMerge(ctx context.Context, tx pgx.Tx, names []string) error {
	rules, err := loadTagRules(ctx, tx)
	if err != nil {
		return err
	}
	var single []string
	for _, n := range names {
		if singleName(rules, n) {
			single = append(single, n)
		}
	}
	if len(single) == 0 {
		return nil
	}
	var (
		name  string
		nodes int
	)
	err = tx.QueryRow(ctx, `SELECT name, count(*) FROM (
			SELECT name, node_id FROM tags WHERE name = ANY($1::text[]) AND value <> ''
			GROUP BY name, node_id HAVING count(*) > 1) x
		GROUP BY name ORDER BY name LIMIT 1`, single).Scan(&name, &nodes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	items := "items"
	if nodes == 1 {
		items = "item"
	}
	return &Error{Code: ErrConflict,
		Msg:   fmt.Sprintf("“%s” holds one value, and this would leave %d %s with several. Nothing was changed: make their values agree first (rename or delete a value), or lift the one-value rule.", name, nodes, items),
		Extra: map[string]any{"name": name, "nodes": nodes}}
}

// moveTagRules moves the rules on from and below it to the same place under
// to. A rule whose new prefix already has a rule outside the move stays put:
// the existing rule is the one an admin set for that name.
func moveTagRules(ctx context.Context, tx pgx.Tx, a Actor, from, to string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT prefix FROM tag_rules
		WHERE prefix = $1 OR left(prefix, length($1) + 1) = $1 || '.' FOR UPDATE`, from)
	if err != nil {
		return 0, err
	}
	var olds []string
	moving := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return 0, err
		}
		olds = append(olds, p)
		moving[p] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(olds) == 0 {
		return 0, nil
	}
	news := make([]string, len(olds))
	for i, p := range olds {
		news[i] = to + p[len(from):]
		if _, err := parseTagName(news[i]); err != nil {
			return 0, errf(ErrInvalid, fmt.Sprintf("the rule on “%s” would move to “%s”: %s", p, news[i], err.Error()))
		}
	}
	exists := map[string]bool{}
	trows, err := tx.Query(ctx, `SELECT prefix FROM tag_rules WHERE prefix = ANY($1::text[])`, news)
	if err != nil {
		return 0, err
	}
	for trows.Next() {
		var p string
		if err := trows.Scan(&p); err != nil {
			trows.Close()
			return 0, err
		}
		exists[p] = true
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return 0, err
	}
	// A target is free when no rule is there or the rule there moves away
	// itself; a rule that stays can block another, so settle until stable.
	for changed := true; changed; {
		changed = false
		for i, p := range olds {
			if moving[p] && exists[news[i]] && !moving[news[i]] {
				moving[p], changed = false, true
			}
		}
	}
	var move []string
	for _, p := range olds {
		if moving[p] {
			move = append(move, p)
		}
	}
	if len(move) == 0 {
		return 0, nil
	}
	// One statement, deletes before inserts (the sort reads every deleted
	// row first), so a rule moving onto one that moves away doesn't clash.
	tag, err := tx.Exec(ctx, `WITH moved AS (DELETE FROM tag_rules WHERE prefix = ANY($1::text[]) RETURNING *)
		INSERT INTO tag_rules (prefix, write, service_id, single, description, updated_by, updated_at)
		SELECT $3::text || substr(prefix, length($2::text) + 1), write, service_id, single, description, $4, now()
		FROM moved ORDER BY prefix`, move, from, to, a.userID())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// moveTags rewrites the rows matching where in one statement: each row is
// deleted and its copy (newCols give name, value, value_key, num) inserted
// from the same snapshot, so no row is dropped without being copied and no
// table lock is needed (a lock here deadlocks with taggers, who hold the
// node row first). Where a node already has the new tag, the copy merges
// into it. The sort reads every moved row, so all deletes are done before
// the first insert: a copy whose new name was itself moved (b.x.x to b.x
// when b.x becomes b) never conflicts with that stale row. Returns the
// rows moved.
func moveTags(ctx context.Context, tx pgx.Tx, where, newCols string, args ...any) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `WITH moved AS (DELETE FROM tags WHERE `+where+` RETURNING *),
		copied AS (INSERT INTO tags (node_id, name, value, value_key, num, set_by, token_id, channel, source, created_at)
			SELECT node_id, `+newCols+`, set_by, token_id, channel, source, created_at FROM moved ORDER BY node_id, name, value_key
			ON CONFLICT (node_id, name, value_key) DO NOTHING)
		SELECT count(*) FROM moved`, args...).Scan(&n)
	return n, err
}

// RenameTagValue renames one value of a property on every node, merging
// where a node already has the new value.
func (s *Service) RenameTagValue(ctx context.Context, a Actor, name, from, to string) (int, error) {
	if err := requireTagAdmin(a); err != nil {
		return 0, err
	}
	name, err := parseTagName(name)
	if err != nil {
		return 0, errf(ErrInvalid, "name: "+err.Error())
	}
	f, err := ParseTag(name + ":" + from)
	if err != nil || f.Value == "" {
		return 0, errf(ErrInvalid, "from_value is not a valid value")
	}
	t, err := ParseTag(name + ":" + to)
	if err != nil || t.Value == "" {
		return 0, errf(ErrInvalid, "to_value is not a valid value")
	}
	var changed int
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if f.Key() == t.Key() {
			// Only the spelling changes.
			tag, err := tx.Exec(ctx, `UPDATE tags SET value = $3 WHERE name = $1 AND value_key = $2 AND value <> $3`, name, f.Key(), t.Value)
			if err != nil {
				return err
			}
			changed = int(tag.RowsAffected())
		} else {
			n, err := moveTags(ctx, tx, `name = $1::text AND value_key = $2::text`,
				`name, $3::text, $4::text, $5::double precision`, name, f.Key(), t.Value, t.Key(), t.Num())
			if err != nil {
				return err
			}
			changed = n
		}
		return s.emit(ctx, tx, a, EventIn{Type: "tags.renamed", Data: map[string]any{
			"from": TagRef{Name: name, Value: f.Value}.String(), "to": TagRef{Name: name, Value: t.Value}.String(), "changed": changed}})
	})
	return changed, err
}

// DeleteTag removes a tag name and everything below it from every node, or
// with a value only that value of the property.
func (s *Service) DeleteTag(ctx context.Context, a Actor, name string, value *string) (int, error) {
	if err := requireTagAdmin(a); err != nil {
		return 0, err
	}
	name, err := parseTagName(name)
	if err != nil {
		return 0, errf(ErrInvalid, "name: "+err.Error())
	}
	var key string
	if value != nil {
		r, err := ParseTag(name + ":" + *value)
		if err != nil || r.Value == "" {
			return 0, errf(ErrInvalid, "value is not a valid value")
		}
		key = r.Key()
	}
	var changed int
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var (
			tag pgconn.CommandTag
			err error
		)
		if value == nil {
			tag, err = tx.Exec(ctx, `DELETE FROM tags WHERE `+tagInSubtree, name)
		} else {
			tag, err = tx.Exec(ctx, `DELETE FROM tags WHERE name = $1 AND value_key = $2`, name, key)
		}
		if err != nil {
			return err
		}
		changed = int(tag.RowsAffected())
		return s.emit(ctx, tx, a, EventIn{Type: "tags.deleted", Data: map[string]any{"name": name, "value": value, "changed": changed}})
	})
	return changed, err
}
