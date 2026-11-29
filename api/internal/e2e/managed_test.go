package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// uploadWith runs the upload flow with extra ticket fields (managed, force,
// conflict) and returns the completed node.
func (c *client) uploadWith(parent, name string, data []byte, extra map[string]any, query string) map[string]any {
	c.e.t.Helper()
	body := map[string]any{"parent_id": parent, "name": name, "size": len(data), "mime": "application/pdf"}
	for k, v := range extra {
		body[k] = v
	}
	t := c.expect(201, "POST", "/api/v1/uploads"+query, body)
	parts := putParts(c.e.t, t, data)
	return c.ok("POST", "/api/v1/uploads/"+t["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
}

// refusedManaged asserts a 423 managed refusal and returns its managed_by.
func (c *client) refusedManaged(method, path string, body any) (string, map[string]any) {
	c.e.t.Helper()
	got, b, _ := c.do(method, path, body)
	var e struct {
		Error, Message string
		ManagedBy      map[string]any `json:"managed_by"`
	}
	_ = json.Unmarshal(b, &e)
	if got != 423 || e.Error != "managed" || e.ManagedBy == nil {
		c.e.t.Fatalf("%s %s: got %d %s, want 423 managed with managed_by", method, path, got, b)
	}
	return e.Message, e.ManagedBy
}

func managedOf(c *client, id string) map[string]any {
	m, _ := c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["managed"].(map[string]any)
	return m
}

func TestManagedFiles(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	comp := ch.mkdir(root, "Compliance") // ch manages it
	ch.ok("POST", "/api/v1/nodes/"+comp+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})

	ci := ch.withToken(ch.tokenFor("compliance CI", nil))
	pdf := ci.uploadWith(comp, "SOC 2.pdf", []byte("%PDF v1"), map[string]any{"managed": true}, "")
	id := pdf["id"].(string)

	m := managedOf(ci, id)
	if m["kind"] != "token" || m["name"] != "compliance CI" || m["yours"] != true || m["token_id"] == nil {
		t.Fatalf("managed as the CI token sees it: %v", m)
	}
	if m := managedOf(ch, id); m["yours"] != false || m["owner"].(map[string]any)["id"] != ch.user["id"] {
		t.Fatalf("managed as its owner's browser sees it: %v", m)
	}

	// The manager writes freely, with or without the flag.
	ci.uploadWith(comp, "SOC 2.pdf", []byte("%PDF v2"), map[string]any{"conflict": "new_version"}, "")
	ci.uploadWith(comp, "SOC 2.pdf", []byte("%PDF v3"), map[string]any{"conflict": "new_version", "managed": true}, "")

	newVersion := map[string]any{"parent_id": comp, "name": "SOC 2.pdf", "size": 3, "mime": "application/pdf", "conflict": "new_version"}
	// Everyone else is refused, with who manages it: the owner's browser, an
	// editor, the owner's other tokens.
	msg, by := ch.refusedManaged("POST", "/api/v1/uploads", newVersion)
	if !strings.Contains(msg, "compliance CI") || !strings.Contains(msg, "SOC 2.pdf") || by["name"] != "compliance CI" {
		t.Fatalf("refusal: %q %v", msg, by)
	}
	br.refusedManaged("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "mine.pdf"})
	br.refusedManaged("PATCH", "/api/v1/nodes/"+id, map[string]any{"parent_id": root})
	br.refusedManaged("DELETE", "/api/v1/nodes/"+id, nil)
	other := ch.withToken(ch.tokenFor("laptop agent", nil))
	other.refusedManaged("POST", "/api/v1/uploads", newVersion)
	other.refusedManaged("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "x.pdf"})
	// Over WebDAV too (Finder shows it as locked).
	e.dav(ch.tokenFor("Finder", nil)).expect(423, "PUT", "/dav/Compliance/SOC%202.pdf", strings.NewReader("hand edit"), nil)
	// Old versions can't be restored over it either.
	vs := list(ci.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
	first := vs[len(vs)-1]["id"].(string)
	ch.refusedManaged("POST", "/api/v1/nodes/"+id+"/versions/"+first+"/restore", nil)
	// A folder holding it can't be trashed by hand.
	fmsg, _ := ch.refusedManaged("DELETE", "/api/v1/nodes/"+comp, nil)
	if !strings.Contains(fmsg, "SOC 2.pdf") {
		t.Fatalf("folder refusal names the file: %q", fmsg)
	}
	// A browser can't make a file managed.
	ch.errOf(422, "invalid", "POST", "/api/v1/uploads", map[string]any{"parent_id": comp, "name": "x.pdf", "size": 1, "mime": "application/pdf", "managed": true})

	// Force needs manage rights: an editor can't, the folder's manager can,
	// and it is recorded.
	br.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+id+"?force=true", map[string]any{"name": "mine.pdf"})
	n := ch.ok("PATCH", "/api/v1/nodes/"+id+"?force=true", map[string]any{"name": "SOC 2 report.pdf"})
	if n["name"] != "SOC 2 report.pdf" || n["managed"] == nil {
		t.Fatalf("forced rename keeps the lock: %v", n)
	}
	ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "SOC 2.pdf", "force": true})
	if ev := adminEvents(h, "node.managed_override"); len(ev) != 2 {
		t.Fatalf("override events: %d", len(ev))
	}

	// Another token of the same person takes over by claiming it (a rotated
	// CI token); then the old one is refused like anyone else.
	other.uploadWith(comp, "SOC 2.pdf", []byte("%PDF v4"), map[string]any{"conflict": "new_version", "managed": true}, "")
	if m := managedOf(other, id); m["name"] != "laptop agent" || m["yours"] != true {
		t.Fatalf("taken over: %v", m)
	}
	ci.refusedManaged("POST", "/api/v1/uploads", newVersion)
	ci.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"managed": true})
	// Someone else's token can't claim it without force.
	brTok := br.withToken(br.tokenFor("ben bot", nil))
	brTok.refusedManaged("PATCH", "/api/v1/nodes/"+id, map[string]any{"managed": true})

	// Releasing: not an editor, yes the folder's manager.
	br.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+id, map[string]any{"managed": false})
	if n := ch.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"managed": false}); n["managed"] != nil {
		t.Fatalf("released: %v", n)
	}
	br.ok("PATCH", "/api/v1/nodes/"+id, map[string]any{"name": "edited by hand.pdf"})
	if len(adminEvents(h, "node.unmanaged")) != 1 || len(adminEvents(h, "node.managed")) < 3 {
		t.Fatal("managed/unmanaged events missing")
	}

	// A service account manages through any of its tokens, so rotating one
	// changes nothing; people's tokens are refused.
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Compliance publisher"})["id"].(string)
	ch.ok("POST", "/api/v1/nodes/"+comp+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	svc1 := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "2026"})["token"].(string))
	svc2 := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "2027"})["token"].(string))
	sp := svc1.uploadWith(comp, "Policies.pdf", []byte("%PDF p1"), map[string]any{"managed": true}, "")
	if m := managedOf(ch, sp["id"].(string)); m["kind"] != "service" || m["name"] != "Compliance publisher" || m["token_id"] != nil {
		t.Fatalf("service managed: %v", m)
	}
	svc2.uploadWith(comp, "Policies.pdf", []byte("%PDF p2"), map[string]any{"conflict": "new_version"}, "")
	ci.refusedManaged("POST", "/api/v1/uploads", map[string]any{"parent_id": comp, "name": "Policies.pdf", "size": 1, "mime": "application/pdf", "conflict": "new_version"})

	// Forced upload by the folder's manager goes through.
	ch.uploadWith(comp, "Policies.pdf", []byte("%PDF hand"), map[string]any{"conflict": "new_version"}, "?force=true")
	// So does trashing the folder, with force, and restoring brings it back managed.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+comp+"?force=true", nil)
	ch.ok("POST", "/api/v1/nodes/"+comp+"/restore", nil)
	if m := managedOf(ch, sp["id"].(string)); m == nil || m["kind"] != "service" {
		t.Fatalf("restored file lost its manager: %v", m)
	}

	// Share-link visitors never see who manages a file.
	link := ch.expect(201, "POST", "/api/v1/nodes/"+sp["id"].(string)+"/links", map[string]any{"mode": "download"})
	u := link["url"].(string)
	pub := e.anon().ok("GET", "/api/public/links/"+u[strings.LastIndex(u, "/s/")+3:], nil)
	if b, _ := json.Marshal(pub); strings.Contains(string(b), "managed") || strings.Contains(string(b), "Compliance publisher") {
		t.Fatalf("public link shows the manager: %s", b)
	}
}
