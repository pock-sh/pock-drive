package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/google/uuid"
)

// POST /api/v1/uploads/check: dropping the same folder again sends only
// what is missing. A file counts as already there only when its name, size
// and fingerprint (or checksum) match; nothing is said about items the
// caller can't read, or about folders they can't upload to.
func TestUploadCheck(t *testing.T) {
	e := setup(t, "")
	h, m := e.as(admin), e.as(member)
	dest := m.mkdir(m.root(), "Drop")
	up := func(c *client, parent, name, fp string, data []byte) map[string]any {
		tk := c.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": parent, "name": name, "size": len(data),
			"mime": "application/octet-stream", "fingerprint": fp})
		return c.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, data)})
	}
	a := up(m, dest, "a.skp", "v1|a.skp|5|100", []byte("alpha"))
	b := up(m, dest, "b.skp", "v1|b.skp|5|200", []byte("bravo"))
	sum := sha256.Sum256([]byte("bravo"))
	// The worker's checksum (it doesn't run here).
	if _, err := e.pool.Exec(e.ctx, `UPDATE versions SET sha256 = $2 WHERE node_id = $1`, b["id"], hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	m.mkdir(dest, "c.skp") // a folder by that name

	check := func(c *client, files ...map[string]any) []map[string]any {
		return list(c.ok("POST", "/api/v1/uploads/check", map[string]any{"files": files})["items"])
	}
	f := func(parent, name string, size int, fp, sha string) map[string]any {
		return map[string]any{"parent_id": parent, "name": name, "size": size, "fingerprint": fp, "sha256": sha}
	}
	got := check(m,
		f(dest, "a.skp", 5, "v1|a.skp|5|100", ""),                         // same local file: present
		f(dest, "A.SKP", 5, "v1|A.SKP|5|100", ""),                         // other fingerprint, same size: different, same_size
		f(dest, "a.skp", 6, "v1|a.skp|6|100", ""),                         // other size
		f(dest, "b.skp", 5, "v1|b.skp|5|999", hex.EncodeToString(sum[:])), // other mtime but same bytes: present
		f(dest, "c.skp", 5, "", ""),                                       // a folder
		f(dest, "new.skp", 5, "v1|new.skp|5|1", ""),                       // absent
		f(dest, "a.skp", 5, "v1|a.skp|5|task:1", ""),                      // no real fingerprint: can't tell
	)
	want := []string{"present", "different", "different", "present", "different", "absent", "different"}
	for i, w := range want {
		if got[i]["state"] != w {
			t.Fatalf("item %d: %v, want %s (all: %v)", i, got[i], w, got)
		}
	}
	if got[0]["id"] != a["id"] || got[1]["same_size"] != true || got[2]["same_size"] != nil {
		t.Fatalf("details: %v", got)
	}

	// A folder the member may upload to, holding an item only the admin reads.
	priv := h.mkdir(h.root(), "Shared drop")
	h.ok("POST", "/api/v1/nodes/"+priv+"/grants", map[string]any{"principal_type": "user", "principal_id": m.user["id"], "role": "contributor"})
	secret := h.mkdir(priv, "Sealed off")
	h.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	h.upload(priv, "mine.skp", "application/octet-stream", []byte("hotel"))
	if s := check(m, f(priv, "mine.skp", 5, "", ""))[0]["state"]; s != "different" {
		t.Fatalf("readable file in a contributor's folder: %v", s)
	}
	if s := check(m, f(priv, "Sealed off", 0, "", ""))[0]["state"]; s != "absent" {
		t.Fatalf("an item the caller can't read: %v, want absent", s)
	}

	// A folder the caller can't upload to: no answers at all.
	other := h.mkdir(h.root(), "Not yours")
	h.ok("PATCH", "/api/v1/nodes/"+other, map[string]any{"restricted": true})
	if code, _, _ := m.do("POST", "/api/v1/uploads/check", map[string]any{"files": []map[string]any{f(other, "a.skp", 5, "", "")}}); code != 404 && code != 403 {
		t.Fatalf("check in a folder the caller can't upload to: %d", code)
	}
	// Bounded.
	many := make([]map[string]any, 1001)
	for i := range many {
		many[i] = f(dest, "a.skp", 5, "", "")
	}
	if body := m.expect(422, "POST", "/api/v1/uploads/check", map[string]any{"files": many}); !strings.Contains(body["message"].(string), "1000") {
		t.Fatalf("over the limit: %v", body)
	}
}

// TestUploadCheckManyFolders: one call may name files in up to
// core.MaxUploadCheckFolders folders, answered with a fixed number of
// queries; each answer is exactly what asking about that file alone says.
func TestUploadCheckManyFolders(t *testing.T) {
	e := setup(t, "")
	h, m := e.as(admin), e.as(member)
	f := func(parent, name string, size int, fp string) map[string]any {
		return map[string]any{"parent_id": parent, "name": name, "size": size, "fingerprint": fp}
	}
	check := func(files ...map[string]any) []map[string]any {
		return list(m.ok("POST", "/api/v1/uploads/check", map[string]any{"files": files})["items"])
	}
	up := func(c *client, parent, name, fp string, data []byte) {
		tk := c.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": parent, "name": name, "size": len(data),
			"mime": "application/octet-stream", "fingerprint": fp})
		c.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, data)})
	}
	// The same names in several folders, with different fates in each.
	var files []map[string]any
	for i := 0; i < 6; i++ {
		d := m.mkdir(m.root(), fmt.Sprintf("Bay %d", i))
		if i%2 == 0 {
			up(m, d, "a.skp", "v1|a.skp|5|1", []byte("alpha"))
		}
		if i%3 == 0 {
			m.mkdir(d, "b.skp")
		}
		files = append(files, f(d, "a.skp", 5, "v1|a.skp|5|1"), f(d, "A.skp", 5, "v1|A.skp|5|1"), f(d, "b.skp", 5, ""), f(d, "c.skp", 5, ""))
	}
	// A shared folder holding something only the admin reads.
	shared := h.mkdir(h.root(), "Shared bay")
	h.ok("POST", "/api/v1/nodes/"+shared+"/grants", map[string]any{"principal_type": "user", "principal_id": m.user["id"], "role": "contributor"})
	h.ok("PATCH", "/api/v1/nodes/"+h.mkdir(shared, "a.skp"), map[string]any{"restricted": true})
	h.upload(shared, "b.skp", "application/octet-stream", []byte("bravo"))
	files = append(files, f(shared, "a.skp", 5, ""), f(shared, "b.skp", 5, ""))

	all := check(files...)
	for i, in := range files {
		alone := check(in)[0]
		if fmt.Sprint(alone) != fmt.Sprint(all[i]) {
			t.Fatalf("item %d (%v): together %v, alone %v", i, in, all[i], alone)
		}
	}
	if all[0]["state"] != "present" || all[4]["state"] != "absent" || all[2]["state"] != "different" || all[len(all)-2]["state"] != "absent" {
		t.Fatalf("answers: %v", all)
	}

	// One folder the caller can't upload to refuses the whole call, as before.
	other := h.mkdir(h.root(), "Not yours")
	h.ok("PATCH", "/api/v1/nodes/"+other, map[string]any{"restricted": true})
	if code, _, _ := m.do("POST", "/api/v1/uploads/check", map[string]any{"files": append(files, f(other, "a.skp", 5, ""))}); code != 404 && code != 403 {
		t.Fatalf("with a folder the caller can't upload to: %d", code)
	}

	// At most core.MaxUploadCheckFolders folders.
	var at []map[string]any
	for i := 0; i < core.MaxUploadCheckFolders; i++ {
		at = append(at, f(m.mkdir(m.root(), fmt.Sprintf("Cell %d", i)), "x.skp", 1, ""))
	}
	if got := check(at...); len(got) != core.MaxUploadCheckFolders {
		t.Fatalf("at the folder limit: %d answers", len(got))
	}
	over := append(at, f(uuid.NewString(), "x.skp", 1, ""))
	if body := m.expect(422, "POST", "/api/v1/uploads/check", map[string]any{"files": over}); !strings.Contains(body["message"].(string), fmt.Sprint(core.MaxUploadCheckFolders)) {
		t.Fatalf("over the folder limit: %v", body)
	}
}

// TestUploadCheckRateLimited: each person has their own budget of checks a
// minute (429 with Retry-After past it); someone else's is untouched.
func TestUploadCheckRateLimited(t *testing.T) {
	e := setup(t, "")
	m, o := e.as(member), e.as(member2)
	e.srv.UploadCheckPerMin = 3
	defer func() { e.srv.UploadCheckPerMin = 0 }()
	body := func(c *client) map[string]any {
		return map[string]any{"files": []map[string]any{{"parent_id": c.root(), "name": "x.skp", "size": 1}}}
	}
	for i := 0; i < 3; i++ {
		m.ok("POST", "/api/v1/uploads/check", body(m))
	}
	code, _, hdr := m.do("POST", "/api/v1/uploads/check", body(m))
	if code != 429 || hdr.Get("Retry-After") == "" {
		t.Fatalf("past the budget: %d %v", code, hdr)
	}
	o.ok("POST", "/api/v1/uploads/check", body(o))
}
