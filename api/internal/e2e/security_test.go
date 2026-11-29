package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TestWebhookRetrySendsOriginalPayload: every attempt of a delivery sends
// the body fixed when the delivery was made, never the item's later name or
// place; and an attempt stops once the subscriber can no longer read it.
func TestWebhookRetrySendsOriginalPayload(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	dir := ch.mkdir(ch.root(), "Watched")
	ch.ok("PATCH", "/api/v1/nodes/"+dir, map[string]any{"restricted": true}) // only grants reach it
	g := ch.ok("POST", "/api/v1/nodes/"+dir+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "manager"})

	bodies := make(chan []byte, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
	}))
	defer recv.Close()
	wh := br.expect(201, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"file.created"}})

	// deliveryFor dispatches and returns the pending delivery for the newest
	// event. Dispatch skips a pass while any transaction on the database
	// server is open, so it is called until the delivery is there.
	deliveryFor := func() uuid.UUID {
		t.Helper()
		var id uuid.UUID
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
				t.Fatal(err)
			}
			err := e.pool.QueryRow(e.ctx, `SELECT id FROM webhook_deliveries WHERE webhook_id = $1 AND status = 'pending'
				ORDER BY created_at DESC LIMIT 1`, wh["id"]).Scan(&id)
			if err == nil {
				return id
			}
			if err != pgx.ErrNoRows || !time.Now().Before(deadline) {
				t.Fatal(err)
			}
		}
	}

	// Renamed and moved after the delivery was made (as between a failed
	// attempt and its retry): the delivery still carries what happened.
	f := ch.upload(dir, "draft.pdf", "application/pdf", []byte("%PDF"))
	did := deliveryFor()
	other := ch.mkdir(dir, "Codename Falcon")
	ch.ok("PATCH", "/api/v1/nodes/"+f["id"].(string), map[string]any{"name": "falcon-board-pack.pdf", "parent_id": other})
	if err := e.svc.DeliverWebhook(e.ctx, e.srv.Webhooks, did); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-bodies:
		var p struct {
			Node struct{ Name, Path string } `json:"node"`
		}
		_ = json.Unmarshal(b, &p)
		if p.Node.Name != "draft.pdf" || p.Node.Path != "/Watched/draft.pdf" || strings.Contains(string(b), "alcon") {
			t.Fatalf("delivery sent the item's later state: %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing delivered")
	}

	// The subscriber loses access before an attempt: nothing is sent, and
	// the delivery stops rather than retrying for a day.
	ch.upload(dir, "second.pdf", "application/pdf", []byte("%PDF"))
	did = deliveryFor()
	ch.expect(204, "DELETE", "/api/v1/grants/"+g["id"].(string), nil)
	if err := e.svc.DeliverWebhook(e.ctx, e.srv.Webhooks, did); err != nil {
		t.Fatalf("an attempt the subscriber may no longer receive asked for a retry: %v", err)
	}
	select {
	case b := <-bodies:
		t.Fatalf("delivered after access was removed: %s", b)
	case <-time.After(500 * time.Millisecond):
	}
	var status string
	if err := e.pool.QueryRow(e.ctx, `SELECT status FROM webhook_deliveries WHERE id = $1`, did).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("delivery status %q (%v), want failed", status, err)
	}
}

// TestWebhooksFollowLateCommits: an event whose transaction commits after a
// later event's is still delivered; the dispatcher never moves its cursor
// past an event that has not committed yet.
func TestWebhooksFollowLateCommits(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "Watched")
	recv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer recv.Close()
	wh := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"file.created"}})
	early := ch.upload(dir, "early.pdf", "application/pdf", []byte("%PDF"))["id"].(string)

	// The held event takes its seq first, in a transaction that stays open
	// while a later upload's event commits with a larger one.
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx) //nolint:errcheck
	var held uuid.UUID
	if err := tx.QueryRow(e.ctx, `INSERT INTO events (id, type, actor_kind, channel, node_id)
		VALUES (gen_random_uuid(), 'file.created', 'system', 'system', $1) RETURNING id`, early).Scan(&held); err != nil {
		t.Fatal(err)
	}
	late := ch.upload(dir, "late.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	var lateEvent uuid.UUID
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM events WHERE node_id = $1 AND type = 'file.created'`, late).Scan(&lateEvent); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}

	delivered := func(ev uuid.UUID) bool {
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM webhook_deliveries WHERE webhook_id = $1 AND event_id = $2`, wh["id"], ev).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	// Dispatch skips a pass while any transaction on the server is open, so
	// call it until both are in or the deadline passes.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
			t.Fatal(err)
		}
		if delivered(held) && delivered(lateEvent) {
			break
		}
	}
	if !delivered(lateEvent) {
		t.Fatal("no delivery for the event that committed first")
	}
	if !delivered(held) {
		t.Fatal("no delivery for the event that committed late (the dispatcher skipped it)")
	}
}

// TestLinkUsesCountedOnceUnderMaxUses: a use is counted once, with what it
// records, and never past max_uses, however many requests were let in.
func TestLinkUsesCountedOnceUnderMaxUses(t *testing.T) {
	e := setup(t, "")
	ch, anon := e.as(member), e.anon()
	root := ch.root()
	uses := func(dir, id string) int {
		t.Helper()
		for _, l := range list(ch.ok("GET", "/api/v1/nodes/"+dir+"/links", nil)["items"]) {
			if l["id"] == id {
				return int(l["uses"].(float64))
			}
		}
		t.Fatalf("link %s not listed", id)
		return 0
	}
	start := func(base, name string) string {
		t.Helper()
		tk := anon.expect(201, "POST", base+"/uploads", map[string]any{"name": name, "size": 4, "mime": "image/jpeg"})
		putParts(t, tk, []byte("jpeg"))
		return tk["upload_id"].(string)
	}

	// A complete retried after a lost answer is one use.
	inbox := ch.mkdir(root, "Inbox")
	ul := ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "upload", "max_uses": 3})
	ub := linkBase(ul)
	id := start(ub, "a.jpg")
	anon.ok("POST", ub+"/uploads/"+id+"/complete", map[string]any{})
	anon.ok("POST", ub+"/uploads/"+id+"/complete", map[string]any{})
	if n := uses(inbox, ul["id"].(string)); n != 1 {
		t.Fatalf("one upload completed twice counted %d uses, want 1", n)
	}

	// Two uploads let in while one use is left (both requests passed the
	// link check before either finished): only one publishes.
	tok := ub[strings.LastIndex(ub, "/")+1:]
	ida, idb := uuid.MustParse(start(ub, "b.jpg")), uuid.MustParse(start(ub, "c.jpg"))
	ch.ok("PATCH", "/api/v1/links/"+ul["id"].(string), map[string]any{"max_uses": 2})
	la, err := e.svc.ResolveLink(e.ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := e.svc.ResolveLink(e.ctx, tok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteLinkUpload(e.ctx, la, ida, nil, "192.0.2.1", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CompleteLinkUpload(e.ctx, lb, idb, nil, "192.0.2.1", "test"); err == nil {
		t.Fatal("an upload past max_uses was published")
	}
	if n := uses(inbox, ul["id"].(string)); n != 2 {
		t.Fatalf("uses %d, want 2 (= max_uses)", n)
	}
	if got := names(ch.ok("GET", "/api/v1/nodes/"+inbox+"/children", nil)); contains(got, "c.jpg") {
		t.Fatalf("refused upload published: %v", got)
	}

	// Downloads: two requests let in for the last use, only one is served.
	dir := ch.mkdir(root, "Out")
	f := ch.upload(dir, "report.txt", "text/plain", []byte("final"))
	fid := uuid.MustParse(f["id"].(string))
	dl := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "download", "max_uses": 1})
	dtok := linkBase(dl)[len("/api/public/links/"):]
	l1, err := e.svc.ResolveLink(e.ctx, dtok)
	if err != nil {
		t.Fatal(err)
	}
	l2, err := e.svc.ResolveLink(e.ctx, dtok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.LinkContentURL(e.ctx, l1, &fid, "attachment", "192.0.2.1", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.LinkContentURL(e.ctx, l2, &fid, "attachment", "192.0.2.1", "test"); err == nil {
		t.Fatal("a signed download past max_uses was handed out")
	}
	dl2 := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "download", "max_uses": 1})
	dtok2 := linkBase(dl2)[len("/api/public/links/"):]
	l3, _ := e.svc.ResolveLink(e.ctx, dtok2)
	l4, _ := e.svc.ResolveLink(e.ctx, dtok2)
	c3, err := e.svc.LinkDownload(e.ctx, l3, &fid, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	c4, err := e.svc.LinkDownload(e.ctx, l4, &fid, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := c3.Record(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := c4.Record(e.ctx); err == nil {
		t.Fatal("a streamed download past max_uses was recorded and served")
	}
	if n := uses(dir, dl["id"].(string)) + uses(dir, dl2["id"].(string)); n != 2 {
		t.Fatalf("download uses %d, want 1 each", n)
	}
}

// TestUploadLinkReachesOnlyUploads: an upload link only sends files in; no
// public route reads anything through it, by id or otherwise.
func TestUploadLinkReachesOnlyUploads(t *testing.T) {
	e := setup(t, "")
	ch, anon := e.as(member), e.anon()
	inbox := ch.mkdir(ch.root(), "Inbox")
	f := ch.upload(inbox, "plan.png", "image/png", []byte("png?"))
	var vid string
	if err := e.pool.QueryRow(e.ctx, `SELECT current_version_id FROM nodes WHERE id = $1`, f["id"]).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1, 'thumbnail', $2, 'image/webp', 4)`, vid, "derived/"+vid+"/t.webp")
	view := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "view"}))
	upload := linkBase(ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "upload"}))
	q := "?node_id=" + f["id"].(string)
	anon.expect(302, "GET", view+"/thumbnail"+q, nil)
	for _, p := range []string{"/thumbnail" + q, "/content" + q, "/download" + q, "/children", "/zip"} {
		anon.expect(403, "GET", upload+p, nil)
	}
}

// TestServicePatchKeepsOmittedCapabilities: PATCH changes only the
// capabilities sent; the rest stay as they were.
func TestServicePatchKeepsOmittedCapabilities(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Encoder"})["id"].(string)
	h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{
		"api_access": true, "webhooks": true, "access_check": true}})
	got := h.ok("PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"mount": true}})
	caps := got["capabilities"].(map[string]any)
	for k, want := range map[string]bool{"api_access": true, "webhooks": true, "access_check": true, "mount": true, "public_links": false, "upload_links": false} {
		if caps[k] != want {
			t.Errorf("after a PATCH sending only mount, %s = %v, want %v", k, caps[k], want)
		}
	}
	h.expect(422, "PATCH", "/api/v1/admin/services/"+sid, map[string]any{"capabilities": map[string]any{"teleport": true}})

	// Creating with a set still grants only what is sent.
	c := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Reader", "capabilities": map[string]any{"api_access": true}})
	if caps := c["capabilities"].(map[string]any); caps["api_access"] != true || caps["webhooks"] != false {
		t.Fatalf("created with: %v", caps)
	}
}

// TestServiceNeverBecomesManager: a service can't be granted manager, and
// making or copying a folder doesn't make it one either.
func TestServiceNeverBecomesManager(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	renders := ch.mkdir(ch.root(), "Renders")
	sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Render farm"})["id"].(string)
	svc := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "farm"})["token"].(string))
	ch.ok("POST", "/api/v1/nodes/"+renders+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})

	job := svc.mkdir(renders, "job-42")
	copied := svc.expect(201, "POST", "/api/v1/nodes/"+job+"/copy", map[string]any{"parent_id": renders, "name": "job-43"})["node"].(map[string]any)["id"].(string)
	for _, id := range []string{job, copied} {
		n := svc.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
		if n["can"].(map[string]any)["manage"] == true || n["role"] == "manager" {
			t.Fatalf("service manages %s: %v", n["name"], n)
		}
		svc.expect(403, "POST", "/api/v1/nodes/"+id+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "viewer"})
	}
}

// TestLinkModeChangeKeepsCreatorLimits (investigation): a manager changing
// someone else's link needs the capability for the mode they pick, and the
// link still only works while its creator has the capability and can share.
func TestLinkModeChangeKeepsCreatorLimits(t *testing.T) {
	e := setup(t, "")
	h, ch, br, anon := e.as(admin), e.as(member), e.as(member2), e.anon()
	dir := ch.mkdir(ch.root(), "Deliverables")
	ch.ok("POST", "/api/v1/nodes/"+dir+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "manager"})
	l := ch.expect(201, "POST", "/api/v1/nodes/"+dir+"/links", map[string]any{"mode": "view"})
	base, id := linkBase(l), l["id"].(string)
	anon.ok("GET", base, nil)

	// An editor without the capability can't switch it.
	h.ok("PATCH", "/api/v1/admin/users/"+br.user["id"].(string), map[string]any{"capabilities": map[string]any{"public_links": false}})
	br.expect(403, "PATCH", "/api/v1/links/"+id, map[string]any{"mode": "download"})
	h.ok("PATCH", "/api/v1/admin/users/"+br.user["id"].(string), map[string]any{"capabilities": map[string]any{"public_links": true}})

	// The creator loses the capability: the link is dead, whatever mode
	// someone else gives it.
	h.ok("PATCH", "/api/v1/admin/users/"+ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"public_links": false}})
	anon.expect(404, "GET", base, nil)
	br.ok("PATCH", "/api/v1/links/"+id, map[string]any{"mode": "download"})
	anon.expect(404, "GET", base, nil)
	anon.expect(404, "GET", base+"/download", nil)
	br.expect(422, "PATCH", "/api/v1/links/"+id, map[string]any{"mode": "upload"})
}

// A webhook URL that names an internal address is refused when saved (a
// name is checked on every delivery, when it connects: core's dial tests).
func TestWebhookRefusesInternalAddress(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	dir := ch.mkdir(ch.root(), "Watched")
	for _, u := range []string{"https://10.0.0.5/hook", "https://100.64.1.2/hook", "https://169.254.169.254/latest", "https://[fd00::1]/hook"} {
		ch.expect(422, "POST", "/api/v1/nodes/"+dir+"/webhooks", map[string]any{"url": u})
	}
	if n := len(list(ch.ok("GET", "/api/v1/nodes/"+dir+"/webhooks", nil)["items"])); n != 0 {
		t.Fatalf("%d webhooks saved", n)
	}
}
