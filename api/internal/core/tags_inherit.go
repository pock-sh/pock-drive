package core

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Inheritance and namespace rules. A folder's tags apply to everything
// inside it, so putting an item into a folder writes, in effect, the tags
// the item newly inherits there. Where a rule keeps the caller from writing
// such a name, the placement is refused the way the tag write itself would
// be: otherwise anyone who can add to a folder a service marked
// `compliance.status:pass` could have any file match as passed.

// ruleWriters names who a rule lets write, for a refusal.
func ruleWriters(r *TagRule) string {
	if r.Write != "service" {
		return "admins"
	}
	if r.Service != nil && r.Service.Name != "" {
		return r.Service.Name
	}
	return "its service account"
}

// inheritWriteAllowed checks that the caller may put an item into dest. It
// refuses when dest carries, itself or from a folder above it, a tag under
// a rule that keeps the caller from writing the name. item, when given, is
// the node being moved: tags it already carries effectively (its own or
// from where it is now) are no new write, so moves inside a protected
// folder stay allowed, and a property the item sets itself shadows the
// folder's. Call it before the placement, in the same transaction.
//
// since is for a restore from the trash, into the folder the item was
// trashed from at that time: a tag row that was already there then is one
// the item carried before, so only rows added since count. A row on a folder
// the item wasn't under then (a folder between it and dest was moved since)
// counts in full.
//
// With no rule that restricts the caller (and for admins, whom no rule
// restricts) it asks nothing more of the database than the rules.
func (s *Service) inheritWriteAllowed(ctx context.Context, q querier, a Actor, dest uuid.UUID, item *uuid.UUID, since *time.Time) error {
	if a.User.IsAdmin() {
		return nil
	}
	rules, err := loadTagRules(ctx, q)
	if err != nil {
		return err
	}
	var closed []string
	for i := range rules {
		if !mayWriteTag(rules, a, rules[i].Prefix) {
			closed = append(closed, rules[i].Prefix)
		}
	}
	if len(closed) == 0 {
		return nil
	}
	ids := []uuid.UUID{dest}
	if item != nil {
		ids = append(ids, *item)
	}
	// The tag rows under a closed prefix on dest, the item and the folders
	// above them, nearest first.
	rows, err := q.Query(ctx, `SELECT p.descendant_id, p.depth, p.ancestor_id, t.name, t.value_key,
			$3::timestamptz IS NOT NULL AND t.created_at <= $3 AND NOT EXISTS (
				SELECT 1 FROM node_paths mp JOIN events e ON e.node_id = mp.ancestor_id
				WHERE mp.descendant_id = p.descendant_id AND mp.depth < p.depth AND e.type = 'node.moved' AND e.at > $3)
		FROM node_paths p JOIN tags t ON t.node_id = p.ancestor_id
		WHERE p.descendant_id = ANY($1::uuid[])
		  AND EXISTS (SELECT 1 FROM unnest($2::text[]) AS x(prefix)
			WHERE t.name = x.prefix OR left(t.name, length(x.prefix) + 1) = x.prefix || '.')
		ORDER BY p.descendant_id, p.depth, t.name, t.value_key`, ids, closed, since)
	if err != nil {
		return err
	}
	type pair struct{ name, key string }
	type carried struct {
		pair
		from uuid.UUID
		old  bool // there already when the item was trashed (since)
	}
	var (
		inDest    []carried
		has       = map[pair]bool{} // what the item carries effectively
		own       = map[string]bool{}
		propDepth = map[uuid.UUID]map[string]int{}
	)
	for rows.Next() {
		var (
			id, anc uuid.UUID
			depth   int
			p       pair
			old     bool
		)
		if err := rows.Scan(&id, &depth, &anc, &p.name, &p.key, &old); err != nil {
			rows.Close()
			return err
		}
		// As effectiveTags: a property's values come from the nearest
		// level that sets the name; labels count from every level.
		if p.key != "" {
			if propDepth[id] == nil {
				propDepth[id] = map[string]int{}
			}
			if d, ok := propDepth[id][p.name]; ok && d != depth {
				continue
			}
			propDepth[id][p.name] = depth
		}
		if id == dest {
			inDest = append(inDest, carried{p, anc, old})
		}
		if item != nil && id == *item {
			has[p] = true
			if depth == 0 && p.key != "" {
				own[p.name] = true
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range inDest {
		if c.old || mayWriteTag(rules, a, c.name) || has[c.pair] || (c.key != "" && own[c.name]) {
			continue
		}
		// The tag is named only when the caller can open the folder it is
		// set on: a folder above that they can't read stays private.
		generic := &Error{Code: ErrForbidden, Msg: "this folder carries a protected tag, so only those who may set that tag can add items to it"}
		if !sharesTags(a) {
			return generic
		}
		names, err := folderNamesIn(ctx, q, a, []uuid.UUID{c.from})
		if err != nil {
			return err
		}
		if _, ok := names[c.from]; !ok {
			return generic
		}
		r := ruleFor(rules, c.name)
		return &Error{Code: ErrForbidden,
			Msg:   fmt.Sprintf("this folder carries “%s”, which only %s may set, so only they can add items to it", c.name, ruleWriters(r)),
			Extra: map[string]any{"prefix": r.Prefix, "tag": c.name}}
	}
	return nil
}
