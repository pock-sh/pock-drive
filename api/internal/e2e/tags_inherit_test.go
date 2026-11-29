package e2e

import (
	"strings"
	"testing"
)

// Putting an item into a folder writes the protected tags it newly inherits
// there: a rule that keeps someone from writing a name also keeps them from
// adding items to a folder that carries it.
func TestTagInheritanceRules(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	proj := ch.mkdir(ch.root(), "Inherit project")
	f := ch.mkdir(proj, "F")
	sub := ch.mkdir(f, "Sub")
	file := func(c *client, parent, name string) string {
		e.t.Helper()
		return c.upload(parent, name, "text/plain", []byte(name))["id"].(string)
	}
	move := func(id, to string) map[string]any { return map[string]any{"parent_id": to} }
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}
	inside := file(ch, f, "inside.txt")
	gone := file(ch, f, "gone.txt")
	out := file(ch, proj, "out.txt")
	const tag = "compliance.status:pass"

	run("no_rules_nothing_changes", func(t *testing.T) {
		ch.tag(f, map[string]any{"add": []string{tag}})
		free := file(ch, proj, "free.txt")
		ch.ok("PATCH", "/api/v1/nodes/"+free, move(free, f))
		ch.mkdir(f, "Free folder")
		file(ch, f, "free2.txt")
		ch.expect(204, "DELETE", "/api/v1/nodes/"+free, nil)
		ch.ok("POST", "/api/v1/nodes/"+free+"/restore", nil)
		ch.tag(f, map[string]any{"remove": []string{tag}})
	})

	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Vetting"})["id"].(string)
	ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	svc := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "k"})["token"].(string))
	h.expect(200, "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "compliance", "write": "service", "service_id": sid})
	// An upload that starts before the folder is tagged.
	late := ch.mkdir(proj, "Late")
	tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": late, "name": "late.txt", "size": 4, "mime": "text/plain"})
	// gone.txt goes to the trash before F is tagged; kept.txt after.
	kept := file(ch, f, "kept.txt")
	shelf := ch.mkdir(proj, "Shelf")
	shelved := file(ch, shelf, "shelved.txt")
	ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+shelved, nil)
	svc.tag(f, map[string]any{"add": []string{tag}})
	svc.tag(late, map[string]any{"add": []string{tag}})

	refused := func(c *client, method, path string, body any) {
		e.t.Helper()
		msg := c.errOf(403, "forbidden", method, path, body)
		if !strings.Contains(msg, "compliance.status") || !strings.Contains(msg, "Vetting") {
			e.t.Fatalf("%s %s: the refusal names the tag and who may set it: %q", method, path, msg)
		}
	}
	d := e.dav(ch.tokenFor("Finder", nil))
	const davProj = "/dav/Inherit project"

	run("editor_refused", func(t *testing.T) {
		refused(ch, "PATCH", "/api/v1/nodes/"+out, move(out, f))
		refused(ch, "PATCH", "/api/v1/nodes/"+out, move(out, sub)) // inherited further down too
		refused(ch, "POST", "/api/v1/nodes/"+f+"/folders", map[string]any{"name": "New"})
		refused(ch, "POST", "/api/v1/uploads", map[string]any{"parent_id": f, "name": "new.txt", "size": 1, "mime": "text/plain"})
		refused(ch, "POST", "/api/v1/uploads", map[string]any{"parent_id": f, "name": "inside.txt", "size": 1, "mime": "text/plain", "conflict": "rename"})
		refused(ch, "POST", "/api/v1/nodes/"+gone+"/restore", nil)
		// The upload that started before the tag doesn't publish into it.
		refused(ch, "POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, []byte("late"))})
		if items := list(ch.ok("GET", "/api/v1/nodes/"+late+"/children", nil)["items"]); len(items) != 0 {
			t.Fatalf("refused completion published: %v", items)
		}
		// WebDAV: copy, move, new file and new folder.
		d.expect(403, "COPY", davProj+"/out.txt", nil, map[string]string{"Destination": davProj + "/F/copy.txt"})
		d.expect(403, "MOVE", davProj+"/out.txt", nil, map[string]string{"Destination": e.ts.URL + davProj + "/F/moved.txt"})
		d.expect(403, "PUT", davProj+"/F/put.txt", strings.NewReader("x"), nil)
		d.expect(403, "MKCOL", davProj+"/F/Dir", nil, nil)
		// A MOVE over a file in F is refused before that file is trashed.
		ch.mkdir(proj, "inside.txt-dir")
		d.expect(403, "MOVE", davProj+"/inside.txt-dir", nil, map[string]string{"Destination": e.ts.URL + davProj + "/F/inside.txt", "Overwrite": "T"})
		if n := ch.ok("GET", "/api/v1/nodes/"+inside, nil); n["trashed_at"] != nil {
			t.Fatalf("the replaced file stayed in the trash: %v", n)
		}
		if got := tagStrings(tagsOf(ch, out)); contains(got, tag) {
			t.Fatalf("out.txt got the tag: %v", got)
		}
	})

	run("editor_allowed", func(t *testing.T) {
		// Inside the protected folder nothing new is inherited.
		ch.ok("PATCH", "/api/v1/nodes/"+inside, move(inside, sub))
		ch.ok("PATCH", "/api/v1/nodes/"+inside, move(inside, f))
		d.expect(201, "MOVE", davProj+"/F/inside.txt", nil, map[string]string{"Destination": e.ts.URL + davProj + "/F/Sub/inside.txt"})
		ch.ok("PATCH", "/api/v1/nodes/"+inside, move(inside, f))
		// Trashing a file in the protected folder can be undone: it carried
		// the tag when it went.
		ch.expect(204, "DELETE", "/api/v1/nodes/"+kept, nil)
		ch.ok("POST", "/api/v1/nodes/"+kept+"/restore", nil)
		if got := tagStrings(tagsOf(ch, kept)); !contains(got, tag) {
			t.Fatalf("restored with its tag: %v", got)
		}
		// A new version of a file already there is no new placement.
		t2 := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": f, "name": "inside.txt", "size": 2, "mime": "text/plain", "conflict": "new_version"})
		ch.ok("POST", "/api/v1/uploads/"+t2["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, t2, []byte("v2"))})
		d.expect(204, "PUT", davProj+"/F/inside.txt", strings.NewReader("v3"), nil)
		// Renaming, trashing and moving out are not placements.
		ch.ok("PATCH", "/api/v1/nodes/"+inside, map[string]any{"name": "inside2.txt"})
		ch.ok("PATCH", "/api/v1/nodes/"+inside, move(inside, proj))
		refused(ch, "PATCH", "/api/v1/nodes/"+inside, move(inside, f))
		// An item that already carries the same tag itself writes nothing new.
		own := file(ch, proj, "own.txt")
		svc.tag(own, map[string]any{"add": []string{tag}})
		ch.ok("PATCH", "/api/v1/nodes/"+own, move(own, f))
		// A different value on the folder is a new write; the item's own
		// value shadows the folder's, so nothing is inherited.
		other := ch.mkdir(proj, "Other")
		svc.tag(other, map[string]any{"add": []string{"compliance.status:fail", "compliance.status.checked"}})
		refused(ch, "PATCH", "/api/v1/nodes/"+own, move(own, other))
		svc.tag(other, map[string]any{"remove": []string{"compliance.status.checked"}})
		ch.ok("PATCH", "/api/v1/nodes/"+own, move(own, other))
		// A longer open prefix lets everyone in again.
		h.expect(200, "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "compliance.note", "write": "anyone"})
		open := ch.mkdir(proj, "Open")
		ch.tag(open, map[string]any{"add": []string{"compliance.note.seen"}})
		ch.ok("PATCH", "/api/v1/nodes/"+out, move(out, open))
		ch.ok("PATCH", "/api/v1/nodes/"+out, move(out, proj))
	})

	run("service_and_admin_allowed", func(t *testing.T) {
		svc.ok("PATCH", "/api/v1/nodes/"+out, move(out, f))
		if got := tagStrings(tagsOf(ch, out)); !contains(got, tag) {
			t.Fatalf("moved by the service: %v", got)
		}
		svc.mkdir(f, "By service")
		file(svc, f, "svc.txt")
		// Its folder moved into F while it was in the trash: it never
		// carried the tag, however old the tag is.
		svc.ok("PATCH", "/api/v1/nodes/"+shelf, move(shelf, f))
		refused(ch, "POST", "/api/v1/nodes/"+shelved+"/restore", nil)
		h.ok("POST", "/api/v1/nodes/"+shelved+"/restore", nil)
		refused(ch, "POST", "/api/v1/nodes/"+gone+"/restore", nil)
		svc.ok("POST", "/api/v1/nodes/"+gone+"/restore", nil)
		// The refused completion kept its bytes: once the tag is gone the
		// same upload completes.
		svc.tag(late, map[string]any{"remove": []string{tag}})
		ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
		h.ok("PATCH", "/api/v1/nodes/"+inside, move(inside, f))
		h.mkdir(f, "By admin")
		file(h, f, "admin.txt")
		// Another service is refused like anyone else.
		oid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Other"})["id"].(string)
		ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": oid, "role": "editor"})
		other := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+oid+"/tokens", map[string]any{"name": "k"})["token"].(string))
		refused(other, "POST", "/api/v1/nodes/"+f+"/folders", map[string]any{"name": "Nope"})
	})

	run("unreadable_ancestor_stays_private", func(t *testing.T) {
		top := h.mkdir(h.root(), "Sealed")
		h.ok("PATCH", "/api/v1/nodes/"+top, map[string]any{"restricted": true})
		child := h.mkdir(top, "Shared room")
		h.ok("POST", "/api/v1/nodes/"+child+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "editor"})
		ch.mkdir(child, "Before")
		h.tag(top, map[string]any{"add": []string{"compliance.secret-audit"}})
		msg := ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+child+"/folders", map[string]any{"name": "After"})
		if strings.Contains(msg, "compliance") || strings.Contains(msg, "secret") || !strings.Contains(msg, "protected tag") {
			t.Fatalf("the refusal leaks a tag from a folder the caller can't open: %q", msg)
		}
	})

	run("rule_removed", func(t *testing.T) {
		h.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix=compliance", nil)
		ch.mkdir(f, "Open again")
	})
}
