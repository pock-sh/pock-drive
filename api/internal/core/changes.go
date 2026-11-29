package core

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The changes feed (GET /api/v1/changes): what a sync client needs to bring
// a local index up to date since a cursor, one bounded page at a time.
//
// It follows the event log by seq, only up to the event horizon (an event
// whose transaction commits after a later one's is never skipped), and
// answers each node with its CURRENT state as the caller sees it now, never
// with what an event said. The privacy rule is absolute: a node the caller
// cannot read now never appears, by id or by name, and neither does an
// unreadable parent's id (parent_id is null there). What left the caller's
// view is said in one of three ways, each naming only what the caller is
// entitled to know:
//
//   - "trashed": the node is in the trash and the caller still holds a grant
//     path to it (readable as the trash view reads it).
//   - "removed": the caller held a grant on that very node (it was purged, and
//     purged_grants remembers the grantees).
//   - "resync": a folder the caller CAN read lost something (moved out,
//     restricted, purged, trashed) that the server will not name: the client
//     re-lists that folder's children.
//
// When the caller's own access may have shrunk anywhere (a grant naming them
// or their group revoked or expired, their group membership or base role
// changed, a group of theirs deleted), the page is a "reset": the client
// re-lists everything. That is coarse on purpose: access loss is rare and a
// delta that misses one removal is a leak of stale data, not of new data, but
// a client cannot repair it without re-listing anyway.
const (
	ChangesMaxLimit     = 500
	changesDefaultLimit = 200
	changesScanCap      = 2000
	// changesHorizonWait is how long a request waits for the horizon to
	// settle before answering "held" (Retry-After).
	changesHorizonWait = 2 * time.Second
	// changesNestedCap bounds the nested shared items looked up per page.
	changesNestedCap = 200
)

// Change is one entry of a changes page.
type Change struct {
	Seq      int64      `json:"seq"`
	Op       string     `json:"op"` // upsert | trashed | removed | resync
	Node     *Node      `json:"node,omitempty"`
	ID       *uuid.UUID `json:"id,omitempty"`
	FolderID *uuid.UUID `json:"folder_id,omitempty"`
	// Resync "subtree" on a folder that came into view: list its subtree.
	Resync string `json:"resync,omitempty"`
}

type ChangesReset struct {
	Reason string `json:"reason"`
}

type ChangesPage struct {
	Changes []Change      `json:"changes"`
	Next    int64         `json:"next"`
	HasMore bool          `json:"has_more"`
	Reset   *ChangesReset `json:"reset"`
	// Held: an open transaction holds the event horizon back; nothing was
	// read and the cursor stays. The handler answers Retry-After.
	Held bool `json:"-"`
}

type ChangesIn struct {
	Since  *int64
	Limit  int
	Folder *uuid.UUID
}

// Event types the feed reads. Node events: the node's current state is
// looked up. Access events also decide resets. Global events only decide
// resets.
var (
	changeNodeTypes = []string{
		"folder.created", "file.created", "file.updated", "node.renamed", "node.moved", "node.trashed",
		"node.restored", "node.purged", "node.copied", "shortcut.created", "shortcut.retargeted",
		"node.managed", "node.unmanaged", "node.managed_override", "database.replaced", "database.committed",
		"folder.sealed", "folder.unsealed", "node.modified_at_set", "file.checksum_verified", "file.checksum_mismatch",
		"node.restricted", "node.unrestricted", "access.granted", "access.changed", "access.revoked", "access.expired",
	}
	changeGlobalTypes = []string{"group.updated", "group.deleted", "user.updated", "user.removed", "user.invited",
		"user.writes_paused", "user.writes_resumed"}
	changeTypes = append(slices.Clone(changeNodeTypes), changeGlobalTypes...)
	// changeRoutineTypes are routine (kept out of activity and the like) but
	// still change what a sync client must know: a claimed SHA-256 the
	// worker verified is when a desktop client may free its local copy.
	changeRoutineTypes = []string{"file.checksum_verified"}
)

// accessEvents is every event type that can shrink what someone may read (or
// change what they may do everywhere), with the data fields resets() needs to
// reset only the people it touched. It is the one list: emit refuses such an
// event without its fields (missingAccessFields), so a new emitter can't
// silently make every sync client re-list everything, and
// TestAccessEventEmitters checks each emitter in this package names them.
// Events logged before a field existed still reset everyone: the conservative
// answer, for old history only.
//
// Not here, on purpose: access.granted and access.changed (still readable:
// the node's upsert with resync "subtree" re-lists it), node.restricted (a
// "resync" of the parent the reader can still see), link.revoked (link
// callers can't read the feed), service.updated (capabilities don't decide
// what a service reads; a disabled service's tokens stop working).
var accessEvents = map[string][]string{
	"access.revoked":      {"principal_type", "principal_id"}, // principal_id null only for all_staff
	"access.expired":      {"principal_type", "principal_id"},
	"group.updated":       {"group_id"}, // and "member" when membership changed ("added")
	"group.deleted":       {"group_id", "members"},
	"user.updated":        {"user_id"},
	"user.removed":        {"user_id"},
	"user.invited":        {"user_id"}, // an invite may change an existing person's base role
	"user.writes_paused":  {"user_id"},
	"user.writes_resumed": {"user_id"},
}

// missingAccessFields names the fields an access event lacks (nil when it
// has them all, or isn't an access event).
func missingAccessFields(typ string, data map[string]any) []string {
	need, ok := accessEvents[typ]
	if !ok {
		return nil
	}
	var miss []string
	for _, k := range need {
		if _, has := data[k]; !has {
			miss = append(miss, k)
		}
	}
	if _, membership := data["added"]; typ == "group.updated" && membership {
		if _, has := data["member"]; !has {
			miss = append(miss, "member")
		}
	}
	return miss
}

// intoView: event types after which a readable folder may hold things the
// client never listed (it came into view whole).
var intoView = map[string]bool{"node.restored": true, "node.copied": true, "access.granted": true,
	"access.changed": true, "node.unrestricted": true}

// leftView: event types after which a node may have left the view of
// someone who could see it.
var leftView = map[string]bool{"node.moved": true, "node.trashed": true, "node.purged": true,
	"node.restricted": true, "access.revoked": true, "access.expired": true}

type changeEvent struct {
	seq    int64
	typ    string
	node   *uuid.UUID
	data   map[string]any
	parent *uuid.UUID // from the event's data: where it was (moved from, trashed/purged from)
}

// Changes answers one page of the feed for the caller.
func (s *Service) Changes(ctx context.Context, a Actor, in ChangesIn) (*ChangesPage, error) {
	if a.User == nil || a.LinkID != nil {
		return nil, ErrForbidden
	}
	limit := in.Limit
	if limit <= 0 {
		limit = changesDefaultLimit
	}
	limit = min(limit, ChangesMaxLimit)
	if in.Folder != nil {
		ok, err := s.readableIDs(ctx, s.DB, a, []uuid.UUID{*in.Folder})
		if err != nil {
			return nil, err
		}
		var trashed bool
		if ok[*in.Folder] {
			if err := s.DB.QueryRow(ctx, `SELECT trashed_at IS NOT NULL OR kind <> 'folder' FROM nodes WHERE id = $1`, *in.Folder).Scan(&trashed); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		if !ok[*in.Folder] || trashed {
			if in.Since == nil {
				return nil, ErrNotFound
			}
			// The same answer for a folder that never existed and one
			// no longer readable: nothing about it is told.
			h, err := s.lastSeq(ctx)
			if err != nil {
				return nil, err
			}
			return &ChangesPage{Changes: []Change{}, Next: h, Reset: &ChangesReset{Reason: "scope_lost"}}, nil
		}
	}
	horizon, settled, err := s.eventHorizon(ctx, "changes", changesHorizonWait)
	if err != nil {
		return nil, err
	}
	page := &ChangesPage{Changes: []Change{}}
	if in.Since != nil {
		page.Next = *in.Since
	}
	if !settled {
		// Every answer below names a position up to the horizon.
		page.Held = true
		return page, nil
	}
	reset := func(reason string) (*ChangesPage, error) {
		return &ChangesPage{Changes: []Change{}, Next: horizon, Reset: &ChangesReset{Reason: reason}}, nil
	}
	if in.Since == nil {
		return reset("no_cursor")
	}
	since := *in.Since
	last, err := s.lastSeq(ctx)
	if err != nil {
		return nil, err
	}
	if since < 0 || since > last {
		return reset("cursor_invalid")
	}
	var oldest *int64
	if err := s.DB.QueryRow(ctx, `SELECT min(seq) FROM events`).Scan(&oldest); err != nil {
		return nil, err
	}
	if oldest != nil && since < *oldest-1 {
		return reset("cursor_expired")
	}
	// Older than the feed reads (purged_grants are pruned past it): re-list.
	var stale bool
	if err := s.DB.QueryRow(ctx, `SELECT coalesce((SELECT at < now() - make_interval(secs => $2) FROM events
		WHERE seq > $1 ORDER BY seq LIMIT 1), false)`, since, changesRetention.Seconds()).Scan(&stale); err != nil {
		return nil, err
	}
	if stale {
		return reset("cursor_expired")
	}
	if since >= horizon {
		// Another replica handed out a cursor past this one's horizon.
		return page, nil
	}

	rows, err := s.DB.Query(ctx, `SELECT seq, type, node_id, data FROM events
		WHERE seq > $1 AND seq <= $2 AND (NOT routine OR type = ANY($5)) AND type = ANY($3) ORDER BY seq LIMIT $4`,
		since, horizon, changeTypes, changesScanCap, changeRoutineTypes)
	if err != nil {
		return nil, err
	}
	var evs []changeEvent
	for rows.Next() {
		var e changeEvent
		if err := rows.Scan(&e.seq, &e.typ, &e.node, &e.data); err != nil {
			rows.Close()
			return nil, err
		}
		e.parent = dataUUID(e.data, "from_parent")
		if e.parent == nil {
			e.parent = dataUUID(e.data, "parent_id")
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page.Next = horizon
	if len(evs) == changesScanCap {
		page.Next, page.HasMore = evs[len(evs)-1].seq, true
	}

	who, err := s.changeIdentity(ctx, a)
	if err != nil {
		return nil, err
	}
	// A reset anywhere in the page wins: re-listing covers everything up
	// to the horizon, so the cursor jumps there.
	for _, e := range evs {
		if who.resets(e) {
			return reset("access_changed")
		}
	}

	b := &changeBuilder{s: s, a: a, scope: in.Folder, who: who}
	if err := b.load(ctx, evs); err != nil {
		return nil, err
	}
	set := &changeSet{}
	for i, e := range evs {
		for _, c := range b.entries(e) {
			set.put(c)
		}
		if set.len() >= limit && i < len(evs)-1 {
			page.Next, page.HasMore = e.seq, true
			break
		}
	}
	page.Changes = set.list()
	return page, nil
}

// changeSet holds one page's entries, one per thing they are about: a node
// (upsert, trashed, removed) or a folder to re-list (resync).
type changeSet struct {
	at  map[string]int
	out []Change
}

func changeKey(c Change) string {
	switch {
	case c.FolderID != nil:
		return "resync:" + c.FolderID.String()
	case c.Node != nil:
		return "n:" + c.Node.ID.String()
	case c.ID != nil:
		return "n:" + c.ID.String()
	}
	return c.Op
}

func (s *changeSet) put(c Change) {
	if s.at == nil {
		s.at = map[string]int{}
	}
	k := changeKey(c)
	if i, ok := s.at[k]; ok {
		s.out[i] = mergeChange(s.out[i], c)
		return
	}
	s.at[k] = len(s.out)
	s.out = append(s.out, c)
}

func (s *changeSet) len() int { return len(s.out) }

func (s *changeSet) list() []Change {
	out := append([]Change{}, s.out...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// mergeChange is the one rule for two entries about the same thing within a
// page (TestMergeChange covers pairs and triples):
//
//   - seq: the later one; the entry moves to where its last event was.
//   - what the node is (op, node, id): the later entry's, since each is built
//     from the node's CURRENT state, except that a node readable now (an
//     upsert or trashed entry) always beats "removed": an id that is back
//     must not be dropped by the client.
//   - resync: the strongest either asked for ("subtree" over none), kept
//     while the result is a folder upsert: a folder shared with the caller
//     and then renamed on the same page must still be listed whole. A
//     trashed or removed result carries none (nothing to list).
func mergeChange(prev, next Change) Change {
	out := next
	if next.Op == "removed" && prev.Node != nil {
		out = prev
	}
	out.Seq = max(prev.Seq, next.Seq)
	out.Resync = ""
	if out.Op == "upsert" && out.Node != nil && out.Node.Kind == "folder" {
		out.Resync = strongerResync(prev.Resync, next.Resync)
	}
	return out
}

func strongerResync(a, b string) string {
	if a == "subtree" || b == "subtree" {
		return "subtree"
	}
	return ""
}

func (s *Service) lastSeq(ctx context.Context) (int64, error) {
	var n int64
	err := s.DB.QueryRow(ctx, `SELECT coalesce(pg_sequence_last_value('events_seq_seq'), 0)`).Scan(&n)
	return n, err
}

func dataUUID(d map[string]any, k string) *uuid.UUID {
	v, _ := d[k].(string)
	if v == "" {
		return nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil
	}
	return &id
}

// changeIdentity is who the caller is for the feed's access decisions.
type changeIdentity struct {
	user   uuid.UUID
	staff  bool
	groups map[uuid.UUID]bool
}

func (s *Service) changeIdentity(ctx context.Context, a Actor) (*changeIdentity, error) {
	w := &changeIdentity{user: a.User.ID, staff: a.User.IsStaff, groups: map[uuid.UUID]bool{}}
	rows, err := s.DB.Query(ctx, `SELECT group_id FROM group_members WHERE user_id = $1`, a.User.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g uuid.UUID
		if err := rows.Scan(&g); err != nil {
			return nil, err
		}
		w.groups[g] = true
	}
	return w, rows.Err()
}

// names reports whether a grant's principal is (or includes) the caller.
// A group the caller has since left does not count: leaving it was itself a
// group.updated event that resets the caller.
func (w *changeIdentity) names(typ string, id *uuid.UUID) bool {
	switch typ {
	case "all_staff":
		return w.staff
	case "user":
		return id != nil && *id == w.user
	case "group":
		return id != nil && w.groups[*id]
	}
	return false
}

// resets reports whether an event may have shrunk the caller's access in
// ways a delta can't place.
func (w *changeIdentity) resets(e changeEvent) bool {
	switch e.typ {
	case "access.revoked", "access.expired":
		pt, _ := e.data["principal_type"].(string)
		if _, has := e.data["principal_id"]; !has && pt != "all_staff" {
			// Logged before revocations named the grantee: assume the
			// caller is one.
			return true
		}
		return w.names(pt, dataUUID(e.data, "principal_id"))
	case "group.updated":
		m := dataUUID(e.data, "member")
		return m != nil && *m == w.user
	case "group.deleted":
		raw, has := e.data["members"]
		if !has {
			return true // logged before the members were recorded
		}
		xs, _ := raw.([]any)
		for _, x := range xs {
			if v, _ := x.(string); v == w.user.String() {
				return true
			}
		}
		return false
	case "user.updated", "user.removed", "user.invited", "user.writes_paused", "user.writes_resumed":
		if _, has := e.data["user_id"]; !has {
			return true // never logged without it; if one were, assume the caller
		}
		u := dataUUID(e.data, "user_id")
		return u != nil && *u == w.user
	}
	return false
}

// changeBuilder holds what one page needs to know about the nodes its
// events touch, loaded in a few batched queries.
type changeBuilder struct {
	s     *Service
	a     Actor
	scope *uuid.UUID
	who   *changeIdentity

	visible map[uuid.UUID]*Node       // readable now, in scope, loaded as the caller sees it
	exists  map[uuid.UUID]bool        // the row is still there
	nested  map[uuid.UUID][]*Node     // visible nodes the caller holds a grant on, below an invisible one
	purged  map[uuid.UUID][]uuid.UUID // purged root -> nodes in it the caller held a grant on
}

// load fills the builder for evs, and sets each access or restriction
// event's parent to the node's current parent (those events don't record it).
func (b *changeBuilder) load(ctx context.Context, evs []changeEvent) error {
	s := b.s
	b.visible, b.exists = map[uuid.UUID]*Node{}, map[uuid.UUID]bool{}
	b.nested, b.purged = map[uuid.UUID][]*Node{}, map[uuid.UUID][]uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	add := func(id *uuid.UUID) {
		if id != nil && !seen[*id] {
			seen[*id] = true
			ids = append(ids, *id)
		}
	}
	for _, e := range evs {
		add(e.node)
	}
	if len(ids) == 0 {
		return nil
	}
	parentOf := map[uuid.UUID]*uuid.UUID{}
	rows, err := s.DB.Query(ctx, `SELECT id, parent_id FROM nodes WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id uuid.UUID
		var p *uuid.UUID
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		b.exists[id], parentOf[id] = true, p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range evs {
		e := &evs[i]
		if e.parent == nil && e.node != nil && leftView[e.typ] {
			e.parent = parentOf[*e.node]
		}
		if leftView[e.typ] {
			add(e.parent)
		}
	}
	if err := b.loadVisible(ctx, ids); err != nil {
		return err
	}

	// Below a trashed/restored/purged node the caller can't see, things
	// shared with the caller directly went with it.
	var hidden, gone []uuid.UUID
	for _, e := range evs {
		if e.node == nil || b.visible[*e.node] != nil {
			continue
		}
		switch e.typ {
		case "node.trashed", "node.restored", "node.purged":
			if b.exists[*e.node] {
				hidden = append(hidden, *e.node)
			} else {
				gone = append(gone, *e.node)
			}
		}
	}
	uid, staff := b.who.user, b.who.staff
	if len(hidden) > 0 {
		rows, err := s.DB.Query(ctx, `SELECT DISTINCT p.ancestor_id, g.node_id FROM grants g
			JOIN node_paths p ON p.descendant_id = g.node_id AND p.depth > 0
			WHERE p.ancestor_id = ANY($1)
			  AND ((g.principal_type = 'user' AND g.principal_id = $2) OR (g.principal_type = 'all_staff' AND $3)
			    OR (g.principal_type = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = $2)))
			LIMIT $4`, hidden, uid, staff, changesNestedCap)
		if err != nil {
			return err
		}
		pairs := map[uuid.UUID][]uuid.UUID{}
		var under []uuid.UUID
		for rows.Next() {
			var root, n uuid.UUID
			if err := rows.Scan(&root, &n); err != nil {
				rows.Close()
				return err
			}
			pairs[root] = append(pairs[root], n)
			under = append(under, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := b.loadVisible(ctx, under); err != nil {
			return err
		}
		for root, ns := range pairs {
			for _, n := range ns {
				if v := b.visible[n]; v != nil {
					b.nested[root] = append(b.nested[root], v)
				}
			}
		}
	}
	if len(gone) > 0 {
		// A caller limited to a folder (its token's root, or folder=) learns
		// only ids that were inside it; rows from before ancestors were
		// recorded never reach such a caller.
		limits := []uuid.UUID{} // never NULL: cardinality must be 0
		for _, r := range []*uuid.UUID{scopeRoot(b.a), b.scope} {
			if r != nil {
				limits = append(limits, *r)
			}
		}
		rows, err := s.DB.Query(ctx, `SELECT DISTINCT root_id, node_id FROM purged_grants
			WHERE root_id = ANY($1)
			  AND ((principal_type = 'user' AND principal_id = $2) OR (principal_type = 'all_staff' AND $3)
			    OR (principal_type = 'group' AND principal_id IN (SELECT group_id FROM group_members WHERE user_id = $2)))
			  AND (cardinality($5::uuid[]) = 0 OR ancestors @> $5::uuid[])
			LIMIT $4`, gone, uid, staff, changesNestedCap, limits)
		if err != nil {
			return err
		}
		for rows.Next() {
			var root, n uuid.UUID
			if err := rows.Scan(&root, &n); err != nil {
				rows.Close()
				return err
			}
			b.purged[root] = append(b.purged[root], n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// loadVisible loads, as the caller, the nodes among ids it can read now and
// that are inside the scope folder; trashed ones included (readable by
// grants, as the trash view is). Their parent_id is cleared when the parent
// isn't readable.
func (b *changeBuilder) loadVisible(ctx context.Context, ids []uuid.UUID) error {
	s, a := b.s, b.a
	var want []uuid.UUID
	for _, id := range ids {
		if _, done := b.visible[id]; !done {
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return nil
	}
	readable, err := s.readableIDs(ctx, s.DB, a, want)
	if err != nil {
		return err
	}
	var ok []uuid.UUID
	for _, id := range want {
		if readable[id] {
			ok = append(ok, id)
		}
	}
	if b.scope != nil && len(ok) > 0 {
		in := map[uuid.UUID]bool{}
		rows, err := s.DB.Query(ctx, `SELECT descendant_id FROM node_paths WHERE ancestor_id = $1 AND descendant_id = ANY($2)`, *b.scope, ok)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			in[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ok = slices.DeleteFunc(ok, func(id uuid.UUID) bool { return !in[id] })
	}
	if len(ok) == 0 {
		return nil
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.id = ANY($3)`, uid, staff, ok)
	if err != nil {
		return err
	}
	nodes, err := s.collect(ctx, a, rows)
	if err != nil {
		return err
	}
	var parents []uuid.UUID
	for _, n := range nodes {
		if n.Kind == "file" && n.CurrentVersion == nil && n.targetID == nil {
			continue // an upload still in flight
		}
		b.visible[n.ID] = n
		if n.ParentID != nil {
			parents = append(parents, *n.ParentID)
		}
	}
	pr, err := s.readableIDs(ctx, s.DB, a, parents)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if n.ParentID != nil && !pr[*n.ParentID] {
			n.ParentID = nil // a root for this caller: its parent is not theirs to know
		}
	}
	return nil
}

// entries turns one event into feed entries, given what load found.
func (b *changeBuilder) entries(e changeEvent) []Change {
	if e.node == nil {
		return nil // a global event that did not reset this caller
	}
	var out []Change
	if n := b.visible[*e.node]; n != nil {
		c := Change{Seq: e.seq, Op: "upsert", Node: n}
		if n.TrashedAt != nil {
			c.Op = "trashed"
		} else if n.Kind == "folder" && (intoView[e.typ] || e.typ == "node.moved" && (e.parent == nil || b.visible[*e.parent] == nil)) {
			c.Resync = "subtree"
		}
		out = append(out, c)
		return out
	}
	// Not visible now. Say what left, naming only what the caller may know.
	if leftView[e.typ] && e.parent != nil {
		if p := b.visible[*e.parent]; p != nil && p.Kind == "folder" && p.TrashedAt == nil {
			id := p.ID
			out = append(out, Change{Seq: e.seq, Op: "resync", FolderID: &id})
		}
	}
	for _, n := range b.nested[*e.node] {
		c := Change{Seq: e.seq, Op: "upsert", Node: n}
		if n.TrashedAt != nil {
			c.Op = "trashed"
		} else if n.Kind == "folder" {
			c.Resync = "subtree"
		}
		out = append(out, c)
	}
	for _, id := range b.purged[*e.node] {
		id := id
		out = append(out, Change{Seq: e.seq, Op: "removed", ID: &id})
	}
	return out
}

// changesRetention is how far back the feed reads: a cursor whose next event
// is older answers cursor_expired (re-list), and purged_grants rows older
// than that (plus a day for transactions in flight) are pruned, since no
// page that still reads their purge event can be served.
const changesRetention = 90 * 24 * time.Hour

// ChangesRetention is how far back a cursor may be (changesRetention).
func (s *Service) ChangesRetention() time.Duration { return changesRetention }

// PrunePurgedGrants drops who-held-a-grant rows the feed can no longer be
// asked about (chore).
func (s *Service) PrunePurgedGrants(ctx context.Context) (int64, error) {
	tag, err := s.DB.Exec(ctx, `DELETE FROM purged_grants WHERE purged_at < now() - make_interval(secs => $1)`,
		(changesRetention + 24*time.Hour).Seconds())
	return tag.RowsAffected(), err
}

// recordPurgedGrants remembers, inside the purge's transaction, who held a
// grant on anything in the subtree about to be deleted (changes feed), and
// where it was (ancestors: for callers limited to a folder).
func recordPurgedGrants(ctx context.Context, tx pgx.Tx, root uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO purged_grants (root_id, node_id, principal_type, principal_id, ancestors)
		SELECT DISTINCT $1::uuid, g.node_id, g.principal_type, g.principal_id,
		       (SELECT array_agg(a.ancestor_id) FROM node_paths a WHERE a.descendant_id = g.node_id)
		FROM grants g JOIN node_paths p ON p.descendant_id = g.node_id WHERE p.ancestor_id = $1`, root)
	return err
}
