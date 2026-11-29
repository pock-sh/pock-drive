package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Third review round on publications and freezes (docs/transforms.md
// section 11).

// 1: a failed freeze lists a failure only to an inspector who may use what
// its sources made; the others still count it.
func TestTransformFailedFreezeFailureSources(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, func(context.Context, inlineStep) error { return errors.New("broken input") })
	id := f.h.ok("POST", freezes, freezeOf(f.item))["id"].(string)
	if v := settle(f, id); v["state"] != "failed" || len(list(v["failures"])) != 1 {
		t.Fatal(v)
	}
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.reader.user["id"].(string), map[string]any{"capabilities": map[string]bool{"manage_transforms": true}})
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", "/api/v1/nodes/"+f.file, nil)
	v := f.reader.ok("GET", freezes+"/"+id, nil)
	if v["failed"] != float64(1) || v["total"] != float64(1) || len(list(v["failures"])) != 0 {
		t.Fatal("a failure from a source the inspector can't read:", v)
	}
	// The frozen folder's managers see it, as they would a locked output.
	if got := list(f.h.ok("GET", freezes+"/"+id, nil)["failures"]); len(got) != 1 || got[0]["path"] != "preview/a.txt" {
		t.Fatal(got)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": false})
	if got := list(f.reader.ok("GET", freezes+"/"+id, nil)["failures"]); len(got) != 1 || got[0]["path"] != "preview/a.txt" {
		t.Fatal(got)
	}
	// Purged sources: only the frozen folder's managers.
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.src, nil)
	f.h.expect(204, "DELETE", "/api/v1/trash/"+f.src, nil)
	if got := list(f.reader.ok("GET", freezes+"/"+id, nil)["failures"]); len(got) != 0 {
		t.Fatal(got)
	}
	f.h.ok("POST", "/api/v1/nodes/"+f.item+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": "manager"})
	if got := list(f.reader.ok("GET", freezes+"/"+id, nil)["failures"]); len(got) != 1 {
		t.Fatal(got)
	}
}

// 2: a reader who can't see a frozen folder, but was given a folder below
// it, gets live results on every surface; one who can see an inner frozen
// folder gets that one's.
func TestTransformFrozenFolderHiddenFromReader(t *testing.T) {
	f := transformReadFixture(t)
	lib := f.rule["anchor_id"].(string)
	f.h.ok("PATCH", "/api/v1/nodes/"+lib, map[string]any{"restricted": true})
	f.h.do("POST", "/api/v1/nodes/"+lib+"/grants", map[string]any{"principal_type": "user", "principal_id": f.h.user["id"], "role": "manager"})
	f.h.ok("POST", "/api/v1/nodes/"+f.item+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": "viewer"})
	guest := f.as(contractor)
	f.h.ok("PATCH", "/api/v1/admin/users/"+guest.user["id"].(string), map[string]any{"capabilities": map[string]bool{"mount": true, "api_access": true}})
	f.h.ok("POST", "/api/v1/nodes/"+f.item+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	if kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil)); kids["preview"] == nil {
		t.Fatal("live:", kids)
	}
	fakeInlineWorker(f.env, nil)
	if v := settle(f, f.h.expect(201, "POST", freezes, freezeOf(lib))["id"].(string)); v["state"] != "ready" {
		t.Fatal(v)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	direct := "/api/v1/files/n/" + f.item + "/preview/a.txt"
	if got := string(f.h.fetch(direct)); got != "FIRST" {
		t.Fatal("the frozen folder's manager:", got)
	}
	tok := f.reader.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: f.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(f.ctx,
		&mcp.StreamableClientTransport{Endpoint: f.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	d := f.dav(f.reader.tokenFor("member", nil))
	dg := f.dav(guest.tokenFor("guest", nil))
	m := f.linkMount(guest, "GUEST", true)
	check := func(want string) {
		t.Helper()
		kids := byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil))
		if kids["preview"] == nil {
			t.Fatal("by id:", kids)
		}
		files := byName(f.reader.ok("GET", "/api/v1/nodes/"+kids["preview"]["id"].(string)+"/children", nil))
		if files["a.txt"] == nil {
			t.Fatal("by id:", files)
		}
		if c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+files["a.txt"]["id"].(string)+"/download", nil, nil); c != 200 || string(b) != want {
			t.Fatalf("download by id: %d %s", c, b)
		}
		if got := string(f.reader.fetch(direct)); got != want {
			t.Fatalf("id-rooted path: %q", got)
		}
		out, err := sess.CallTool(f.ctx, &mcp.CallToolParams{Name: "list_folder", Arguments: map[string]any{"folder_id": f.item}})
		if err != nil {
			t.Fatal(err)
		}
		if text := out.Content[0].(*mcp.TextContent).Text; out.IsError || !strings.Contains(text, `"preview"`) {
			t.Fatal("MCP:", text)
		}
		if b, _ := d.expect(200, "GET", "/dav/Shared%20with%20me/Item/preview/a.txt", nil, nil); string(b) != want {
			t.Fatalf("WebDAV: %q", b)
		}
		if b, _ := dg.expect(200, "GET", "/dav/Item/preview/a.txt", nil, nil); string(b) != want {
			t.Fatalf("guest WebDAV: %q", b)
		}
		manifest := entries(m.ok("GET", "/api/mount/v1/manifest", nil))
		preview := manifest["/Item/preview"]
		if preview == nil {
			t.Fatal("guest mount:", manifest)
		}
		listed, _ := generatedListing(t, m, preview["id"].(string))
		if code, data, _ := m.mountRequest("GET", "/api/mount/v1/nodes/"+listed["a.txt"]["id"].(string)+"/content", nil); code != 200 || data != want {
			t.Fatal("guest mount:", code, data)
		}
	}
	check("SECOND")
	// An inner frozen folder the reader can see applies to them; the
	// outermost one still applies to its managers.
	if v := settle(f, f.h.expect(201, "POST", freezes, freezeOf(f.item))["id"].(string)); v["state"] != "ready" {
		t.Fatal(v)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("third"))
	check("SECOND")
	if got := string(f.h.fetch(direct)); got != "FIRST" {
		t.Fatal("the outer frozen folder's manager:", got)
	}
}

// 3: one capture statement never records many more paths than the cap.
func TestTransformFreezeReachStatementBounded(t *testing.T) {
	f := transformReadFixture(t)
	pub := f.h.mkdir(f.h.root(), "Release")
	wide := f.h.mkdir(f.h.root(), "Wide")
	for i := range 10 {
		f.h.mkdir(wide, fmt.Sprintf("d%d", i))
	}
	f.h.expect(201, "POST", "/api/v1/nodes/"+pub+"/shortcuts", map[string]any{"target_id": wide, "name": "W"})
	// A sequence isn't rolled back with the failing capture.
	f.exec("CREATE SEQUENCE test_reach_rows")
	f.exec(`CREATE FUNCTION test_count_reach() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM nextval('test_reach_rows'); RETURN NEW; END $$`)
	f.exec("CREATE TRIGGER test_count_reach BEFORE INSERT ON transform_freeze_reach FOR EACH ROW EXECUTE FUNCTION test_count_reach()")
	f.svc.PublicationEntriesMax = 3
	id := f.h.expect(201, "POST", freezes, freezeOf(pub))["id"].(string)
	if v := settle(f, id); v["state"] != "failed" || !strings.Contains(v["error"].(string), "more than 3 paths") {
		t.Fatal(v)
	}
	if n := f.count("SELECT last_value FROM test_reach_rows"); n > 4 {
		t.Fatalf("capture wrote %d paths for a cap of 3", n)
	}
}

// 4: ?publication= of a freeze still building, on a folder under another
// ready frozen folder, reports the one applied.
func TestTransformPublicationBuildingUnderReady(t *testing.T) {
	f := transformReadFixture(t)
	lib := f.rule["anchor_id"].(string)
	pub := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	if v := settle(f, f.h.expect(201, "POST", freezes, freezeOf(lib))["id"].(string)); v["state"] != "ready" {
		t.Fatal(v)
	}
	f.h.expect(201, "POST", freezes, freezeOf(pub))
	q := "?publication=" + pub
	n := f.reader.ok("GET", "/api/v1/nodes/"+f.item+q, nil)["node"].(map[string]any)
	if p, _ := n["publication"].(map[string]any); p == nil || p["id"] != lib || n["publication_state"] != nil {
		t.Fatal(n)
	}
	page := f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children"+q, nil)
	kids := byName(page)
	if kids["preview"] == nil || kids["preview"]["frozen"] != true || kids["preview"]["publication_state"] != nil {
		t.Fatal(kids)
	}
	if p, _ := kids["preview"]["publication"].(map[string]any); p == nil || p["id"] != lib {
		t.Fatal(kids)
	}
}

// 5: a capture batch that runs after its freeze failed changes nothing.
func TestTransformFailedFreezeCaptureRace(t *testing.T) {
	f := transformReadFixture(t)
	lib := f.rule["anchor_id"].(string)
	id := f.h.expect(201, "POST", freezes, freezeOf(lib))["id"].(string)
	// Reached, as capture's first statement records it; items next.
	f.exec(`INSERT INTO transform_freeze_reach(freeze_id,node_id,via) SELECT $1,p.descendant_id,'{}' FROM node_paths p
 JOIN nodes n ON n.id=p.descendant_id AND n.kind='folder' WHERE p.ancestor_id=$2`, id, lib)
	f.exec("UPDATE transform_freezes SET phase='items',next_at=now() WHERE id=$1", id)
	// The batch's step stops on the users table (loading the creator) after
	// it read the phase; the freeze fails meanwhile.
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "LOCK TABLE users IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.svc.RunFreezes(f.ctx) }()
	for until := time.Now().Add(10 * time.Second); ; {
		var waiting bool
		if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '%FROM users%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(until) {
			t.Fatal("the step never reached the creator")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := tx.Exec(f.ctx, "UPDATE transform_freezes SET state='failed',error='failed meanwhile',phase='reach',items_after=NULL,outputs=0,captured_at=NULL WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := f.count("SELECT count(*) FROM transform_freezes WHERE id=$1 AND state='failed' AND phase='reach' AND captured_at IS NULL AND items_after IS NULL AND error='failed meanwhile'", id); n != 1 {
		var phase string
		_ = f.pool.QueryRow(f.ctx, "SELECT phase FROM transform_freezes WHERE id=$1", id).Scan(&phase)
		t.Fatal("a capture batch changed a failed freeze; phase", phase)
	}
	if n := f.count("SELECT count(*) FROM transform_freeze_rules WHERE freeze_id=$1", id); n != 0 {
		t.Fatalf("a capture batch recorded %d rules for a failed freeze", n)
	}
}
