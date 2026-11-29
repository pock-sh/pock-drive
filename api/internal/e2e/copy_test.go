package e2e

import (
	"bytes"
	"crypto/rand"
	"slices"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func childByName(c *client, folder, name string) map[string]any {
	c.e.t.Helper()
	n := byName(c.ok("GET", "/api/v1/nodes/"+folder+"/children", nil))[name]
	if n == nil {
		c.e.t.Fatalf("no %q in %s", name, folder)
	}
	return n
}

func objectKey(e *env, node string) string {
	e.t.Helper()
	var key string
	if err := e.pool.QueryRow(e.ctx, `SELECT v.object_key FROM nodes n JOIN versions v ON v.id = n.current_version_id WHERE n.id = $1`, node).Scan(&key); err != nil {
		e.t.Fatal(err)
	}
	return key
}

// subtreeRows counts the real nodes under (and including) id.
func subtreeRows(e *env, id string) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM node_paths WHERE ancestor_id = $1`, id).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestCopyFolder(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	const nodes = "/api/v1/nodes/"
	root := ch.root()
	src := ch.mkdir(root, "Src")
	sub := ch.mkdir(src, "sub")
	deeper := ch.mkdir(sub, "deeper")
	a := ch.upload(src, "a.txt", "text/plain", []byte("alpha"))["id"].(string)
	b := ch.upload(sub, "b.bin", "application/octet-stream", []byte("bravo bytes"))["id"].(string)
	other := ch.mkdir(root, "Other")
	x := ch.upload(other, "x.txt", "text/plain", []byte("x"))["id"].(string)
	ch.expect(201, "POST", nodes+sub+"/shortcuts", map[string]any{"target_id": x, "name": "link to x"})
	ch.tag(a, map[string]any{"add": []string{"status.draft"}})
	ch.ok("POST", nodes+a+"/links", map[string]any{"mode": "view"})
	ch.ok("POST", nodes+sub+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
	// An upload still in flight is not copied.
	ch.ok("POST", "/api/v1/uploads", map[string]any{"name": "pending.bin", "parent_id": src, "size": 1})
	dest := ch.mkdir(root, "Dest")

	res := ch.expect(201, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest})
	cp := res["node"].(map[string]any)
	cid := cp["id"].(string)
	if cid == src || cp["name"] != "Src" || cp["parent_id"] != dest || res["folders"] != float64(3) || res["files"] != float64(2) ||
		res["shortcuts"] != float64(1) || res["bytes"] != float64(len("alpha")+len("bravo bytes")) {
		t.Fatalf("copy: %v", res)
	}
	if got := names(ch.ok("GET", nodes+cid+"/children", nil)); !slices.Equal(got, []string{"sub", "a.txt"}) {
		t.Fatalf("copy children: %v", got)
	}
	csub := childByName(ch, cid, "sub")["id"].(string)
	if got := names(ch.ok("GET", nodes+csub+"/children", nil)); !slices.Equal(got, []string{"deeper", "b.bin", "link to x"}) {
		t.Fatalf("copy sub children: %v", got)
	}
	ca := childByName(ch, cid, "a.txt")
	caID := ca["id"].(string)
	cb := childByName(ch, csub, "b.bin")["id"].(string)
	if l := childByName(ch, csub, "link to x"); targetID(l) != x {
		t.Fatalf("copied shortcut: %v", l)
	}
	if string(ch.fetch(nodes+caID+"/content")) != "alpha" || string(ch.fetch(nodes+cb+"/content")) != "bravo bytes" {
		t.Fatal("copied bytes differ")
	}
	// Each copy has its own stored object, so purging the original leaves it.
	if objectKey(e, caID) == objectKey(e, a) || objectKey(e, cb) == objectKey(e, b) {
		t.Fatal("a copy shares its original's object")
	}
	// The copy has none of the original's tags, links or direct grants.
	if tags := tagsOf(ch, caID); len(tags) != 0 {
		t.Fatalf("copied tags: %v", tags)
	}
	if l := list(ch.ok("GET", nodes+caID+"/links", nil)["items"]); len(l) != 0 {
		t.Fatalf("copied links: %v", l)
	}
	var grants int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM grants WHERE node_id = $1`, csub).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("copied grants: %d %v", grants, err)
	}
	// Each copied file is queued for previews and search like an upload.
	var jobs int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM jobs j JOIN nodes n ON n.current_version_id::text = j.payload->>'version_id'
		WHERE j.kind = 'extract' AND n.id = ANY($1::uuid[])`, []string{caID, cb}).Scan(&jobs); err != nil || jobs != 2 {
		t.Fatalf("extract jobs: %d %v", jobs, err)
	}
	if acts := activityTypes(ch, cid); !slices.Contains(acts, "node.copied") {
		t.Fatalf("activity: %v", acts)
	}
	ch.expect(204, "DELETE", nodes+a, nil)
	ch.expect(204, "DELETE", "/api/v1/trash/"+a, nil)
	if string(ch.fetch(nodes+caID+"/content")) != "alpha" {
		t.Fatal("copy lost its bytes when the original was purged")
	}
	_ = deeper

	// Names: the same place clashes unless renaming is asked for.
	ch.expect(409, "POST", nodes+src+"/copy", map[string]any{"parent_id": root})
	if n := ch.expect(201, "POST", nodes+src+"/copy", map[string]any{"parent_id": root, "conflict": "rename"})["node"].(map[string]any); n["name"] != "Src (1)" {
		t.Fatalf("renamed copy: %v", n)
	}
	if n := ch.expect(201, "POST", nodes+b+"/copy", map[string]any{"parent_id": sub, "conflict": "rename"})["node"].(map[string]any); n["name"] != "b (1).bin" || n["kind"] != "file" {
		t.Fatalf("file copy: %v", n)
	}
	if n := ch.expect(201, "POST", nodes+b+"/copy", map[string]any{"parent_id": dest, "name": "renamed.bin"})["node"].(map[string]any); n["name"] != "renamed.bin" {
		t.Fatalf("named copy: %v", n)
	}

	// Refusals.
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{"parent_id": src})    // into itself
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{"parent_id": deeper}) // into a descendant
	ch.expect(404, "POST", nodes+src+"/copy", map[string]any{"parent_id": a})      // in the trash
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{"parent_id": b})      // not a folder
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{})
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest, "conflict": "replace"})
	ch.expect(422, "POST", nodes+root+"/copy", map[string]any{"parent_id": dest})

	// Permission: read on everything copied, own access; add rights on the destination.
	private := ch.mkdir(src, "Private")
	ch.ok("PATCH", nodes+private, map[string]any{"restricted": true})
	ch.upload(private, "p.txt", "text/plain", []byte("p"))
	if n := br.ok("GET", nodes+src, nil)["node"].(map[string]any); n["can"].(map[string]any)["read"] != true {
		t.Fatalf("member2 reads Src: %v", n)
	}
	br.expect(403, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest})
	h.expect(403, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest}) // an admin's override doesn't carry content out
	br.ok("POST", nodes+sub+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})
	ch.ok("POST", nodes+src+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})
	ch.expect(204, "DELETE", nodes+private, nil)
	viewOnly := ch.mkdir(root, "View only")
	ch.ok("PATCH", nodes+viewOnly, map[string]any{"restricted": true})
	ch.ok("POST", nodes+viewOnly+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	br.expect(403, "POST", nodes+sub+"/copy", map[string]any{"parent_id": viewOnly})
	secretDest := ch.mkdir(root, "Secret dest")
	ch.ok("PATCH", nodes+secretDest, map[string]any{"restricted": true})
	br.expect(404, "POST", nodes+sub+"/copy", map[string]any{"parent_id": secretDest})
	h.expect(403, "POST", nodes+sub+"/copy", map[string]any{"parent_id": secretDest}) // nor into a restricted area
	e.anon().expect(401, "POST", nodes+sub+"/copy", map[string]any{"parent_id": dest})

	// A shortcut inside pointing at something the copier can't open (or that
	// is in the trash) stops the copy; one whose target was deleted forever
	// is copied as a broken shortcut.
	secret := ch.mkdir(root, "Secret")
	ch.ok("PATCH", nodes+secret, map[string]any{"restricted": true})
	links := ch.mkdir(root, "Links")
	ch.expect(201, "POST", nodes+links+"/shortcuts", map[string]any{"target_id": secret, "name": "secret"})
	if msg := br.errOf(403, "forbidden", "POST", nodes+links+"/copy", map[string]any{"parent_id": dest}); !strings.Contains(msg, "“secret”") {
		t.Fatalf("message: %s", msg)
	}
	ch.ok("POST", nodes+links+"/copy", map[string]any{"parent_id": dest})
	ch.expect(204, "DELETE", nodes+secret, nil)
	ch.expect(403, "POST", nodes+links+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})
	ch.expect(204, "DELETE", "/api/v1/trash/"+secret, nil)
	if n := ch.ok("POST", nodes+links+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"}); n["shortcuts"] != float64(1) {
		t.Fatalf("broken shortcut copy: %v", n)
	}

	// Seals: a sealed folder can be copied, the copy isn't sealed; nothing
	// is copied into a seal.
	h.ok("POST", nodes+sub+"/seal", nil)
	sealed := ch.ok("POST", nodes+sub+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})["node"].(map[string]any)
	if sealed["sealed"] == true || sealed["sealed_at"] != nil || sealed["can"].(map[string]any)["upload"] != true {
		t.Fatalf("copy of a sealed folder: %v", sealed)
	}
	ch.expect(403, "POST", nodes+b+"/copy", map[string]any{"parent_id": sub, "conflict": "rename"})
	ch.expect(403, "POST", nodes+other+"/copy", map[string]any{"parent_id": deeper})

	// Caps: items and bytes per request.
	defer func(n int, b int64) { core.CopyNodeMax, core.CopyBytesMax = n, b }(core.CopyNodeMax, core.CopyBytesMax)
	core.CopyNodeMax = 3
	if msg := ch.errOf(422, "invalid", "POST", nodes+src+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"}); !strings.Contains(msg, "more than 3 items") {
		t.Fatalf("node cap: %s", msg)
	}
	core.CopyNodeMax = 1000
	core.CopyBytesMax = 4
	ch.expect(422, "POST", nodes+src+"/copy", map[string]any{"parent_id": dest, "conflict": "rename"})
	core.CopyBytesMax = 1 << 30

	// Quota at the destination counts the copied bytes.
	tight := ch.mkdir(root, "Tight")
	h.ok("PUT", "/api/v1/admin/folders/"+tight+"/quota", map[string]any{"bytes": 5})
	ch.expect(413, "POST", nodes+b+"/copy", map[string]any{"parent_id": tight})
	ch.expect(201, "POST", nodes+x+"/copy", map[string]any{"parent_id": tight})
}

// Objects over the single-call limit are copied part by part, inside storage.
func TestCopyLargeFile(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	defer func(a, p int64) { blob.CopyMultipartAbove, blob.CopyPartSize = a, p }(blob.CopyMultipartAbove, blob.CopyPartSize)
	blob.CopyMultipartAbove, blob.CopyPartSize = 5<<20, 5<<20
	data := make([]byte, 11<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	f := ch.upload(root, "big.bin", "application/octet-stream", data)["id"].(string)
	dest := ch.mkdir(root, "Dest")
	cp := ch.expect(201, "POST", "/api/v1/nodes/"+f+"/copy", map[string]any{"parent_id": dest})["node"].(map[string]any)
	if got := ch.fetch("/api/v1/nodes/" + cp["id"].(string) + "/content"); !bytes.Equal(got, data) {
		t.Fatalf("multipart copy: %d bytes", len(got))
	}
}

// Generated folders aren't nodes and aren't copied; seals, freezes and
// transform rules anchored inside stay with the original.
func TestCopyFolderTransforms(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	const nodes = "/api/v1/nodes/"
	h := f.h
	root := h.root()
	lib := h.ok("GET", "/api/v1/resolve?path=/Library", nil)["id"].(string)
	f.read("FIRST")

	// Copied beside the original, the copy gets its own generated folder
	// from the rule above; its rows are only the real ones.
	cp := h.expect(201, "POST", nodes+f.item+"/copy", map[string]any{"parent_id": lib, "conflict": "rename"})
	item := cp["node"].(map[string]any)["id"].(string)
	if cp["folders"] != float64(2) || cp["files"] != float64(1) || subtreeRows(f.env, item) != 3 {
		t.Fatalf("copy of an item: %v rows=%d", cp, subtreeRows(f.env, item))
	}
	if got := names(h.ok("GET", nodes+item+"/children", nil)); !slices.Contains(got, "preview") || !slices.Contains(got, "source") {
		t.Fatalf("copy listing: %v", got)
	}
	gen := childByName(h, item, "preview")["id"].(string)
	h.expect(403, "POST", nodes+gen+"/copy", map[string]any{"parent_id": root})
	h.expect(403, "POST", nodes+f.item+"/copy", map[string]any{"parent_id": gen})

	// A sealed, frozen publication with a rule of its own.
	p := publication(f, "First")
	h.expect(201, "POST", "/api/v1/transforms/bindings", map[string]any{"anchor_id": p, "pattern": "*", "transform_id": f.rule["transform_id"], "folder_name": "inner"})
	h.ok("POST", nodes+p+"/seal", nil)
	id := h.ok("POST", freezes, freezeOf(p))["id"].(string)
	waitFreeze(f, id, 1)
	res := h.expect(201, "POST", nodes+p+"/copy", map[string]any{"parent_id": root, "conflict": "rename"})
	c := res["node"].(map[string]any)
	if c["name"] != "First (1)" || c["sealed"] == true || c["frozen"] == true || c["frozen_at"] != nil || res["shortcuts"] != float64(1) {
		t.Fatalf("copy of a publication: %v", res)
	}
	if s := childByName(h, c["id"].(string), "Item"); targetID(s) != f.item {
		t.Fatalf("copied publication shortcut: %v", s)
	}
	var bindings, frozen int
	if err := f.pool.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM transform_bindings WHERE anchor_id = $1),
		(SELECT count(*) FROM transform_freezes WHERE folder_id = $1)`, c["id"]).Scan(&bindings, &frozen); err != nil || bindings != 0 || frozen != 0 {
		t.Fatalf("copied bindings=%d freezes=%d %v", bindings, frozen, err)
	}
}
