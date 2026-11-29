package e2e

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// pinList is GET /api/v1/pins as the caller sees it.
func pinList(t *testing.T, c *client) (items []map[string]any, hidden int, raw string) {
	t.Helper()
	got := c.ok("GET", "/api/v1/pins", nil)
	b, _ := json.Marshal(got)
	h, ok := got["hidden"].(float64)
	if !ok {
		t.Fatalf("pins without hidden: %s", b)
	}
	return list(got["items"]), int(h), string(b)
}

// pathNames renders a pin's path as "Drive/Projects/…".
func pathNames(p map[string]any) string {
	var names []string
	for _, s := range list(p["path"]) {
		names = append(names, s["name"].(string))
	}
	return strings.Join(names, "/")
}

// Pins that become unavailable (access lost, trashed) are hidden, never
// named, don't count toward the 50, and can be removed in one go.
func TestPinsHiddenNotCounted(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	shared := ch.mkdir(root, "Avengers Tower Shared")
	gone := ch.mkdir(root, "Avengers Tower Gone")
	br.expect(204, "PUT", "/api/v1/pins/"+shared, nil)
	br.expect(204, "PUT", "/api/v1/pins/"+gone, nil)

	// Access lost: left out, counted, and its name is nowhere in the answer.
	ch.ok("PATCH", "/api/v1/nodes/"+shared, map[string]any{"restricted": true})
	items, hidden, raw := pinList(t, br)
	if len(items) != 1 || hidden != 1 || strings.Contains(raw, "Avengers Tower Shared") || strings.Contains(raw, shared) {
		t.Fatalf("access lost: hidden=%d %s", hidden, raw)
	}
	// Trashed: also hidden.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
	if items, hidden, _ = pinList(t, br); len(items) != 0 || hidden != 2 {
		t.Fatalf("trashed: %d items, hidden=%d", len(items), hidden)
	}
	// Access back: it returns.
	ch.ok("PATCH", "/api/v1/nodes/"+shared, map[string]any{"restricted": false})
	if items, hidden, _ = pinList(t, br); len(items) != 1 || hidden != 1 {
		t.Fatalf("access back: %d items, hidden=%d", len(items), hidden)
	}

	// The bug this fixes: hidden pins used up the limit invisibly. With one
	// hidden and one visible pin, 49 more fit; the 50th visible is refused.
	for i := range 49 {
		br.expect(204, "PUT", "/api/v1/pins/"+br.mkdir(root, "P"+strconv.Itoa(i)), nil)
	}
	if items, hidden, _ = pinList(t, br); len(items) != 50 || hidden != 1 {
		t.Fatalf("full: %d items, hidden=%d", len(items), hidden)
	}
	br.expect(422, "PUT", "/api/v1/pins/"+br.mkdir(root, "One too many"), nil)

	// Removing hidden pins needs hidden=1; then they are gone for good.
	br.expect(422, "DELETE", "/api/v1/pins", nil)
	if got := br.ok("DELETE", "/api/v1/pins?hidden=1", nil); got["removed"] != float64(1) {
		t.Fatalf("removed: %v", got)
	}
	ch.ok("POST", "/api/v1/nodes/"+gone+"/restore", nil)
	if items, hidden, _ = pinList(t, br); len(items) != 50 || hidden != 0 {
		t.Fatalf("after removing hidden: %d items, hidden=%d", len(items), hidden)
	}
}

// A pin is by id: it follows renames and moves and lists the current name
// and place. The path names only folders the person can open themselves.
func TestPinPathsAndPrivacy(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	projects := ch.mkdir(root, "Projects")
	tower := ch.mkdir(projects, "Avengers Tower")
	models := ch.mkdir(tower, "Models")
	ch.expect(204, "PUT", "/api/v1/pins/"+models, nil)
	items, _, _ := pinList(t, ch)
	if len(items) != 1 || pathNames(items[0]) != "Drive/Projects/Avengers Tower" {
		t.Fatalf("path: %v", items)
	}
	if loc, _ := items[0]["location"].(map[string]any); loc == nil || loc["id"] != tower || loc["name"] != "Avengers Tower" {
		t.Fatalf("location: %v", items[0]["location"])
	}

	// Renamed and moved: the same pin, under its new name and place.
	ch.ok("PATCH", "/api/v1/nodes/"+models, map[string]any{"name": "Models (federated)", "parent_id": projects})
	items, _, _ = pinList(t, ch)
	if len(items) != 1 || items[0]["id"] != models || items[0]["name"] != "Models (federated)" || pathNames(items[0]) != "Drive/Projects" {
		t.Fatalf("after rename and move: %v", items)
	}

	// Pins are private: nobody else sees them, admins included.
	if items, hidden, _ := pinList(t, br); len(items) != 0 || hidden != 0 {
		t.Fatal("pins are per person")
	}
	if items, hidden, _ := pinList(t, h); len(items) != 0 || hidden != 0 {
		t.Fatal("an admin sees only their own pins")
	}

	// A folder granted inside a restricted one: the parent stays anonymous.
	vault := ch.mkdir(root, "Vault")
	inner := ch.mkdir(vault, "Inner")
	ch.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	ch.ok("POST", "/api/v1/nodes/"+inner+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	br.expect(204, "PUT", "/api/v1/pins/"+inner, nil)
	items, _, raw := pinList(t, br)
	// (Its id is the pin's parent_id, as on any node: ids aren't names.)
	if len(items) != 1 || strings.Contains(raw, "Vault") || items[0]["location"] != nil {
		t.Fatalf("restricted parent named: %s", raw)
	}
	if p := list(items[0]["path"]); len(p) != 2 || p[1]["name"] != "…" || p[1]["id"] != nil {
		t.Fatalf("restricted parent segment: %s", raw)
	}
	// An admin granted the inner folder: their override names nothing either.
	ch.ok("POST", "/api/v1/nodes/"+inner+"/grants", map[string]any{"principal_type": "user", "principal_id": h.user["id"], "role": "viewer"})
	h.expect(204, "PUT", "/api/v1/pins/"+inner, nil)
	if _, _, raw := pinList(t, h); strings.Contains(raw, "Vault") {
		t.Fatalf("admin override named in a pin path: %s", raw)
	}
}

// A folder-limited token lists only pins in its folder, and the others
// aren't "hidden": removing hidden pins through it keeps them.
func TestPinsScopedToken(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	work := ch.mkdir(root, "Work")
	inside, outside := ch.mkdir(work, "Inside"), ch.mkdir(root, "Outside")
	ch.expect(204, "PUT", "/api/v1/pins/"+inside, nil)
	ch.expect(204, "PUT", "/api/v1/pins/"+outside, nil)
	tok := e.anon().withToken(ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent", "root_node_id": work})["token"].(string))
	items, hidden, raw := pinList(t, tok)
	if len(items) != 1 || items[0]["id"] != inside || hidden != 0 || strings.Contains(raw, "Outside") {
		t.Fatalf("scoped pins: hidden=%d %s", hidden, raw)
	}
	if p := pathNames(items[0]); strings.Contains(p, "Drive") {
		t.Fatalf("scoped path reaches past the token's folder: %q", p)
	}
	tok.ok("DELETE", "/api/v1/pins?hidden=1", nil)
	if items, _, _ := pinList(t, ch); len(items) != 2 {
		t.Fatalf("a token's cleanup removed visible pins: %d left", len(items))
	}
	// Hidden pins (trashed folders) inside and outside the token's folder:
	// its cleanup removes only the one inside; the person's own removes the rest.
	gone, away := ch.mkdir(work, "Gone"), ch.mkdir(root, "Away")
	ch.expect(204, "PUT", "/api/v1/pins/"+gone, nil)
	ch.expect(204, "PUT", "/api/v1/pins/"+away, nil)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+away, nil)
	if _, hidden, _ := pinList(t, ch); hidden != 2 {
		t.Fatalf("want 2 hidden pins, got %d", hidden)
	}
	tok.ok("DELETE", "/api/v1/pins?hidden=1", nil)
	if _, hidden, _ := pinList(t, ch); hidden != 1 {
		t.Fatalf("a folder-limited token removed hidden pins outside its folder: %d hidden left, want 1", hidden)
	}
	ch.ok("DELETE", "/api/v1/pins?hidden=1", nil)
	if items, hidden, _ := pinList(t, ch); hidden != 0 || len(items) != 2 {
		t.Fatalf("the person's own cleanup: %d hidden, %d listed", hidden, len(items))
	}
}

// Pin paths follow the rule for personal features: an admin's own access
// counts (outside restricted folders an admin reaches everything as
// themselves), the override inside a restricted folder does not. So a
// non-staff admin without grants sees the names above a pinned folder, as a
// staff admin does, and neither sees a restricted parent's name.
func TestPinPathsAdminOwnAccess(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	tower := ch.mkdir(ch.mkdir(root, "Projects"), "Tower")
	models := ch.mkdir(tower, "Models")
	vault := ch.mkdir(root, "Vault")
	inner := ch.mkdir(vault, "Inner")
	ch.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
	ch.ok("POST", "/api/v1/nodes/"+inner+"/grants", map[string]any{"principal_type": "user", "principal_id": h.user["id"], "role": "viewer"})
	h.expect(204, "PUT", "/api/v1/pins/"+models, nil)
	h.expect(204, "PUT", "/api/v1/pins/"+inner, nil)
	for _, staff := range []bool{true, false} {
		if _, err := e.pool.Exec(e.ctx, `UPDATE users SET is_staff = $2 WHERE id = $1`, h.user["id"], staff); err != nil {
			t.Fatal(err)
		}
		items, _, raw := pinList(t, h)
		paths := map[any]string{}
		for _, it := range items {
			paths[it["id"]] = pathNames(it)
		}
		if paths[models] != "Drive/Projects/Tower" || paths[inner] != "Drive/…" || strings.Contains(raw, "Vault") {
			t.Fatalf("staff=%v: pin paths %v", staff, paths)
		}
		// Search names the same path for the same item.
		for _, it := range list(h.ok("GET", "/api/v1/search?q=Models", nil)["items"]) {
			if it["node"].(map[string]any)["id"] == models && pathNames(it) != "Drive/Projects/Tower" {
				t.Fatalf("staff=%v: search path %q", staff, pathNames(it))
			}
		}
	}
}

// A thumbnail.png standing in for a folder's cover shows on its pin too.
func TestPinThumbnailFallback(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	tower := ch.mkdir(ch.root(), "Avengers Tower")
	ch.expect(204, "PUT", "/api/v1/pins/"+tower, nil)
	png := ch.upload(tower, "thumbnail.png", "image/png", []byte("png"))
	vid := png["current_version"].(map[string]any)["id"].(string)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1::uuid, 'thumbnail', 'derived/'||$1::text||'/t.webp', 'image/webp', 1)`, vid); err != nil {
		t.Fatal(err)
	}
	items, _, _ := pinList(t, ch)
	ref, _ := items[0]["thumbnail_from"].(map[string]any)
	if ref == nil || ref["id"] != png["id"] {
		t.Fatalf("pin thumbnail_from: %v", items[0]["thumbnail_from"])
	}
}

// PinnedIDs (for search ranking) is the caller's own pins in order, and
// nobody else's.
func TestPinnedIDs(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	a, b := ch.mkdir(root, "Alpha"), ch.mkdir(root, "Bravo")
	ch.expect(204, "PUT", "/api/v1/pins/"+b, nil)
	ch.expect(204, "PUT", "/api/v1/pins/"+a, nil)
	br.expect(204, "PUT", "/api/v1/pins/"+a, nil)
	u, err := e.srv.S.UserByID(e.ctx, uuid.MustParse(ch.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.srv.S.PinnedIDs(e.ctx, core.Actor{User: u, Channel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[uuid.MustParse(b)] != 0 || got[uuid.MustParse(a)] != 1 {
		t.Fatalf("PinnedIDs: %v", got)
	}
	if none, _ := e.srv.S.PinnedIDs(e.ctx, core.Actor{}); len(none) != 0 {
		t.Fatal("no user, no pins")
	}
}
