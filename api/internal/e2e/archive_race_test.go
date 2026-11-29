package e2e

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// raceTiering is scriptTiering with a hook at the moment a storage call is in
// flight, to interleave the sync chore with a move back to Standard. As on S3,
// ToStandard takes the tag off.
type raceTiering struct {
	*scriptTiering
	onMark, onToStandard func()
}

// State fails as a real call would once its context is done.
func (r *raceTiering) State(ctx context.Context, key string, m blob.Mark) (blob.ObjectState, error) {
	if err := ctx.Err(); err != nil {
		return blob.ObjectState{}, err
	}
	return r.scriptTiering.State(ctx, key, m)
}

func (r *raceTiering) Mark(ctx context.Context, key, tier string) error {
	if f := r.onMark; f != nil {
		r.onMark = nil
		f()
	}
	return r.scriptTiering.Mark(ctx, key, tier)
}

func (r *raceTiering) ToStandard(_ context.Context, key string) error {
	r.mu.Lock()
	delete(r.marked, key)
	r.mu.Unlock()
	if f := r.onToStandard; f != nil {
		r.onToStandard = nil
		f()
	}
	return nil
}

func (r *raceTiering) tagged(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.marked[key]
	return ok
}

// TestArchiveSyncRaces: the sync chore and a move back to Standard working on
// the same object never leave a tier tag on an object the drive has no row
// for, and a move back never forgets a mark made while it ran.
func TestArchiveSyncRaces(t *testing.T) {
	a := newArchiveEnv(t, "Races")
	e, h := a.e, a.h
	u, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	use := func(t *testing.T) *raceTiering {
		rt := &raceTiering{scriptTiering: newScriptTiering()}
		old := e.svc.Tiering
		e.svc.Tiering = rt
		t.Cleanup(func() { e.svc.Tiering = old })
		return rt
	}
	archived := func() (id, key string) {
		id = a.big(a.proj)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		return id, e.objectKey(id)
	}
	moveBack := func(t *testing.T, id string) {
		t.Helper()
		if _, err := e.svc.MoveToStandard(e.ctx, core.Actor{User: u, Channel: "web"}, uuid.MustParse(id), ""); err != nil {
			t.Fatal(err)
		}
	}
	sync := func(t *testing.T) {
		t.Helper()
		if _, err := e.svc.SyncTiers(e.ctx); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("moved_back_while_sync_tags", func(t *testing.T) {
		rt := use(t)
		id, key := archived()
		// The chore has read the row and is about to tag; the move back
		// finishes first.
		rt.onMark = func() { moveBack(t, id) }
		sync(t)
		if a.row(key).found {
			t.Fatal("row kept after the move back")
		}
		if rt.tagged(key) {
			t.Fatal("object left tagged with no row: lifecycle would move a file the drive believes is in Standard")
		}
	})

	t.Run("moved_back_then_sync_run_out_of_time", func(t *testing.T) {
		rt := use(t)
		id, key := archived()
		// The chore is about to tag; the move back finishes first, and the
		// run's deadline passes before the chore can look at the row again.
		ctx, cancel := context.WithCancel(e.ctx)
		defer cancel()
		rt.onMark = func() { moveBack(t, id); cancel() }
		_, _ = e.svc.SyncTiers(ctx)
		if a.row(key).found {
			t.Fatal("row kept after the move back")
		}
		if rt.tagged(key) {
			t.Fatal("object left tagged with no row after the run was cut short")
		}
	})

	t.Run("sync_tags_while_moving_back", func(t *testing.T) {
		rt := use(t)
		id, key := archived()
		// Storage has untagged and copied; the chore tags and confirms before
		// the move back drops the row.
		rt.onToStandard = func() { sync(t) }
		moveBack(t, id)
		if a.row(key).found {
			t.Fatal("row kept after the move back")
		}
		if rt.tagged(key) {
			t.Fatal("object left tagged with no row")
		}
	})

	t.Run("raised_while_moving_back", func(t *testing.T) {
		rt := use(t)
		id, key := archived()
		rt.onToStandard = func() {
			h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		}
		moveBack(t, id)
		var tier string
		_ = e.pool.QueryRow(e.ctx, `SELECT tier FROM object_tiers WHERE object_key = $1`, key).Scan(&tier)
		if tier != "deep" {
			t.Fatalf("tier %q: the move back forgot a deep archive asked for while it ran", tier)
		}
		sync(t)
		if !rt.tagged(key) {
			t.Fatal("the raised row was not tagged again")
		}
	})

	t.Run("lost_tag_is_put_back", func(t *testing.T) {
		rt := use(t)
		_, key := archived()
		sync(t) // tagged and seen; storage has not moved it yet
		if !rt.tagged(key) {
			t.Fatal("not tagged")
		}
		rt.mu.Lock()
		delete(rt.marked, key)
		rt.mu.Unlock()
		e.exec(`UPDATE object_tiers SET attempted_at = now() - interval '1 day' WHERE object_key = $1`, key)
		sync(t)
		if !rt.tagged(key) {
			t.Fatal("a row waiting for storage to move it lost its tag and was not tagged again")
		}
	})
}

// TestArchiveRestoreManagersOnly: with DRIVE_ARCHIVE_RESTORE_BY=managers a
// reader can no longer restore a file from deep archive; a manager still can.
func TestArchiveRestoreManagersOnly(t *testing.T) {
	a := newArchiveEnv(t, "RestoreBy")
	e, h, br := a.e, a.h, a.br
	var id string
	a.area("readers", "viewer", func(f string) { id = a.big(f) })
	a.deepOld(id)
	e.svc.ArchiveRestoreManagers = true
	t.Cleanup(func() { e.svc.ArchiveRestoreManagers = false })
	if code, _, _ := br.do("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{}); code != 403 {
		t.Fatalf("reader restore: %d, want 403", code)
	}
	if st := a.state(h, id); st != "archived" {
		t.Fatalf("state after the refused request: %s", st)
	}
	h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
	if st := a.state(h, id); st != "restoring" && st != "restored" {
		t.Fatalf("manager restore: %s", st)
	}
}
