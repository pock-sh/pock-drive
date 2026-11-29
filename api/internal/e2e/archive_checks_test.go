package e2e

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// dyingTiering is raceTiering whose untag fails once dead is set: the cleanup
// an operation would have done had its process not been killed.
type dyingTiering struct {
	*raceTiering
	dead atomic.Bool
}

func (d *dyingTiering) Unmark(ctx context.Context, key string) error {
	if d.dead.Load() {
		return errors.New("killed")
	}
	return d.raceTiering.Unmark(ctx, key)
}

// TestArchiveTagChecks: an operation that dies between tagging an object (or
// deleting its row) and its own cleanup leaves a note, and a later sync run
// takes the stray tag off.
func TestArchiveTagChecks(t *testing.T) {
	a := newArchiveEnv(t, "Checks")
	e, h := a.e, a.h
	u, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	use := func(t *testing.T) *dyingTiering {
		dt := &dyingTiering{raceTiering: &raceTiering{scriptTiering: newScriptTiering()}}
		old := e.svc.Tiering
		e.svc.Tiering = dt
		t.Cleanup(func() { e.svc.Tiering = old })
		return dt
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
	notes := func(key string) (n int) {
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM object_tier_checks WHERE object_key = $1`, key).Scan(&n)
		return
	}
	age := func(key string) {
		e.exec(`UPDATE object_tier_checks SET noted_at = now() - interval '1 day' WHERE object_key = $1`, key)
	}
	// strayAfterSync: the chore tags after a move back finished, then dies
	// before it can take the tag off again.
	strayAfterSync := func(t *testing.T, dt *dyingTiering) (id, key string) {
		t.Helper()
		id, key = archived()
		dt.onMark = func() { moveBack(t, id); dt.dead.Store(true) }
		sync(t)
		dt.dead.Store(false)
		if a.row(key).found || !dt.tagged(key) {
			t.Fatalf("setup: row found %v, tagged %v; want a tag with no row", a.row(key).found, dt.tagged(key))
		}
		if notes(key) != 1 {
			t.Fatalf("notes after the killed run: %d, want 1", notes(key))
		}
		return id, key
	}

	t.Run("clean_runs_leave_no_note", func(t *testing.T) {
		dt := use(t)
		id, key := archived()
		sync(t)
		if !dt.tagged(key) || notes(key) != 0 {
			t.Fatalf("after sync: tagged %v, notes %d", dt.tagged(key), notes(key))
		}
		moveBack(t, id)
		if dt.tagged(key) || notes(key) != 0 {
			t.Fatalf("after the move back: tagged %v, notes %d", dt.tagged(key), notes(key))
		}
	})

	t.Run("sync_killed_after_tagging", func(t *testing.T) {
		dt := use(t)
		_, key := strayAfterSync(t, dt)
		// A fresh note may belong to an operation still running: left alone.
		sync(t)
		if !dt.tagged(key) || notes(key) != 1 {
			t.Fatalf("fresh note: tagged %v, notes %d; want it left alone", dt.tagged(key), notes(key))
		}
		age(key)
		sync(t)
		if dt.tagged(key) {
			t.Fatal("stray tag still on the object after the sweep")
		}
		if notes(key) != 0 {
			t.Fatalf("notes after the sweep: %d", notes(key))
		}
		if a.watch(key) == nil {
			t.Fatal("no watch row: storage moving the object anyway would go unseen")
		}
	})

	t.Run("lifecycle_moved_the_stray_first", func(t *testing.T) {
		dt := use(t)
		id, key := strayAfterSync(t, dt)
		dt.set(key, blob.ClassDeep)
		age(key)
		sync(t)
		var tier string
		var watch bool
		_ = e.pool.QueryRow(e.ctx, `SELECT tier, release_after IS NOT NULL FROM object_tiers WHERE object_key = $1`, key).Scan(&tier, &watch)
		if tier != "deep" || watch {
			t.Fatalf("row tier %q watch %v: the drive does not know the file is in deep archive", tier, watch)
		}
		if st := a.state(h, id); st != "archived" {
			t.Fatalf("state %q, want archived (Restore offered)", st)
		}
	})

	t.Run("move_back_killed_before_last_untag", func(t *testing.T) {
		dt := use(t)
		id, key := archived()
		// Storage has untagged and copied; the chore tags and confirms; the
		// move back deletes the row and dies before its last untag.
		dt.onToStandard = func() { sync(t); dt.dead.Store(true) }
		moveBack(t, id)
		dt.dead.Store(false)
		if a.row(key).found || !dt.tagged(key) || notes(key) != 1 {
			t.Fatalf("setup: row %v tagged %v notes %d", a.row(key).found, dt.tagged(key), notes(key))
		}
		age(key)
		sync(t)
		if dt.tagged(key) || notes(key) != 0 {
			t.Fatalf("after the sweep: tagged %v, notes %d", dt.tagged(key), notes(key))
		}
	})

	t.Run("ordinary_row_keeps_its_tag", func(t *testing.T) {
		dt := use(t)
		_, key := archived()
		sync(t)
		e.exec(`INSERT INTO object_tier_checks (object_key, noted_at) VALUES ($1, now() - interval '1 day')`, key)
		sync(t)
		if !dt.tagged(key) || notes(key) != 0 || !a.row(key).found {
			t.Fatalf("tagged %v notes %d row %v", dt.tagged(key), notes(key), a.row(key).found)
		}
	})
}
