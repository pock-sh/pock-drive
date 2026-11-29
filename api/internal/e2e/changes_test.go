package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// feedPage is one GET /api/v1/changes answer, plus its raw body.
type feedPage struct {
	Changes []map[string]any `json:"changes"`
	Next    int64            `json:"next"`
	HasMore bool             `json:"has_more"`
	Reset   *struct {
		Reason string `json:"reason"`
	} `json:"reset"`
	raw string
}

// feed asks until the answer is not "held" (Retry-After: an open
// transaction somewhere on the database server holds the event horizon
// back) and returns that answer. Every held answer must have the
// documented shape: no changes, the cursor asked with (0 without one), no
// reset. A held answer is never a cursor or a verdict on one.
func (c *client) feed(query string) feedPage {
	c.e.t.Helper()
	q, err := url.ParseQuery(strings.TrimPrefix(query, "?"))
	if err != nil {
		c.e.t.Fatal(err)
	}
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	for deadline := time.Now().Add(30 * time.Second); ; {
		code, b, h := c.do("GET", "/api/v1/changes"+query, nil)
		if code != 200 {
			c.e.t.Fatalf("GET /api/v1/changes%s: %d %s", query, code, b)
		}
		var p feedPage
		if err := json.Unmarshal(b, &p); err != nil {
			c.e.t.Fatalf("changes: %v: %s", err, b)
		}
		p.raw = string(b)
		if h.Get("Retry-After") == "" {
			return p
		}
		if len(p.Changes) != 0 || p.HasMore || p.Reset != nil || p.Next != since {
			c.e.t.Fatalf("GET /api/v1/changes%s: held answer with content: %s", query, b)
		}
		if time.Now().After(deadline) {
			c.e.t.Fatalf("GET /api/v1/changes%s: held for 30 s", query)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// lastEventSeq is the last event seq handed out in the test's database.
func (e *env) lastEventSeq() int64 {
	e.t.Helper()
	var n int64
	if err := e.pool.QueryRow(e.ctx, `SELECT coalesce(pg_sequence_last_value('events_seq_seq'), 0)`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// pull reads every page since cur, as a sync client does, until the feed
// has passed every event written before the call (or answers a reset); it
// returns the changes, the new cursor, the reset reason (if any) and every
// raw body read.
//
// The feed reads only up to the event horizon, and the horizon waits for
// every transaction open on the database SERVER (the xmin is server-wide):
// a long transaction anywhere, another test run's included, can make a
// page answer "held" (feed asks again) or end at an older settled
// horizon. A single answer is therefore not "everything so far"; one that
// stops short is followed, never taken as the answer. Every body read is
// returned, so privacy checks see them all.
func (c *client) pull(cur int64, extra string) ([]map[string]any, int64, string, []string) {
	c.e.t.Helper()
	mark := c.e.lastEventSeq()
	deadline := time.Now().Add(30 * time.Second)
	var all []map[string]any
	var raws []string
	for pages := 0; ; {
		p := c.feed(fmt.Sprintf("?since=%d%s", cur, extra))
		raws = append(raws, p.raw)
		if p.Reset != nil {
			return nil, p.Next, p.Reset.Reason, raws
		}
		all = append(all, p.Changes...)
		if p.Next < cur {
			c.e.t.Fatalf("cursor went back: %d -> %d", cur, p.Next)
		}
		cur = p.Next
		if p.HasMore {
			if pages++; pages >= 50 {
				c.e.t.Fatal("feed never ended")
			}
			continue
		}
		if cur >= mark {
			return all, cur, "", raws
		}
		// Held, or settled short of the writes before this call: ask again.
		if time.Now().After(deadline) {
			c.e.t.Fatalf("the feed stayed at %d, short of event %d written before the pull", cur, mark)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func findChange(cs []map[string]any, op, id string) map[string]any {
	for _, c := range cs {
		if c["op"] != op {
			continue
		}
		if n, ok := c["node"].(map[string]any); ok && n["id"] == id {
			return c
		}
		if c["id"] == id || c["folder_id"] == id {
			return c
		}
	}
	return nil
}

// secrets is what a caller must never see: ids and names of nodes it
// can't read.
type secrets map[string]bool

func (s secrets) check(t *testing.T, step string, raws []string) {
	t.Helper()
	for _, raw := range raws {
		for x := range s {
			if strings.Contains(raw, x) {
				t.Fatalf("%s: the feed leaked %q: %s", step, x, raw)
			}
		}
	}
}

// TestChangesFeedPermissionMatrix: a guest shared one folder in a tower it
// can't see follows the feed while the owner works around it, gains and
// loses access to a sibling, moves things in and out of its view, and finally
// deletes its folder for good while it is offline. No id or name of anything
// the guest can't read may ever appear; what left its view is said only in
// ways that name what it may know.
func TestChangesFeedPermissionMatrix(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	root := owner.root()
	tower := owner.mkdir(root, "Avengers Tower")
	lobby := owner.mkdir(tower, "Lobby")
	lab := owner.mkdir(tower, "Secret Lab")
	armory := owner.mkdir(tower, "Armory")
	suit := owner.upload(armory, "mark-42-specs.txt", "text/plain", []byte("suit"))["id"].(string)
	owner.ok("POST", "/api/v1/nodes/"+lobby+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})

	hidden := secrets{root: true, tower: true, "Avengers Tower": true, lab: true, "Secret Lab": true,
		armory: true, "Armory": true, suit: true, "mark-42-specs": true}

	// Bootstrap: no cursor, a reset that hands one out.
	b := guest.feed("")
	if b.Reset == nil || b.Reset.Reason != "no_cursor" || len(b.Changes) != 0 {
		t.Fatalf("bootstrap: %s", b.raw)
	}
	cur := b.Next
	ownerCur := owner.feed("").Next

	// 1. Work in and out of the guest's view, including a restricted
	// folder inside the very folder the guest can read.
	plan := owner.upload(lobby, "plan.pdf", "application/pdf", []byte("%PDF-1.4 plan"))["id"].(string)
	arc := owner.upload(lab, "arc-reactor.txt", "text/plain", []byte("arc"))["id"].(string)
	owner.ok("PATCH", "/api/v1/nodes/"+lab, map[string]any{"name": "Vault Room"})
	hall := owner.mkdir(tower, "Hall")
	archive := owner.mkdir(lobby, "Stark Archive")
	owner.ok("PATCH", "/api/v1/nodes/"+archive, map[string]any{"restricted": true})
	blue := owner.upload(archive, "blueprints.txt", "text/plain", []byte("bp"))["id"].(string)
	owner.ok("PATCH", "/api/v1/nodes/"+archive, map[string]any{"name": "Stark Vault"})
	for _, x := range []string{arc, "arc-reactor", "Vault Room", hall, "Hall", archive, "Stark Archive", "Stark Vault", blue, "blueprints"} {
		hidden[x] = true
	}

	cs, next, reset, raws := guest.pull(cur, "")
	hidden.check(t, "step 1", raws)
	if reset != "" {
		t.Fatalf("step 1: unexpected reset %s", reset)
	}
	up := findChange(cs, "upsert", plan)
	if up == nil {
		t.Fatalf("step 1: no upsert for the new file: %v", raws)
	}
	n := up["node"].(map[string]any)
	if n["parent_id"] != lobby || n["name"] != "plan.pdf" || n["size"] == nil || n["can"] == nil ||
		n["current_version"].(map[string]any)["id"] == nil {
		t.Fatalf("step 1: node shape: %v", n)
	}
	for _, c := range cs {
		if c["op"] == "upsert" || c["op"] == "trashed" || c["op"] == "removed" {
			if id := fmt.Sprint(c["id"]); c["node"] != nil && c["node"].(map[string]any)["id"] != plan || c["id"] != nil && id != plan {
				t.Fatalf("step 1: unexpected entry %v", c)
			}
		}
	}
	cur = next

	// The owner sees all of it (the test is not vacuous).
	ocs, ownerCur2, _, _ := owner.pull(ownerCur, "")
	for _, id := range []string{plan, arc, lab, hall, archive, blue} {
		if findChange(ocs, "upsert", id) == nil {
			t.Fatalf("owner: no upsert for %s in %v", id, ocs)
		}
	}
	ownerCur = ownerCur2

	// 2. The guest gains a sibling folder: it comes into view whole, as a
	// root (its parent is not the guest's to know).
	g := owner.ok("POST", "/api/v1/nodes/"+armory+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	delete(hidden, armory)
	delete(hidden, "Armory")
	cs, cur, reset, raws = guest.pull(cur, "")
	hidden.check(t, "step 2", raws)
	c := findChange(cs, "upsert", armory)
	if reset != "" || c == nil || c["resync"] != "subtree" || c["node"].(map[string]any)["parent_id"] != nil {
		t.Fatalf("step 2: access gained: %v", raws)
	}

	// 3. A file moves out of view: the folder it left is resynced, and
	// where it went is never named.
	owner.ok("PATCH", "/api/v1/nodes/"+plan, map[string]any{"parent_id": lab})
	cs, cur, reset, raws = guest.pull(cur, "")
	hidden.check(t, "step 3", raws)
	if reset != "" || findChange(cs, "resync", lobby) == nil || findChange(cs, "upsert", plan) != nil {
		t.Fatalf("step 3: moved out of view: %v", raws)
	}

	// 4. The guest loses the sibling: a reset, and nothing about it.
	owner.expect(204, "DELETE", "/api/v1/grants/"+g["id"].(string), nil)
	hidden[armory], hidden["Armory"] = true, true
	_, next, reset, raws = guest.pull(cur, "")
	hidden.check(t, "step 4", raws)
	if reset != "access_changed" || next < cur {
		t.Fatalf("step 4: access lost: reset=%q %v", reset, raws)
	}
	cur = next
	guest.expect(404, "GET", "/api/v1/nodes/"+armory, nil)

	// 5. A file moves into view: now it may be named.
	owner.ok("PATCH", "/api/v1/nodes/"+arc, map[string]any{"parent_id": lobby})
	delete(hidden, arc)
	delete(hidden, "arc-reactor")
	cs, cur, reset, raws = guest.pull(cur, "")
	hidden.check(t, "step 5", raws)
	if c := findChange(cs, "upsert", arc); reset != "" || c == nil || c["node"].(map[string]any)["parent_id"] != lobby {
		t.Fatalf("step 5: moved into view: %v", raws)
	}

	// 6. While the guest is offline its folder is trashed and deleted for
	// good: its parent is not the guest's, yet it is told the folder it
	// held is gone, by that folder's id alone.
	owner.expect(204, "DELETE", "/api/v1/nodes/"+lobby, nil)
	owner.expect(204, "DELETE", "/api/v1/trash/"+lobby, nil)
	cs, _, reset, raws = guest.pull(cur, "")
	hidden.check(t, "step 6", raws)
	if reset != "" || findChange(cs, "removed", lobby) == nil {
		t.Fatalf("step 6: purged while offline: %v", raws)
	}
	for _, c := range cs {
		if c["op"] == "resync" {
			t.Fatalf("step 6: resync of a folder the guest can't read: %v", c)
		}
	}
	_ = ownerCur
}

// TestChangesFeedTrashSeenOnline: a guest online when its shared folder is
// trashed is told so with the folder's state; restoring brings it back.
func TestChangesFeedTrashRestore(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	deck := owner.mkdir(tower, "Deck")
	owner.ok("POST", "/api/v1/nodes/"+deck+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	cur := guest.feed("").Next
	owner.expect(204, "DELETE", "/api/v1/nodes/"+tower, nil) // trashes the parent: deck goes with it
	cs, cur, reset, raws := guest.pull(cur, "")
	secrets{tower: true, "Avengers Tower": true}.check(t, "trash", raws)
	if c := findChange(cs, "trashed", deck); reset != "" || c == nil {
		t.Fatalf("nested shared folder trashed with an unreadable parent: %v", raws)
	}
	owner.ok("POST", "/api/v1/nodes/"+tower+"/restore", nil)
	cs, _, _, raws = guest.pull(cur, "")
	secrets{tower: true, "Avengers Tower": true}.check(t, "restore", raws)
	if c := findChange(cs, "upsert", deck); c == nil {
		t.Fatalf("restored: %v", raws)
	}
}

// TestChangesFeedCursorsScopeAndDevices covers the cursor rules, paging, a
// folder scope and a device (mount) token.
func TestChangesFeedCursorsScopeAndDevices(t *testing.T) {
	e := setup(t, "")
	owner := e.as(member)
	root := owner.root()
	tower := owner.mkdir(root, "Avengers Tower")
	floor := owner.mkdir(tower, "Floor 7")
	other := owner.mkdir(root, "Elsewhere")
	cur := owner.feed("").Next

	// A cursor from the future, or nonsense.
	if p := owner.feed(fmt.Sprintf("?since=%d", cur+1_000_000)); p.Reset == nil || p.Reset.Reason != "cursor_invalid" {
		t.Fatalf("future cursor: %s", p.raw)
	}
	if p := owner.feed("?since=-5"); p.Reset == nil || p.Reset.Reason != "cursor_invalid" {
		t.Fatalf("negative cursor: %s", p.raw)
	}
	owner.expect(422, "GET", "/api/v1/changes?since=abc", nil)
	owner.expect(422, "GET", "/api/v1/changes?since=1&limit=501", nil)

	for i := 0; i < 5; i++ {
		owner.mkdir(floor, fmt.Sprintf("room %d", i))
	}
	owner.mkdir(other, "outside")
	// Paging: one entry a page, cursor strictly forward, nothing lost. As in
	// pull, a page that ends short of the writes above (a held or older
	// horizon) is followed, not taken as the end.
	seen := map[string]bool{}
	c, mark := cur, e.lastEventSeq()
	for pages, deadline := 0, time.Now().Add(30*time.Second); ; {
		p := owner.feed(fmt.Sprintf("?since=%d&limit=1", c))
		if len(p.Changes) > 1 || p.Next < c || p.Reset != nil {
			t.Fatalf("page: %s", p.raw)
		}
		for _, ch := range p.Changes {
			seen[ch["node"].(map[string]any)["name"].(string)] = true
		}
		c = p.Next
		if p.HasMore {
			if pages++; pages >= 20 {
				t.Fatalf("paging never ended: %v", seen)
			}
			continue
		}
		if c >= mark {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("paging stayed at %d, short of %d", c, mark)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for i := 0; i < 5; i++ {
		if !seen[fmt.Sprintf("room %d", i)] || !seen["outside"] {
			t.Fatalf("paging lost entries: %v", seen)
		}
	}

	// A folder scope: only that subtree.
	cs, _, _, _ := owner.pull(cur, "&folder="+tower)
	for _, ch := range cs {
		if ch["node"].(map[string]any)["name"] == "outside" {
			t.Fatalf("scope leaked an outside change: %v", ch)
		}
	}
	if len(cs) < 5 {
		t.Fatalf("scope lost changes: %v", cs)
	}
	owner.expect(404, "GET", "/api/v1/changes?folder="+other+"x", nil)
	guest := e.as(contractor)
	guest.expect(404, "GET", "/api/v1/changes?folder="+tower, nil)
	if p := guest.feed(fmt.Sprintf("?since=%d&folder=%s", cur, tower)); p.Reset == nil || p.Reset.Reason != "scope_lost" {
		t.Fatalf("unreadable scope with a cursor: %s", p.raw)
	}

	// A device's mount token reads the feed too.
	dev, _ := e.linkDevice(owner, "Avengers Tower workstation")
	p := dev.feed(fmt.Sprintf("?since=%d", cur))
	if p.Reset != nil || len(p.Changes) == 0 {
		t.Fatalf("device feed: %s", p.raw)
	}
}

// TestChangesFeedSharedThenRenamed: a folder shared with the guest and then
// renamed before the guest next reads the feed must still say "list its
// subtree" (the rename alone would not), on one page and across a page
// boundary. Otherwise the client upserts the folder and never learns what is
// inside it.
func TestChangesFeedSharedThenRenamed(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	for _, extra := range []string{"", "&limit=1"} {
		name := "Deck" + extra
		deck := owner.mkdir(tower, name)
		owner.upload(deck, "manifest.txt", "text/plain", []byte("m"))
		cur := guest.feed("").Next
		owner.ok("POST", "/api/v1/nodes/"+deck+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
		owner.ok("PATCH", "/api/v1/nodes/"+deck, map[string]any{"name": name + " renamed"})
		cs, _, reset, raws := guest.pull(cur, extra)
		secrets{tower: true, "Avengers Tower": true}.check(t, "shared then renamed", raws)
		resync, last := false, ""
		for _, c := range cs {
			if n, ok := c["node"].(map[string]any); ok && n["id"] == deck && c["op"] == "upsert" {
				resync = resync || c["resync"] == "subtree"
				last = n["name"].(string)
			}
		}
		if reset != "" || !resync || last != name+" renamed" {
			t.Fatalf("limit %q: shared then renamed lost the subtree resync (resync=%v, name=%q): %v", extra, resync, last, raws)
		}
	}
}

// TestChangesFeedReviewRevokeResetsOnlyTheGrantee: an access review that
// revokes one person's grant resets that person's feed, and nobody else's.
func TestChangesFeedReviewRevokeResetsOnlyTheGrantee(t *testing.T) {
	e := setup(t, "")
	h, owner, guest, other := e.as(admin), e.as(member), e.as(contractor), e.as(member2)
	deck := owner.mkdir(owner.root(), "Deck")
	g := owner.ok("POST", "/api/v1/nodes/"+deck+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	gcur, ocur, xcur := guest.feed("").Next, owner.feed("").Next, other.feed("").Next
	h.ok("POST", "/api/v1/admin/access-review", map[string]any{"note": "quarterly review", "items": []any{
		map[string]any{"type": "grant", "id": g["id"], "action": "revoke"}}})
	if _, _, reset, raws := other.pull(xcur, ""); reset != "" {
		t.Fatalf("a bystander was reset by someone else's review revocation: %v", raws)
	}
	if _, _, reset, raws := owner.pull(ocur, ""); reset != "" {
		t.Fatalf("the owner was reset by the guest's review revocation: %v", raws)
	}
	if _, _, reset, raws := guest.pull(gcur, ""); reset != "access_changed" {
		t.Fatalf("the guest whose grant a review revoked was not reset (%q): %v", reset, raws)
	}
}

// TestChangesFeedPurgedAndScoped: things the caller held a grant on and that
// were deleted for good are told as "removed", but a token limited to a
// folder (or a folder= feed) only learns ids that were inside that folder.
func TestChangesFeedPurgedAndScoped(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	inside := owner.mkdir(tower, "Inside")
	outside := owner.mkdir(tower, "Outside")
	gone := owner.mkdir(inside, "Gone in")
	away := owner.mkdir(outside, "Gone out")
	for _, id := range []string{inside, gone, away} {
		owner.ok("POST", "/api/v1/nodes/"+id+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	}
	e.as(admin).ok("PATCH", "/api/v1/admin/users/"+guest.user["id"].(string), map[string]any{"capabilities": map[string]any{"api_access": true}})
	scoped := guest.withToken(guest.tokenFor("inside only", map[string]any{"root_node_id": inside}))
	scur, gcur := scoped.feed("").Next, guest.feed("").Next
	for _, id := range []string{gone, away} {
		owner.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)
		owner.expect(204, "DELETE", "/api/v1/trash/"+id, nil)
	}
	// The person's own session is told about both.
	cs, _, _, raws := guest.pull(gcur, "")
	if findChange(cs, "removed", gone) == nil || findChange(cs, "removed", away) == nil {
		t.Fatalf("session: %v", raws)
	}
	// The folder-limited token and a folder= feed only about the one inside.
	for name, pull := range map[string]func() ([]map[string]any, []string){
		"token":   func() ([]map[string]any, []string) { cs, _, _, r := scoped.pull(scur, ""); return cs, r },
		"folder=": func() ([]map[string]any, []string) { cs, _, _, r := guest.pull(gcur, "&folder="+inside); return cs, r },
	} {
		cs, raws := pull()
		secrets{away: true, outside: true}.check(t, name, raws)
		if findChange(cs, "removed", gone) == nil {
			t.Fatalf("%s: lost the removal inside its folder: %v", name, raws)
		}
	}
}

// TestChangesFeedPurgedGrantsPruned: who held a grant inside a deleted
// subtree is kept only as long as the feed can still be read across that
// deletion: older rows are pruned, and a cursor from before then is told to
// re-list (cursor_expired), never silently missing a removal.
func TestChangesFeedPurgedGrantsPruned(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	deck := owner.mkdir(owner.root(), "Deck")
	owner.ok("POST", "/api/v1/nodes/"+deck+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	cur := guest.feed("").Next
	owner.expect(204, "DELETE", "/api/v1/nodes/"+deck, nil)
	owner.expect(204, "DELETE", "/api/v1/trash/"+deck, nil)
	count := func() (n int) {
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM purged_grants WHERE root_id = $1`, deck).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n, err := e.svc.PrunePurgedGrants(e.ctx); err != nil || n != 0 || count() == 0 {
		t.Fatalf("pruned a fresh row: %d %v", n, err)
	}
	// Time passes beyond the feed's retention.
	old := e.svc.ChangesRetention() + 48*time.Hour
	if _, err := e.pool.Exec(e.ctx, `UPDATE purged_grants SET purged_at = purged_at - $1::interval WHERE root_id = $2`, old.String(), deck); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE events SET at = at - $1::interval WHERE seq > $2`, old.String(), cur); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.PrunePurgedGrants(e.ctx); err != nil || n == 0 || count() != 0 {
		t.Fatalf("not pruned: %d %v", n, err)
	}
	if _, _, reset, raws := guest.pull(cur, ""); reset != "cursor_expired" {
		t.Fatalf("a cursor older than the retention: %q %v", reset, raws)
	}
}
