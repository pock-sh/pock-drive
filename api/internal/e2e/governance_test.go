package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// uploadOver saves a new version of an existing file (conflict=new_version).
func (c *client) uploadOver(parent, name, mime string, data []byte) map[string]any {
	c.e.t.Helper()
	t := c.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": parent, "name": name, "size": len(data), "mime": mime, "conflict": "new_version"})
	parts := putParts(c.e.t, t, data)
	return c.ok("POST", "/api/v1/uploads/"+t["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
}

// errOf asserts a status and error code, returning the message.
func (c *client) errOf(want int, code, method, path string, body any) string {
	c.e.t.Helper()
	got, b, _ := c.do(method, path, body)
	var e struct{ Error, Message string }
	_ = json.Unmarshal(b, &e)
	if got != want || e.Error != code {
		c.e.t.Fatalf("%s %s: got %d %s, want %d %s", method, path, got, b, want, code)
	}
	return e.Message
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) dbNow() time.Time {
	var t time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT now()`).Scan(&t); err != nil {
		e.t.Fatal(err)
	}
	return t
}

// adminEvents returns the admin audit log's events of one type.
func adminEvents(h *client, typ string) []map[string]any {
	return list(h.ok("GET", "/api/v1/admin/events?type="+typ, nil)["items"])
}

func TestLegalHold(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "Matter")
	contracts := ch.mkdir(proj, "Contracts")
	sub := ch.mkdir(contracts, "Signed")
	elsewhere := ch.mkdir(root, "Elsewhere")
	a := ch.upload(contracts, "a.txt", "text/plain", []byte("lease v1"))["id"].(string)
	b := ch.upload(sub, "b.txt", "text/plain", []byte("schedule"))["id"].(string)
	early := ch.upload(contracts, "early.txt", "text/plain", []byte("trashed before the hold"))["id"].(string)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+early, nil)

	ch.expect(403, "POST", "/api/v1/admin/holds", map[string]any{"node_id": contracts, "reason": "x"})
	h.errOf(422, "invalid", "POST", "/api/v1/admin/holds", map[string]any{"node_id": contracts, "reason": " "})
	h.errOf(422, "invalid", "POST", "/api/v1/admin/holds", map[string]any{"node_id": a, "reason": "files can't be held"})
	hold := h.expect(201, "POST", "/api/v1/admin/holds", map[string]any{"node_id": contracts, "reason": "Smith v Pock, preserve"})
	if hold["node"].(map[string]any)["path"] != "/Matter/Contracts" || hold["released_at"] != nil {
		t.Fatalf("hold: %v", hold)
	}

	// Nothing at or under it can be trashed (the folder, a file, a folder
	// inside it, or a folder above it, which would take it along).
	msg := ch.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+a, nil)
	if !strings.Contains(msg, "Contracts") || strings.Contains(msg, "Smith") {
		t.Fatalf("hold message names the folder, never the reason: %q", msg)
	}
	ch.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+b, nil)
	ch.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+contracts, nil)
	ch.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+proj, nil)
	// What was in the trash already can't be deleted forever, by anyone.
	h.errOf(423, "legal_hold", "DELETE", "/api/v1/trash/"+early, nil)
	// Moving out is refused, moving within is fine, the folder itself stays.
	ch.errOf(423, "legal_hold", "PATCH", "/api/v1/nodes/"+a, map[string]any{"parent_id": elsewhere})
	ch.errOf(423, "legal_hold", "PATCH", "/api/v1/nodes/"+contracts, map[string]any{"parent_id": elsewhere})
	ch.ok("PATCH", "/api/v1/nodes/"+a, map[string]any{"parent_id": sub})
	ch.ok("PATCH", "/api/v1/nodes/"+a, map[string]any{"parent_id": contracts, "name": "a (renamed).txt"})
	// New versions keep the old ones, so saving over a file is allowed …
	ch.uploadOver(contracts, "a (renamed).txt", "text/plain", []byte("lease v2"))
	if n := len(list(ch.ok("GET", "/api/v1/nodes/"+a+"/versions", nil)["items"])); n != 2 {
		t.Fatalf("versions: %d", n)
	}
	// … and no stored version can be deleted, whatever path tries it.
	_, err := e.pool.Exec(e.ctx, `DELETE FROM versions WHERE node_id = $1`, a)
	if err == nil || !strings.Contains(err.Error(), "legal hold") {
		t.Fatalf("deleting a held version: %v", err)
	}
	// Trash restore still works under a hold.
	ch.ok("POST", "/api/v1/nodes/"+early+"/restore", nil)
	ch.errOf(423, "legal_hold", "DELETE", "/api/v1/nodes/"+early, nil)

	active := list(h.ok("GET", "/api/v1/admin/holds?active=1", nil)["items"])
	if len(active) != 1 || active[0]["reason"] != "Smith v Pock, preserve" {
		t.Fatalf("active holds: %v", active)
	}
	pol := h.ok("GET", "/api/v1/admin/folders/"+sub+"/policy", nil)
	if len(list(pol["holds"])) != 1 {
		t.Fatalf("a subfolder shows the hold above it: %v", pol)
	}
	if ev := adminEvents(h, "hold.placed"); len(ev) != 1 || ev[0]["node_id"] != contracts {
		t.Fatalf("hold.placed: %v", ev)
	}

	h.errOf(422, "invalid", "POST", "/api/v1/admin/holds/"+hold["id"].(string)+"/release", map[string]any{"reason": ""})
	rel := h.ok("POST", "/api/v1/admin/holds/"+hold["id"].(string)+"/release", map[string]any{"reason": "settled"})
	if rel["released_at"] == nil || rel["release_reason"] != "settled" {
		t.Fatalf("released: %v", rel)
	}
	h.expect(404, "POST", "/api/v1/admin/holds/"+hold["id"].(string)+"/release", map[string]any{"reason": "again"})
	if len(adminEvents(h, "hold.released")) != 1 {
		t.Fatal("no hold.released event")
	}
	ch.expect(204, "DELETE", "/api/v1/nodes/"+early, nil)
	ch.expect(204, "DELETE", "/api/v1/trash/"+early, nil)
	ch.ok("PATCH", "/api/v1/nodes/"+a, map[string]any{"parent_id": elsewhere})
	if all := list(h.ok("GET", "/api/v1/admin/holds", nil)["items"]); len(all) != 1 || all[0]["released_by"] == nil {
		t.Fatalf("released holds stay listed: %v", all)
	}
}

func TestRetentionAndTrashAutoPurge(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	records := ch.mkdir(root, "Records")
	inner := ch.mkdir(records, "2026")
	scratch := ch.mkdir(root, "Scratch")

	ch.expect(403, "PUT", "/api/v1/admin/folders/"+records+"/retention", map[string]any{"days": 30})
	h.errOf(422, "invalid", "PUT", "/api/v1/admin/folders/"+records+"/retention", map[string]any{"days": 0})
	pol := h.ok("PUT", "/api/v1/admin/folders/"+records+"/retention", map[string]any{"days": 30})
	if pol["retention_days"].(float64) != 30 {
		t.Fatalf("policy: %v", pol)
	}
	if p := h.ok("GET", "/api/v1/admin/folders/"+inner+"/policy", nil); p["retention_days"] != nil || p["effective_retention_days"].(float64) != 30 {
		t.Fatalf("inherited retention: %v", p)
	}

	// Trashing is fine; deleting forever waits for the period.
	young := ch.upload(inner, "young.txt", "text/plain", []byte("kept"))["id"].(string)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+young, nil)
	msg := ch.errOf(423, "retention_period", "DELETE", "/api/v1/trash/"+young, nil)
	if !strings.Contains(msg, "Records") || !strings.Contains(msg, "30 days") {
		t.Fatalf("retention message: %q", msg)
	}
	// Old enough: content from 40 days ago may go.
	e.exec(`UPDATE nodes SET created_at = now() - interval '40 days' WHERE id = $1`, young)
	e.exec(`UPDATE versions SET created_at = now() - interval '40 days' WHERE node_id = $1`, young)
	ch.expect(204, "DELETE", "/api/v1/trash/"+young, nil)
	if ps := list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]); len(ps) != 1 || ps[0]["node"].(map[string]any)["path"] != "/Records" {
		t.Fatalf("policies: %v", ps)
	}

	// Auto-purge is off by default.
	st := h.ok("GET", "/api/v1/admin/settings", nil)
	if st["trash_purge_days"].(float64) != 0 || st["guard"].(map[string]any)["enabled"] != true {
		t.Fatalf("default settings: %v", st)
	}
	ch.expect(403, "PATCH", "/api/v1/admin/settings", map[string]any{"trash_purge_days": 7})
	old := ch.upload(scratch, "old.bin", "application/octet-stream", []byte("old bytes"))["id"].(string)
	recent := ch.upload(scratch, "recent.bin", "application/octet-stream", []byte("recent"))["id"].(string)
	kept := ch.upload(inner, "kept.txt", "text/plain", []byte("retained"))["id"].(string)
	held := ch.mkdir(scratch, "Held")
	heldFile := ch.upload(held, "evidence.txt", "text/plain", []byte("evidence"))["id"].(string)
	for _, id := range []string{old, recent, kept, heldFile} {
		ch.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)
	}
	h.expect(201, "POST", "/api/v1/admin/holds", map[string]any{"node_id": held, "reason": "audit"})
	e.exec(`UPDATE nodes SET trashed_at = now() - interval '10 days' WHERE id = ANY($1::uuid[])`, []string{old, kept, heldFile})
	var oldKey string
	if err := e.pool.QueryRow(e.ctx, `SELECT object_key FROM versions WHERE node_id = $1`, old).Scan(&oldKey); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.PurgeOldTrash(e.ctx); err != nil || n != 0 {
		t.Fatalf("purge while off: %d %v", n, err)
	}
	h.errOf(422, "invalid", "PATCH", "/api/v1/admin/settings", map[string]any{"trash_purge_days": -1})
	st = h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"trash_purge_days": 7})
	if st["trash_purge_days"].(float64) != 7 || st["guard"].(map[string]any)["window_minutes"].(float64) != 10 {
		t.Fatalf("patched settings keep the rest: %v", st)
	}
	if n, err := e.svc.PurgeOldTrash(e.ctx); err != nil || n != 1 {
		t.Fatalf("auto-purge: %d %v", n, err)
	}
	// Only the old, unprotected item went, objects and all.
	trash := names(ch.ok("GET", "/api/v1/trash", nil))
	if contains(trash, "old.bin") || !contains(trash, "recent.bin") || !contains(trash, "kept.txt") || !contains(trash, "evidence.txt") {
		t.Fatalf("trash after auto-purge: %v", trash)
	}
	if _, err := e.svc.Blob.Size(e.ctx, oldKey); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("purged object still stored: %v", err)
	}
	ev := adminEvents(h, "node.purged")
	if len(ev) != 2 || ev[0]["node_id"] != old || ev[0]["data"].(map[string]any)["auto"] != true || ev[0]["actor"].(map[string]any)["kind"] != "system" {
		t.Fatalf("auto-purge event: %v", ev)
	}
	if len(adminEvents(h, "settings.updated")) != 1 {
		t.Fatal("settings change not audited")
	}
	// Idempotent: nothing more to do.
	if n, _ := e.svc.PurgeOldTrash(e.ctx); n != 0 {
		t.Fatalf("second run purged %d", n)
	}
}

func TestLightIndexingPolicy(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	renders := ch.mkdir(root, "Renders")
	shot := ch.mkdir(renders, "shot_010")
	stills := ch.mkdir(shot, "stills")

	ch.expect(403, "PUT", "/api/v1/admin/folders/"+renders+"/indexing", map[string]any{"mode": "light"})
	h.errOf(422, "invalid", "PUT", "/api/v1/admin/folders/"+renders+"/indexing", map[string]any{"mode": "none"})
	pol := h.ok("PUT", "/api/v1/admin/folders/"+renders+"/indexing", map[string]any{"mode": "light"})
	if pol["indexing"] != "light" || pol["effective_indexing"] != "light" {
		t.Fatalf("set light: %v", pol)
	}
	// Inherited below; a 'full' further down wins there.
	if p := h.ok("GET", "/api/v1/admin/folders/"+shot+"/policy", nil); p["indexing"] != nil || p["effective_indexing"] != "light" {
		t.Fatalf("inherited: %v", p)
	}
	h.ok("PUT", "/api/v1/admin/folders/"+stills+"/indexing", map[string]any{"mode": "full"})
	if p := h.ok("GET", "/api/v1/admin/folders/"+stills+"/policy", nil); p["effective_indexing"] != "full" {
		t.Fatalf("nearest wins: %v", p)
	}
	if p := h.ok("GET", "/api/v1/admin/folders/"+root+"/policy", nil); p["effective_indexing"] != "full" {
		t.Fatalf("default: %v", p)
	}
	if ps := list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]); len(ps) != 2 {
		t.Fatalf("listed: %v", ps)
	}
	if len(adminEvents(h, "folder.indexing_set")) != 2 {
		t.Fatal("indexing change not audited")
	}
	h.ok("PUT", "/api/v1/admin/folders/"+stills+"/indexing", map[string]any{"mode": nil})
	h.ok("PUT", "/api/v1/admin/folders/"+renders+"/indexing", map[string]any{"mode": nil})
	if ps := list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]); len(ps) != 0 {
		t.Fatalf("cleared indexing leaves no policy: %v", ps)
	}
}

func TestQuotaAndStorage(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "Alpha")
	inside := ch.mkdir(proj, "Drawings")
	other := ch.mkdir(root, "Beta")

	h.errOf(422, "invalid", "PUT", "/api/v1/admin/folders/"+proj+"/quota", map[string]any{"bytes": 0})
	pol := h.ok("PUT", "/api/v1/admin/folders/"+proj+"/quota", map[string]any{"bytes": 1000})
	if pol["quota_bytes"].(float64) != 1000 || pol["used_bytes"].(float64) != 0 {
		t.Fatalf("quota: %v", pol)
	}
	first := ch.upload(proj, "a.bin", "application/octet-stream", randomBytes(600))["id"].(string)
	msg := ch.errOf(413, "quota_exceeded", "POST", "/api/v1/uploads", map[string]any{"parent_id": inside, "name": "b.bin", "size": 500, "mime": "application/octet-stream"})
	if !strings.Contains(msg, "Alpha") || !strings.Contains(msg, "1000 bytes") || !strings.Contains(msg, "600 bytes") {
		t.Fatalf("quota message: %q", msg)
	}
	// An upload in flight holds its bytes: a second one can't squeeze past.
	ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "c.bin", "size": 300, "mime": "application/octet-stream"})
	ch.errOf(413, "quota_exceeded", "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "d.bin", "size": 200, "mime": "application/octet-stream"})
	// Moving bytes in counts too; moving within doesn't.
	big := ch.upload(other, "big.bin", "application/octet-stream", randomBytes(500))["id"].(string)
	ch.errOf(413, "quota_exceeded", "PATCH", "/api/v1/nodes/"+big, map[string]any{"parent_id": inside})
	ch.ok("PATCH", "/api/v1/nodes/"+first, map[string]any{"parent_id": inside})
	// Trash still counts until it's emptied.
	ch.expect(204, "DELETE", "/api/v1/nodes/"+first, nil)
	ch.errOf(413, "quota_exceeded", "PATCH", "/api/v1/nodes/"+big, map[string]any{"parent_id": inside})
	ch.expect(204, "DELETE", "/api/v1/trash/"+first, nil)
	ch.ok("PATCH", "/api/v1/nodes/"+big, map[string]any{"parent_id": inside})
	if len(adminEvents(h, "folder.quota_set")) != 1 {
		t.Fatal("quota change not audited")
	}
	h.ok("PUT", "/api/v1/admin/folders/"+proj+"/quota", map[string]any{"bytes": nil})
	v2 := randomBytes(700)
	ch.uploadOver(inside, "big.bin", "application/octet-stream", v2)
	if ps := list(h.ok("GET", "/api/v1/admin/policies", nil)["items"]); len(ps) != 0 {
		t.Fatalf("a cleared quota leaves no policy: %v", ps)
	}

	// Storage report: Alpha holds big.bin's two versions (500 + 700) and a
	// trashed 100-byte file; Beta one 50-byte file.
	gone := ch.upload(inside, "gone.bin", "application/octet-stream", randomBytes(100))["id"].(string)
	ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
	ch.upload(other, "small.bin", "application/octet-stream", randomBytes(50))
	code, body, _ := ch.do("GET", "/api/v1/nodes/"+big+"/download", nil)
	if code != 200 || len(body) != 700 {
		t.Fatalf("download: %d %d", code, len(body))
	}
	ch.expect(403, "GET", "/api/v1/admin/storage", nil)
	rep := h.ok("GET", "/api/v1/admin/storage", nil)
	byName := map[string]map[string]any{}
	for _, p := range list(rep["projects"]) {
		byName[p["name"].(string)] = p
	}
	alpha, beta := byName["Alpha"], byName["Beta"]
	want := map[string]float64{"current_bytes": 700, "versions_bytes": 1300, "trash_bytes": 100, "files": 1, "trashed_files": 1,
		"added_bytes_30d": 1300, "added_files_30d": 1}
	for k, v := range want {
		if alpha[k].(float64) != v {
			t.Fatalf("Alpha %s = %v, want %v: %v", k, alpha[k], v, alpha)
		}
	}
	if beta["current_bytes"].(float64) != 50 || alpha["quota_bytes"] != nil {
		t.Fatalf("Beta: %v / Alpha quota %v", beta, alpha["quota_bytes"])
	}
	tot := rep["totals"].(map[string]any)
	if tot["versions_bytes"].(float64) != 1350 || tot["current_bytes"].(float64) != 750 || tot["trash_bytes"].(float64) != 100 {
		t.Fatalf("totals: %v", tot)
	}
	cost := rep["cost"].(map[string]any)
	if cost["storage_per_gb_month"].(float64) != 0.025 || cost["egress_per_gb"].(float64) != 0.114 || cost["currency"] != "USD" ||
		cost["downloads_30d"].(float64) != 1 {
		t.Fatalf("cost: %v", cost)
	}
}

func TestGrantExpiryAndAccessReview(t *testing.T) {
	e := setup(t, "")
	h, ch, guest := e.as(admin), e.as(member), e.as(contractor)
	root := ch.root()
	site := ch.mkdir(root, "Site")
	extra := ch.mkdir(root, "Extra")
	quiet := ch.mkdir(root, "Quiet")
	gid := guest.user["id"].(string)

	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+site+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "viewer", "expires_at": past})
	soon := time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339Nano)
	g := ch.ok("POST", "/api/v1/nodes/"+site+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "viewer", "expires_at": soon})
	if g["expires_at"] == nil {
		t.Fatalf("grant: %v", g)
	}
	guest.ok("GET", "/api/v1/nodes/"+site, nil)
	time.Sleep(time.Until(time.Now().Add(2500 * time.Millisecond)))
	// Expired: it stops working at once, before any cleanup runs.
	guest.expect(404, "GET", "/api/v1/nodes/"+site, nil)
	guest.expect(404, "GET", "/api/v1/nodes/"+site+"/children", nil)
	if d := list(ch.ok("GET", "/api/v1/nodes/"+site+"/access", nil)["direct"]); len(d) != 1 { // only ch's own manager grant
		t.Fatalf("expired grant still listed: %v", d)
	}
	if n, err := e.svc.ExpireGrants(e.ctx); err != nil || n != 1 {
		t.Fatalf("expire grants: %d %v", n, err)
	}
	if ev := adminEvents(h, "access.expired"); len(ev) != 1 || ev[0]["node_id"] != site {
		t.Fatalf("access.expired: %v", ev)
	}

	// Changing the role keeps the expiry unless it is given; null clears it.
	later := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	ch.ok("POST", "/api/v1/nodes/"+site+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "viewer", "expires_at": later})
	g = ch.ok("POST", "/api/v1/nodes/"+site+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "contributor"})
	if exp, _ := time.Parse(time.RFC3339, g["expires_at"].(string)); !exp.Equal(later) || g["role"] != "contributor" {
		t.Fatalf("role change kept expiry? %v", g)
	}
	siteGrant := g["id"].(string)

	// A group grant, and a quiet direct grant from long ago.
	grp := h.expect(201, "POST", "/api/v1/admin/groups", map[string]any{"name": "Surveyors"})["id"].(string)
	h.expect(204, "POST", "/api/v1/admin/groups/"+grp+"/members", map[string]any{"user_id": gid})
	groupGrant := ch.ok("POST", "/api/v1/nodes/"+extra+"/grants", map[string]any{"principal_type": "group", "principal_id": grp, "role": "viewer"})["id"].(string)
	quietGrant := ch.ok("POST", "/api/v1/nodes/"+quiet+"/grants", map[string]any{"principal_type": "user", "principal_id": gid, "role": "viewer"})["id"].(string)
	e.exec(`UPDATE grants SET created_at = now() - interval '60 days' WHERE id = ANY($1::uuid[])`, []string{quietGrant, groupGrant})
	guest.ok("GET", "/api/v1/nodes/"+extra+"/children", nil) // used: not stale
	link := ch.expect(201, "POST", "/api/v1/nodes/"+site+"/links", map[string]any{"mode": "view", "expires_at": time.Now().Add(72 * time.Hour)})["id"].(string)

	stale := list(h.ok("GET", "/api/v1/admin/access-review/stale?days=30", nil)["items"])
	if len(stale) != 1 || stale[0]["id"] != quietGrant || stale[0]["user"].(map[string]any)["email"] != contractor || stale[0]["node"].(map[string]any)["path"] != "/Quiet" {
		t.Fatalf("stale: %v", stale)
	}
	exp := h.ok("GET", "/api/v1/admin/access-review/expiring?days=14", nil)
	if gs, ls := list(exp["grants"]), list(exp["links"]); len(gs) != 1 || gs[0]["id"] != siteGrant || len(ls) != 1 || ls[0]["id"] != link {
		t.Fatalf("expiring: %v", exp)
	}

	who := h.ok("GET", "/api/v1/admin/access-review/people/"+gid, nil)
	via := map[string]string{}
	for _, gr := range list(who["grants"]) {
		via[gr["node"].(map[string]any)["name"].(string)] = gr["via"].(string)
	}
	if via["Site"] != "direct" || via["Extra"] != "group" || via["Quiet"] != "direct" || len(list(who["groups"])) != 1 {
		t.Fatalf("person access: %v", who)
	}
	for _, gr := range list(who["grants"]) {
		if (gr["node"].(map[string]any)["name"] == "Extra") != (gr["last_access_at"] != nil) {
			t.Fatalf("last access: %v", gr)
		}
	}
	mine := h.ok("GET", "/api/v1/admin/access-review/people/"+ch.user["id"].(string), nil)
	if ls := list(mine["links"]); len(ls) != 1 || ls[0]["node"].(map[string]any)["path"] != "/Site" || mine["devices"] == nil {
		t.Fatalf("creator's links: %v", mine)
	}
	var row map[string]any
	for _, p := range list(h.ok("GET", "/api/v1/admin/access-review/people", nil)["items"]) {
		if p["user"].(map[string]any)["id"] == gid {
			row = p
		}
	}
	if row == nil || row["direct_grants"].(float64) != 2 || row["group_grants"].(float64) != 1 || row["next_expiry"] == nil {
		t.Fatalf("people row: %v", row)
	}

	// Review: revoke the quiet and group grants and the link, confirm the
	// site grant for another month. All or nothing, all audited.
	ch.expect(403, "POST", "/api/v1/admin/access-review", map[string]any{"items": []any{}})
	h.errOf(422, "invalid", "POST", "/api/v1/admin/access-review", map[string]any{"items": []any{map[string]any{"type": "grant", "id": quietGrant, "action": "keep"}}})
	month := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second)
	out := h.ok("POST", "/api/v1/admin/access-review", map[string]any{"note": "quarterly review", "items": []any{
		map[string]any{"type": "grant", "id": quietGrant, "action": "revoke"},
		map[string]any{"type": "grant", "id": groupGrant, "action": "revoke"},
		map[string]any{"type": "grant", "id": siteGrant, "action": "confirm", "expires_at": month},
		map[string]any{"type": "link", "id": link, "action": "revoke"},
		map[string]any{"type": "grant", "id": "0190f5d6-0000-7000-8000-000000000000", "action": "revoke"},
	}})
	if out["confirmed"].(float64) != 1 || out["revoked"].(float64) != 3 || len(out["missing"].([]any)) != 1 {
		t.Fatalf("review: %v", out)
	}
	guest.expect(404, "GET", "/api/v1/nodes/"+quiet, nil)
	guest.expect(404, "GET", "/api/v1/nodes/"+extra, nil)
	guest.ok("GET", "/api/v1/nodes/"+site, nil)
	for _, gr := range list(h.ok("GET", "/api/v1/admin/access-review/people/"+gid, nil)["grants"]) {
		if gr["id"] == siteGrant {
			if exp, _ := time.Parse(time.RFC3339, gr["expires_at"].(string)); !exp.Equal(month) || gr["reviewed_at"] == nil {
				t.Fatalf("confirmed grant: %v", gr)
			}
		}
	}
	if len(adminEvents(h, "access.reviewed")) != 1 || len(adminEvents(h, "access.review")) != 1 || len(adminEvents(h, "link.revoked")) != 1 {
		t.Fatal("review not audited")
	}
	revoked := 0
	for _, ev := range adminEvents(h, "access.revoked") {
		if ev["data"].(map[string]any)["review"] == true {
			revoked++
		}
	}
	if revoked != 2 {
		t.Fatalf("revocations from the review: %d", revoked)
	}
}

func TestMassDeleteIncidentAndBulkRestore(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	w := ch.mkdir(root, "Work")
	h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"guard": map[string]any{"delete_threshold": 10}})
	var ids []string
	for i := range 12 {
		ids = append(ids, ch.upload(w, fmt.Sprintf("f%02d.txt", i), "text/plain", []byte("draft"))["id"].(string))
	}
	if n, _ := e.svc.DetectIncidents(e.ctx); n != 0 {
		t.Fatal("uploads aren't destructive")
	}
	for _, id := range ids {
		ch.expect(204, "DELETE", "/api/v1/nodes/"+id, nil)
	}
	if n, err := e.svc.DetectIncidents(e.ctx); err != nil || n != 1 {
		t.Fatalf("detect: %d %v", n, err)
	}
	if n, _ := e.svc.DetectIncidents(e.ctx); n != 1 {
		t.Fatal("the same burst grows its incident")
	}
	incs := list(h.ok("GET", "/api/v1/admin/incidents?status=open", nil)["items"])
	if len(incs) != 1 {
		t.Fatalf("incidents: %v", incs)
	}
	inc := incs[0]
	if inc["rules"].([]any)[0] != "mass_delete" || inc["counts"].(map[string]any)["trashed"].(float64) != 12 || inc["paused"] != false ||
		inc["actor"].(map[string]any)["email"] != member || len(list(inc["samples"])) != 12 {
		t.Fatalf("incident: %v", inc)
	}
	if ev := adminEvents(h, "incident.opened"); len(ev) != 1 || ev[0]["node_id"] != root {
		t.Fatalf("incident.opened: %v", ev)
	}
	ch.ok("POST", "/api/v1/nodes/"+w+"/folders", map[string]any{"name": "still writable"}) // mass delete alerts, doesn't pause

	iid := inc["id"].(string)
	dry := h.ok("POST", "/api/v1/admin/bulk-restore", map[string]any{"incident_id": iid, "dry_run": true})
	if dry["trash"].(map[string]any)["count"].(float64) != 12 || len(list(dry["trash"].(map[string]any)["items"])) != 12 || dry["dry_run"] != true {
		t.Fatalf("dry run: %v", dry)
	}
	if n := len(names(ch.ok("GET", "/api/v1/nodes/"+w+"/children", nil))); n != 1 {
		t.Fatalf("a dry run changes nothing: %d", n)
	}
	run := h.ok("POST", "/api/v1/admin/bulk-restore", map[string]any{"incident_id": iid})
	if run["trash"].(map[string]any)["count"].(float64) != 12 || len(run["failed"].([]any)) != 0 || run["remaining"].(float64) != 0 {
		t.Fatalf("run: %v", run)
	}
	if n := len(names(ch.ok("GET", "/api/v1/nodes/"+w+"/children", nil))); n != 13 {
		t.Fatalf("restored: %d", n)
	}
	again := h.ok("POST", "/api/v1/admin/bulk-restore", map[string]any{"incident_id": iid})
	if again["trash"].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("not idempotent: %v", again)
	}
	if len(adminEvents(h, "restore.bulk")) != 2 {
		t.Fatal("bulk restores not audited")
	}
	// The restores ran as the admin through the system channel: no incident.
	if n, _ := e.svc.DetectIncidents(e.ctx); n != 1 {
		t.Fatal("still the member's one open incident")
	}

	h.errOf(422, "invalid", "POST", "/api/v1/admin/incidents/"+iid+"/resolve", map[string]any{"note": ""})
	res := h.ok("POST", "/api/v1/admin/incidents/"+iid+"/resolve", map[string]any{"note": "cleanup gone wrong; restored"})
	if res["status"] != "resolved" || res["resolved_by"] == nil {
		t.Fatalf("resolved: %v", res)
	}
	if n, _ := e.svc.DetectIncidents(e.ctx); n != 0 {
		t.Fatal("a resolved burst isn't reported again")
	}
	h.errOf(422, "invalid", "POST", "/api/v1/admin/bulk-restore", map[string]any{"actor_id": ch.user["id"]})
	h.errOf(422, "invalid", "POST", "/api/v1/admin/bulk-restore", map[string]any{"actor_id": ch.user["id"],
		"from": time.Now().Add(-60 * 24 * time.Hour), "to": time.Now()})
}

func TestRansomwareIncidentPausesWrites(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	w := ch.mkdir(root, "Shared work")
	h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"guard": map[string]any{"suspicious_threshold": 5}})

	// Alerts reach webhooks on the drive root.
	got := make(chan []byte, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- b
	}))
	defer recv.Close()
	h.expect(201, "POST", "/api/v1/nodes/"+root+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"incident.opened"}})
	go e.runner.Run(e.ctx)

	text := []byte(strings.Repeat("Level 3 timber cladding schedule, revision B. ", 100))
	var ids []string
	for i := range 6 {
		ids = append(ids, ch.upload(w, fmt.Sprintf("doc%d.txt", i), "text/plain", text)["id"].(string))
	}
	from := e.dbNow()
	for i := range 6 {
		ch.uploadOver(w, fmt.Sprintf("doc%d.txt", i), "text/plain", randomBytes(4096+i))
	}
	ch.ok("PATCH", "/api/v1/nodes/"+ids[0], map[string]any{"name": "doc0.txt.locked"})
	if n, err := e.svc.DetectIncidents(e.ctx); err != nil || n != 1 {
		t.Fatalf("detect: %d %v", n, err)
	}
	inc := list(h.ok("GET", "/api/v1/admin/incidents", nil)["items"])[0]
	if !contains(strs(inc["rules"]), "ransomware") || inc["paused"] != true || inc["actor_paused"] != true ||
		inc["counts"].(map[string]any)["suspicious"].(float64) != 7 {
		t.Fatalf("incident: %v", inc)
	}
	whys := ""
	for _, s := range list(inc["samples"]) {
		whys += s["why"].(string) + "\n"
	}
	if !strings.Contains(whys, "entropy") || !strings.Contains(whys, "doc0.txt.locked") {
		t.Fatalf("samples explain: %s", whys)
	}

	// Paused: reads work, every change is refused with the reason.
	ch.ok("GET", "/api/v1/nodes/"+ids[1], nil)
	ch.errOf(423, "writes_paused", "POST", "/api/v1/uploads", map[string]any{"parent_id": w, "name": "x.txt", "size": 1, "mime": "text/plain"})
	ch.errOf(423, "writes_paused", "DELETE", "/api/v1/nodes/"+ids[1], nil)
	ch.errOf(423, "writes_paused", "PATCH", "/api/v1/nodes/"+ids[1], map[string]any{"name": "y.txt"})
	ch.errOf(423, "writes_paused", "POST", "/api/v1/nodes/"+w+"/folders", map[string]any{"name": "z"})
	if me := ch.ok("GET", "/api/v1/me", nil)["user"].(map[string]any); me["writes_paused_at"] == nil {
		t.Fatalf("me shows the pause: %v", me)
	}
	if len(adminEvents(h, "user.writes_paused")) != 1 {
		t.Fatal("pause not audited")
	}
	select {
	case b := <-got:
		var p map[string]any
		_ = json.Unmarshal(b, &p)
		d := p["data"].(map[string]any)
		if p["type"] != "incident.opened" || d["actor_email"] != member || !contains(strs(d["rules"]), "ransomware") {
			t.Fatalf("alert: %s", b)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no incident webhook")
	}

	// Bulk restore by person and window: names back, contents back.
	to := e.dbNow().Add(time.Minute)
	body := map[string]any{"actor_id": ch.user["id"], "from": from, "to": to, "dry_run": true}
	dry := h.ok("POST", "/api/v1/admin/bulk-restore", body)
	if dry["versions"].(map[string]any)["count"].(float64) != 6 || dry["renames"].(map[string]any)["count"].(float64) != 1 ||
		dry["trash"].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("dry run: %v", dry)
	}
	if d := list(dry["renames"].(map[string]any)["items"])[0]["detail"]; d != "doc0.txt.locked → doc0.txt" {
		t.Fatalf("rename detail: %v", d)
	}
	body["dry_run"] = false
	run := h.ok("POST", "/api/v1/admin/bulk-restore", body)
	if run["versions"].(map[string]any)["count"].(float64) != 6 || run["renames"].(map[string]any)["count"].(float64) != 1 || len(run["failed"].([]any)) != 0 {
		t.Fatalf("run: %v", run)
	}
	for i, id := range ids {
		code, b, _ := h.do("GET", "/api/v1/nodes/"+id+"/download", nil)
		if code != 200 || string(b) != string(text) {
			t.Fatalf("doc%d not rolled back: %d", i, code)
		}
	}
	if n := h.ok("GET", "/api/v1/nodes/"+ids[0], nil)["node"].(map[string]any)["name"]; n != "doc0.txt" {
		t.Fatalf("name: %v", n)
	}
	again := h.ok("POST", "/api/v1/admin/bulk-restore", body)
	if again["versions"].(map[string]any)["count"].(float64) != 0 || again["renames"].(map[string]any)["count"].(float64) != 0 {
		t.Fatalf("not idempotent: %v", again)
	}

	// Admins can't pause or resume themselves; another admin's resume works.
	h.errOf(422, "invalid", "POST", "/api/v1/admin/users/"+h.user["id"].(string)+"/pause", map[string]any{"reason": "test"})
	ch.expect(403, "POST", "/api/v1/admin/users/"+ch.user["id"].(string)+"/resume", map[string]any{})
	res := h.ok("POST", "/api/v1/admin/incidents/"+inc["id"].(string)+"/resolve", map[string]any{"note": "restored from versions", "resume_writes": true})
	if res["actor_paused"] != false {
		t.Fatalf("resumed: %v", res)
	}
	ch.ok("POST", "/api/v1/nodes/"+w+"/folders", map[string]any{"name": "back to work"})
	if len(adminEvents(h, "user.writes_resumed")) != 1 {
		t.Fatal("resume not audited")
	}
	// A manual pause works the same way.
	u := h.ok("POST", "/api/v1/admin/users/"+ch.user["id"].(string)+"/pause", map[string]any{"reason": "laptop stolen"})
	if u["writes_paused_at"] == nil {
		t.Fatalf("paused: %v", u)
	}
	ch.errOf(423, "writes_paused", "POST", "/api/v1/nodes/"+w+"/folders", map[string]any{"name": "nope"})
	h.ok("POST", "/api/v1/admin/users/"+ch.user["id"].(string)+"/resume", map[string]any{})
	ch.ok("POST", "/api/v1/nodes/"+w+"/folders", map[string]any{"name": "yes"})
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}
