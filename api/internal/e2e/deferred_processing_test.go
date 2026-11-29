package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// Deferred processing (docs/api.md "Deferred processing"): an uploader with
// the defer_processing capability asks, per upload, for its background work
// to wait ("deferred") or not to run until someone looks ("none").

// dpJobs is every job queued for a version: kind and payload.
func dpJobs(t *testing.T, e *env, vid string) []map[string]any {
	t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT kind, payload, status FROM jobs WHERE payload->>'version_id' = $1 ORDER BY id`, vid)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var kind, status string
		var payload []byte
		if err := rows.Scan(&kind, &payload, &status); err != nil {
			t.Fatal(err)
		}
		var p map[string]any
		_ = json.Unmarshal(payload, &p)
		out = append(out, map[string]any{"kind": kind, "payload": p, "status": status})
	}
	return out
}

func dpNode(c *client, id string) map[string]any {
	return c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
}

func dpVersion(n map[string]any) map[string]any {
	return n["current_version"].(map[string]any)
}

// dpEnv: a folder the member manages, a render service that can edit it
// (with or without the capability) and the admin.
type dpEnv struct {
	e             *env
	h, ch, br     *client
	folder        string
	svc, plainSvc *client
	svcID         string
}

func dpSetup(t *testing.T) *dpEnv {
	t.Helper()
	e := setup(t, "")
	f := &dpEnv{e: e, h: e.as(admin), ch: e.as(member), br: e.as(member2)}
	f.folder = f.ch.mkdir(f.ch.root(), "Renders "+randHex(3))
	svc := func(name string, caps map[string]any) (*client, string) {
		sid := f.h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": name, "capabilities": caps})["id"].(string)
		f.ch.ok("POST", "/api/v1/nodes/"+f.folder+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
		tok := f.h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "main"})["token"].(string)
		return e.anon().withToken(tok), sid
	}
	f.svc, f.svcID = svc("Frame writer", map[string]any{"api_access": true, "defer_processing": true})
	f.plainSvc, _ = svc("Plain writer", map[string]any{"api_access": true})
	return f
}

func TestDeferredProcessingField(t *testing.T) {
	f := dpSetup(t)
	start := func(c *client, name string, extra map[string]any) map[string]any {
		body := map[string]any{"parent_id": f.folder, "name": name, "size": 3, "mime": "image/png"}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	// Without the capability: refused with its own code, never silently normal.
	for _, mode := range []string{"deferred", "none"} {
		msg := f.plainSvc.errOf(403, "processing_not_allowed", "POST", "/api/v1/uploads", start(f.plainSvc, "a.png", map[string]any{"processing": mode}))
		if !strings.Contains(msg, "defer_processing") {
			t.Fatalf("refusal names the capability: %q", msg)
		}
		f.ch.errOf(403, "processing_not_allowed", "POST", "/api/v1/uploads", start(f.ch, "a.png", map[string]any{"processing": mode}))
	}
	// Unknown values are 422, for everyone; "normal" and "" need nothing.
	f.svc.errOf(422, "invalid", "POST", "/api/v1/uploads", start(f.svc, "a.png", map[string]any{"processing": "later"}))
	f.plainSvc.errOf(422, "invalid", "POST", "/api/v1/uploads", start(f.plainSvc, "a.png", map[string]any{"processing": "DEFERRED"}))
	if tk := f.plainSvc.expect(201, "POST", "/api/v1/uploads", start(f.plainSvc, "n.png", map[string]any{"processing": "normal"})); tk["processing"] != "normal" {
		t.Fatalf("ticket processing: %v", tk["processing"])
	}

	// The capability: a PATCH that leaves it out keeps it.
	f.h.ok("PATCH", "/api/v1/admin/services/"+f.svcID, map[string]any{"capabilities": map[string]any{"mount": true}})
	if caps := f.h.ok("GET", "/api/v1/admin/services/"+f.svcID, nil)["capabilities"].(map[string]any); caps["defer_processing"] != true || caps["mount"] != true {
		t.Fatalf("capability lost: %v", caps)
	}
	// People can have it too (admin-granted, default off).
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"defer_processing": true}})
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.ch.user["id"].(string), map[string]any{"capabilities": map[string]any{"mount": true}})
	ch := f.e.as(member) // the capability is read at sign-in
	if tk := ch.expect(201, "POST", "/api/v1/uploads", start(ch, "p.png", map[string]any{"processing": "deferred"})); tk["processing"] != "deferred" {
		t.Fatalf("person's ticket: %v", tk)
	}

	// Deferred: stored, listed, versioned now; read back; jobs carry it.
	d := f.svc.uploadWith(f.folder, "frame_0001.png", []byte("png"), map[string]any{"processing": "deferred"}, "")
	dn := dpNode(f.ch, d["id"].(string))
	if v := dpVersion(dn); v["processing"] != "deferred" {
		t.Fatalf("version processing: %v", v)
	}
	if dn["index_state"] != "low_priority" || dn["indexed"] != "pending" {
		t.Fatalf("index state: %v %v", dn["index_state"], dn["indexed"])
	}
	vid := dpVersion(dn)["id"].(string)
	jobs := dpJobs(t, f.e, vid)
	if len(jobs) != 1 || jobs[0]["kind"] != "extract" {
		t.Fatalf("jobs: %v", jobs)
	}
	p := jobs[0]["payload"].(map[string]any)
	if p["priority"] != "deferred" || p["folder"] != f.folder {
		t.Fatalf("payload: %v", p)
	}
	if vs := list(f.ch.ok("GET", "/api/v1/nodes/"+d["id"].(string)+"/versions", nil)["items"]); vs[0]["processing"] != "deferred" {
		t.Fatalf("versions list: %v", vs)
	}
	// Listing: name search and the folder show it at once.
	if !contains(names(f.ch.ok("GET", "/api/v1/nodes/"+f.folder+"/children", nil)), "frame_0001.png") {
		t.Fatal("not listed")
	}

	// None: nothing queued; not_processed (older field: none).
	nn := f.svc.uploadWith(f.folder, "frame_0002.png", []byte("png"), map[string]any{"processing": "none"}, "")
	nNode := dpNode(f.ch, nn["id"].(string))
	if dpVersion(nNode)["processing"] != "none" || nNode["index_state"] != "not_processed" || nNode["indexed"] != "none" {
		t.Fatalf("none: %v %v %v", dpVersion(nNode)["processing"], nNode["index_state"], nNode["indexed"])
	}
	if jobs := dpJobs(t, f.e, dpVersion(nNode)["id"].(string)); len(jobs) != 0 {
		t.Fatalf("none queued: %v", jobs)
	}
	// A new version takes its own value (default normal).
	nv := f.svc.uploadWith(f.folder, "frame_0002.png", []byte("png2"), map[string]any{"conflict": "new_version"}, "")
	if v := dpVersion(dpNode(f.ch, nv["id"].(string))); v["processing"] != nil {
		t.Fatalf("new version kept the old value: %v", v)
	}
	// Normal: no field, no priority.
	n := f.svc.uploadWith(f.folder, "poster.png", []byte("png"), nil, "")
	nvid := dpVersion(dpNode(f.ch, n["id"].(string)))
	if nvid["processing"] != nil {
		t.Fatalf("normal processing: %v", nvid)
	}
	if jobs := dpJobs(t, f.e, nvid["id"].(string)); len(jobs) != 1 || jobs[0]["payload"].(map[string]any)["priority"] != nil {
		t.Fatalf("normal jobs: %v", jobs)
	}

	// The folder's quiet period is pushed back once per deferred upload.
	var quietRows int
	if err := f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM deferred_folders WHERE folder_id = $1 AND quiet_until > now() AND waiting_since IS NOT NULL`, f.folder).Scan(&quietRows); err != nil || quietRows != 1 {
		t.Fatalf("deferred_folders: %d %v", quietRows, err)
	}
}

func TestDeferredProcessingResumeKeepsChoice(t *testing.T) {
	f := dpSetup(t)
	data := []byte("resumable frame")
	body := map[string]any{"parent_id": f.folder, "name": "frame_0100.png", "size": len(data), "mime": "image/png",
		"fingerprint": "frame_0100.png|15|1", "processing": "deferred"}
	first := f.svc.expect(201, "POST", "/api/v1/uploads", body)
	body["processing"] = "normal"
	again := f.svc.expect(201, "POST", "/api/v1/uploads", body)
	if again["resumed"] != true || again["upload_id"] != first["upload_id"] || again["processing"] != "deferred" {
		t.Fatalf("resume: %v", again)
	}
	putParts(t, again, data)
	done := f.svc.ok("POST", "/api/v1/uploads/"+again["upload_id"].(string)+"/complete", map[string]any{})
	if v := dpVersion(dpNode(f.ch, done["id"].(string))); v["processing"] != "deferred" {
		t.Fatalf("after resume: %v", v)
	}
}

func TestDeferredProcessingOnDemand(t *testing.T) {
	f := dpSetup(t)
	d := f.svc.uploadWith(f.folder, "frame_0001.png", []byte("png1"), map[string]any{"processing": "deferred"}, "")["id"].(string)
	nn := f.svc.uploadWith(f.folder, "frame_0002.png", []byte("png2"), map[string]any{"processing": "none"}, "")["id"].(string)
	dv := dpVersion(dpNode(f.ch, d))["id"].(string)
	nv := dpVersion(dpNode(f.ch, nn))["id"].(string)
	cursor := f.ch.feed("").Next

	// Services and people who can't read the file promote nothing.
	f.svc.ok("GET", "/api/v1/nodes/"+d+"/derivatives", nil)
	f.e.as(contractor).expect(404, "GET", "/api/v1/nodes/"+d+"/derivatives", nil)
	if p := dpJobs(t, f.e, dv)[0]["payload"].(map[string]any); p["priority"] != "deferred" {
		t.Fatalf("promoted by a service or a stranger: %v", p)
	}
	// A share-link visitor neither.
	link := f.ch.expect(201, "POST", "/api/v1/nodes/"+d+"/links", map[string]any{"mode": "view"})
	tok := linkBase(link)
	f.e.anon().do("GET", tok+"/thumbnail", nil)
	if p := dpJobs(t, f.e, dv)[0]["payload"].(map[string]any); p["priority"] != "deferred" {
		t.Fatalf("promoted by a link visitor: %v", p)
	}

	// A person opening it: deferred -> promoted (normal), once.
	f.ch.ok("GET", "/api/v1/nodes/"+d+"/derivatives", nil)
	jobs := dpJobs(t, f.e, dv)
	if len(jobs) != 1 || jobs[0]["payload"].(map[string]any)["priority"] != "promoted" {
		t.Fatalf("after open: %v", jobs)
	}
	if s := dpNode(f.ch, d)["index_state"]; s != "pending" {
		t.Fatalf("promoted index state: %v", s)
	}
	// None: the thumbnail request queues one normal extract and the version
	// becomes normal; asking again queues nothing more.
	f.ch.do("GET", "/api/v1/nodes/"+nn+"/thumbnail", nil)
	f.ch.do("GET", "/api/v1/nodes/"+nn+"/thumbnail", nil)
	jobs = dpJobs(t, f.e, nv)
	if len(jobs) != 1 || jobs[0]["kind"] != "extract" || jobs[0]["payload"].(map[string]any)["priority"] != "promoted" {
		t.Fatalf("none on open: %v", jobs)
	}
	n := dpNode(f.ch, nn)
	if dpVersion(n)["processing"] != nil || n["index_state"] != "pending" {
		t.Fatalf("none after open: %v %v", dpVersion(n)["processing"], n["index_state"])
	}

	// The feed stays quiet: nothing about either file changed for a reader.
	if ch, _, _, _ := f.ch.pull(cursor, ""); len(ch) != 0 {
		t.Fatalf("feed noise: %v", ch)
	}

	// The cap: with 32 on-demand jobs waiting drive-wide, views do nothing
	// and the explicit action is refused with rate_limited.
	more := f.svc.uploadWith(f.folder, "frame_0003.png", []byte("png3"), map[string]any{"processing": "none"}, "")["id"].(string)
	later := f.svc.uploadWith(f.folder, "frame_0004.png", []byte("png4"), map[string]any{"processing": "deferred"}, "")["id"].(string)
	f.e.exec(`INSERT INTO jobs (kind, payload) SELECT 'extract', jsonb_build_object('version_id', gen_random_uuid(), 'priority', 'promoted') FROM generate_series(1, 30)`)
	f.ch.ok("GET", "/api/v1/nodes/"+more+"/derivatives", nil)
	f.ch.ok("GET", "/api/v1/nodes/"+later+"/derivatives", nil)
	if p := dpVersion(dpNode(f.ch, more)); p["processing"] != "none" {
		t.Fatalf("past the cap, none was processed: %v", p)
	}
	if p := dpJobs(t, f.e, dpVersion(dpNode(f.ch, later))["id"].(string))[0]["payload"].(map[string]any); p["priority"] != "deferred" {
		t.Fatalf("past the cap, deferred was promoted: %v", p)
	}
	f.ch.errOf(429, "rate_limited", "POST", "/api/v1/nodes/"+more+"/process", nil)

	// Process now: editors only; queues once.
	f.e.exec(`DELETE FROM jobs WHERE payload->>'priority' = 'promoted' AND kind = 'extract' AND payload->>'version_id' NOT IN ($1, $2)`, dv, nv)
	f.e.as(contractor).expect(404, "POST", "/api/v1/nodes/"+more+"/process", nil)
	f.ch.ok("POST", "/api/v1/nodes/"+f.folder+"/grants", map[string]any{"principal_type": "user", "principal_id": f.br.user["id"], "role": "viewer"})
	f.br.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+more+"/process", nil)
	if r := f.ch.ok("POST", "/api/v1/nodes/"+more+"/process", nil); r["index_state"] != "pending" {
		t.Fatalf("process now: %v", r)
	}
	f.ch.ok("POST", "/api/v1/nodes/"+more+"/process", nil) // nothing left to do: 200, nothing queued
	if jobs := dpJobs(t, f.e, dpVersion(dpNode(f.ch, more))["id"].(string)); len(jobs) != 1 {
		t.Fatalf("process twice: %v", jobs)
	}
	f.e.as(contractor).expect(404, "POST", "/api/v1/nodes/"+f.folder+"/process", nil)
	f.ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f.folder+"/process", nil)
}

func TestDeferredProcessingCopyAndStats(t *testing.T) {
	f := dpSetup(t)
	d := f.svc.uploadWith(f.folder, "frame_0001.png", []byte("png1"), map[string]any{"processing": "deferred"}, "")["id"].(string)
	nn := f.svc.uploadWith(f.folder, "frame_0002.png", []byte("png2"), map[string]any{"processing": "none"}, "")["id"].(string)
	dest := f.ch.mkdir(f.ch.root(), "Selects "+randHex(3))
	cd := f.ch.expect(201, "POST", "/api/v1/nodes/"+d+"/copy", map[string]any{"parent_id": dest})["node"].(map[string]any)
	cn := f.ch.expect(201, "POST", "/api/v1/nodes/"+nn+"/copy", map[string]any{"parent_id": dest})["node"].(map[string]any)
	cdv := dpVersion(dpNode(f.ch, cd["id"].(string)))
	if cdv["processing"] != "deferred" {
		t.Fatalf("copy of deferred: %v", cdv)
	}
	if p := dpJobs(t, f.e, cdv["id"].(string))[0]["payload"].(map[string]any); p["priority"] != "deferred" || p["folder"] != dest {
		t.Fatalf("copy job: %v", p)
	}
	cnv := dpVersion(dpNode(f.ch, cn["id"].(string)))
	if cnv["processing"] != "none" || len(dpJobs(t, f.e, cnv["id"].(string))) != 0 {
		t.Fatalf("copy of none: %v %v", cnv, dpJobs(t, f.e, cnv["id"].(string)))
	}

	// Live activity lists the normal file's job and counts the deferred one
	// apart.
	normal := f.svc.uploadWith(f.folder, "notes.txt", []byte("hello"), nil, "")["id"].(string)
	live := f.h.ok("GET", "/api/v1/activity/live?scope=all", nil)
	var listed []string
	for _, j := range list(live["processing"]) {
		listed = append(listed, j["node_id"].(string))
	}
	if !contains(listed, normal) || contains(listed, d) {
		t.Fatalf("live processing: %v (normal %s, deferred %s)", listed, normal, d)
	}
	if dq, _ := live["deferred"].(map[string]any); dq == nil || dq["waiting"].(float64) < 2 {
		t.Fatalf("live deferred: %v", live["deferred"])
	}

	st := f.h.ok("GET", "/api/v1/admin/stats", nil)
	if st["jobs_deferred"].(float64) != 2 || st["deferred_folders_waiting"].(float64) != 2 {
		t.Fatalf("stats: %v", st)
	}
	f.ch.expect(403, "GET", "/api/v1/admin/stats", nil)
	// Worker health leaves deferred jobs out: a backlog waiting on purpose
	// is neither queued work nor the oldest job waiting.
	var queued int
	if err := f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM jobs WHERE status = 'queued' AND payload->>'priority' IS DISTINCT FROM 'deferred'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	f.e.exec(`UPDATE jobs SET created_at = now() - interval '5 hours' WHERE payload->>'priority' = 'deferred'`)
	jh := f.h.ok("GET", "/api/v1/admin/overview", nil)["health"].(map[string]any)["jobs"].(map[string]any)
	if int(jh["queued"].(float64)) != queued || jh["oldest_queued_seconds"].(float64) > 3600 {
		t.Fatalf("health counts deferred jobs: %v (want queued %d)", jh, queued)
	}
}

// No worker job for a file that needs none: a single-PUT upload (up to 32
// MiB) is hashed at complete when the client sends a sha256, and nothing
// is claimed when it doesn't; only a claimed (multipart) one gets a
// checksum job, and that one stays prompt whatever the processing class.
func TestDeferredProcessingChecksumJobs(t *testing.T) {
	f := dpSetup(t)
	for _, mode := range []string{"", "deferred", "none"} {
		data := []byte("small frame " + mode)
		extra := map[string]any{}
		if mode != "" {
			extra["processing"] = mode
		}
		body := map[string]any{"parent_id": f.folder, "name": "s" + mode + ".png", "size": len(data), "mime": "image/png"}
		for k, v := range extra {
			body[k] = v
		}
		tk := f.svc.expect(201, "POST", "/api/v1/uploads", body)
		putParts(t, tk, data)
		done := f.svc.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"sha256": sha(data)})
		v := dpVersion(dpNode(f.ch, done["id"].(string)))
		if v["checksum_state"] != "verified" {
			t.Fatalf("%q: checksum_state %v", mode, v["checksum_state"])
		}
		for _, j := range dpJobs(t, f.e, v["id"].(string)) {
			if j["kind"] == "checksum" {
				t.Fatalf("%q: a checksum job for a single-PUT upload", mode)
			}
		}
		plain := f.svc.uploadWith(f.folder, "p"+mode+".png", data, extra, "")
		for _, j := range dpJobs(t, f.e, dpVersion(dpNode(f.ch, plain["id"].(string)))["id"].(string)) {
			if j["kind"] == "checksum" {
				t.Fatalf("%q: a checksum job without a client sha256", mode)
			}
		}
	}
	// A claimed multipart upload with processing none still gets its prompt
	// checksum job (normal priority), and nothing else.
	data := make([]byte, 33<<20)
	tk := f.svc.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": f.folder, "name": "big.png", "size": len(data), "mime": "image/png", "processing": "none"})
	parts := putParts(t, tk, data)
	done := f.svc.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts, "sha256": sha(data)})
	jobs := dpJobs(t, f.e, dpVersion(dpNode(f.ch, done["id"].(string)))["id"].(string))
	if len(jobs) != 1 || jobs[0]["kind"] != "checksum" || jobs[0]["payload"].(map[string]any)["priority"] != nil {
		t.Fatalf("claimed none upload: %v", jobs)
	}
}

// A transform builds from the object itself, not from what extract made of
// it: a source uploaded with processing "none" still builds, and building
// doesn't process it.
func TestDeferredProcessingNoneFeedsTransforms(t *testing.T) {
	e, h, _ := materialLibrary(t)
	h.ok("PATCH", "/api/v1/admin/users/"+h.user["id"].(string), map[string]any{"capabilities": map[string]any{"defer_processing": true}})
	h = e.as(admin)
	src := h.ok("GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/source", nil)["id"].(string)
	data := []byte("PK usdz, not processed")
	tk := h.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": src, "name": "chair.usdz", "size": len(data),
		"mime": "model/vnd.usdz+zip", "conflict": "new_version", "processing": "none"})
	putParts(t, tk, data)
	id := h.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{})["id"].(string)
	n := dpNode(h, id)
	if dpVersion(n)["processing"] != "none" || n["index_state"] != "not_processed" {
		t.Fatalf("source: %v %v", dpVersion(n)["processing"], n["index_state"])
	}
	fakeInlineWorker(e, nil)
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	waitNames(t, h, h.ok("GET", prefix+"preview", nil)["id"].(string), []string{"preview-material.json", "preview.jpg", "swatch.jpg"})
	var runs int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM transform_runs WHERE state = 'done' AND plan::text LIKE '%' || $1 || '%'`, dpVersion(n)["id"]).Scan(&runs); err != nil || runs == 0 {
		t.Fatalf("no finished run read the none version: %d %v", runs, err)
	}
	if n := dpNode(h, id); n["index_state"] != "not_processed" || len(dpJobs(t, e, dpVersion(n)["id"].(string))) != 0 {
		t.Fatalf("building processed the source: %v", n["index_state"])
	}
}
