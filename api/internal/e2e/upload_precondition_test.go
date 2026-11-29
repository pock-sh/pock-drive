package e2e

import (
	"fmt"
	"sync"
	"testing"
)

// "Replace only if the current version is still X": POST /api/v1/uploads
// with conflict new_version and base_version_id, for a personal token and
// a service's token alike. A stale base is 409 version_conflict when the
// upload starts, and again when it completes if another save finished in
// between; the other save is kept.
func TestUploadBaseVersion(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	folder := h.mkdir(h.root(), "Packages")
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Catalog"})["id"].(string)
	h.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	service := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "catalog"})["token"].(string))
	scoped := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "catalog folder", "root_node_id": folder})["token"].(string))
	personal := e.anon().withToken(h.tokenFor("script", nil))

	for _, c := range []struct {
		name string
		as   *client
	}{{"personal", personal}, {"service", service}, {"folder-scoped service", scoped}} {
		t.Run(c.name, func(t *testing.T) {
			f := h.upload(folder, c.name+".usdz", "model/vnd.usdz+zip", []byte("one"))
			id := f["id"].(string)
			v1 := f["current_version"].(map[string]any)["id"].(string)
			start := func(base string) map[string]any {
				return map[string]any{"parent_id": folder, "name": c.name + ".usdz", "size": 3, "mime": "model/vnd.usdz+zip",
					"conflict": "new_version", "base_version_id": base}
			}
			current := func() string {
				return h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["current_version"].(map[string]any)["id"].(string)
			}
			// Still v1: saved.
			tk := c.as.expect(201, "POST", "/api/v1/uploads", start(v1))
			putParts(t, tk, []byte("two"))
			c.as.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
			v2 := current()
			if v2 == v1 || v2 != tk["version_id"] {
				t.Fatalf("conditional save: %s", v2)
			}
			// v1 again: stale at the start.
			if got := c.as.expect(409, "POST", "/api/v1/uploads", start(v1)); got["error"] != "version_conflict" {
				t.Fatalf("stale start: %v", got)
			}
			// Based on v2, but someone saves v3 while it uploads: stale at
			// completion, and v3 stays.
			slow := c.as.expect(201, "POST", "/api/v1/uploads", start(v2))
			other := h.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": c.name + ".usdz", "size": 3,
				"mime": "model/vnd.usdz+zip", "conflict": "new_version"})
			putParts(t, other, []byte("thr"))
			h.ok("POST", "/api/v1/uploads/"+other["upload_id"].(string)+"/complete", map[string]any{})
			putParts(t, slow, []byte("for"))
			if got := c.as.expect(409, "POST", "/api/v1/uploads/"+slow["upload_id"].(string)+"/complete", map[string]any{}); got["error"] != "version_conflict" {
				t.Fatalf("stale complete: %v", got)
			}
			if cur := current(); cur != other["version_id"] {
				t.Fatalf("the other save was replaced: %s", cur)
			}
			c.as.expect(204, "DELETE", "/api/v1/uploads/"+slow["upload_id"].(string), nil)
			// Without base_version_id: last writer wins, as before.
			plain := c.as.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": c.name + ".usdz", "size": 3,
				"mime": "model/vnd.usdz+zip", "conflict": "new_version"})
			putParts(t, plain, []byte("fiv"))
			c.as.ok("POST", "/api/v1/uploads/"+plain["upload_id"].(string)+"/complete", map[string]any{})
			if cur := current(); cur != plain["version_id"] {
				t.Fatalf("plain save: %s", cur)
			}
		})
	}
}

// A resume (same fingerprint) only picks up an upload made with the same
// condition: one based on an older version would 409 forever, one with a
// base would make an unconditional save conditional.
func TestUploadBaseVersionResume(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	c := e.as(member)
	folder := h.mkdir(h.root(), "Packages")
	h.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": c.user["id"], "role": "editor"})
	f := c.upload(folder, "m.usdz", "model/vnd.usdz+zip", []byte("one"))
	id := f["id"].(string)
	current := func() string {
		return h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["current_version"].(map[string]any)["id"].(string)
	}
	start := func(fp string, base any) map[string]any {
		body := map[string]any{"parent_id": folder, "name": "m.usdz", "size": 3, "mime": "model/vnd.usdz+zip", "conflict": "new_version", "fingerprint": fp}
		if base != nil {
			body["base_version_id"] = base
		}
		return c.expect(201, "POST", "/api/v1/uploads", body)
	}
	saveOther := func(data string) string {
		tk := h.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": "m.usdz", "size": 3, "mime": "model/vnd.usdz+zip", "conflict": "new_version"})
		putParts(t, tk, []byte(data))
		h.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
		return tk["version_id"].(string)
	}

	// Same base: resumed.
	v1 := current()
	first := start("F", v1)
	if again := start("F", v1); again["resumed"] != true || again["upload_id"] != first["upload_id"] {
		t.Fatalf("same base not resumed: %v", again)
	}
	// Stalled on v1; someone saves v2; the client reopens v2 and saves with
	// the same fingerprint: a fresh upload, which completes.
	v2 := saveOther("two")
	fresh := start("F", v2)
	if fresh["resumed"] == true || fresh["upload_id"] == first["upload_id"] {
		t.Fatalf("resumed the v1-based upload: %v", fresh)
	}
	putParts(t, fresh, []byte("thr"))
	c.ok("POST", "/api/v1/uploads/"+fresh["upload_id"].(string)+"/complete", map[string]any{})
	if current() != fresh["version_id"] {
		t.Fatal("fresh conditional save not published")
	}
	// Reverse: a conditional upload stalls; a start without a base doesn't
	// pick it up, so it saves unconditionally even after another save.
	v3 := current()
	cond := start("G", v3)
	plain := start("G", nil)
	if plain["resumed"] == true || plain["upload_id"] == cond["upload_id"] {
		t.Fatalf("an unconditional start resumed a conditional upload: %v", plain)
	}
	saveOther("for")
	putParts(t, plain, []byte("fiv"))
	c.ok("POST", "/api/v1/uploads/"+plain["upload_id"].(string)+"/complete", map[string]any{})
	if current() != plain["version_id"] {
		t.Fatal("unconditional save not published")
	}
}

// base_version_id only means something with new_version: a fresh start
// ignores it otherwise, and so must a resume (it used to 409, the new
// file having no current version to match).
func TestUploadBaseIgnoredOnResume(t *testing.T) {
	e := setup(t, "")
	c := e.as(member)
	folder := c.mkdir(c.root(), "Plain")
	other := c.upload(folder, "other.txt", "text/plain", []byte("one"))["id"].(string)
	base := c.ok("GET", "/api/v1/nodes/"+other, nil)["node"].(map[string]any)["current_version"].(map[string]any)["id"]
	// new_version naming no existing file makes a new one: no condition either.
	for _, conflict := range []string{"", "rename", "new_version"} {
		body := map[string]any{"parent_id": folder, "name": "new" + conflict + ".txt", "size": 3, "mime": "text/plain",
			"fingerprint": "N" + conflict, "base_version_id": base}
		if conflict != "" {
			body["conflict"] = conflict
		}
		first := c.expect(201, "POST", "/api/v1/uploads", body)
		again := c.expect(201, "POST", "/api/v1/uploads", body)
		if again["resumed"] != true || again["upload_id"] != first["upload_id"] {
			t.Fatalf("conflict %q: not resumed: %v", conflict, again)
		}
		putParts(t, again, []byte("two"))
		c.ok("POST", "/api/v1/uploads/"+again["upload_id"].(string)+"/complete", map[string]any{})
	}
}

// Two conditional saves on the same base completing at once: one wins, the
// other is 409; an abort racing a completion leaves one outcome. No
// deadlock (version row, then the file's, on every path).
func TestUploadBaseVersionConcurrent(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	folder := h.mkdir(h.root(), "Packages")
	f := h.upload(folder, "m.usdz", "model/vnd.usdz+zip", []byte("one"))
	id := f["id"].(string)
	for round := 0; round < 5; round++ {
		base := h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)["current_version"].(map[string]any)["id"].(string)
		var tks []map[string]any
		for i := 0; i < 3; i++ {
			tk := h.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": folder, "name": "m.usdz", "size": 3, "mime": "model/vnd.usdz+zip",
				"conflict": "new_version", "base_version_id": base})
			putParts(t, tk, []byte(fmt.Sprintf("%d-%d", round, i)))
			tks = append(tks, tk)
		}
		codes := make([]int, len(tks)+1)
		bodies := make([]string, len(tks)+1)
		var wg sync.WaitGroup
		for i, tk := range tks {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var b []byte
				codes[i], b, _ = h.do("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})
				bodies[i] = string(b)
			}()
		}
		wg.Add(1)
		go func() { // abort the last while the others complete
			defer wg.Done()
			codes[len(tks)], _, _ = h.do("DELETE", "/api/v1/uploads/"+tks[len(tks)-1]["upload_id"].(string), nil)
		}()
		wg.Wait()
		won := 0
		for i, c := range codes[:len(tks)] {
			aborted := i == len(tks)-1 // its bytes may be gone already: 422
			switch {
			case c == 200:
				won++
			case c == 409, c == 404, aborted && c == 422:
			default:
				t.Fatalf("round %d: codes %v %q", round, codes, bodies)
			}
		}
		if won != 1 {
			t.Fatalf("round %d: %d saves won: %v", round, won, codes)
		}
	}
}
