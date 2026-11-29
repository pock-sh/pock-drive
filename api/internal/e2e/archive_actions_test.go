package e2e

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"encoding/json"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// archiveEnv is what the three archive-action tests share.
type archiveEnv struct {
	e      *env
	h, br  *client // admin (manager everywhere), member2 (the restricted roles)
	proj   string
	nfiles int
}

func newArchiveEnv(t *testing.T, name string) *archiveEnv {
	e := setup(t, "")
	a := &archiveEnv{e: e, h: e.as(admin), br: e.as(member2)}
	a.proj = a.h.mkdir(a.h.root(), name)
	return a
}

func (a *archiveEnv) file(folder string, size int) string {
	a.nfiles++
	return a.h.upload(folder, "f"+strings.Repeat("x", a.nfiles%7)+itoaT(a.nfiles)+".bin", "application/octet-stream", randomBytes(size))["id"].(string)
}

func itoaT(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (a *archiveEnv) big(folder string) string { return a.file(folder, 200<<10) }

// area makes a restricted folder holding the files make creates, where member2
// has only the given role.
func (a *archiveEnv) area(name, role string, make func(folder string)) string {
	f := a.h.mkdir(a.h.root(), name)
	if make != nil {
		make(f)
	}
	a.h.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"restricted": true})
	a.h.ok("POST", "/api/v1/nodes/"+f+"/grants", map[string]any{"principal_type": "user", "principal_id": a.br.user["id"], "role": role})
	return f
}

// deepOld is e.deep with the mark an hour old: the database clock can run a
// little ahead of this process's, and the emulated storage reads set_at
// against the process clock, so a mark made "now" may not have moved yet.
func (a *archiveEnv) deepOld(fileID string) {
	a.e.t.Helper()
	a.e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled)
		VALUES ($1, 'deep', 'manual', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true) ON CONFLICT (object_key) DO NOTHING`, a.e.objectKey(fileID))
}

func (a *archiveEnv) state(c *client, id string) string {
	a.e.t.Helper()
	n := c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
	ar, _ := n["archive"].(map[string]any)
	if ar == nil {
		return ""
	}
	return ar["state"].(string)
}

type tierState struct {
	tier        string
	status      *string
	days        *int
	speed       *string
	requestedAt *time.Time
	expiresAt   *time.Time
	found       bool
}

func (a *archiveEnv) row(key string) tierState {
	a.e.t.Helper()
	var r tierState
	err := a.e.pool.QueryRow(a.e.ctx, `SELECT tier, restore_status, restore_days, restore_speed, restore_requested_at, restore_expires_at
		FROM object_tiers WHERE object_key = $1`, key).Scan(&r.tier, &r.status, &r.days, &r.speed, &r.requestedAt, &r.expiresAt)
	r.found = err == nil
	return r
}

// watch is the row's release_after (nil: not a watch row).
func (a *archiveEnv) watch(key string) *time.Time {
	a.e.t.Helper()
	var at *time.Time
	_ = a.e.pool.QueryRow(a.e.ctx, `SELECT release_after FROM object_tiers WHERE object_key = $1`, key).Scan(&at)
	return at
}

func (a *archiveEnv) eventCount(typ, node string) (n int) {
	a.e.t.Helper()
	if err := a.e.pool.QueryRow(a.e.ctx, `SELECT count(*) FROM events WHERE type = $1 AND node_id = $2`, typ, node).Scan(&n); err != nil {
		a.e.t.Fatal(err)
	}
	return n
}

func cnt(t *testing.T, m map[string]any, k string) int {
	t.Helper()
	v, ok := m[k].(float64)
	if !ok {
		t.Fatalf("%s in %v", k, m)
	}
	return int(v)
}

func TestArchiveActions(t *testing.T) {
	a := newArchiveEnv(t, "Actions")
	e, h, br := a.e, a.h, a.br

	t.Run("archive_file", func(t *testing.T) {
		id := a.big(a.proj)
		c := h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 1 || cnt(t, c, "bytes") != 204800 {
			t.Fatalf("count: %v", c)
		}
		if s := a.state(h, id); s != "archiving" {
			t.Fatalf("state %q", s)
		}
		// (the database clock can run ahead of this process: age the mark)
		e.exec(`UPDATE object_tiers SET set_at = now() - interval '1 hour' WHERE object_key = $1`, e.objectKey(id))
		if _, err := e.svc.SyncTiers(e.ctx); err != nil {
			t.Fatal(err)
		}
		if s := a.state(h, id); s != "archived" {
			t.Fatalf("after sync %q", s)
		}
		h.ok("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		h.errOf(422, "invalid", "POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "cold"})
		ed := a.area("archive editor", "editor", func(f string) { id = a.big(f) })
		_ = ed
		br.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
	})

	t.Run("archive_folder", func(t *testing.T) {
		f := h.mkdir(a.proj, "folder")
		sub := h.mkdir(f, "sub")
		var ids []string
		for i := 0; i < 3; i++ {
			ids = append(ids, a.big(f))
		}
		subFile := a.big(sub)
		small := a.file(f, 10<<10)
		trashed := a.big(f)
		trashedKey, smallKey := e.objectKey(trashed), e.objectKey(small)
		h.ok("DELETE", "/api/v1/nodes/"+trashed, nil)
		c := h.ok("POST", "/api/v1/nodes/"+f+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 4 || cnt(t, c, "bytes") != 4*204800 {
			t.Fatalf("count: %v", c)
		}
		for _, k := range []string{trashedKey, smallKey} {
			if a.row(k).found {
				t.Fatalf("row for %s", k)
			}
		}
		for _, id := range append(ids, subFile) {
			if !a.row(e.objectKey(id)).found {
				t.Fatalf("no row for %s", id)
			}
		}
	})

	t.Run("deep_now", func(t *testing.T) {
		id := a.big(a.proj)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
	})

	t.Run("raise_not_lower", func(t *testing.T) {
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		if err := e.pool.QueryRow(e.ctx, `UPDATE object_tiers SET confirmed_class = 'GLACIER_IR', confirmed_at = now(), settled = true WHERE object_key = $1 RETURNING object_key`, key).Scan(&key); err != nil {
			t.Fatal(err)
		}
		c := h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		if cnt(t, c, "files") != 1 || a.row(key).tier != "deep" {
			t.Fatalf("raise: %v %v", c, a.row(key))
		}
		var settled bool
		var confirmedAt *time.Time
		e.pool.QueryRow(e.ctx, `SELECT settled, confirmed_at FROM object_tiers WHERE object_key = $1`, key).Scan(&settled, &confirmedAt)
		if settled || confirmedAt != nil {
			t.Fatalf("a raise must reset sync: settled %v confirmed %v", settled, confirmedAt)
		}
		c = h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 0 || a.row(key).tier != "deep" {
			t.Fatalf("lowered: %v %v", c, a.row(key))
		}
		// deep first, then archive.
		id2 := a.big(a.proj)
		h.ok("POST", "/api/v1/nodes/"+id2+"/archive", map[string]any{"tier": "deep"})
		c = h.ok("POST", "/api/v1/nodes/"+id2+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 0 || a.row(e.objectKey(id2)).tier != "deep" {
			t.Fatalf("deep then archive: %v", c)
		}
	})

	t.Run("summary", func(t *testing.T) {
		folder := a.area("summary area", "manager", func(f string) {
			a.big(f)
			arch, deep, restoring, restored := a.big(f), a.big(f), a.big(f), a.big(f)
			a.file(f, 10<<10)
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(arch))
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'deep', 'policy')`, e.objectKey(deep))
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason, restore_status) VALUES ($1, 'deep', 'policy', 'requested')`, e.objectKey(restoring))
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason, restore_status, restore_expires_at) VALUES ($1, 'deep', 'policy', 'ready', now() + interval '1 day')`, e.objectKey(restored))
		})
		s := br.ok("GET", "/api/v1/nodes/"+folder+"/archive", nil)
		want := map[string][2]int{"standard": {2, 204800 + 10<<10}, "archive": {1, 204800}, "deep": {1, 204800}, "restoring": {1, 204800}, "restored": {1, 204800}}
		for k, w := range want {
			m := s[k].(map[string]any)
			if cnt(t, m, "files") != w[0] || cnt(t, m, "bytes") != w[1] {
				t.Fatalf("%s: %v, want %v (%v)", k, m, w, s)
			}
		}
		// Folder numbers preview a restore, so they need the folder actions' right.
		vf := a.area("summary viewer", "viewer", func(f string) { a.big(f) })
		br.errOf(403, "forbidden", "GET", "/api/v1/nodes/"+vf+"/archive", nil)
		// A single file counts its versions.
		f := a.big(a.proj)
		s = h.ok("GET", "/api/v1/nodes/"+f+"/archive", nil)
		if cnt(t, s["standard"].(map[string]any), "files") != 1 {
			t.Fatalf("file summary: %v", s)
		}
	})

	t.Run("events", func(t *testing.T) {
		id := a.big(a.proj)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		if n := a.eventCount("archive.set", id); n != 1 {
			t.Fatalf("%d archive.set events", n)
		}
		var data map[string]any
		var raw []byte
		if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'archive.set' AND node_id = $1`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal(raw, &data)
		if data["tier"] != "deep" || data["files"] != float64(1) || data["bytes"] != float64(204800) || data["name"] == nil {
			t.Fatalf("data: %v", data)
		}
		seen := func(items []map[string]any) bool {
			for _, it := range items {
				if it["type"] == "archive.set" {
					return true
				}
			}
			return false
		}
		if !seen(list(h.ok("GET", "/api/v1/nodes/"+id+"/activity", nil)["items"])) {
			t.Fatal("not in the node's activity")
		}
		if !seen(list(h.ok("GET", "/api/v1/admin/events?type=archive.set&node_id="+id, nil)["items"])) {
			t.Fatal("not in /admin/events")
		}
	})

	t.Run("off", func(t *testing.T) {
		id := a.big(a.proj)
		e.archiveOff(t)
		for _, c := range [][2]string{{"GET", ""}, {"POST", ""}, {"POST", "/restore"}, {"DELETE", ""}} {
			var body any
			if c[0] == "POST" && c[1] == "" {
				body = map[string]any{"tier": "archive"}
			} else if c[0] == "POST" {
				body = map[string]any{}
			}
			h.errOf(501, "not_configured", c[0], "/api/v1/nodes/"+id+"/archive"+c[1], body)
		}
	})
}

func TestArchiveRestore(t *testing.T) {
	a := newArchiveEnv(t, "Restore")
	e, h, br := a.e, a.h, a.br
	reset := func(restore, transition time.Duration) {
		e.tiering.RestoreAfter, e.tiering.TransitionAfter = restore, transition
		t.Cleanup(func() { e.tiering.RestoreAfter, e.tiering.TransitionAfter = 0, 0 })
	}
	advance := func() int {
		t.Helper()
		n, err := e.svc.AdvanceRestores(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	backdate := func(key string) {
		e.exec(`UPDATE object_tiers SET restore_requested_at = now() - interval '2 hours' WHERE object_key = $1`, key)
	}
	content := func(c *client, id string) int {
		code, _, _ := c.do("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		return code
	}

	t.Run("file_by_reader", func(t *testing.T) {
		reset(time.Hour, 0)
		var id string
		area := a.area("reader area", "viewer", func(f string) { id = a.big(f) })
		_ = area
		a.deepOld(id)
		key := e.objectKey(id)
		c := br.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		if cnt(t, c, "files") != 1 || a.state(br, id) != "restoring" {
			t.Fatalf("request: %v %s", c, a.state(br, id))
		}
		if advance(); a.state(br, id) != "restoring" {
			t.Fatalf("early: %s", a.state(br, id))
		}
		backdate(key)
		advance()
		if a.state(br, id) != "restored" {
			t.Fatalf("ready: %s", a.state(br, id))
		}
		r := a.row(key)
		want := r.requestedAt.Add(time.Hour + 7*24*time.Hour)
		if d := r.expiresAt.Sub(want); d < -time.Second || d > time.Second {
			t.Fatalf("expires %v, want %v", r.expiresAt, want)
		}
		if content(br, id) != 200 {
			t.Fatal("restored file not readable")
		}
	})

	t.Run("defaults_and_bounds", func(t *testing.T) {
		reset(time.Hour, 0)
		id := a.big(a.proj)
		a.deepOld(id)
		for _, body := range []map[string]any{{"days": 0}, {"days": 31}, {"speed": "fast"}} {
			h.errOf(422, "invalid", "POST", "/api/v1/nodes/"+id+"/archive/restore", body)
		}
		if a.row(e.objectKey(id)).status != nil {
			t.Fatal("a refused request wrote the row")
		}
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		r := a.row(e.objectKey(id))
		if r.days == nil || *r.days != 7 || r.speed == nil || *r.speed != "standard" {
			t.Fatalf("defaults: %+v", r)
		}
		id2 := a.big(a.proj)
		a.deepOld(id2)
		h.ok("POST", "/api/v1/nodes/"+id2+"/archive/restore", map[string]any{"days": 30, "speed": "bulk"})
		r = a.row(e.objectKey(id2))
		if *r.days != 30 || *r.speed != "bulk" {
			t.Fatalf("bulk: %+v", r)
		}
		// Asking again changes nothing and counts nothing.
		c := h.ok("POST", "/api/v1/nodes/"+id2+"/archive/restore", map[string]any{"days": 2})
		if cnt(t, c, "files") != 0 || *a.row(e.objectKey(id2)).days != 30 {
			t.Fatalf("again: %v", c)
		}
	})

	t.Run("not_deep", func(t *testing.T) {
		id := a.big(a.proj)
		h.errOf(422, "invalid", "POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(id))
		msg := h.errOf(422, "invalid", "POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		if !strings.Contains(msg, "only files in deep archive need restoring") {
			t.Fatalf("message: %s", msg)
		}
	})

	t.Run("folder_needs_manager", func(t *testing.T) {
		reset(time.Hour, 0)
		var inside []string
		area := a.area("folder rights", "editor", func(f string) {
			for i := 0; i < 3; i++ {
				id := a.big(f)
				a.deepOld(id)
				inside = append(inside, id)
			}
		})
		e.exec(`UPDATE object_tiers SET restore_status = 'requested', restore_requested_at = now() WHERE object_key = $1`, e.objectKey(inside[0]))
		br.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+area+"/archive/restore", map[string]any{})
		// Managers: give member2 the manager role on a second area.
		var deeper []string
		mgr := a.area("folder rights mgr", "manager", func(f string) {
			sub := h.mkdir(f, "sub")
			for _, p := range []string{f, sub, sub} {
				id := a.big(p)
				a.deepOld(id)
				deeper = append(deeper, id)
			}
		})
		e.exec(`UPDATE object_tiers SET restore_status = 'ready', restore_expires_at = now() + interval '1 day' WHERE object_key = $1`, e.objectKey(deeper[2]))
		c := br.ok("POST", "/api/v1/nodes/"+mgr+"/archive/restore", map[string]any{})
		if cnt(t, c, "files") != 2 {
			t.Fatalf("manager restore: %v", c)
		}
		for _, id := range deeper[:2] {
			if s := a.state(br, id); s != "restoring" {
				t.Fatalf("state %s", s)
			}
		}
		if a.eventCount("archive.restore_requested", mgr) != 1 {
			t.Fatal("no archive.restore_requested event")
		}
	})

	t.Run("link_cannot", func(t *testing.T) {
		f := h.mkdir(a.proj, "linked")
		id := a.big(f)
		a.deepOld(id)
		l := h.expect(201, "POST", "/api/v1/nodes/"+f+"/links", map[string]any{"mode": "view"})
		code, b, _ := e.anon().do("POST", linkBase(l)+"/archive/restore", map[string]any{})
		if code != 404 && code != 405 {
			t.Fatalf("link restore: %d %s", code, b)
		}
		if a.row(e.objectKey(id)).status != nil {
			t.Fatal("a link requested a restore")
		}
	})

	t.Run("not_moved_yet", func(t *testing.T) {
		reset(0, time.Hour)
		id := a.big(a.proj)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		c := h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		if cnt(t, c, "files") != 1 {
			t.Fatalf("count: %v", c)
		}
		// Storage never moved it: readable at once, untagged, and the row is
		// only a watch now (in case storage moves it anyway), shown as nothing.
		if !a.row(e.objectKey(id)).found || a.watch(e.objectKey(id)) == nil || a.state(h, id) != "" {
			t.Fatal("not a watch row for a file storage never moved")
		}
		if content(h, id) != 200 {
			t.Fatal("not readable")
		}
		if r := e.readAt(id); r == nil || time.Since(*r) > time.Minute {
			t.Fatalf("read_at %v", r)
		}
	})

	t.Run("not_moved_from_archive", func(t *testing.T) {
		reset(0, time.Hour)
		id := a.big(a.proj)
		key := e.objectKey(id)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at, settled) VALUES ($1, 'archive', 'policy', 'GLACIER_IR', now(), true)`, key)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		// Still in GLACIER_IR with the deep tag: readable now, never lowered;
		// untagged and watched, shown where storage has it.
		r := a.row(key)
		if !r.found || r.tier != "deep" || r.status != nil || r.expiresAt != nil || a.watch(key) == nil {
			t.Fatalf("row: %+v", r)
		}
		var class string
		e.pool.QueryRow(e.ctx, `SELECT confirmed_class FROM object_tiers WHERE object_key = $1`, key).Scan(&class)
		if class != "GLACIER_IR" || a.state(h, id) != "archived" {
			t.Fatalf("class %q state %q", class, a.state(h, id))
		}
		if content(h, id) != 200 {
			t.Fatal("not readable")
		}
	})

	t.Run("event_once", func(t *testing.T) {
		reset(time.Hour, 0)
		f := h.mkdir(a.proj, "watched")
		id := a.big(f)
		a.deepOld(id)
		key := e.objectKey(id)
		got := make(chan []byte, 10)
		recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got <- b
		}))
		defer recv.Close()
		h.expect(201, "POST", "/api/v1/nodes/"+f+"/webhooks", map[string]any{"url": recv.URL, "event_types": []string{"archive.restored"}})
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
		br.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		backdate(key)

		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = e.svc.AdvanceRestores(e.ctx)
			}(i)
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("a replica failed: %v", err)
			}
		}
		if n := a.eventCount("archive.restored", id); n != 1 {
			t.Fatalf("%d archive.restored events", n)
		}
		// The runner (webhook delivery) starts only now, so its own chore pass
		// cannot hold the lock while the calls above race, and it stops with
		// the subtest so it never overlaps the next one.
		rctx, stop := context.WithCancel(e.ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); e.runner.Run(rctx) }()
		defer func() { stop(); <-stopped }()
		var raw []byte
		var actorKind string
		var routine bool
		e.pool.QueryRow(e.ctx, `SELECT data, actor_kind, routine FROM events WHERE type = 'archive.restored' AND node_id = $1`, id).Scan(&raw, &actorKind, &routine)
		var data map[string]any
		_ = json.Unmarshal(raw, &data)
		if data["requested_by"] != br.user["id"] || data["restore_expires_at"] == nil || data["name"] == nil || actorKind != "system" || routine {
			t.Fatalf("event: %s %s %v", raw, actorKind, routine)
		}
		var changes []map[string]any
		deadline := time.After(3 * time.Second)
	read:
		for {
			select {
			case l := <-lines:
				if strings.HasPrefix(l, "data: ") && strings.Contains(l, `"archive.restored"`) {
					var c map[string]any
					_ = json.Unmarshal([]byte(strings.TrimPrefix(l, "data: ")), &c)
					changes = append(changes, c)
				}
			case <-deadline:
				break read
			}
		}
		if len(changes) != 1 || changes[0]["for"] != br.user["id"] || changes[0]["node_id"] != id {
			t.Fatalf("stream changes: %v", changes)
		}
		select {
		case b := <-got:
			if !strings.Contains(string(b), "archive.restored") {
				t.Fatalf("webhook: %s", b)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("webhook never delivered")
		}
	})

	t.Run("expiry", func(t *testing.T) {
		reset(time.Hour, 0)
		id := a.big(a.proj)
		a.deepOld(id)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		backdate(key)
		advance()
		if content(h, id) != 200 {
			t.Fatal("restored file not readable")
		}
		e.exec(`UPDATE object_tiers SET restore_expires_at = now() - interval '1 minute' WHERE object_key = $1`, key)
		advance()
		if s := a.state(h, id); s != "archived" {
			t.Fatalf("state after expiry %q", s)
		}
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content") // restore_status is null
		r := a.row(key)
		if r.status != nil || r.requestedAt != nil || r.expiresAt != nil || r.days != nil || r.speed != nil {
			t.Fatalf("restore fields kept: %+v", r)
		}
		c := h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		if cnt(t, c, "files") != 1 || a.state(h, id) != "restoring" {
			t.Fatalf("again: %v %s", c, a.state(h, id))
		}
	})

	t.Run("object_gone", func(t *testing.T) {
		reset(time.Hour, 0)
		f := h.mkdir(a.proj, "gone")
		gone, keep := a.big(f), a.big(f)
		a.deepOld(gone)
		a.deepOld(keep)
		goneKey, keepKey := e.objectKey(gone), e.objectKey(keep)
		h.ok("POST", "/api/v1/nodes/"+f+"/archive/restore", map[string]any{})
		backdate(goneKey)
		backdate(keepKey)
		old := e.svc.Tiering
		e.svc.Tiering = flakyTiering{Tiering: old, gone: goneKey}
		t.Cleanup(func() { e.svc.Tiering = old })
		if n := advance(); n != 2 {
			t.Fatalf("handled %d", n)
		}
		if a.row(goneKey).found {
			t.Fatal("row for a missing object kept")
		}
		if r := a.row(keepKey); r.status == nil || *r.status != "ready" {
			t.Fatalf("other row: %+v", r)
		}
	})

	t.Run("folder_current_only", func(t *testing.T) {
		reset(time.Hour, 0)
		f := h.mkdir(a.proj, "current only")
		id := h.upload(f, "two.bin", "application/octet-stream", randomBytes(200<<10))["id"].(string)
		oldKey := e.objectKey(id)
		h.uploadOver(f, "two.bin", "application/octet-stream", randomBytes(200<<10))
		newKey := e.objectKey(id)
		for _, k := range []string{oldKey, newKey} {
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled)
				VALUES ($1, 'deep', 'policy', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true)`, k)
		}
		s := h.ok("GET", "/api/v1/nodes/"+f+"/archive", nil)
		if cnt(t, s["deep"].(map[string]any), "files") != 1 {
			t.Fatalf("summary counts old versions: %v", s)
		}
		c := h.ok("POST", "/api/v1/nodes/"+f+"/archive/restore", map[string]any{})
		if cnt(t, c, "files") != 1 {
			t.Fatalf("count: %v", c)
		}
		if r := a.row(newKey); r.status == nil || *r.status != "requested" {
			t.Fatalf("current version: %+v", r)
		}
		if r := a.row(oldKey); r.status != nil {
			t.Fatalf("old version restored by a folder restore: %+v", r)
		}
	})

	t.Run("shared_object_counted_once", func(t *testing.T) {
		f := h.mkdir(a.proj, "shared")
		id := h.upload(f, "s.bin", "application/octet-stream", randomBytes(200<<10))["id"].(string)
		h.uploadOver(f, "s.bin", "application/octet-stream", randomBytes(200<<10))
		cur := e.objectKey(id)
		e.exec(`UPDATE versions SET object_key = $2 WHERE node_id = $1`, id, cur)
		c := h.ok("POST", "/api/v1/nodes/"+f+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 1 || cnt(t, c, "bytes") != 204800 {
			t.Fatalf("archive now: %v", c)
		}
		c = h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		if cnt(t, c, "files") != 1 {
			t.Fatalf("file archive now: %v", c)
		}
		s := h.ok("GET", "/api/v1/nodes/"+id+"/archive", nil)
		if cnt(t, s["deep"].(map[string]any), "files") != 1 {
			t.Fatalf("summary: %v", s)
		}
	})

	t.Run("version", func(t *testing.T) {
		reset(time.Hour, 0)
		f := h.mkdir(a.proj, "versions")
		first := h.upload(f, "v.bin", "application/octet-stream", randomBytes(200<<10))
		id := first["id"].(string)
		oldKey := e.objectKey(id)
		h.uploadOver(f, "v.bin", "application/octet-stream", randomBytes(200<<10))
		newKey := e.objectKey(id)
		for _, k := range []string{oldKey, newKey} {
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled)
				VALUES ($1, 'deep', 'policy', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true)`, k)
		}
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{"version": "1"})
		if r := a.row(oldKey); r.status == nil || *r.status != "requested" {
			t.Fatalf("old version: %+v", r)
		}
		if r := a.row(newKey); r.status != nil {
			t.Fatalf("current version restored too: %+v", r)
		}
	})
}

func TestArchiveMoveBack(t *testing.T) {
	a := newArchiveEnv(t, "Move back")
	e, h, br := a.e, a.h, a.br
	var _ blob.Tiering = e.tiering

	t.Run("from_archive", func(t *testing.T) {
		e.siteArchiveDays(30, 0) // so the ArchiveDue below would take a 40-day-old file
		f := h.mkdir(a.proj, "old")
		id := a.big(f)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		e.svc.SyncTiers(e.ctx)
		e.exec(`UPDATE versions SET ready_at = now() - interval '40 days' WHERE node_id = $1`, id)
		e.exec(`UPDATE nodes SET created_at = now() - interval '40 days' WHERE id = $1`, id)
		n := h.ok("DELETE", "/api/v1/nodes/"+id+"/archive", nil)
		if n["archive"] != nil && n["id"] == nil {
			t.Fatalf("node: %v", n)
		}
		if a.row(key).found || a.state(h, id) != "" {
			t.Fatal("still archived")
		}
		if r := e.readAt(id); r == nil || time.Since(*r) > time.Minute {
			t.Fatalf("read_at %v", r)
		}
		if _, err := e.svc.ArchiveDue(e.ctx); err != nil {
			t.Fatal(err)
		}
		if a.row(key).found {
			t.Fatal("re-marked straight away")
		}
	})

	t.Run("from_deep_needs_restore", func(t *testing.T) {
		id := a.big(a.proj)
		a.deepOld(id)
		m := h.errOf(409, "archived", "DELETE", "/api/v1/nodes/"+id+"/archive", nil)
		if !strings.Contains(m, "deep archive") {
			t.Fatalf("message: %s", m)
		}
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		// (the database clock can run ahead of this process: age the request)
		e.exec(`UPDATE object_tiers SET restore_requested_at = now() - interval '1 hour' WHERE object_key = $1`, e.objectKey(id))
		if _, err := e.svc.AdvanceRestores(e.ctx); err != nil {
			t.Fatal(err)
		}
		if a.state(h, id) != "restored" {
			t.Fatalf("state %q", a.state(h, id))
		}
		h.ok("DELETE", "/api/v1/nodes/"+id+"/archive", nil)
		if a.row(e.objectKey(id)).found {
			t.Fatal("row kept")
		}
	})

	t.Run("survives_dropped_request", func(t *testing.T) {
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		ctx, cancel := context.WithCancel(e.ctx)
		defer cancel()
		old := e.svc.Tiering
		e.svc.Tiering = cancelingTiering{Tiering: old, cancel: cancel}
		defer func() { e.svc.Tiering = old }()
		u, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.MoveToStandard(ctx, core.Actor{User: u, Channel: "web"}, uuid.MustParse(id), ""); err != nil && ctx.Err() == nil {
			t.Fatal(err)
		}
		if ctx.Err() == nil {
			t.Fatal("test double did not cancel")
		}
		if a.row(key).found {
			t.Fatal("row kept after the copy")
		}
		if r := e.readAt(id); r == nil || time.Since(*r) > time.Minute {
			t.Fatalf("read_at %v", r)
		}
	})

	t.Run("folder", func(t *testing.T) {
		f := h.mkdir(a.proj, "folder")
		h.errOf(422, "invalid", "DELETE", "/api/v1/nodes/"+f+"/archive", nil)
	})

	t.Run("standard_file", func(t *testing.T) {
		id := a.big(a.proj)
		h.errOf(422, "invalid", "DELETE", "/api/v1/nodes/"+id+"/archive", nil)
	})

	t.Run("rights", func(t *testing.T) {
		var id string
		a.area("move rights", "editor", func(f string) {
			id = a.big(f)
			e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(id))
		})
		br.errOf(403, "forbidden", "DELETE", "/api/v1/nodes/"+id+"/archive", nil)
	})

	t.Run("event", func(t *testing.T) {
		id := a.big(a.proj)
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason) VALUES ($1, 'archive', 'policy')`, e.objectKey(id))
		h.ok("DELETE", "/api/v1/nodes/"+id+"/archive", nil)
		var raw []byte
		if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'archive.cleared' AND node_id = $1`, id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		_ = json.Unmarshal(raw, &d)
		if d["tier"] != "archive" || d["name"] == nil {
			t.Fatalf("data: %s", raw)
		}
	})

	t.Run("purge_cleans_rows", func(t *testing.T) {
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		if !a.row(key).found {
			t.Fatal("no row")
		}
		h.ok("DELETE", "/api/v1/nodes/"+id, nil)
		h.expect(204, "DELETE", "/api/v1/trash/"+id, nil)
		if a.row(key).found {
			t.Fatal("row survived the purge")
		}
	})
}

// cancelingTiering cancels the request once the storage copy is done.
type cancelingTiering struct {
	blob.Tiering
	cancel context.CancelFunc
}

func (c cancelingTiering) ToStandard(ctx context.Context, key string) error {
	err := c.Tiering.ToStandard(ctx, key)
	c.cancel()
	return err
}
