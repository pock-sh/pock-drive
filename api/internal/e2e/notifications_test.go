package e2e

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Notifications (docs/guide-notifications.md): the bell, link upload
// sessions, subscriptions, and above all who may see what.

func notifyEnv(t *testing.T) *env {
	t.Helper()
	e := setup(t, "")
	e.svc.Notifications = true
	return e
}

// process runs the consumer the job runner runs.
func (e *env) process() {
	e.t.Helper()
	if _, err := e.svc.ProcessNotifications(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// visitor is an anonymous uploader with their own visitor cookie.
type visitor struct {
	c       *client
	token   string
	session string
}

func (e *env) visitor(linkURL string) *visitor {
	e.t.Helper()
	_, token, _ := strings.Cut(linkURL, "/s/")
	v := &visitor{c: e.anon(), token: token}
	v.c.ok("GET", "/api/public/links/"+token+"/", nil) // sets the visitor cookie
	return v
}

func (v *visitor) send(name string, data []byte, extra map[string]any) {
	v.c.e.t.Helper()
	body := map[string]any{"name": name, "size": len(data), "mime": "text/plain"}
	if v.session != "" {
		body["session_id"] = v.session
	}
	for k, x := range extra {
		body[k] = x
	}
	drop := "/api/public/links/" + v.token + "/uploads"
	tk := v.c.expect(201, "POST", drop, body)
	if s, _ := tk["session_id"].(string); s != "" {
		v.session = s
	}
	parts := putParts(v.c.e.t, tk, data)
	v.c.ok("POST", drop+"/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
}

func (v *visitor) finish(files int) int {
	v.c.e.t.Helper()
	code, _, _ := v.c.do("POST", "/api/public/links/"+v.token+"/sessions/"+v.session+"/finish", map[string]any{"files": files})
	return code
}

func (c *client) inbox(query string) map[string]any {
	c.e.t.Helper()
	return c.ok("GET", "/api/v1/notifications"+query, nil)
}

func TestNotifyLinkUploadSession(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "Avengers Tower")
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload", "label": "Avengers Tower – structural drawings"})
	if link["label"] != "Avengers Tower – structural drawings" || link["notify_me"] != true {
		t.Fatalf("label or notify_me missing on the new link: %v", link)
	}

	// One visitor sends three files: one session, one notification.
	v := e.visitor(link["url"].(string))
	v.send("a.txt", []byte("aaa"), map[string]any{"uploader_name": "Sam‮<b>"})
	first := v.session
	v.send("b.txt", []byte("bb"), nil)
	v.send("c.txt", []byte("c"), nil)
	if first == "" || v.session != first {
		t.Fatalf("session not issued or not kept: %q then %q", first, v.session)
	}
	e.process()
	page := ch.inbox("")
	items := list(page["items"])
	if len(items) != 1 || page["unseen"].(float64) != 1 {
		t.Fatalf("want one unseen notification, got %d (unseen %v): %v", len(items), page["unseen"], page)
	}
	n := items[0]
	if n["kind"] != "link.upload" || n["item_count"].(float64) != 3 || n["stage"] != "open" || n["reason"] != "link_creator" {
		t.Fatalf("notification: %v", n)
	}
	if !strings.Contains(n["text"].(string), "Sam<b> (via ‘Avengers Tower – structural drawings’) is uploading to Avengers Tower") {
		t.Fatalf("text: %q", n["text"])
	}
	if n["href"] != "/uploads/"+first || len(list(n["items"])) != 3 {
		t.Fatalf("href or items: %v", n)
	}
	// The bell opened: seen. More files don't light it again.
	ch.ok("POST", "/api/v1/notifications/seen", map[string]any{})
	v.send("d.txt", []byte("d"), nil)
	e.process()
	if c := ch.ok("GET", "/api/v1/notifications/count", nil); c["unseen"].(float64) != 0 || c["unread"].(float64) != 1 {
		t.Fatalf("a growing row must not re-light the badge: %v", c)
	}
	// Read halfway: the next file brings the same row back, "+1 new".
	id := n["id"].(string)
	ch.ok("POST", "/api/v1/notifications/read", map[string]any{"ids": []string{id}})
	v.send("e.txt", []byte("e"), nil)
	e.process()
	items = list(ch.inbox("")["items"])
	if len(items) != 1 || items[0]["read"] != false || items[0]["new_since_read"].(float64) != 1 || items[0]["item_count"].(float64) != 5 {
		t.Fatalf("read mid-upload must resurface the same row: %v", items)
	}
	// The page says it's done: finished, badge once more.
	ch.ok("POST", "/api/v1/notifications/seen", map[string]any{})
	if code := v.finish(5); code != 204 {
		t.Fatalf("finish: %d", code)
	}
	if code := v.finish(5); code != 204 {
		t.Fatalf("finishing twice must be fine: %d", code)
	}
	e.process()
	items = list(ch.inbox("")["items"])
	if items[0]["stage"] != "finished" || items[0]["seen"] != false || !strings.Contains(items[0]["text"].(string), "sent 5 files to Avengers Tower") {
		t.Fatalf("finished: %v", items[0])
	}
	var finished int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'link.upload_session.finished' AND data->>'session_id' = $1`, first).Scan(&finished); err != nil || finished != 1 {
		t.Fatalf("link.upload_session.finished recorded %d times (%v)", finished, err)
	}
	// The review page lists exactly those files; another visitor can't finish it.
	sess := ch.ok("GET", "/api/v1/link-sessions/"+first, nil)
	if len(list(sess["items"])) != 5 || sess["stage"] != "finished" {
		t.Fatalf("session: %v", sess)
	}
	other := e.visitor(link["url"].(string))
	other.session = first
	if code := other.finish(1); code != 404 {
		t.Fatalf("someone else's session: %d", code)
	}
	// A new upload after finishing is a new session and a new row; a second
	// visitor gets their own row too.
	v.send("f.txt", []byte("f"), nil)
	other.send("g.txt", []byte("g"), nil)
	if v.session == first || other.session == first || other.session == v.session {
		t.Fatal("sessions must not be reused across finishing or visitors")
	}
	e.process()
	if got := len(list(ch.inbox("")["items"])); got != 3 {
		t.Fatalf("want 3 rows (finished, new session, second visitor), got %d", got)
	}
	// Done: out of the inbox, under Done; and back.
	ch.ok("PATCH", "/api/v1/notifications/"+id, map[string]any{"done": true})
	if len(list(ch.inbox("?view=done")["items"])) != 1 || len(list(ch.inbox("")["items"])) != 2 {
		t.Fatal("done must move the row from inbox to done")
	}
	ch.ok("PATCH", "/api/v1/notifications/"+id, map[string]any{"done": false})
	// Download all: one zip of the session's files.
	code, body, hdr := ch.do("GET", "/api/v1/link-sessions/"+first+"/zip", nil)
	if code != 200 || !strings.Contains(hdr.Get("Content-Disposition"), "Avengers Tower") || len(body) == 0 {
		t.Fatalf("zip: %d %v", code, hdr)
	}
}

func TestNotifyOptOutAndForgedSession(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	a := ch.mkdir(ch.root(), "A")
	b := ch.mkdir(ch.root(), "B")
	quiet := ch.expect(201, "POST", "/api/v1/nodes/"+a+"/links", map[string]any{"mode": "upload", "notify_me": false})
	if quiet["notify_me"] != false {
		t.Fatalf("opted out: %v", quiet)
	}
	loud := ch.expect(201, "POST", "/api/v1/nodes/"+b+"/links", map[string]any{"mode": "upload"})
	va := e.visitor(quiet["url"].(string))
	va.send("x.txt", []byte("x"), nil)
	// A session from link A sent to link B is not accepted, even by the same
	// visitor (same cookie, so only the link check stands in the way): B
	// opens its own.
	_, loudToken, _ := strings.Cut(loud["url"].(string), "/s/")
	va.c.ok("GET", "/api/public/links/"+loudToken+"/", nil)
	vb := &visitor{c: va.c, token: loudToken, session: va.session}
	vb.send("y.txt", []byte("y"), nil)
	if vb.session == va.session {
		t.Fatal("a session id from another link was accepted")
	}
	var sameVisitor bool
	if err := e.pool.QueryRow(e.ctx, `SELECT a.visitor = b.visitor FROM link_upload_sessions a, link_upload_sessions b WHERE a.id = $1 AND b.id = $2`,
		va.session, vb.session).Scan(&sameVisitor); err != nil || !sameVisitor {
		t.Fatalf("the test needs one visitor on both links: %v %v", sameVisitor, err)
	}
	e.process()
	items := list(ch.inbox("")["items"])
	if len(items) != 1 || items[0]["subject"].(map[string]any)["id"] != b {
		t.Fatalf("only the subscribed link notifies: %v", items)
	}
	// Turning it on later works, and off again from the row's subscription.
	ch.ok("PUT", "/api/v1/links/"+quiet["id"].(string)+"/subscription", nil)
	va.send("z.txt", []byte("z"), nil)
	e.process()
	items = list(ch.inbox("")["items"])
	if len(items) != 2 || items[0]["reason"] != "link_creator" {
		t.Fatalf("after subscribing: %v", items)
	}
	ch.expect(204, "DELETE", "/api/v1/notification-subscriptions/"+items[0]["subscription_id"].(string), nil)
	va.send("w.txt", []byte("w"), nil)
	e.process()
	if got := list(ch.inbox("")["items"])[0]["item_count"].(float64); got != 1 {
		t.Fatalf("stopped subscription still notifies: %v", got)
	}
	// The row no longer offers Stop; taking the link up again (Undo) offers
	// the new subscription.
	link := items[0]["link"].(map[string]any)["id"].(string)
	if sid := list(ch.inbox("")["items"])[0]["subscription_id"]; sid != nil {
		t.Fatalf("stopped row still offers its subscription: %v", sid)
	}
	sub := ch.ok("PUT", "/api/v1/links/"+link+"/subscription", nil)
	if sid := list(ch.inbox("")["items"])[0]["subscription_id"]; sid != sub["subscription_id"] {
		t.Fatalf("after Undo the row offers %v, want %v", sid, sub["subscription_id"])
	}
}

func TestNotifyAlsoNotifyAndPrivacy(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	br := e.as("ben@pock.example")
	guest := e.as("contractor@example.com")
	brID := br.user["id"].(string)
	// Restricted, so only grants count: Ben sees it only once granted.
	folder := ch.mkdir(ch.root(), "Avengers Tower")
	ch.ok("PATCH", "/api/v1/nodes/"+folder, map[string]any{"restricted": true})
	secret := ch.mkdir(folder, "Board")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload", "label": "Client drop"})
	lid := link["id"].(string)
	subs := "/api/v1/links/" + lid + "/subscribers"

	// Someone who can't see the folder can't be added (or offered).
	guestID := guest.user["id"].(string)
	ch.expect(422, "POST", subs, map[string]any{"user_id": guestID})
	for _, c := range list(ch.ok("GET", subs+"/candidates?q=a", nil)["items"]) {
		if c["id"] == guestID {
			t.Fatal("the picker offered someone who can't see the folder")
		}
	}
	ch.expect(422, "POST", subs, map[string]any{"user_id": brID})
	// Ben can read the folder: he can be found and added, and hears who added him.
	grant := ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": brID, "role": "viewer"})
	// Only those who manage the link manage its subscribers.
	br.expect(403, "GET", subs, nil)
	br.expect(403, "POST", subs, map[string]any{"user_id": brID})
	found := false
	for _, c := range list(ch.ok("GET", subs+"/candidates?q=ben", nil)["items"]) {
		found = found || c["id"] == brID
	}
	if !found {
		t.Fatal("the picker didn't offer a person who can see the folder")
	}
	added := ch.expect(201, "POST", subs, map[string]any{"user_id": brID})
	if added["added_by"].(map[string]any)["id"] != ch.user["id"] {
		t.Fatalf("added_by: %v", added)
	}
	e.process()
	var addedRow map[string]any
	for _, n := range list(br.inbox("")["items"]) {
		if n["kind"] == "link.added" {
			addedRow = n
		}
	}
	if addedRow == nil || !strings.Contains(addedRow["text"].(string), "Carl (member) added you to uploads to Avengers Tower") ||
		addedRow["subscription_id"] == nil || !strings.Contains(addedRow["why"].(string), "Carl") {
		t.Fatalf("the added person must see who added them: %v", addedRow)
	}
	// Stop, then Undo: Ben can't subscribe himself (he doesn't manage the
	// link), but his own Stop comes back as it was, once, and only for him.
	sid := addedRow["subscription_id"].(string)
	br.expect(204, "DELETE", "/api/v1/notification-subscriptions/"+sid, nil)
	for _, n := range list(br.inbox("")["items"]) {
		if n["kind"] == "link.added" && (n["subscription_id"] != nil || !strings.HasSuffix(n["body"].(string), "· You stopped these notifications.")) {
			t.Fatalf("stopped row: %v", n)
		}
	}
	br.expect(403, "PUT", "/api/v1/links/"+link["id"].(string)+"/subscription", nil)
	guest.expect(404, "POST", "/api/v1/notification-subscriptions/"+sid+"/restore", nil)
	br.expect(204, "POST", "/api/v1/notification-subscriptions/"+sid+"/restore", nil)
	br.expect(204, "POST", "/api/v1/notification-subscriptions/"+sid+"/restore", nil) // twice: still one
	back := list(ch.ok("GET", subs, nil)["items"])
	n := 0
	for _, s := range back {
		if s["user"].(map[string]any)["id"] == brID {
			n++
			if s["subscription_id"] != sid || s["added_by"].(map[string]any)["id"] != ch.user["id"] || s["reason"] != "link_added_by" {
				t.Fatalf("restored subscription isn't as it was: %v", s)
			}
		}
	}
	if n != 1 {
		t.Fatalf("restored %d times: %v", n, back)
	}

	v := e.visitor(link["url"].(string))
	v.send("plan.txt", []byte("p"), nil)
	v.send("notes.txt", []byte("n"), nil)
	e.process()
	var row map[string]any
	for _, n := range list(br.inbox("")["items"]) {
		if n["kind"] == "link.upload" {
			row = n
		}
	}
	if row == nil || row["item_count"].(float64) != 2 || row["reason"] != "link_added_by" {
		t.Fatalf("ben's upload row: %v", row)
	}
	if row["actor"].(map[string]any)["browser"] != nil {
		t.Fatal("visitor details shown to someone who doesn't manage the folder")
	}
	// The review page: open to him as a subscriber, without visitor details;
	// a viewer who isn't subscribed doesn't find it.
	sess := br.ok("GET", "/api/v1/link-sessions/"+v.session, nil)
	if sess["who"].(map[string]any)["browser"] != nil || len(list(sess["items"])) != 2 {
		t.Fatalf("session for a subscriber: %v", sess)
	}
	if ch.ok("GET", "/api/v1/link-sessions/"+v.session, nil)["who"].(map[string]any)["browser"] == nil {
		t.Fatal("the folder's manager should see the visitor's browser")
	}
	// Names are read when he looks: a renamed file shows its new name; a
	// file moved where he can't see drops out of the row and its count.
	files := list(row["items"])
	ch.ok("PATCH", "/api/v1/nodes/"+files[0]["id"].(string), map[string]any{"name": "renamed.txt"})
	ch.ok("PATCH", "/api/v1/nodes/"+files[1]["id"].(string), map[string]any{"parent_id": secret})
	row = nil
	for _, n := range list(br.inbox("")["items"]) {
		if n["kind"] == "link.upload" {
			row = n
		}
	}
	if row["item_count"].(float64) != 1 || list(row["items"])[0]["name"] != "renamed.txt" {
		t.Fatalf("after rename and move: %v", row)
	}
	if strings.Contains(fmt.Sprint(row), "notes.txt") {
		t.Fatal("a file ben can't read is named")
	}
	// Access removed: the rows about that folder are hidden, and the badge drops.
	ch.expect(204, "DELETE", "/api/v1/grants/"+grant["id"].(string), nil)
	br.expect(404, "GET", "/api/v1/link-sessions/"+v.session, nil)
	page := br.inbox("")
	for _, n := range list(page["items"]) {
		if n["kind"] == "link.upload" || n["kind"] == "link.added" {
			t.Fatalf("a notification about a folder ben can no longer read is shown: %v", n)
		}
	}
	// "Shared with you" was about the same folder: hidden too; nothing names it.
	if c := br.ok("GET", "/api/v1/notifications/count", nil); strings.Contains(fmt.Sprint(page), "Avengers") || c["unread"].(float64) != 0 || c["unseen"].(float64) != 0 {
		t.Fatalf("the folder leaked or still counts: %v %v", c, page)
	}
	// He can still stop the subscription himself; it shows as paused, unnamed.
	mine := list(br.ok("GET", "/api/v1/notification-subscriptions", nil)["items"])
	if len(mine) != 1 || mine[0]["paused"] != true || mine[0]["folder"] != nil {
		t.Fatalf("paused subscription: %v", mine)
	}
	br.expect(204, "DELETE", "/api/v1/links/"+lid+"/subscription", nil)
	// His access back but no longer subscribed: a viewer who isn't told
	// about the link doesn't find its review page.
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": brID, "role": "viewer"})
	br.expect(404, "GET", "/api/v1/link-sessions/"+v.session, nil)

	// Someone else's notification is not found, whatever they do with it.
	carlRow := list(ch.inbox("")["items"])[0]["id"].(string)
	br.expect(404, "PATCH", "/api/v1/notifications/"+carlRow, map[string]any{"read": true})
	// Audited: subscribed and unsubscribed (Ben's Stop and its Undo too).
	var subscribed, unsubscribed int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE type = 'notification.subscribed'), count(*) FILTER (WHERE type = 'notification.unsubscribed')
		FROM events WHERE data->>'link_id' = $1`, lid).Scan(&subscribed, &unsubscribed)
	if subscribed != 3 || unsubscribed != 2 {
		t.Fatalf("audit: %d subscribed, %d unsubscribed", subscribed, unsubscribed)
	}
}

func TestNotifyAdminOverrideNeverCounts(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	admin := e.as("harrison@pock.example")
	folder := ch.mkdir(ch.root(), "Vault")
	ch.ok("PATCH", "/api/v1/nodes/"+folder, map[string]any{"restricted": true})
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	// The admin can manage the link (override) and subscribe themselves...
	admin.ok("PUT", "/api/v1/links/"+link["id"].(string)+"/subscription", nil)
	e.visitor(link["url"].(string)).send("secret.txt", []byte("s"), nil)
	e.process()
	// ...but without a grant of their own they hear nothing about it.
	if got := list(admin.inbox("")["items"]); len(got) != 0 {
		t.Fatalf("an admin without a grant was told about a restricted folder: %v", got)
	}
	if len(list(ch.inbox("")["items"])) != 1 {
		t.Fatal("the creator, who has a grant, should be told")
	}

	// Read time: an admin told while they had a grant stops seeing the row
	// once the grant goes, though they could still open the folder by
	// override; the badge drops with it.
	grant := ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": admin.user["id"], "role": "viewer"})
	e.visitor(link["url"].(string)).send("later.txt", []byte("l"), nil)
	e.process()
	var row map[string]any
	for _, n := range list(admin.inbox("")["items"]) {
		if n["kind"] == "link.upload" {
			row = n
		}
	}
	if row == nil {
		t.Fatal("with a grant, the admin should be told")
	}
	ch.expect(204, "DELETE", "/api/v1/grants/"+grant["id"].(string), nil)
	admin.ok("GET", "/api/v1/nodes/"+folder, nil) // still reachable by override
	for _, n := range list(admin.inbox("")["items"]) {
		if n["kind"] == "link.upload" {
			t.Fatalf("shown by override after the grant went: %v", n)
		}
	}
	if c := admin.ok("GET", "/api/v1/notifications/count", nil); c["unread"].(float64) != 0 || c["unseen"].(float64) != 0 {
		t.Fatalf("counted by override after the grant went: %v", c)
	}
}

// An admin managing a link's notifications inside a restricted folder
// without a grant acts by override, and every such action is recorded as
// one: listing the subscribers (with their emails) or the picker's
// candidates, adding, subscribing themselves and removing. The link's
// creator doing the same is recorded as themselves, and their reads aren't.
func TestNotifyAdminOverrideRecorded(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	br := e.as("ben@pock.example")
	admin := e.as("harrison@pock.example")
	folder := ch.mkdir(ch.root(), "Vault")
	ch.ok("PATCH", "/api/v1/nodes/"+folder, map[string]any{"restricted": true})
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	lid := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})["id"].(string)
	subs := "/api/v1/links/" + lid + "/subscribers"
	kinds := func(actor string) map[string]int {
		out := map[string]int{}
		rows, err := e.pool.Query(e.ctx, `SELECT type || ':' || actor_kind FROM events WHERE actor_id = $1 AND type LIKE 'notification.%'`, actor)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			_ = rows.Scan(&k)
			out[k]++
		}
		return out
	}

	// The creator: reads aren't recorded, writes are theirs.
	ch.ok("GET", subs, nil)
	ch.ok("GET", subs+"/candidates?q=b", nil)
	ch.expect(201, "POST", subs, map[string]any{"user_id": br.user["id"]})
	ch.expect(204, "DELETE", subs+"/"+br.user["id"].(string), nil)
	if got := kinds(ch.user["id"].(string)); got["notification.subscribed:user"] != 2 || got["notification.unsubscribed:user"] != 1 || len(got) != 2 {
		t.Fatalf("the creator's actions: %v", got)
	}

	// The admin, by override.
	admin.ok("GET", subs, nil)
	admin.ok("GET", subs+"/candidates?q=b", nil)
	admin.expect(201, "POST", subs, map[string]any{"user_id": br.user["id"]})
	admin.ok("PUT", "/api/v1/links/"+lid+"/subscription", nil)
	admin.expect(204, "DELETE", subs+"/"+br.user["id"].(string), nil)
	want := map[string]int{"notification.subscribers_viewed:admin_override": 2, "notification.subscribed:admin_override": 2,
		"notification.unsubscribed:admin_override": 1}
	if got := kinds(admin.user["id"].(string)); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("the admin's override actions: %v, want %v", got, want)
	}
	// Overrides show in the folder's activity, to its people.
	n := 0
	for _, ev := range list(ch.ok("GET", "/api/v1/nodes/"+folder+"/activity?limit=200", nil)["items"]) {
		if strings.HasPrefix(ev["type"].(string), "notification.") {
			n++
		}
	}
	if n != 5 {
		t.Fatalf("want the 5 override events in the folder's activity, got %d", n)
	}
}

// A visitor chooses their files' names, and those names reach other
// people's bells: rendered into a notification they lose control and
// direction-changing characters (the stored name is left as it is).
func TestNotifyFileNamesCleaned(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	const sent = "invoice\u202egnp.exe\u200b\u2066.txt"
	e.visitor(link["url"].(string)).send(sent, []byte("x"), nil)
	e.process()
	items := list(ch.inbox("")["items"])
	if len(items) != 1 || len(list(items[0]["items"])) != 1 {
		t.Fatalf("inbox: %v", items)
	}
	it := list(items[0]["items"])[0]
	if got := it["name"].(string); got != "invoicegnp.exe.txt" {
		t.Fatalf("name in the notification: %q", got)
	}
	if stored := ch.ok("GET", "/api/v1/nodes/"+it["id"].(string), nil)["name"]; stored == "invoicegnp.exe.txt" {
		t.Fatalf("the stored name was changed: %q", stored)
	}
}

func TestNotifyShareReceived(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	br := e.as("ben@pock.example")
	folder := ch.mkdir(ch.root(), "Avengers Tower")
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
	// A grant to yourself, or to everyone, tells nobody.
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "manager"})
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "all_staff", "role": "viewer"})
	e.process()
	items := list(br.inbox("")["items"])
	if len(items) != 1 || items[0]["kind"] != "share.received" || items[0]["body"] != "Viewer → Editor" ||
		!strings.Contains(items[0]["text"].(string), "Carl (member) changed your access to Avengers Tower") || items[0]["href"] != "/f/"+folder ||
		len(list(items[0]["items"])) != 0 {
		t.Fatalf("shared with you: %v", items)
	}
	if got := list(ch.inbox("")["items"]); len(got) != 0 {
		t.Fatalf("self-grant notified: %v", got)
	}

	// Many things shared by one person at once are one row, like an upload
	// batch: "Carl shared 3 items with you", the items listed in order.
	cs := e.as("contractor@example.com")
	var want []string
	for _, name := range []string{"Briefing 1", "Briefing 2", "Briefing 3"} {
		f := ch.mkdir(ch.root(), name)
		want = append(want, name)
		ch.ok("POST", "/api/v1/nodes/"+f+"/grants", map[string]any{"principal_type": "user", "principal_id": cs.user["id"], "role": "viewer"})
	}
	e.process()
	got := list(cs.inbox("")["items"])
	if len(got) != 1 || got[0]["text"] != "Carl (member) shared 3 items with you" || got[0]["href"] != "/shared" || got[0]["item_count"] != float64(3) {
		t.Fatalf("one person's shares, grouped: %v", got)
	}
	var names []string
	for _, it := range list(got[0]["items"]) {
		names = append(names, it["name"].(string))
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("grouped items %v, want %v", names, want)
	}
	// All in one folder the reader can open: the row opens that folder.
	hr := e.as("harrison@pock.example")
	packs := ch.mkdir(ch.root(), "Packs")
	for _, name := range []string{"Pack A", "Pack B"} {
		f := ch.mkdir(packs, name)
		ch.ok("POST", "/api/v1/nodes/"+f+"/grants", map[string]any{"principal_type": "user", "principal_id": hr.user["id"], "role": "viewer"})
	}
	e.process()
	if got := list(hr.inbox("")["items"]); len(got) != 1 || got[0]["href"] != "/f/"+packs {
		t.Fatalf("shares in one readable folder: %v", got)
	}
}

func TestNotifyTokensAndOff(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "F")
	scoped := ch.withToken(ch.tokenFor("one folder", map[string]any{"root_node_id": folder}))
	scoped.expect(403, "GET", "/api/v1/notifications", nil)
	ro := ch.withToken(ch.tokenFor("reader", map[string]any{"read_only": true}))
	ro.ok("GET", "/api/v1/notifications", nil)
	ro.expect(403, "POST", "/api/v1/notifications/read", map[string]any{"all": true})

	e.svc.Notifications = false
	ch.expect(404, "GET", "/api/v1/notifications", nil)
	if cfg := ch.ok("GET", "/api/v1/config", nil); cfg["notifications"] != nil {
		t.Fatal("config advertises notifications while off")
	}
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	e.visitor(link["url"].(string)).send("x.txt", []byte("x"), nil)
	var queued, subs int
	_ = e.pool.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM notification_queue), (SELECT count(*) FROM notification_subscriptions)`).Scan(&queued, &subs)
	if queued != 0 || subs != 0 {
		t.Fatalf("switched off, yet %d queued and %d subscriptions", queued, subs)
	}
}

// The 50,000-row queue cap holds while a backlog is being drained (a drain
// that never finishes never refreshed the depth producers compared
// against). Past the cap the upload still succeeds; its notification is
// dropped, counted and logged. Once the queue is short again, rows queue.
func TestNotifyQueueCapDuringBacklog(t *testing.T) {
	e := notifyEnv(t)
	logs := e.captureLog(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	e.process() // the consumer has seen a short queue
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO notification_queue (kind) SELECT 'test.backlog' FROM generate_series(1, 50000)`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond) // older than the producers' depth refresh
	dropped := core.NotifyDropped()
	v := e.visitor(link["url"].(string))
	v.send("during-backlog.txt", []byte("x"), nil) // the upload itself succeeds
	queued := func() int {
		var n int
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM notification_queue WHERE kind = 'link.upload'`).Scan(&n)
		return n
	}
	if n := queued(); n != 0 || core.NotifyDropped() <= dropped || !strings.Contains(logs(), "notification queue full") {
		t.Fatalf("over the cap: %d queued, dropped %d → %d, log %q", n, dropped, core.NotifyDropped(), logs())
	}
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM notification_queue WHERE kind = 'test.backlog'`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	v.send("after.txt", []byte("y"), nil)
	if n := queued(); n != 1 {
		t.Fatalf("below the cap again, want the upload queued, got %d", n)
	}
}

// Two replicas drain the queue in parallel, so a session's "finished" row
// can be processed before its file rows. Either way round the person's row
// ends finished.
func TestNotifyFinishedBeforeFiles(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	stageOf := func(session string) any {
		for _, n := range list(ch.inbox("")["items"]) {
			if n["session_id"] == session {
				return n["stage"]
			}
		}
		return nil
	}
	for _, finishedFirst := range []bool{true, false} {
		v := e.visitor(link["url"].(string))
		v.send("a.txt", []byte("a"), nil)
		v.send("b.txt", []byte("b"), nil)
		if code := v.finish(2); code != 204 {
			t.Fatalf("finish: %d", code)
		}
		if finishedFirst { // as if another replica took the finished row first
			if _, err := e.pool.Exec(e.ctx, `UPDATE notification_queue SET id = -id WHERE payload->>'finished' = 'true'`); err != nil {
				t.Fatal(err)
			}
		}
		e.process()
		if got := stageOf(v.session); got != "finished" {
			t.Fatalf("finished first=%v: stage %v", finishedFirst, got)
		}
	}
}

// Subscription changes are private to the people involved and the link's
// managers: not in the folder's activity (even with include_routine), not
// on the live stream, not sent to webhooks; the admin audit log keeps them.
// link.upload_session.finished still reaches webhooks, without the file and
// byte counts (which could include files since moved where the subscriber
// can't see).
func TestNotifyEventPrivacy(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	br := e.as("ben@pock.example")
	h := e.as("harrison@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	recv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer recv.Close()
	ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/webhooks", map[string]any{"url": recv.URL})

	req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+"/api/v1/stream", nil)
	resp, err := br.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", err, resp)
	}
	defer resp.Body.Close()
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	time.Sleep(200 * time.Millisecond)

	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"}) // subscribes carl
	lid := link["id"].(string)
	ch.expect(201, "POST", "/api/v1/links/"+lid+"/subscribers", map[string]any{"user_id": br.user["id"]})
	br.expect(204, "DELETE", "/api/v1/links/"+lid+"/subscription", nil)
	v := e.visitor(link["url"].(string))
	v.send("a.txt", []byte("a"), nil)
	if code := v.finish(1); code != 204 {
		t.Fatalf("finish: %d", code)
	}
	ch.mkdir(folder, "Sentinel")

	// The stream: the sentinel arrives, no subscription change before it.
	timeout := time.After(5 * time.Second)
stream:
	for {
		select {
		case l := <-lines:
			if strings.Contains(l, "notification.") {
				t.Fatalf("a subscription change was streamed: %s", l)
			}
			if strings.HasPrefix(l, "data: ") && strings.Contains(l, `"folder.created"`) {
				break stream
			}
		case <-timeout:
			t.Fatal("the sentinel never came")
		}
	}
	// Activity, for a viewer and for the folder's own manager.
	for _, c := range []*client{br, ch} {
		for _, ev := range list(c.ok("GET", "/api/v1/nodes/"+folder+"/activity?include_routine=1&limit=200", nil)["items"]) {
			if strings.HasPrefix(ev["type"].(string), "notification.") {
				t.Fatalf("%s sees %v in the folder's activity", c.user["email"], ev)
			}
		}
	}
	// Webhooks.
	if _, err := e.svc.DispatchWebhooks(e.ctx); err != nil {
		t.Fatal(err)
	}
	delivered := map[string]int{}
	rows, err := e.pool.Query(e.ctx, `SELECT e.type FROM webhook_deliveries d JOIN events e ON e.id = d.event_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var typ string
		_ = rows.Scan(&typ)
		delivered[typ]++
	}
	rows.Close()
	if delivered["notification.subscribed"]+delivered["notification.unsubscribed"] != 0 || delivered["link.upload_session.finished"] != 1 {
		t.Fatalf("webhook deliveries by type: %v", delivered)
	}
	var data map[string]any
	if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'link.upload_session.finished'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if _, ok := data["files"]; ok || data["bytes"] != nil || data["session_id"] == nil || data["stage"] != "finished" {
		t.Fatalf("finished event data: %v", data)
	}
	// The admin audit log keeps them.
	if got := list(h.ok("GET", "/api/v1/admin/events?type=notification.subscribed", nil)["items"]); len(got) != 2 {
		t.Fatalf("admin audit: %d notification.subscribed", len(got))
	}
}

// blockInserts holds a lock that lets reads through but stops INSERTs into
// table until release: two writers that count then insert both get to
// count before either inserts, unless something serialises them.
func (e *env) blockInserts(table string) (release func()) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		e.t.Fatal(err)
	}
	return func() { _ = tx.Rollback(e.ctx) }
}

// The per-link limits hold under concurrency: 21 subscriptions a link
// (its creator and 20 people), on every path (adding someone, subscribing
// yourself); 20 new rows per person and link an hour, with two consumers;
// 2,000 notifications a person, as rows are made.
func TestNotifyCapsUnderConcurrency(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	br := e.as("ben@pock.example")
	harrison := e.as("harrison@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	ch.ok("POST", "/api/v1/nodes/"+folder+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})

	// Subscribers: 20 already, then two added at once.
	quiet := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload", "notify_me": false})
	qid := quiet["id"].(string)
	if _, err := e.pool.Exec(e.ctx, `WITH u AS (INSERT INTO users (id, subject, email, name, base_role)
			SELECT gen_random_uuid(), 'cap-' || g, 'cap' || g || '@example.com', 'Cap ' || g, 'member' FROM generate_series(1, 20) g RETURNING id)
		INSERT INTO notification_subscriptions (id, user_id, kind, link_id, reason) SELECT gen_random_uuid(), id, 'link.upload', $1, 'link_subscriber' FROM u`, qid); err != nil {
		t.Fatal(err)
	}
	subsCount := func(link string) int {
		var n int
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM notification_subscriptions WHERE link_id = $1`, link).Scan(&n)
		return n
	}
	release := e.blockInserts("notification_subscriptions")
	codes := make(chan int, 2)
	for _, who := range []string{br.user["id"].(string), harrison.user["id"].(string)} {
		go func() {
			code, _, _ := ch.do("POST", "/api/v1/links/"+qid+"/subscribers", map[string]any{"user_id": who})
			codes <- code
		}()
	}
	time.Sleep(500 * time.Millisecond)
	release()
	got := map[int]int{}
	for range 2 {
		got[<-codes]++
	}
	if got[201] != 1 || got[422] != 1 || subsCount(qid) != 21 {
		t.Fatalf("two adds at 20 subscribers: codes %v, %d subscriptions", got, subsCount(qid))
	}
	// Subscribing yourself counts too.
	ch.expect(422, "PUT", "/api/v1/links/"+qid+"/subscription", nil)
	if subsCount(qid) != 21 {
		t.Fatalf("subscribe-me passed the cap: %d", subsCount(qid))
	}

	// Hourly rows: 19 this hour, then two new sessions taken by two
	// consumers at once.
	loud := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	lid := loud["id"].(string)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO notifications (id, user_id, kind, group_key, node_id, link_id, session_id, actor_kind, reason)
		SELECT gen_random_uuid(), $1, 'link.upload', 'session:' || g, $2, $3, gen_random_uuid(), 'link', 'link_creator' FROM generate_series(1, 19) g`,
		ch.user["id"], folder, lid); err != nil {
		t.Fatal(err)
	}
	e.visitor(loud["url"].(string)).send("a.txt", []byte("a"), nil)
	e.visitor(loud["url"].(string)).send("b.txt", []byte("b"), nil)
	var second int64
	if err := e.pool.QueryRow(e.ctx, `SELECT max(id) FROM notification_queue`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	holdSecond, err := e.pool.Begin(e.ctx) // the first consumer takes only the first row
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holdSecond.Exec(e.ctx, `SELECT 1 FROM notification_queue WHERE id = $1 FOR UPDATE`, second); err != nil {
		t.Fatal(err)
	}
	release = e.blockInserts("notifications")
	errs := make(chan error, 2)
	go func() { _, err := e.svc.ProcessNotifications(e.ctx); errs <- err }()
	time.Sleep(400 * time.Millisecond)
	_ = holdSecond.Rollback(e.ctx)
	go func() { _, err := e.svc.ProcessNotifications(e.ctx); errs <- err }()
	time.Sleep(400 * time.Millisecond)
	release()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	var sessions, overflow int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE session_id IS NOT NULL), count(*) FILTER (WHERE group_key LIKE 'overflow:%')
		FROM notifications WHERE user_id = $1 AND link_id = $2`, ch.user["id"], lid).Scan(&sessions, &overflow)
	if sessions != 20 || overflow != 1 {
		t.Fatalf("two consumers at 19 rows: %d session rows, %d overflow (want 20 and 1)", sessions, overflow)
	}

	// 2,000 a person: the oldest read one makes room for a new one.
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM notifications WHERE user_id = $1`, ch.user["id"]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO notifications (id, user_id, kind, group_key, node_id, actor_kind, reason, read_at, last_at, created_at)
		SELECT gen_random_uuid(), $1, 'share.received', 'old:' || g, $2, 'user', 'direct_grant', now(), now() - g * interval '1 minute', now() - interval '2 hours'
		FROM generate_series(1, 2000) g`, ch.user["id"], folder); err != nil {
		t.Fatal(err)
	}
	e.visitor(loud["url"].(string)).send("c.txt", []byte("c"), nil)
	e.process()
	var total, fresh int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE read_at IS NULL) FROM notifications WHERE user_id = $1`, ch.user["id"]).Scan(&total, &fresh)
	if total != 2000 || fresh != 1 {
		t.Fatalf("per-person cap: %d rows (%d unread), want 2000 with the new one", total, fresh)
	}
}

func TestNotifyFloodIsBounded(t *testing.T) {
	e := notifyEnv(t)
	ch := e.as("carl@pock.example")
	folder := ch.mkdir(ch.root(), "Drop")
	link := ch.expect(201, "POST", "/api/v1/nodes/"+folder+"/links", map[string]any{"mode": "upload"})
	// 24 "visitors" (rotating cookies) each start a session.
	for i := 0; i < 24; i++ {
		e.visitor(link["url"].(string)).send(fmt.Sprintf("f%d.txt", i), []byte("x"), nil)
	}
	e.process()
	var rows, overflow int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE group_key LIKE 'overflow:%') FROM notifications WHERE user_id = $1`,
		ch.user["id"]).Scan(&rows, &overflow)
	if rows != 21 || overflow != 1 {
		t.Fatalf("want 20 session rows and 1 overflow row, got %d rows (%d overflow)", rows, overflow)
	}
	items := list(ch.inbox("?limit=50")["items"])
	if !strings.HasPrefix(items[0]["text"].(string), "Many uploads through an upload link to Drop") || items[0]["item_count"].(float64) != 4 {
		t.Fatalf("overflow row: %v", items[0])
	}
}
