package e2e

import (
	"strings"
	"testing"
)

// A service's token limited to a folder is the usual consumer of a rule
// anchored inside that folder (a catalog service's token limited to Library, a
// rule on Library/materials): it reads, claims and resolves that rule's write-backs.
// Rules anchored outside the folder stay invisible; another service, an
// admin's scoped token and a read-only token's writes stay refused.
func TestWriteBackFolderScopedService(t *testing.T) {
	f := writeBackFixture(t, map[string]any{"mode": "capture"})
	h := f.h
	lib := h.ok("GET", "/api/v1/resolve?path=/Library", nil)["id"].(string)
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Catalog"})["id"].(string)
	other := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Other"})["id"].(string)
	for _, s := range []string{sid, other} { // a folder-limited token needs the folder shared with its service
		h.ok("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": s, "role": "viewer"})
	}
	token := func(service, name string, extra map[string]any) *client {
		body := map[string]any{"name": name}
		for k, v := range extra {
			body[k] = v
		}
		return f.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+service+"/tokens", body)["token"].(string))
	}
	scoped := token(sid, "catalog", map[string]any{"root_node_id": lib})
	scopedRO := token(sid, "catalog ro", map[string]any{"root_node_id": lib, "read_only": true})
	narrow := token(sid, "item only", map[string]any{"root_node_id": f.item}) // the rule's anchor (Library) is outside
	otherScoped := token(other, "other", map[string]any{"root_node_id": lib})
	adminScoped := f.anon().withToken(h.tokenFor("admin folder", map[string]any{"root_node_id": lib}))
	f.rule["write_back"] = map[string]any{"mode": "capture", "service_id": sid}
	f.setRule()

	d := f.dav(f.writer.tokenFor("Finder", nil))
	d.expect(204, "PUT", wbFile, strings.NewReader("one"), nil)
	feed := "/api/v1/transforms/writebacks"

	// Inside its folder: the feed, one event, its bytes.
	items := list(scoped.ok("GET", feed, nil)["items"])
	if len(items) != 1 || items[0]["path"] != "a.txt" || items[0]["binding_id"] != f.binding {
		t.Fatalf("scoped feed: %v", items)
	}
	id := items[0]["id"].(string)
	if got := scoped.ok("GET", feed+"/"+id, nil); got["id"] != id {
		t.Fatalf("scoped get: %v", got)
	}
	if code, b, _ := scoped.do("GET", feed+"/"+id+"/content", nil); code != 200 || string(b) != "one" {
		t.Fatalf("scoped content: %d %s", code, b)
	}

	// A read-only scoped token reads but doesn't claim or resolve.
	if got := list(scopedRO.ok("GET", feed, nil)["items"]); len(got) != 1 {
		t.Fatalf("read-only scoped feed: %v", got)
	}
	scopedRO.ok("GET", feed+"/"+id, nil)
	scopedRO.expect(403, "POST", feed+"/"+id+"/claim", map[string]any{})
	scopedRO.expect(403, "POST", feed+"/"+id+"/resolve", map[string]any{"state": "applied"})

	// A rule anchored outside the token's folder is invisible.
	if got := list(narrow.ok("GET", feed, nil)["items"]); len(got) != 0 {
		t.Fatalf("anchor outside the folder: %v", got)
	}
	narrow.expect(404, "GET", feed+"/"+id, nil)
	narrow.expect(404, "GET", feed+"/"+id+"/content", nil)
	narrow.expect(404, "POST", feed+"/"+id+"/claim", map[string]any{})
	narrow.expect(404, "POST", feed+"/"+id+"/resolve", map[string]any{"state": "applied"})

	// Another service's scoped token: nothing.
	if got := list(otherScoped.ok("GET", "/api/v1/transforms/writebacks?binding_id="+f.binding, nil)["items"]); len(got) != 0 {
		t.Fatalf("other service: %v", got)
	}
	otherScoped.expect(404, "GET", feed+"/"+id, nil)
	otherScoped.expect(404, "POST", feed+"/"+id+"/claim", map[string]any{})

	// An admin's (or anyone's but a service's) scoped token: still refused.
	if msg := adminScoped.errOf(403, "forbidden", "GET", feed, nil); !strings.Contains(msg, "limited to a folder") {
		t.Fatalf("admin scoped: %s", msg)
	}
	adminScoped.expect(403, "GET", feed+"/"+id, nil)
	adminScoped.expect(403, "POST", feed+"/"+id+"/claim", map[string]any{})
	// The scoped service token still can't manage transforms.
	scoped.expect(403, "GET", "/api/v1/transforms/bindings", nil)

	// Claim and resolve inside the folder.
	if c := scoped.ok("POST", feed+"/"+id+"/claim", map[string]any{"seconds": 60}); c["state"] != "claimed" {
		t.Fatalf("claim: %v", c)
	}
	r := scoped.ok("POST", feed+"/"+id+"/resolve", map[string]any{"state": "applied", "note": "material updated"})
	if r["state"] != "applied" || r["resolved_by"].(map[string]any)["id"] != sid {
		t.Fatalf("resolve: %v", r)
	}

	// Moving the rule's anchor outside the token's folder hides it again.
	f.rule["anchor_id"] = h.root()
	f.rule["pattern"] = "Library/*"
	f.setRule()
	if got := list(scoped.ok("GET", feed, nil)["items"]); len(got) != 0 {
		t.Fatalf("anchor moved out: %v", got)
	}
	scoped.expect(404, "GET", feed+"/"+id, nil)
}
