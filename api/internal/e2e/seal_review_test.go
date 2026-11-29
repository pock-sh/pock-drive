package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func TestSealReview(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	const nodes = "/api/v1/nodes/"
	root := h.root()
	parent := h.mkdir(root, "Library")
	pub := h.mkdir(parent, "Edition")
	route := nodes + pub + "/seal"
	h.ok("POST", route, nil)
	var sealedAt time.Time
	if err := e.pool.QueryRow(e.ctx, "SELECT sealed_at FROM nodes WHERE id=$1", pub).Scan(&sealedAt); err != nil {
		t.Fatal(err)
	}
	device, _ := e.linkDevice(h, "Seal review")
	for _, token := range []string{h.tokenFor("API or MCP", nil), device.bear} {
		if code, _, _ := h.withToken(token).do("DELETE", route, nil); code != 403 {
			t.Errorf("admin bearer unseal returned %d, want 403", code)
			h.ok("POST", route, nil)
		}
	}
	if msg := h.errOf(403, "sealed", "DELETE", nodes+parent, nil); !strings.Contains(msg, "Edition") {
		t.Errorf("trash refusal omitted the blocking folder: %q", msg)
	}
	h.ok("PATCH", nodes+parent, map[string]any{"name": "Published"})
	h.ok("DELETE", route, nil)
	for typ, path := range map[string]string{"folder.sealed": "/Library/Edition", "folder.unsealed": "/Published/Edition"} {
		events := adminEvents(h, typ)
		if len(events) != 1 {
			t.Fatalf("%s count %d, want 1", typ, len(events))
		}
		data, _ := events[0]["data"].(map[string]any)
		if data["name"] != "Edition" || data["path"] != path {
			t.Errorf("%s snapshot: %v", typ, data)
		}
		if typ == "folder.unsealed" {
			stamp, _ := data["sealed_at"].(string)
			at, err := time.Parse(time.RFC3339Nano, stamp)
			if data["sealed_by"] != h.user["id"] || err != nil || !at.Equal(sealedAt) {
				t.Errorf("missing original seal: %v", data)
			}
		}
	}
	if msg := h.errOf(422, "invalid", "POST", nodes+root+"/seal", nil); !strings.Contains(msg, "root") {
		t.Errorf("root refusal: %q", msg)
	}
}

// Hold a move at its actual UPDATE, after it has acquired its seal guards.
// Wait for a database-confirmed blocker before timing a one-byte upload through storage and publication.
func TestSealIndependentUpload(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	common := h.mkdir(h.root(), "Projects")
	a := h.mkdir(common, "A")
	b := h.mkdir(common, "B")
	src := uuid.MustParse(h.mkdir(a, "moving"))
	dst := uuid.MustParse(h.mkdir(a, "destination"))
	user, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	actor := core.Actor{User: user, Channel: "web"}
	e.exec(`CREATE FUNCTION pause_move() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(72901); RETURN NEW; END $$;
		CREATE TRIGGER pause_move BEFORE UPDATE OF parent_id ON nodes FOR EACH ROW EXECUTE FUNCTION pause_move()`)
	for _, name := range []string{"no seals", "sealed sibling"} {
		t.Run(name, func(t *testing.T) {
			if name == "sealed sibling" {
				folder := h.mkdir(common, "Publication")
				h.ok("POST", "/api/v1/nodes/"+folder+"/seal", nil)
				dst = uuid.MustParse(a)
			}
			start := time.Now()
			if _, _, err := e.svc.SaveStream(e.ctx, actor, core.UploadIn{ParentID: uuid.MustParse(b), Name: name + " baseline", Size: 1}, strings.NewReader("x")); err != nil {
				t.Fatal(err)
			}
			baseline := time.Since(start)
			blocker, err := e.pool.Begin(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback(e.ctx)
			pid := int(blocker.Conn().PgConn().PID())
			if _, err := blocker.Exec(e.ctx, "SELECT pg_advisory_xact_lock(72901)"); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := e.svc.Update(e.ctx, actor, src, core.UpdateIn{ParentID: &dst})
				done <- err
			}()
			defer func() {
				_ = blocker.Rollback(e.ctx)
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			waitSealBlockers(t, e, pid, 1)
			ctx, stop := context.WithTimeout(e.ctx, baseline+100*time.Millisecond)
			defer stop()
			start = time.Now()
			if _, _, err := e.svc.SaveStream(ctx, actor, core.UploadIn{ParentID: uuid.MustParse(b), Name: name, Size: 1}, strings.NewReader("x")); err != nil {
				t.Fatalf("independent upload exceeded baseline %v + 100 ms: %v", baseline, err)
			}
			t.Logf("upload baseline %v, during move %v", baseline, time.Since(start))
		})
	}
}

func TestSealPrivateBlocker(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	parent := ch.mkdir(ch.root(), "Library")
	child := h.mkdir(parent, "Secret edition")
	h.ok("PATCH", "/api/v1/nodes/"+child, map[string]any{"restricted": true})
	h.ok("POST", "/api/v1/nodes/"+child+"/seal", nil)
	ch.expect(404, "GET", "/api/v1/nodes/"+child, nil)
	msg := ch.errOf(403, "sealed", "DELETE", "/api/v1/nodes/"+parent, nil)
	if strings.Contains(msg, "Secret edition") || !strings.Contains(msg, "sealed") {
		t.Fatalf("private blocker exposed: %q", msg)
	}
	// Nor anywhere else in the body (sealed_folder is for readers only).
	if _, b, _ := ch.do("DELETE", "/api/v1/nodes/"+parent, nil); strings.Contains(string(b), "Secret edition") ||
		strings.Contains(string(b), child) || strings.Contains(string(b), "sealed_folder") {
		t.Fatalf("private blocker exposed in the body: %s", b)
	}
	// The admin, who can read it, is told which folder it is.
	if _, b, _ := h.do("DELETE", "/api/v1/nodes/"+parent, nil); !strings.Contains(string(b), `"sealed_folder":{"id":"`+child+`","name":"Secret edition"}`) {
		t.Fatalf("a reader isn't told the sealed folder: %s", b)
	}
}

// TestSealRefusalCode: every seal refusal is 403 "sealed"; the sealed folder
// above is named to readers only, never to a guest shared a file inside.
func TestSealRefusalCode(t *testing.T) {
	e := setup(t, "")
	owner, guest := e.as(member), e.as(contractor)
	tower := owner.mkdir(owner.root(), "Avengers Tower")
	vault := owner.mkdir(tower, "Vault")
	inner := owner.mkdir(vault, "Blueprints")
	f := owner.upload(inner, "arc.txt", "text/plain", []byte("reactor"))
	owner.ok("POST", "/api/v1/nodes/"+inner+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "editor"})
	e.as(admin).ok("POST", "/api/v1/nodes/"+vault+"/seal", nil) // sealing is an admin's

	for _, c := range []struct {
		who          *client
		method, path string
		body         any
	}{
		{owner, "PATCH", "/api/v1/nodes/" + f["id"].(string), map[string]any{"name": "arc2.txt"}},
		{owner, "POST", "/api/v1/nodes/" + inner + "/folders", map[string]any{"name": "New"}},
		{guest, "PATCH", "/api/v1/nodes/" + f["id"].(string), map[string]any{"name": "arc2.txt"}},
		{guest, "POST", "/api/v1/nodes/" + inner + "/folders", map[string]any{"name": "New"}},
	} {
		code, b, _ := c.who.do(c.method, c.path, c.body)
		var body struct {
			Error        string
			SealedFolder *struct{ ID, Name string } `json:"sealed_folder"`
		}
		_ = json.Unmarshal(b, &body)
		if code != 403 || body.Error != "sealed" {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, b)
		}
		if c.who == owner && (body.SealedFolder == nil || body.SealedFolder.ID != vault || body.SealedFolder.Name != "Vault") {
			t.Fatalf("owner not told the sealed folder: %s", b)
		}
		if c.who == guest && (strings.Contains(string(b), vault) || strings.Contains(string(b), "Vault") || body.SealedFolder != nil) {
			t.Fatalf("guest told about a folder they can't read: %s", b)
		}
	}
	// A bad name has its own code too.
	if code, b, _ := owner.do("POST", "/api/v1/nodes/"+tower+"/folders", map[string]any{"name": "a/b"}); code != 422 || !strings.Contains(string(b), `"error":"invalid_name"`) {
		t.Fatalf("bad name: %d %s", code, b)
	}
}

func TestSealRechecksLegacyCompletion(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	folder := h.mkdir(h.root(), "Edition")
	file := h.upload(folder, "old", "text/plain", []byte("x"))["id"].(string)
	u, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	// An admitted pre-upgrade completion on a descendant, still invisible
	// when the sealer first inspects ready tickets.
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	var pid int
	if err := tx.QueryRow(e.ctx, "SELECT pg_backend_pid() FROM nodes WHERE id=$1 FOR KEY SHARE", file).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, "UPDATE versions SET immutable_object=false,ready_at=clock_timestamp() WHERE node_id=$1", file); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- e.svc.SetSeal(e.ctx, core.Actor{User: u, Channel: "web"}, uuid.MustParse(folder), true)
	}()
	waitSealBlockers(t, e, pid, 1)
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, core.ErrConflict) {
		t.Fatalf("seal accepted outstanding legacy ticket: %v", err)
	}
	if got := h.ok("GET", "/api/v1/nodes/"+file, nil)["node"].(map[string]any); got["sealed"] == true {
		t.Fatal("failed seal left a gate closed")
	}
}

// A positive pid selects waiters on that backend. A zero pid counts all
// lock waiters in this test's private database.
func waitSealBlockers(t *testing.T, e *env, pid, count int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	for {
		var blocked int
		err := e.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
			AND wait_event_type='Lock' AND ($1::int=0 OR $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSealCommitOrdersWrites(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	root := h.root()
	pub := h.mkdir(root, "Release")
	dir := h.mkdir(pub, "Contents")
	in := uuid.MustParse(h.mkdir(dir, "Moving out"))
	trash := uuid.MustParse(h.mkdir(dir, "Trashed"))
	h.ok("DELETE", "/api/v1/nodes/"+trash.String(), nil)
	outside := uuid.MustParse(h.mkdir(root, "Other"))
	move := uuid.MustParse(h.mkdir(outside.String(), "Moving in"))
	victim := uuid.MustParse(h.mkdir(outside.String(), "Victim"))
	ticket := h.ok("POST", "/api/v1/uploads", map[string]any{"name": "ticket", "parent_id": dir, "size": 1})
	putParts(t, ticket, []byte("x"))
	upload := uuid.MustParse(ticket["upload_id"].(string))
	user, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	a := core.Actor{User: user, Channel: "web"}
	e.exec(`CREATE FUNCTION pause_seal() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(72902); RETURN NEW; END $$;
		CREATE TRIGGER pause_seal BEFORE INSERT ON events FOR EACH ROW WHEN (NEW.type='folder.sealed') EXECUTE FUNCTION pause_seal()`)
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, "SELECT pg_advisory_xact_lock(72902)"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.svc.SetSeal(e.ctx, a, uuid.MustParse(pub), true) }()
	waitSealBlockers(t, e, int(tx.Conn().PgConn().PID()), 1)
	dest := uuid.MustParse(dir)
	ops := map[string]func() error{
		"upload completion": func() error { _, err := e.svc.CompleteUpload(e.ctx, a, upload, nil); return err },
		"move in":           func() error { _, err := e.svc.Update(e.ctx, a, move, core.UpdateIn{ParentID: &dest}); return err },
		"DAV overwrite": func() error {
			dav := a
			dav.Channel = "dav"
			name := "Victim"
			_, err := e.svc.MoveReplacing(e.ctx, dav, in, core.UpdateIn{ParentID: &outside, Name: &name}, victim)
			return err
		},
		"restore": func() error { _, err := e.svc.Restore(e.ctx, a, trash); return err },
	}
	results := map[string]chan error{}
	for name, op := range ops {
		ch := make(chan error, 1)
		results[name] = ch
		go func() { ch <- op() }()
	}
	waitSealBlockers(t, e, 0, len(ops)+1)
	if err := tx.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for name, ch := range results {
		if err := <-ch; !errors.Is(err, core.ErrForbidden) {
			t.Errorf("%s after seal: %v", name, err)
		}
	}
	var intact bool
	if err := e.pool.QueryRow(e.ctx, `SELECT (SELECT status='pending' FROM versions WHERE id=$1)
		AND (SELECT parent_id=$2 FROM nodes WHERE id=$3)
		AND (SELECT trashed_at IS NULL FROM nodes WHERE id=$4)
		AND (SELECT trashed_at IS NOT NULL FROM nodes WHERE id=$5)`, upload, outside, move, victim, trash).Scan(&intact); err != nil || !intact {
		t.Fatalf("sealed race changed a node: %v", err)
	}
}
