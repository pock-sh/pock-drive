package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Tags classify files and folders: `name` labels and `name:value`
// properties (syntax in tags_syntax.go). A node's effective tags are its own
// plus its folders'. For a property the nearest level that sets the name
// wins entirely, so a file's own value shadows its folder's; labels
// accumulate from every level. Writing needs Can.Write (the right to rename)
// and is not blocked by the managed lock: classification isn't content.

const (
	maxOwnTags   = 100 // per node
	maxTagsShown = 100 // per node in listings
	maxApplyIDs  = 500
	// tagHintSimilarity is the trigram similarity a near-duplicate segment
	// or value needs before "did you mean" speaks up.
	tagHintSimilarity = 0.6
	maxTagHintsEach   = 5
	// maxHintScans: the new names one request checks for near-duplicates
	// (each is a scan of the names in use).
	maxHintScans = 20
)

// Tag is one effective tag on a node.
type Tag struct {
	Tag    string    `json:"tag"` // canonical: name or name:value
	Name   string    `json:"name"`
	Value  string    `json:"value,omitempty"`
	Num    *float64  `json:"num,omitempty"`
	Source string    `json:"source"` // person | model | integration | auto
	SetBy  *UserRef  `json:"set_by,omitempty"`
	At     time.Time `json:"at"`
	// InheritedFrom is the folder it comes from; nil when it is the node's
	// own. A folder the caller can't open is an empty object: the tag still
	// shows, because the file's classification is the file's.
	InheritedFrom *TagOrigin `json:"inherited_from,omitempty"`
}

// TagOrigin is the folder an inherited tag comes from; both fields are
// absent (`{}`) when the caller can't open it.
type TagOrigin struct {
	ID   *uuid.UUID `json:"id,omitempty"`
	Name string     `json:"name,omitempty"`
}

// TagHint says a newly written tag looks like one already in use.
type TagHint struct {
	Tag        string   `json:"tag"`
	DidYouMean []string `json:"did_you_mean"`
	Reason     string   `json:"reason"` // similar_name | similar_value | label_or_property
}

// TagsIn is one tagging request: remove, then set, then add, together.
type TagsIn struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
	// Set replaces every value of a property on the node; for a label it is add.
	Set []string `json:"set"`
	// Strict refuses (ErrSimilarTag) instead of writing a tag with hints.
	Strict bool `json:"strict"`
}

type TagsOut struct {
	Tags  []Tag     `json:"tags"`
	Hints []TagHint `json:"hints"`
}

// sharesTags: tags stay inside the drive; share-link visitors never see them.
func sharesTags(a Actor) bool {
	return a.User != nil && a.LinkID == nil && a.Channel != "link"
}

// tagSource is how a tag came to be: models write through MCP, integrations
// with a service account or an API token; everyone else is a person.
func tagSource(a Actor) string {
	switch {
	case a.Channel == "mcp":
		return "model"
	case a.User.IsService(), a.Scope != nil && a.Scope.Kind == "api" && a.Channel == "api":
		return "integration"
	}
	return "person"
}

// ---- reading ----

// Tags returns a node's effective tags, own first.
func (s *Service) Tags(ctx context.Context, a Actor, id uuid.UUID) ([]Tag, error) {
	if m, rel, ok := s.resolveHostNode(ctx, id); ok {
		if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
			return nil, err
		}
		all := s.loadAllHostTags(ctx)
		tags := hostEffectiveTagsFromMap(m, rel, all[m.Name])
		if tags == nil {
			tags = []Tag{}
		}
		return tags, nil
	}
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.effectiveTags(ctx, a, []*Node{n}, 0); err != nil {
		return nil, err
	}
	if n.Tags == nil {
		return []Tag{}, nil
	}
	return n.Tags, nil
}

// addTags fills Tags on nodes for listings, in one query, at most 100 each.
func (s *Service) addTags(ctx context.Context, a Actor, nodes []*Node) error {
	if sharesTags(a) {
		if err := s.addArchive(ctx, nodes); err != nil {
			return err
		}
	}
	return s.effectiveTags(ctx, a, nodes, maxTagsShown)
}

// loadTagged loads a node the way loadNode does and attaches its tags, for
// endpoints that hand a node straight back to the caller.
func (s *Service) loadTagged(ctx context.Context, a Actor, id uuid.UUID) (*Node, error) {
	n, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.addTargets(ctx, s.DB, a, []*Node{n}); err != nil {
		return nil, err
	}
	return n, s.addTags(ctx, a, []*Node{n})
}

// effectiveTags fills Tags (limit 0: all). Shortcuts carry none.
func (s *Service) effectiveTags(ctx context.Context, a Actor, nodes []*Node, limit int) error {
	if !sharesTags(a) {
		return nil
	}
	// A shortcut carries none itself, but what it points at does.
	all := make([]*Node, 0, len(nodes))
	for _, n := range nodes {
		all = append(all, n)
		if n.Kind == "shortcut" && n.Target != nil {
			all = append(all, n.Target)
		}
	}
	byID := map[uuid.UUID][]*Node{}
	var ids []uuid.UUID
	for _, n := range all {
		if n.Kind == "shortcut" {
			continue
		}
		if byID[n.ID] == nil {
			ids = append(ids, n.ID)
		}
		byID[n.ID] = append(byID[n.ID], n)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT np.descendant_id, np.depth, np.ancestor_id, t.name, t.value, t.num, t.source, t.set_by, u.name, t.created_at
		FROM node_paths np JOIN tags t ON t.node_id = np.ancestor_id LEFT JOIN users u ON u.id = t.set_by
		WHERE np.descendant_id = ANY($1)
		ORDER BY np.descendant_id, np.depth, t.name, t.value_key`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	type state struct {
		labels    map[string]bool
		propDepth map[string]int
		tags      []Tag
	}
	type inherited struct {
		node     uuid.UUID
		i        int
		ancestor uuid.UUID
	}
	states := map[uuid.UUID]*state{}
	var pending []inherited
	var ancestors []uuid.UUID
	seenAnc := map[uuid.UUID]bool{}
	for rows.Next() {
		var (
			id, anc   uuid.UUID
			depth     int
			t         Tag
			setBy     *uuid.UUID
			setByName *string
		)
		if err := rows.Scan(&id, &depth, &anc, &t.Name, &t.Value, &t.Num, &t.Source, &setBy, &setByName, &t.At); err != nil {
			return err
		}
		st := states[id]
		if st == nil {
			st = &state{labels: map[string]bool{}, propDepth: map[string]int{}}
			states[id] = st
		}
		// Rows come nearest first: a label shows once, a property's
		// values come from the nearest level that sets the name.
		if t.Value == "" {
			if st.labels[t.Name] {
				continue
			}
			st.labels[t.Name] = true
		} else {
			if d, ok := st.propDepth[t.Name]; ok && d != depth {
				continue
			}
			st.propDepth[t.Name] = depth
		}
		if limit > 0 && len(st.tags) >= limit {
			continue
		}
		t.Tag = TagRef{Name: t.Name, Value: t.Value}.String()
		if setBy != nil {
			t.SetBy = &UserRef{ID: *setBy, Name: deref(setByName)}
		}
		if depth > 0 {
			t.InheritedFrom = &TagOrigin{}
			pending = append(pending, inherited{id, len(st.tags), anc})
			if !seenAnc[anc] {
				seenAnc[anc] = true
				ancestors = append(ancestors, anc)
			}
		}
		st.tags = append(st.tags, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	// Folders are named only where the caller can open them.
	names, err := s.folderNames(ctx, a, ancestors)
	if err != nil {
		return err
	}
	for _, p := range pending {
		if name, ok := names[p.ancestor]; ok {
			anc := p.ancestor
			states[p.node].tags[p.i].InheritedFrom = &TagOrigin{ID: &anc, Name: name}
		}
	}
	for id, st := range states {
		for _, n := range byID[id] {
			n.Tags = st.tags
		}
	}
	return nil
}

// ---- writing ----

// tagOps is a parsed TagsIn.
type tagOps struct{ add, remove, set []TagRef }

func parseTagsIn(in TagsIn) (tagOps, error) {
	parse := func(xs []string, field string) ([]TagRef, error) {
		if len(xs) > maxOwnTags {
			return nil, errf(ErrInvalid, fmt.Sprintf("%s takes at most %d tags", field, maxOwnTags))
		}
		out := make([]TagRef, 0, len(xs))
		for _, x := range xs {
			r, err := ParseTag(x)
			if err != nil {
				return nil, errf(ErrInvalid, fmt.Sprintf("“%s”: %s", x, err.Error()))
			}
			out = append(out, r)
		}
		return out, nil
	}
	var ops tagOps
	var err error
	if ops.add, err = parse(in.Add, "add"); err != nil {
		return ops, err
	}
	if ops.remove, err = parse(in.Remove, "remove"); err != nil {
		return ops, err
	}
	if ops.set, err = parse(in.Set, "set"); err != nil {
		return ops, err
	}
	if len(ops.add)+len(ops.remove)+len(ops.set) == 0 {
		return ops, errf(ErrInvalid, "nothing to change: give add, remove or set")
	}
	return ops, nil
}

// names are the distinct tag names the request touches.
func (o tagOps) names() []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]TagRef{o.add, o.remove, o.set} {
		for _, r := range l {
			if !seen[r.Name] {
				seen[r.Name] = true
				out = append(out, r.Name)
			}
		}
	}
	return out
}

// ApplyTags changes the own tags of up to 500 nodes in one transaction:
// every node must be writable, or nothing is written and the error names
// the first one that isn't. Returns each node's effective tags and the hints
// for tags that are new and look like existing ones.
func (s *Service) ApplyTags(ctx context.Context, a Actor, ids []uuid.UUID, in TagsIn) (map[uuid.UUID][]Tag, []TagHint, error) {
	ops, err := parseTagsIn(in)
	if err != nil {
		return nil, nil, err
	}
	var uniq []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return nil, nil, errf(ErrInvalid, "ids is empty")
	}
	if len(uniq) > maxApplyIDs {
		return nil, nil, errf(ErrInvalid, fmt.Sprintf("tag at most %d items at once", maxApplyIDs))
	}
	if a.User == nil || a.LinkID != nil {
		return nil, nil, ErrForbidden
	}
	if hostOut, handled, err := s.applyHostTags(ctx, a, uniq, ops); handled {
		return hostOut, []TagHint{}, err
	}
	// Hints depend only on the tags asked for and what is in use, so they
	// are worked out before any row is locked: their name scans would
	// otherwise hold up to 500 nodes meanwhile. Strict still refuses only
	// after the access checks below, with nothing written.
	hints, err := s.boundedHints(ctx, a, append(append([]TagRef(nil), ops.set...), ops.add...), in.Strict)
	if err != nil {
		return nil, nil, err
	}
	var nodes []*Node
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		nodes, err = s.applyTagsLocked(ctx, tx, a, uniq, ops, in.Strict, hints)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if err := s.effectiveTags(ctx, a, nodes, 0); err != nil {
		return nil, nil, err
	}
	out := make(map[uuid.UUID][]Tag, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n.Tags
		if out[n.ID] == nil {
			out[n.ID] = []Tag{}
		}
	}
	return out, hints, nil
}

// applyTagsLocked is ApplyTags' transaction: every access check, then the
// writes.
func (s *Service) applyTagsLocked(ctx context.Context, tx pgx.Tx, a Actor, uniq []uuid.UUID, ops tagOps, strict bool, hints []TagHint) ([]*Node, error) {
	nodes, err := s.tagTargets(ctx, tx, a, uniq)
	if err != nil {
		return nil, err
	}
	// Lock in id order so two overlapping bulk requests can't deadlock.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM nodes WHERE id = ANY($1) ORDER BY id FOR UPDATE`, uniq); err != nil {
		return nil, err
	}
	if err := s.tagWriteAllowed(ctx, tx, a, ops.names()); err != nil {
		return nil, err
	}
	if strict && len(hints) > 0 {
		h := hints[0]
		return nil, &Error{Code: ErrSimilarTag,
			Msg: fmt.Sprintf("“%s” looks like “%s”, which is already in use. Use that, or send it again without strict to make a new tag.",
				h.Tag, strings.Join(h.DidYouMean, "”, “")),
			Extra: map[string]any{"hints": hints}}
	}
	rules, err := loadTagRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if err := s.writeTags(ctx, tx, a, n, ops, rules); err != nil {
			return nil, err
		}
	}
	return nodes, nil
}

// rehearseApplyTags is ApplyTags' every check for a (not strict; no
// hints), none of its writes (rehearse.go).
func (s *Service) rehearseApplyTags(ctx context.Context, a Actor, ids []uuid.UUID, in TagsIn) error {
	ops, err := parseTagsIn(in)
	if err != nil {
		return err
	}
	var uniq []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 || len(uniq) > maxApplyIDs {
		return errf(ErrInvalid, "ids is empty or too long")
	}
	if a.User == nil || a.LinkID != nil {
		return ErrForbidden
	}
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := s.applyTagsLocked(ctx, tx, a, uniq, ops, false, nil)
		return err
	})
}

// tagTargets loads the nodes to tag, in the order asked, and refuses the
// whole request at the first one the caller can't tag.
func (s *Service) tagTargets(ctx context.Context, tx pgx.Tx, a Actor, ids []uuid.UUID) ([]*Node, error) {
	uid, staff := userArgs(a)
	rows, err := tx.Query(ctx, nodeSelect+`WHERE n.id = ANY($3)`, uid, staff, ids)
	if err != nil {
		return nil, err
	}
	type found struct {
		n   *Node
		inR bool
	}
	byID := map[uuid.UUID]found{}
	for rows.Next() {
		n, inR, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		byID[n.ID] = found{n, inR}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*Node, 0, len(ids))
	for _, id := range ids {
		f, ok := byID[id]
		live := ok && f.n.TrashedAt == nil && (f.n.Kind != "file" || f.n.CurrentVersion != nil)
		if live {
			if err := s.finish(ctx, tx, a, f.n, f.inR); err != nil {
				return nil, err
			}
		}
		if !live || f.n.rank < RankViewer {
			return nil, &Error{Code: ErrNotFound, Msg: fmt.Sprintf("item %s not found", id), Extra: map[string]any{"id": id}}
		}
		n := f.n
		if n.Kind == "shortcut" {
			return nil, &Error{Code: ErrInvalid, Msg: fmt.Sprintf("“%s” is a shortcut; tag what it points at instead", n.Name),
				Extra: map[string]any{"id": id}}
		}
		if !n.Can.Write {
			if a.User.WritesPausedAt != nil {
				return nil, Forbidden(a)
			}
			return nil, &Error{Code: ErrForbidden, Msg: fmt.Sprintf("you can't change the tags of “%s”", n.Name),
				Extra: map[string]any{"id": id}}
		}
		out = append(out, n)
	}
	return out, nil
}

// applyTagsTx writes tags in the caller's transaction, without hints: an
// upload's tags when it completes. Access is the caller's to check.
func (s *Service) applyTagsTx(ctx context.Context, tx pgx.Tx, a Actor, n *Node, in TagsIn) error {
	ops, err := parseTagsIn(in)
	if err != nil {
		return err
	}
	if err := s.tagWriteAllowed(ctx, tx, a, ops.names()); err != nil {
		return err
	}
	rules, err := loadTagRules(ctx, tx)
	if err != nil {
		return err
	}
	return s.writeTags(ctx, tx, a, n, ops, rules)
}

// writeTags changes one node's own tags (remove, set, add) and records one
// node.untagged and one node.tagged event for what actually changed.
func (s *Service) writeTags(ctx context.Context, tx pgx.Tx, a Actor, n *Node, ops tagOps, rules []TagRule) error {
	if n.Kind == "shortcut" {
		return errf(ErrInvalid, "shortcuts can't be tagged")
	}
	// One writer per node at a time, so the cap and single names hold.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM nodes WHERE id = $1 FOR UPDATE`, n.ID); err != nil {
		return err
	}
	var added, removed []string
	deleted := func(rows pgx.Rows, err error) error {
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r TagRef
			if err := rows.Scan(&r.Name, &r.Value); err != nil {
				return err
			}
			removed = append(removed, r.String())
		}
		return rows.Err()
	}
	for _, r := range ops.remove {
		if err := deleted(tx.Query(ctx, `DELETE FROM tags WHERE node_id = $1 AND name = $2 AND value_key = $3 RETURNING name, value`,
			n.ID, r.Name, r.Key())); err != nil {
			return err
		}
	}
	// Properties being replaced: set, and add on a single name. Labels
	// under the same name stay.
	replace := map[string][]string{}
	var order []string
	var writes []TagRef
	for i, l := range [][]TagRef{ops.set, ops.add} {
		for _, r := range l {
			writes = append(writes, r)
			if r.Value == "" || (i == 1 && !singleName(rules, r.Name)) {
				continue
			}
			if _, ok := replace[r.Name]; !ok {
				order = append(order, r.Name)
			}
			replace[r.Name] = append(replace[r.Name], r.Key())
		}
	}
	for _, name := range order {
		keys := replace[name]
		if singleName(rules, name) && len(uniqueStrings(keys)) > 1 {
			return errf(ErrInvalid, fmt.Sprintf("“%s” holds one value", name))
		}
		if err := deleted(tx.Query(ctx, `DELETE FROM tags WHERE node_id = $1 AND name = $2 AND value <> '' AND value_key <> ALL($3)
			RETURNING name, value`, n.ID, name, keys)); err != nil {
			return err
		}
	}
	var tokenID *uuid.UUID
	if a.Scope != nil {
		tokenID = &a.Scope.TokenID
	}
	source := tagSource(a)
	for _, r := range writes {
		// The first spelling of a value stays.
		tag, err := tx.Exec(ctx, `INSERT INTO tags (node_id, name, value, value_key, num, set_by, token_id, channel, source)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`,
			n.ID, r.Name, r.Value, r.Key(), r.Num(), a.userID(), tokenID, channelOr(a.Channel), source)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			added = append(added, r.String())
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM tags WHERE node_id = $1`, n.ID).Scan(&count); err != nil {
		return err
	}
	if count > maxOwnTags {
		return errf(ErrInvalid, fmt.Sprintf("“%s” would have more than %d tags of its own", n.Name, maxOwnTags))
	}
	via := channelOr(a.Channel)
	if len(removed) > 0 {
		if err := s.emit(ctx, tx, a, EventIn{Type: "node.untagged", NodeID: &n.ID,
			Data: map[string]any{"name": n.Name, "tags": removed, "via": via}, Override: n.overrideFor(RankEditor)}); err != nil {
			return err
		}
	}
	if len(added) > 0 {
		if err := s.emit(ctx, tx, a, EventIn{Type: "node.tagged", NodeID: &n.ID,
			Data: map[string]any{"name": n.Name, "tags": added, "via": via}, Override: n.overrideFor(RankEditor)}); err != nil {
			return err
		}
	}
	return nil
}

func uniqueStrings(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// ---- hints ----

// tagReadable is the condition that a tags row t sits on a node the caller
// can read (within a token's scope) and isn't in the trash: only those count as "in use" for
// hints, so a hint never reveals a tag from a folder the caller can't open.
// $1 user, $2 staff, $3 admin, $4 scope root.
const tagReadable = `EXISTS (SELECT 1 FROM nodes tn WHERE tn.id = t.node_id AND tn.trashed_at IS NULL)
	AND drive_access_rank($1::uuid, $2::boolean, $3, t.node_id) >= 1
	AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM node_paths sp WHERE sp.ancestor_id = $4 AND sp.descendant_id = t.node_id))`

// tagHints looks at each tag that is new to the caller's vocabulary and
// says when it resembles one in use: a twin in the other form (`a.b.c` and
// `a.b:c`), a name one segment off (trigram similarity of that segment), or
// a near value of a known property. One hint per tag at most.
//
// At most maxHintScans new names get the similar-name scan; skipped says how
// many more would have needed one.
func (s *Service) tagHints(ctx context.Context, q querier, a Actor, refs []TagRef) (out []TagHint, skipped int, err error) {
	out = []TagHint{}
	scans := 0
	seen := map[string]bool{}
	for _, r := range refs {
		k := r.Name + ":" + r.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		h, err := s.tagHint(ctx, q, a, r, &scans)
		if err != nil {
			return nil, 0, err
		}
		if h != nil {
			out = append(out, *h)
		}
	}
	return out, max(scans-maxHintScans, 0), nil
}

// boundedHints is tagHints as a bounded read (bounded.go). Hints are advice:
// when they can't be worked out in time, or for every new name, the write
// goes ahead without them. A strict request relies on them, so it is
// refused instead and can be sent again.
func (s *Service) boundedHints(ctx context.Context, a Actor, refs []TagRef, strict bool) ([]TagHint, error) {
	var (
		hints   []TagHint
		skipped int
	)
	err := s.boundedRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		hints, skipped, err = s.tagHints(ctx, tx, a, refs)
		return err
	})
	switch {
	case errors.Is(err, ErrBusy) && strict:
		return nil, &Error{Code: ErrBusy, Msg: "couldn't check for similar tags in time, so nothing was written; try again, or send it without strict"}
	case errors.Is(err, ErrBusy):
		return []TagHint{}, nil
	case err != nil:
		return nil, err
	case skipped > 0 && strict:
		return nil, errf(ErrInvalid, fmt.Sprintf("strict checks at most %d new tag names in one request; send fewer new names at once, or without strict", maxHintScans))
	}
	return hints, nil
}

func (s *Service) tagHint(ctx context.Context, q querier, a Actor, r TagRef, scans *int) (*TagHint, error) {
	uid, staff := userArgs(a)
	base := []any{uid, staff, a.User.IsAdmin(), scopeRoot(a)}
	args := func(more ...any) []any { return append(append([]any(nil), base...), more...) }
	exists := func(where string, more ...any) (bool, error) {
		var ok bool
		err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tags t WHERE `+where+` AND `+tagReadable+`)`, args(more...)...).Scan(&ok)
		return ok, err
	}
	// firstValue is how a known property value is spelled.
	firstValue := func(name, key string) (string, error) {
		var v string
		err := q.QueryRow(ctx, `SELECT t.value FROM tags t WHERE t.name = $5 AND t.value_key = $6 AND `+tagReadable+`
			ORDER BY t.created_at LIMIT 1`, args(name, key)...).Scan(&v)
		return v, err
	}
	hint := func(reason string, dym ...string) *TagHint {
		return &TagHint{Tag: r.String(), DidYouMean: dym, Reason: reason}
	}
	segs := strings.Split(r.Name, ".")
	label := r.Value == ""

	if label {
		if known, err := exists(`t.name = $5 AND t.value_key = ''`, r.Name); err != nil || known {
			return nil, err
		}
		// `a.b.c` new, `a.b:c` in use.
		if len(segs) > 1 {
			parent, last := strings.Join(segs[:len(segs)-1], "."), segs[len(segs)-1]
			twin, err := exists(`t.name = $5 AND t.value_key = $6`, parent, last)
			if err != nil {
				return nil, err
			}
			if twin {
				v, err := firstValue(parent, last)
				if err != nil {
					return nil, err
				}
				return hint("label_or_property", TagRef{Name: parent, Value: v}.String()), nil
			}
		}
		if *scans++; *scans > maxHintScans {
			return nil, nil
		}
		names, err := s.similarTagNames(ctx, q, args, r.Name, segs, true)
		if err != nil || len(names) == 0 {
			return nil, err
		}
		return hint("similar_name", names...), nil
	}

	if known, err := exists(`t.name = $5 AND t.value_key = $6`, r.Name, r.Key()); err != nil || known {
		return nil, err
	}
	// `a.b:c` new, `a.b.c` in use.
	if len(segs) < maxTagSegments {
		if twinName, err := parseTagName(r.Name + "." + r.Key()); err == nil {
			twin, err := exists(`t.name = $5 AND t.value_key = ''`, twinName)
			if err != nil {
				return nil, err
			}
			if twin {
				return hint("label_or_property", twinName), nil
			}
		}
	}
	nameKnown, err := exists(`t.name = $5 AND t.value_key <> ''`, r.Name)
	if err != nil {
		return nil, err
	}
	if !nameKnown {
		if *scans++; *scans > maxHintScans {
			return nil, nil
		}
		names, err := s.similarTagNames(ctx, q, args, r.Name, segs, false)
		if err != nil || len(names) == 0 {
			return nil, err
		}
		dym := make([]string, len(names))
		for i, n := range names {
			dym[i] = TagRef{Name: n, Value: r.Value}.String()
		}
		return hint("similar_name", dym...), nil
	}
	// Numbers near each other are different numbers, not typos.
	if r.Num() != nil {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT v.value FROM (
			SELECT DISTINCT ON (t.value_key) t.value_key, t.value FROM tags t
			WHERE t.name = $5 AND t.value <> '' AND t.value_key <> $6 AND similarity(t.value_key, $6) >= $7 AND `+tagReadable+`
			ORDER BY t.value_key, t.created_at) v
		ORDER BY similarity(v.value_key, $6) DESC, v.value_key LIMIT $8`,
		args(r.Name, r.Key(), tagHintSimilarity, maxTagHintsEach)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dym []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		dym = append(dym, TagRef{Name: r.Name, Value: v}.String())
	}
	if err := rows.Err(); err != nil || len(dym) == 0 {
		return nil, err
	}
	return hint("similar_value", dym...), nil
}

// similarTagNames are names in use (labels, or property names) with the
// same number of segments as name and exactly one segment different, by
// at most a typo: `furniture.chair` for `furniture.chaire`.
func (s *Service) similarTagNames(ctx context.Context, q querier, args func(...any) []any, name string, segs []string, label bool) ([]string, error) {
	if s.DB != nil && s.DB.IsSQLite() {
		rows, err := q.Query(ctx, `SELECT DISTINCT t.name FROM tags t
			WHERE (t.value_key = '') = $6 AND t.name <> $5 AND `+tagReadable+`
			ORDER BY similarity(t.name, $5) DESC, t.name`,
			args(name, label)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var cand string
			if err := rows.Scan(&cand); err != nil {
				return nil, err
			}
			cSegs := strings.Split(cand, ".")
			if len(cSegs) != len(segs) {
				continue
			}
			diff, ok := 0, true
			for i := range segs {
				if cSegs[i] != segs[i] {
					diff++
					if diff > 1 || db.TrigramSimilarity(cSegs[i], segs[i]) < tagHintSimilarity {
						ok = false
						break
					}
				}
			}
			if ok && diff == 1 {
				out = append(out, cand)
				if len(out) >= maxTagHintsEach {
					break
				}
			}
		}
		return out, rows.Err()
	}
	rows, err := q.Query(ctx, `SELECT c.name FROM (
			SELECT DISTINCT t.name FROM tags t
			WHERE (t.value_key = '') = $6 AND t.name <> $5 AND cardinality(string_to_array(t.name, '.')) = $7) c
		WHERE (SELECT count(*) FILTER (WHERE x <> y) = 1 AND bool_and(x = y OR similarity(x, y) >= $9)
				FROM unnest(string_to_array(c.name, '.'), $8::text[]) AS p(x, y))
		  AND EXISTS (SELECT 1 FROM tags t WHERE t.name = c.name AND (t.value_key = '') = $6 AND `+tagReadable+`)
		ORDER BY similarity(c.name, $5) DESC, c.name LIMIT $10`,
		args(name, label, len(segs), segs, tagHintSimilarity, maxTagHintsEach)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// uploadTags checks an upload's tags at start and returns them in canonical
// form (stored on the pending version, applied when it completes) with the
// names they use.
func uploadTags(in []string) (tags, names []string, err error) {
	if len(in) == 0 {
		return []string{}, nil, nil
	}
	ops, err := parseTagsIn(TagsIn{Add: in})
	if err != nil {
		return nil, nil, err
	}
	tags = make([]string, len(ops.add))
	for i, r := range ops.add {
		tags[i] = r.String()
	}
	return tags, ops.names(), nil
}

// checkTagCap refuses adding tags (canonical, as uploadTags returns them)
// that would take a node past its own-tag cap, counting what writeTags would
// leave: tags it already has don't count twice, and an add on a single name
// replaces that name's other values.
func checkTagCap(ctx context.Context, q querier, n *Node, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	ops, err := parseTagsIn(TagsIn{Add: tags})
	if err != nil {
		return err
	}
	rules, err := loadTagRules(ctx, q)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `SELECT name, value_key FROM tags WHERE node_id = $1`, n.ID)
	if err != nil {
		return err
	}
	have := map[string]map[string]bool{}
	count := 0
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			rows.Close()
			return err
		}
		if have[name] == nil {
			have[name] = map[string]bool{}
		}
		have[name][key] = true
		count++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range ops.add {
		if have[r.Name] == nil {
			have[r.Name] = map[string]bool{}
		}
		if r.Value != "" && singleName(rules, r.Name) {
			for k := range have[r.Name] {
				if k != "" && k != r.Key() {
					delete(have[r.Name], k)
					count--
				}
			}
		}
		if !have[r.Name][r.Key()] {
			have[r.Name][r.Key()] = true
			count++
		}
	}
	if count > maxOwnTags {
		return errf(ErrInvalid, fmt.Sprintf("“%s” would have more than %d tags of its own", n.Name, maxOwnTags))
	}
	return nil
}
