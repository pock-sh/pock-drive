package e2e

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Managed folders (docs/api.md "Managed folders"): a folder whose structure
// only its managing service changes. The matrix below mirrors the table in
// the docs: every structural operation, by everyone who might try it, at
// every depth, refused or allowed, with nothing changed when refused.

const mfMessage = "Drop new materials in Avengers Tower/ingest instead."

// mfEnv is a drive with a restricted Library that people and two services
// reach in known roles. Staging, inside Library but not managed, is where
// things are moved and copied from and to (inside Library, so the
// folder-limited tokens reach it too).
type mfEnv struct {
	e                *env
	h, ch, br, guest *client // admin, manager of Library, editor, viewer
	owner, ownerIn   *client // the managing service: a full token, one limited to Library
	other            *client // another service with the same capability
	brIn             *client // the editor's token limited to Library
	visitor          *client
	ownerID          string
	root, lib, stage string
	stageFile        string
	rootFile         string // outside Library: what the admin reaches without an override
	n                int
}

func mfSetup(t *testing.T) *mfEnv {
	t.Helper()
	e := dbSetup(t, core.DatabaseLimits{})
	f := &mfEnv{e: e, h: e.as(admin), ch: e.as(member), br: e.as(member2), guest: e.as(contractor), visitor: e.anon()}
	f.root = f.ch.root()
	f.lib = f.ch.mkdir(f.root, "Library")
	f.ch.ok("PATCH", "/api/v1/nodes/"+f.lib, map[string]any{"restricted": true})
	f.stage = f.ch.mkdir(f.lib, "Staging")
	f.stageFile = f.ch.upload(f.stage, "swatch.txt", "text/plain", []byte("swatch"))["id"].(string)
	f.rootFile = f.ch.upload(f.root, "public swatch.txt", "text/plain", []byte("swatch"))["id"].(string)
	svc := func(name string) (*client, string) {
		sid := f.h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": name,
			"capabilities": map[string]any{"api_access": true, "managed_folders": true, "mount": true}})["id"].(string)
		f.ch.ok("POST", "/api/v1/nodes/"+f.lib+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
		tok := f.h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "main"})["token"].(string)
		return e.anon().withToken(tok), sid
	}
	f.owner, f.ownerID = svc("Library service")
	f.other, _ = svc("Other service")
	f.ownerIn = e.anon().withToken(f.serviceToken(map[string]any{"name": "library only", "root_node_id": f.lib}))
	f.ch.ok("POST", "/api/v1/nodes/"+f.lib+"/grants", map[string]any{"principal_type": "user", "principal_id": f.br.user["id"], "role": "editor"})
	f.ch.ok("POST", "/api/v1/nodes/"+f.lib+"/grants", map[string]any{"principal_type": "user", "principal_id": f.guest.user["id"], "role": "viewer"})
	f.brIn = e.anon().withToken(f.br.tokenFor("library only", map[string]any{"root_node_id": f.lib}))
	return f
}

// source is what c points a shortcut at or copies: a shortcut or a copy
// never reaches through an admin's override into a restricted area, so the
// admin's is outside Library.
func (f *mfEnv) source(c *client) string {
	if c == f.h {
		return f.rootFile
	}
	return f.stageFile
}

// serviceToken makes another token of the managing service.
func (f *mfEnv) serviceToken(body map[string]any) string {
	return f.h.expect(201, "POST", "/api/v1/admin/services/"+f.ownerID+"/tokens", body)["token"].(string)
}

// mfTree is one managed folder made for one cell: Library/<name> (M) with
// M/a/b (deep), a folder and a shortcut to act on at both depths, an item
// the owner trashed at both depths, and an upload link at both depths made
// before the claim.
type mfTree struct {
	m, a, deep           string
	file, sub            string // children of M
	deepFile, deepSub    string // children of deep
	shortcut, deepShort  string
	link, deepLink       string // public upload paths
	trashed, deepTrashed string
	incoming             string // in Staging, to move in
}

func (f *mfEnv) tree(name string) *mfTree { return f.makeTree(name, true) }

// makeTree builds the tree; without files (the matrix, which doesn't use
// them) it spares the shared test storage two uploads per cell.
func (f *mfEnv) makeTree(name string, files bool) *mfTree {
	f.e.t.Helper()
	o := f.owner
	tr := &mfTree{m: o.mkdir(f.lib, name)}
	tr.a = o.mkdir(tr.m, "a")
	tr.deep = o.mkdir(tr.a, "b")
	if files {
		tr.file = o.upload(tr.m, "m.txt", "text/plain", []byte("m"))["id"].(string)
		tr.deepFile = o.upload(tr.deep, "d.txt", "text/plain", []byte("d"))["id"].(string)
	}
	tr.sub = o.mkdir(tr.m, "msub "+name)
	tr.deepSub = o.mkdir(tr.deep, "dsub "+name)
	tr.shortcut = o.expect(201, "POST", "/api/v1/nodes/"+tr.m+"/shortcuts", map[string]any{"target_id": f.stageFile, "name": "ms"})["id"].(string)
	tr.deepShort = o.expect(201, "POST", "/api/v1/nodes/"+tr.deep+"/shortcuts", map[string]any{"target_id": f.stageFile, "name": "ds"})["id"].(string)
	link := func(folder string) string {
		l := f.ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
		_, tok, _ := strings.Cut(l["url"].(string), "/s/")
		return "/api/public/links/" + tok + "/uploads"
	}
	tr.link, tr.deepLink = link(tr.m), link(tr.deep)
	tr.incoming = f.ch.mkdir(f.stage, "incoming "+name)
	tr.trashed = o.mkdir(tr.m, "gone")
	tr.deepTrashed = o.mkdir(tr.deep, "dgone")
	o.expect(204, "DELETE", "/api/v1/nodes/"+tr.trashed, nil)
	o.expect(204, "DELETE", "/api/v1/nodes/"+tr.deepTrashed, nil)
	n := o.ok("PATCH", "/api/v1/nodes/"+tr.m, map[string]any{"managed_tree": true, "managed_tree_message": mfMessage})
	if mt, _ := n["managed_tree"].(map[string]any); mt == nil || mt["root"] != true || mt["yours"] != true || mt["message"] != mfMessage {
		f.e.t.Fatalf("claim: %v", n)
	}
	return tr
}

// snapshot is what a refusal must leave as it was: the cell's tree (names,
// places and shortcut targets), Library's and Staging's children, as
// Library's manager sees them (an admin's listing leaves out shortcut
// targets it reaches only through its override).
func (f *mfEnv) snapshot(tr *mfTree) []string {
	var out []string
	var walk func(id, prefix string, deep bool)
	walk = func(id, prefix string, deep bool) {
		code, b, _ := f.ch.do("GET", "/api/v1/nodes/"+id+"/children?limit=500", nil)
		if code != 200 {
			out = append(out, fmt.Sprintf("%s: %d", prefix, code))
			return
		}
		var page map[string]any
		_ = json.Unmarshal(b, &page)
		for _, n := range list(page["items"]) {
			p := prefix + "/" + n["name"].(string)
			if t, ok := n["target"].(map[string]any); ok {
				p += " -> " + t["id"].(string)
			}
			out = append(out, p)
			if deep && n["kind"] == "folder" {
				walk(n["id"].(string), p, deep)
			}
		}
	}
	walk(tr.m, "M", true)
	walk(f.lib, "Library", false)
	walk(f.stage, "Staging", false)
	slices.Sort(out)
	return out
}

// mfActor is someone trying a structural write, and what they should get.
type mfActor struct {
	name  string
	c     func(f *mfEnv) *client
	force bool
	want  int // 0 allowed, 423 managed, 403 forbidden
}

var mfActors = []mfActor{
	{"owner service", func(f *mfEnv) *client { return f.owner }, false, 0},
	{"owner service, folder-limited token", func(f *mfEnv) *client { return f.ownerIn }, false, 0},
	{"another service", func(f *mfEnv) *client { return f.other }, false, 423},
	{"another service forcing", func(f *mfEnv) *client { return f.other }, true, 403},
	{"viewer", func(f *mfEnv) *client { return f.guest }, false, 403},
	{"editor", func(f *mfEnv) *client { return f.br }, false, 423},
	{"editor forcing", func(f *mfEnv) *client { return f.br }, true, 403},
	{"editor's folder-limited token", func(f *mfEnv) *client { return f.brIn }, false, 423},
	{"manager", func(f *mfEnv) *client { return f.ch }, false, 423},
	{"manager forcing", func(f *mfEnv) *client { return f.ch }, true, 0},
	{"admin", func(f *mfEnv) *client { return f.h }, false, 423},
	{"admin forcing", func(f *mfEnv) *client { return f.h }, true, 0},
}

// mfOp is one operation at one place in the tree: "direct" (in M), "deep"
// (in M/a/b) or "root" (M itself).
type mfOp struct {
	name string
	locs []string
	run  func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte)
}

func mfAt(tr *mfTree, loc string) string {
	if loc == "deep" {
		return tr.deep
	}
	return tr.m
}

// item is what a rename, move or trash acts on at loc.
func mfItem(tr *mfTree, loc string) string {
	switch loc {
	case "deep":
		return tr.deepSub
	case "root":
		return tr.m
	}
	return tr.sub
}

func mfCall(c *client, method, path string, body any) (int, []byte) {
	code, b, _ := c.do(method, path, body)
	return code, b
}

var mfOps = []mfOp{
	{"new folder", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "POST", "/api/v1/nodes/"+mfAt(tr, loc)+"/folders"+q, map[string]any{"name": "New category"})
	}},
	{"upload a new name", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		data := []byte("stray")
		code, b := mfCall(c, "POST", "/api/v1/uploads"+q, map[string]any{"parent_id": mfAt(tr, loc), "name": "stray.txt", "size": len(data), "mime": "text/plain"})
		if code == 201 {
			var t map[string]any
			_ = json.Unmarshal(b, &t)
			c.ok("POST", "/api/v1/uploads/"+t["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(f.e.t, t, data)})
		}
		return code, b
	}},
	{"new shortcut", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "POST", "/api/v1/nodes/"+mfAt(tr, loc)+"/shortcuts"+q, map[string]any{"target_id": f.source(c), "name": "pointer"})
	}},
	{"new database", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "POST", "/api/v1/nodes/"+mfAt(tr, loc)+"/databases"+q, map[string]any{"name": "stray.sqlite", "schema_sql": todoSchema})
	}},
	{"copy into", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "POST", "/api/v1/nodes/"+f.source(c)+"/copy"+q, map[string]any{"parent_id": mfAt(tr, loc)})
	}},
	{"rename", []string{"direct", "deep", "root"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "PATCH", "/api/v1/nodes/"+mfItem(tr, loc)+q, map[string]any{"name": fmt.Sprintf("Renamed %d", f.n)})
	}},
	{"move out", []string{"direct", "deep", "root"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "PATCH", "/api/v1/nodes/"+mfItem(tr, loc)+q, map[string]any{"parent_id": f.stage})
	}},
	{"move in", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "PATCH", "/api/v1/nodes/"+tr.incoming+q, map[string]any{"parent_id": mfAt(tr, loc)})
	}},
	{"move within", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		to := tr.a
		if loc == "deep" {
			to = tr.m
		}
		return mfCall(c, "PATCH", "/api/v1/nodes/"+mfItem(tr, loc)+q, map[string]any{"parent_id": to})
	}},
	{"move to the trash", []string{"direct", "deep", "root"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		return mfCall(c, "DELETE", "/api/v1/nodes/"+mfItem(tr, loc)+q, nil)
	}},
	{"restore from the trash into it", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		id := tr.trashed
		if loc == "deep" {
			id = tr.deepTrashed
		}
		return mfCall(c, "POST", "/api/v1/nodes/"+id+"/restore"+q, nil)
	}},
	{"re-point a shortcut", []string{"direct", "deep"}, func(f *mfEnv, tr *mfTree, c *client, loc, q string) (int, []byte) {
		id := tr.shortcut
		if loc == "deep" {
			id = tr.deepShort
		}
		to := f.stage // the shortcuts point at Staging's file
		if c == f.h {
			to = f.rootFile
		}
		return mfCall(c, "PUT", "/api/v1/nodes/"+id+"/target"+q, map[string]any{"target_id": to})
	}},
}

// managedRefusal checks a 423 names the service, the folder and its message.
func (f *mfEnv) managedRefusal(t *testing.T, what string, b []byte, m string) {
	t.Helper()
	var e struct {
		Error, Message string
		ManagedBy      map[string]any `json:"managed_by"`
		ManagedTree    map[string]any `json:"managed_tree"`
	}
	_ = json.Unmarshal(b, &e)
	folder, _ := e.ManagedTree["folder"].(map[string]any)
	if e.Error != "managed" || e.ManagedBy["name"] != "Library service" || e.ManagedBy["kind"] != "service" ||
		folder["id"] != m || e.ManagedTree["message"] != mfMessage || !strings.Contains(e.Message, mfMessage) {
		t.Fatalf("%s: not the uniform refusal: %s", what, b)
	}
}

func TestManagedFoldersMatrix(t *testing.T) {
	f := mfSetup(t)
	forced := 0
	for _, op := range mfOps {
		for _, loc := range op.locs {
			for _, ac := range mfActors {
				what := fmt.Sprintf("%s (%s) by %s", op.name, loc, ac.name)
				f.n++
				tr := f.makeTree(fmt.Sprintf("M%d", f.n), false)
				before := f.snapshot(tr)
				q := ""
				if ac.force {
					q = "?force=true"
				}
				code, b := op.run(f, tr, ac.c(f), loc, q)
				after := f.snapshot(tr)
				want := ac.want
				if op.name == "copy into" && ac.c(f) == f.h {
					// A copy needs the caller's own access where it lands; an
					// admin's override doesn't reach into restricted Library.
					want = 403
				}
				switch want {
				case 0:
					if code < 200 || code > 299 {
						t.Fatalf("%s: want allowed, got %d %s", what, code, b)
					}
					if slices.Equal(before, after) {
						t.Fatalf("%s: allowed but nothing changed", what)
					}
					if ac.force {
						forced++
					}
				case 423:
					if code != 423 {
						t.Fatalf("%s: want 423 managed, got %d %s", what, code, b)
					}
					f.managedRefusal(t, what, b, tr.m)
				default:
					var e struct{ Error string }
					_ = json.Unmarshal(b, &e)
					if code != want || e.Error != "forbidden" {
						t.Fatalf("%s: want %d forbidden, got %d %s", what, want, code, b)
					}
				}
				if want != 0 && !slices.Equal(before, after) {
					t.Fatalf("%s: refused, but the tree changed:\n%v\n%v", what, before, after)
				}
			}
		}
	}
	// Every forced change is recorded once, naming the folder's service.
	ev := adminEvents(f.h, "node.managed_override")
	if len(ev) != forced {
		t.Fatalf("override events: %d, forced changes: %d", len(ev), forced)
	}
	for _, x := range ev {
		d := x["data"].(map[string]any)
		if d["managed_by"].(map[string]any)["name"] != "Library service" || d["managed_folder"] == nil || d["action"] == nil {
			t.Fatalf("override event: %v", x)
		}
	}
}

// A share link's visitors are refused without being told who manages the
// folder, at both depths; an upload link can't be made into a managed tree.
func TestManagedFoldersVisitors(t *testing.T) {
	f := mfSetup(t)
	tr := f.tree("Visited")
	before := f.snapshot(tr)
	for _, drop := range []string{tr.link, tr.deepLink} {
		code, b, _ := f.visitor.do("POST", drop, map[string]any{"name": "delivery.txt", "size": 1, "mime": "text/plain"})
		var e map[string]any
		_ = json.Unmarshal(b, &e)
		if code != 423 || e["error"] != "managed" || e["managed_by"] != nil || e["managed_tree"] != nil || strings.Contains(string(b), "Library service") {
			t.Fatalf("visitor upload: %d %s", code, b)
		}
		// Opening the link says so too, before any file is picked.
		if code, b, _ := f.visitor.do("GET", strings.TrimSuffix(drop, "/uploads"), nil); code != 423 || strings.Contains(string(b), "Library service") {
			t.Fatalf("visitor open: %d %s", code, b)
		}
	}
	if !slices.Equal(before, f.snapshot(tr)) {
		t.Fatal("visitors changed the tree")
	}
	for _, c := range []*client{f.ch, f.h} {
		code, b, _ := c.do("POST", "/api/v1/nodes/"+tr.deep+"/links", map[string]any{"mode": "upload"})
		if code != 423 || !strings.Contains(string(b), `"managed"`) {
			t.Fatalf("upload link into a managed tree: %d %s", code, b)
		}
	}
	// A view link changes nothing and is fine; its visitors never see the marker.
	f.ch.expect(201, "POST", "/api/v1/nodes/"+tr.deep+"/links", map[string]any{"mode": "view"})
	l := f.ch.expect(201, "POST", "/api/v1/nodes/"+tr.m+"/links", map[string]any{"mode": "view"})
	_, tok, _ := strings.Cut(l["url"].(string), "/s/")
	if _, b, _ := f.visitor.do("GET", "/api/public/links/"+tok+"/children", nil); strings.Contains(string(b), "managed") || strings.Contains(string(b), "Library service") {
		t.Fatalf("visitor listing shows the marker: %s", b)
	}
}

// What stays allowed inside a managed tree for people with the usual rights.
func TestManagedFoldersAllowed(t *testing.T) {
	f := mfSetup(t)
	tr := f.tree("Open")
	before := f.snapshot(tr)
	br, ch := f.br, f.ch
	br.ok("POST", "/api/v1/nodes/"+tr.deepFile+"/tags", map[string]any{"add": []string{"finish.matte"}})
	br.ok("POST", "/api/v1/nodes/"+tr.deep+"/tags", map[string]any{"add": []string{"finish.gloss"}})
	br.ok("PUT", "/api/v1/nodes/"+tr.deepFile+"/geo", map[string]any{"lat": 40.75, "lon": -73.98, "label": "Avengers Tower"})
	br.expect(204, "PUT", "/api/v1/pins/"+tr.deep, nil)
	ch.ok("POST", "/api/v1/nodes/"+tr.deep+"/grants", map[string]any{"principal_type": "user", "principal_id": f.guest.user["id"], "role": "editor"})
	ch.expect(201, "POST", "/api/v1/nodes/"+tr.m+"/links", map[string]any{"mode": "download"})
	ch.ok("PATCH", "/api/v1/nodes/"+tr.sub, map[string]any{"restricted": true})
	// A new version of an existing (unmanaged) file: the file rule decides.
	br.uploadOver(tr.deep, "d.txt", "text/plain", []byte("d v2"))
	if got := string(br.fetch("/api/v1/nodes/" + tr.deepFile + "/content")); got != "d v2" {
		t.Fatalf("download: %q", got)
	}
	if !slices.Equal(before, f.snapshot(tr)) {
		t.Fatal("allowed operations changed the structure")
	}
	// A managed file inside a managed tree keeps its own rule.
	mf := f.owner.uploadWith(tr.deep, "managed.pdf", []byte("%PDF"), map[string]any{"managed": true}, "")
	br.refusedManaged("POST", "/api/v1/uploads", map[string]any{"parent_id": tr.deep, "name": "managed.pdf", "size": 1, "mime": "application/pdf", "conflict": "new_version"})
	f.owner.uploadWith(tr.deep, "managed.pdf", []byte("%PDF 2"), map[string]any{"conflict": "new_version"}, "")
	_ = mf

	// The marker: on the folder itself and inside it, with who and what.
	for _, c := range []struct {
		who      *client
		id       string
		root     bool
		yours    bool
		canForce bool
	}{
		{f.owner, tr.m, true, true, false},
		{br, tr.m, true, false, false},
		{br, tr.deepFile, false, false, false},
		{ch, tr.deep, false, false, true},
		{f.h, tr.deepSub, false, false, true},
	} {
		n := c.who.ok("GET", "/api/v1/nodes/"+c.id, nil)["node"].(map[string]any)
		mt, _ := n["managed_tree"].(map[string]any)
		if mt == nil || mt["root"] != c.root || mt["yours"] != c.yours || mt["can_force"] != c.canForce ||
			mt["message"] != mfMessage || mt["folder"].(map[string]any)["id"] != tr.m || mt["managed_by"].(map[string]any)["name"] != "Library service" {
			t.Fatalf("marker on %s: %v", c.id, n["managed_tree"])
		}
	}
	// Listings carry it too; the folder above doesn't.
	for _, n := range list(br.ok("GET", "/api/v1/nodes/"+tr.m+"/children", nil)["items"]) {
		if n["managed_tree"] == nil {
			t.Fatalf("listing without the marker: %v", n)
		}
	}
	if n := br.ok("GET", "/api/v1/nodes/"+f.lib, nil)["node"].(map[string]any); n["managed_tree"] != nil {
		t.Fatalf("marker above the managed folder: %v", n)
	}
	// The drive app's manifest: no new items offered anywhere in the tree,
	// files still writable, the folder above unchanged.
	dev, _ := f.e.linkDevice(br, "mf-mac")
	byID := map[string]map[string]any{}
	for _, x := range list(dev.ok("GET", "/api/mount/v1/manifest", nil)["entries"]) {
		byID[x["id"].(string)] = x
	}
	for _, id := range []string{tr.m, tr.deep, tr.deepSub} {
		if e := byID[id]; e == nil || e["can_upload"] != false {
			t.Fatalf("manifest entry %s: %v", id, e)
		}
	}
	if e := byID[tr.deepFile]; e == nil || e["writable"] != true {
		t.Fatalf("manifest file: %v", e)
	}
	if e := byID[f.stage]; e == nil || e["can_upload"] != true {
		t.Fatalf("manifest outside the tree: %v", e)
	}
}

// Claiming and releasing: who may, and the one-owner-per-subtree rule.
func TestManagedFoldersClaim(t *testing.T) {
	f := mfSetup(t)
	o := f.owner
	m := o.mkdir(f.lib, "Claimed")
	file := o.upload(m, "x.txt", "text/plain", []byte("x"))["id"].(string)
	claim := map[string]any{"managed_tree": true}

	// People, people's tokens and services without the capability can't.
	f.h.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+m, claim)
	f.br.withToken(f.br.tokenFor("bot", nil)).errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+m, claim)
	sid := f.h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Plain service"})["id"].(string)
	f.ch.ok("POST", "/api/v1/nodes/"+f.lib+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
	plain := f.e.anon().withToken(f.h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "t"})["token"].(string))
	if msg := plain.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+m, claim); !strings.Contains(msg, "managed_folders") {
		t.Fatalf("capability refusal: %q", msg)
	}
	// A capability PATCH that leaves it out keeps it; it is for services only.
	f.h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"managed_folders": true}})
	f.h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"mount": false}})
	if caps := f.h.ok("GET", "/api/v1/admin/services/"+sid, nil)["capabilities"].(map[string]any); caps["managed_folders"] != true {
		t.Fatalf("capability lost: %v", caps)
	}
	f.h.errOf(422, "invalid", "PATCH", "/api/v1/admin/users/"+f.br.user["id"].(string), map[string]any{"capabilities": map[string]any{"managed_folders": true}})
	// Only folders; a read-only token can't.
	o.errOf(422, "invalid", "PATCH", "/api/v1/nodes/"+file, claim)
	ro := f.e.anon().withToken(f.h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "ro", "read_only": true})["token"].(string))
	ro.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+m, claim)
	// The message is bounded plain text.
	o.errOf(422, "invalid", "PATCH", "/api/v1/nodes/"+m, map[string]any{"managed_tree": true, "managed_tree_message": strings.Repeat("x", 301)})
	o.errOf(422, "invalid", "PATCH", "/api/v1/nodes/"+m, map[string]any{"managed_tree": true, "managed_tree_message": "line\nbreak"})

	o.ok("PATCH", "/api/v1/nodes/"+m, claim)
	o.ok("PATCH", "/api/v1/nodes/"+m, claim) // idempotent
	// The owner changes the message; nobody else can.
	if n := o.ok("PATCH", "/api/v1/nodes/"+m, map[string]any{"managed_tree_message": mfMessage}); n["managed_tree"].(map[string]any)["message"] != mfMessage {
		t.Fatalf("message: %v", n["managed_tree"])
	}
	f.ch.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+m, map[string]any{"managed_tree_message": "mine"})
	// Claiming changes no file's own managed state.
	if n := o.ok("GET", "/api/v1/nodes/"+file, nil)["node"].(map[string]any); n["managed"] != nil {
		t.Fatalf("claim made a file managed: %v", n)
	}

	// One owner per subtree: another service can't claim inside, on or above it.
	inner := o.mkdir(m, "inner")
	f.other.errOf(409, "name_conflict", "PATCH", "/api/v1/nodes/"+inner, claim)
	f.other.errOf(409, "name_conflict", "PATCH", "/api/v1/nodes/"+m, claim)
	f.other.errOf(409, "name_conflict", "PATCH", "/api/v1/nodes/"+f.lib, claim)
	// The owner may nest its own claims (a different message deeper down).
	o.ok("PATCH", "/api/v1/nodes/"+inner, map[string]any{"managed_tree": true, "managed_tree_message": "Inner rules."})
	if mt := f.br.ok("GET", "/api/v1/nodes/"+o.mkdir(inner, "x"), nil)["node"].(map[string]any)["managed_tree"].(map[string]any); mt["message"] != "Inner rules." {
		t.Fatalf("nearest claim wins: %v", mt)
	}
	// Moving another service's tree into it is refused, even when forced.
	theirs := f.other.mkdir(f.lib, "Theirs")
	f.other.ok("PATCH", "/api/v1/nodes/"+theirs, claim)
	f.h.errOf(409, "name_conflict", "PATCH", "/api/v1/nodes/"+theirs+"?force=true", map[string]any{"parent_id": m})
	o.errOf(423, "managed", "PATCH", "/api/v1/nodes/"+theirs, map[string]any{"parent_id": m})

	// Releasing: not another service, not a manager; an admin only with force.
	release := map[string]any{"managed_tree": false}
	f.other.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+inner, release)
	f.ch.errOf(403, "forbidden", "PATCH", "/api/v1/nodes/"+inner+"?force=true", release)
	code, b, _ := f.h.do("PATCH", "/api/v1/nodes/"+inner, release)
	if code != 423 || !strings.Contains(string(b), `"can_force":true`) {
		t.Fatalf("admin release without force: %d %s", code, b)
	}
	if n := f.h.ok("PATCH", "/api/v1/nodes/"+inner+"?force=true", release); n["managed_tree"].(map[string]any)["root"] != false {
		t.Fatalf("released inner still a root: %v", n["managed_tree"])
	}
	f.other.ok("PATCH", "/api/v1/nodes/"+theirs, release)
	if len(adminEvents(f.h, "folder.managed")) < 3 || len(adminEvents(f.h, "folder.unmanaged")) != 2 {
		t.Fatal("claim/release events")
	}
	// Admins see every managed folder and who owns it.
	items := list(f.h.ok("GET", "/api/v1/admin/managed-folders", nil)["items"])
	if len(items) != 1 || items[0]["id"] != m || items[0]["managed_by"].(map[string]any)["name"] != "Library service" ||
		items[0]["message"] != mfMessage || items[0]["path"] != "/Library/Claimed" {
		t.Fatalf("admin list: %v", items)
	}
	f.ch.expect(403, "GET", "/api/v1/admin/managed-folders", nil)
}

// How managed folders meet the folder above, seals, holds, the trash,
// copies, shortcuts and each other.
func TestManagedFoldersInteractions(t *testing.T) {
	f := mfSetup(t)
	o, ch, h, br := f.owner, f.ch, f.h, f.br

	// The folder above: renaming and moving it leave the tree below as it
	// was; trashing it would take the managed folder along, so it needs force.
	parent := ch.mkdir(f.lib, "Collections")
	a := f.tree("Materials")
	o.ok("PATCH", "/api/v1/nodes/"+a.m, map[string]any{"parent_id": parent})
	ch.ok("PATCH", "/api/v1/nodes/"+parent, map[string]any{"name": "Collections 2026"})
	ch.ok("PATCH", "/api/v1/nodes/"+parent, map[string]any{"parent_id": f.stage})
	ch.ok("PATCH", "/api/v1/nodes/"+parent, map[string]any{"parent_id": f.lib})
	_, body, _ := ch.do("DELETE", "/api/v1/nodes/"+parent, nil)
	f.managedRefusal(t, "trash the folder above", body, a.m)
	br.errOf(423, "managed", "DELETE", "/api/v1/nodes/"+parent, nil)
	br.errOf(403, "forbidden", "DELETE", "/api/v1/nodes/"+parent+"?force=true", nil)

	// A seal still wins: not even the owner or a forcing admin gets past it.
	s := f.tree("Sealed")
	h.expect(204, "POST", "/api/v1/nodes/"+s.deep+"/seal", nil)
	o.errOf(403, "sealed", "POST", "/api/v1/nodes/"+s.deep+"/folders", map[string]any{"name": "x"})
	h.errOf(403, "sealed", "POST", "/api/v1/nodes/"+s.deep+"/folders?force=true", map[string]any{"name": "x"})

	// A legal hold still wins over the owner.
	hd := f.tree("Held")
	h.ok("POST", "/api/v1/admin/holds", map[string]any{"node_id": hd.deep, "reason": "dispute"})
	o.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+hd.deepSub, nil)

	// Deleting forever what is already in the trash isn't structural.
	pg := f.tree("Purge")
	ch.expect(204, "DELETE", "/api/v1/trash/"+pg.trashed, nil)

	// A copy of a managed folder is an ordinary folder.
	cp := ch.expect(201, "POST", "/api/v1/nodes/"+pg.m+"/copy", map[string]any{"parent_id": f.stage})["node"].(map[string]any)
	if cp["managed_tree"] != nil {
		t.Fatalf("copy is managed: %v", cp["managed_tree"])
	}
	br.mkdir(cp["id"].(string), "free to add")

	// Shortcuts pointing in are fine (one inside is part of the structure).
	sc := br.expect(201, "POST", "/api/v1/nodes/"+f.stage+"/shortcuts", map[string]any{"target_id": pg.deep, "name": "to deep"})["id"].(string)
	br.ok("PUT", "/api/v1/nodes/"+sc+"/target", map[string]any{"target_id": pg.m})

	// Two trees: the owner of one is like anyone else in the other's.
	theirs := f.other.mkdir(f.lib, "Theirs")
	f.other.ok("PATCH", "/api/v1/nodes/"+theirs, map[string]any{"managed_tree": true})
	o.errOf(423, "managed", "POST", "/api/v1/nodes/"+theirs+"/folders", map[string]any{"name": "x"})
	o.errOf(423, "managed", "PATCH", "/api/v1/nodes/"+pg.sub, map[string]any{"parent_id": theirs})

	// Restoring the managed folder itself puts it back, still managed.
	rs := f.tree("Restorable")
	o.expect(204, "DELETE", "/api/v1/nodes/"+rs.m, nil)
	ch.ok("POST", "/api/v1/nodes/"+rs.m+"/restore", nil)
	if n := br.ok("GET", "/api/v1/nodes/"+rs.deep, nil)["node"].(map[string]any); n["managed_tree"] == nil {
		t.Fatal("restored tree lost its claim")
	}

	// Last: the manager forces the folder above into the trash, recorded.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+parent+"?force=true", nil)
	ev := adminEvents(h, "node.managed_override")
	if len(ev) != 1 || ev[0]["data"].(map[string]any)["managed_folders"] == nil {
		t.Fatalf("override for the folder above: %v", ev)
	}
}

// Over WebDAV there is no force: every structural write is 403 (Explorer
// and Finder say "you don't have permission"), new versions follow the file
// rule, and the owner's own mount writes go through.
func TestManagedFoldersDAV(t *testing.T) {
	f := mfSetup(t)
	tr := f.tree("Mounted")
	before := f.snapshot(tr)
	stage := f.e.ts.URL + "/dav/Library/Staging"
	for _, who := range []struct {
		name string
		tok  string
	}{
		{"editor", f.br.tokenFor("Explorer", nil)},
		{"manager", f.ch.tokenFor("Explorer", nil)},
	} {
		d := f.e.dav(who.tok)
		base := "/dav/Library/Mounted"
		for _, r := range []struct {
			method, path string
			hdr          map[string]string
			body         string
		}{
			{"MKCOL", base + "/New%20category", nil, ""},
			{"MKCOL", base + "/a/b/New%20category", nil, ""},
			{"PUT", base + "/stray.txt", nil, "stray"},
			{"PUT", base + "/a/b/stray.txt", nil, "stray"},
			{"MOVE", base + "/msub%20Mounted", map[string]string{"Destination": f.e.ts.URL + base + "/renamed"}, ""},
			{"MOVE", base + "/a/b/dsub%20Mounted", map[string]string{"Destination": f.e.ts.URL + base + "/dsub"}, ""},
			{"MOVE", base + "/m.txt", map[string]string{"Destination": stage + "/m.txt"}, ""},
			{"MOVE", "/dav/Library/Staging/swatch.txt", map[string]string{"Destination": f.e.ts.URL + base + "/swatch.txt"}, ""},
			{"COPY", "/dav/Library/Staging/swatch.txt", map[string]string{"Destination": f.e.ts.URL + base + "/a/b/swatch.txt"}, ""},
			{"DELETE", base + "/a/b/d.txt", nil, ""},
			{"DELETE", base, nil, ""},
			{"MOVE", base, map[string]string{"Destination": f.e.ts.URL + "/dav/Library/Elsewhere"}, ""},
		} {
			code, b, _ := d.do(r.method, r.path, strings.NewReader(r.body), r.hdr)
			if code != 403 || !strings.Contains(string(b), "Library service") {
				t.Fatalf("%s %s by %s: %d %s", r.method, r.path, who.name, code, b)
			}
		}
		// Browsing writes nothing that is refused: listing works, and
		// Finder's bookkeeping files (core.MacNoise, which WebDAV accepts
		// and drops everywhere) are dropped here too, never refused.
		d.expect(207, "PROPFIND", base+"/a", nil, map[string]string{"Depth": "1"})
		d.expect(201, "PUT", base+"/.DS_Store", strings.NewReader("x"), nil)
		d.expect(201, "PUT", base+"/a/b/._d.txt", strings.NewReader("x"), nil)
		// Windows' and other systems' bookkeeping (core.WriteBackJunk) is
		// dropped the way a generated folder drops it: answered as stored,
		// never kept, so Explorer shows no error either.
		d.expect(201, "PUT", base+"/desktop.ini", strings.NewReader("x"), nil)
		d.expect(201, "PUT", base+"/a/b/Thumbs.db", strings.NewReader("x"), nil)
		d.expect(201, "MKCOL", base+"/$RECYCLE.BIN", nil, nil)
		d.expect(200, "LOCK", base+"/a/desktop.ini", strings.NewReader(lockBody), map[string]string{"Timeout": "Second-60"})
		d.expect(404, "GET", base+"/desktop.ini", nil, nil)
		// A new version of an existing file goes through.
		d.expect(204, "PUT", base+"/a/b/d.txt", strings.NewReader("edited by the "+who.name), nil)
	}
	if !slices.Equal(before, f.snapshot(tr)) {
		t.Fatal("DAV refusals changed the tree")
	}
	// Outside a managed folder the same names behave as they always have.
	sd := f.e.dav(f.br.tokenFor("Explorer outside", nil))
	sd.expect(201, "PUT", "/dav/Library/Staging/desktop.ini", strings.NewReader("x"), nil)
	sd.expect(201, "PUT", "/dav/Library/Staging/.DS_Store", strings.NewReader("x"), nil)
	od := f.e.dav(f.serviceToken(map[string]any{"name": "mount"}))
	od.expect(201, "MKCOL", "/dav/Library/Mounted/New%20category", nil, nil)
	od.expect(201, "PUT", "/dav/Library/Mounted/New%20category/new.txt", strings.NewReader("new"), nil)
}
