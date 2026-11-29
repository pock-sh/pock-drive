package e2e

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// scriptTiering is storage the test scripts: State reports the class set
// per key (STANDARD otherwise), Restore refuses objects not in deep archive
// the way S3 does, and the calls are recorded.
type scriptTiering struct {
	mu       sync.Mutex
	class    map[string]string
	unmarked map[string]int
	marked   map[string]string
}

func newScriptTiering() *scriptTiering {
	return &scriptTiering{class: map[string]string{}, unmarked: map[string]int{}, marked: map[string]string{}}
}

func (s *scriptTiering) set(key, class string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.class[key] = class
}

func (s *scriptTiering) unmarks(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unmarked[key]
}

func (s *scriptTiering) Mark(_ context.Context, key, tier string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marked[key] = tier
	return nil
}

func (s *scriptTiering) Unmark(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unmarked[key]++
	delete(s.marked, key)
	return nil
}

func (s *scriptTiering) State(_ context.Context, key string, _ blob.Mark) (blob.ObjectState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.class[key]; c != "" {
		return blob.ObjectState{Class: c}, nil
	}
	return blob.ObjectState{Class: blob.ClassStandard}, nil
}

func (s *scriptTiering) Restore(_ context.Context, key string, _ int, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.class[key] != blob.ClassDeep {
		return blob.ErrNotReadable
	}
	return nil
}

func (s *scriptTiering) ToStandard(context.Context, string) error { return nil }

// TestArchiveStorageTruth: what storage reports has the last word on where an
// object is, and the drive never forgets a mark it cannot prove is moot.
func TestArchiveStorageTruth(t *testing.T) {
	a := newArchiveEnv(t, "Truth")
	e, h := a.e, a.h
	use := func(t *testing.T) *scriptTiering {
		st := newScriptTiering()
		old := e.svc.Tiering
		e.svc.Tiering = st
		t.Cleanup(func() { e.svc.Tiering = old })
		return st
	}
	content := func(id string) int {
		code, _, _ := h.do("GET", "/api/v1/nodes/"+id+"/content?redirect=0", nil)
		return code
	}
	sync := func(t *testing.T) {
		t.Helper()
		if _, err := e.svc.SyncTiers(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	// due makes a row's next re-check due now.
	due := func(key string) {
		e.exec(`UPDATE object_tiers SET attempted_at = now() - interval '1 day' WHERE object_key = $1`, key)
	}
	tierOf := func(key string) (tier, class string, settled bool) {
		_ = e.pool.QueryRow(e.ctx, `SELECT tier, coalesce(confirmed_class, ''), settled FROM object_tiers WHERE object_key = $1`, key).Scan(&tier, &class, &settled)
		return
	}
	shown := func(id string) string {
		n := h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
		ar, _ := n["archive"].(map[string]any)
		if ar == nil {
			return ""
		}
		return ar["tier"].(string) + "/" + ar["state"].(string)
	}
	// untagged requests a restore of a deep file storage holds in Standard:
	// the drive untags it and keeps a watch row.
	untagged := func(t *testing.T, st *scriptTiering) (string, string) {
		t.Helper()
		id := a.big(a.proj)
		a.deepOld(id)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive/restore", map[string]any{})
		w := a.watch(key)
		if w == nil || st.unmarks(key) == 0 {
			t.Fatalf("not untagged and watched: %v %d", w, st.unmarks(key))
		}
		if d := time.Until(*w); d < 47*time.Hour || d > 49*time.Hour {
			t.Fatalf("release_after %v from now, want 48h", d)
		}
		if content(id) != 200 || shown(id) != "" {
			t.Fatalf("watch row: read %d, shown %q", content(id), shown(id))
		}
		return id, key
	}

	t.Run("untagged_then_moved_to_deep", func(t *testing.T) {
		st := use(t)
		id, key := untagged(t, st)
		// Re-checked while storage still says Standard: kept, still readable.
		due(key)
		sync(t)
		if a.watch(key) == nil || content(id) != 200 {
			t.Fatal("watch ended early")
		}
		// Lifecycle had chosen it before the tag came off.
		st.set(key, blob.ClassDeep)
		due(key)
		sync(t)
		if tier, class, settled := tierOf(key); tier != "deep" || class != blob.ClassDeep || !settled || a.watch(key) != nil {
			t.Fatalf("row: %s %s %v %v", tier, class, settled, a.watch(key))
		}
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		if got := shown(id); got != "deep/archived" {
			t.Fatalf("shown %q", got)
		}
	})

	t.Run("watch_follows_reported_class", func(t *testing.T) {
		st := use(t)
		id, key := untagged(t, st)
		// No chore yet: the row itself already follows what storage last said.
		e.exec(`UPDATE object_tiers SET confirmed_class = 'DEEP_ARCHIVE' WHERE object_key = $1`, key)
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
	})

	t.Run("untagged_then_released", func(t *testing.T) {
		st := use(t)
		_, key := untagged(t, st)
		e.exec(`UPDATE object_tiers SET release_after = now() - interval '1 minute' WHERE object_key = $1`, key)
		due(key)
		sync(t)
		if a.row(key).found {
			t.Fatal("watch row kept after 48 hours in Standard")
		}
	})

	t.Run("deep_seen_in_archive_class_stays_deep", func(t *testing.T) {
		st := use(t)
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "deep"})
		st.set(key, blob.ClassArchive)
		sync(t)
		if tier, class, settled := tierOf(key); tier != "deep" || class != blob.ClassArchive || settled {
			t.Fatalf("row: %s %s %v", tier, class, settled)
		}
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		if got := shown(id); got != "deep/archiving" {
			t.Fatalf("shown %q", got)
		}
	})

	t.Run("archive_seen_in_deep_becomes_deep", func(t *testing.T) {
		st := use(t)
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		st.set(key, blob.ClassDeep)
		sync(t)
		if tier, class, settled := tierOf(key); tier != "deep" || class != blob.ClassDeep || !settled {
			t.Fatalf("row: %s %s %v", tier, class, settled)
		}
		h.wantArchived("GET", "/api/v1/nodes/"+id+"/content")
		if got := shown(id); got != "deep/archived" {
			t.Fatalf("shown %q", got)
		}
	})

	t.Run("archive_now_over_a_watch", func(t *testing.T) {
		st := use(t)
		id, key := untagged(t, st)
		c := h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		if cnt(t, c, "files") != 1 || a.watch(key) != nil {
			t.Fatalf("archive now over a watch row: %v %v", c, a.watch(key))
		}
		if tier, _, _ := tierOf(key); tier != "archive" {
			t.Fatalf("tier %s", tier)
		}
	})
}

// detachedTiering blocks ToStandard until released, then answers as the
// context it was given says.
type detachedTiering struct {
	blob.Tiering
	started, release chan struct{}
}

func (d detachedTiering) ToStandard(ctx context.Context, key string) error {
	close(d.started)
	select {
	case <-d.release:
	case <-ctx.Done():
	}
	return ctx.Err()
}

// TestArchiveMoveBackDetached: once started, a move back to Standard finishes
// even if the request goes away, within its own deadline.
func TestArchiveMoveBackDetached(t *testing.T) {
	a := newArchiveEnv(t, "Detached")
	e, h := a.e, a.h
	u, err := e.svc.UserByID(e.ctx, uuid.MustParse(h.user["id"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	move := func(t *testing.T, cancelFirst bool) (string, error) {
		id := a.big(a.proj)
		key := e.objectKey(id)
		h.ok("POST", "/api/v1/nodes/"+id+"/archive", map[string]any{"tier": "archive"})
		d := detachedTiering{Tiering: e.svc.Tiering, started: make(chan struct{}), release: make(chan struct{})}
		old := e.svc.Tiering
		e.svc.Tiering = d
		t.Cleanup(func() { e.svc.Tiering = old })
		ctx, cancel := context.WithCancel(e.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := e.svc.MoveToStandard(ctx, core.Actor{User: u, Channel: "web"}, uuid.MustParse(id), "")
			done <- err
		}()
		<-d.started
		if cancelFirst {
			cancel() // the tab closed while the copy runs
			close(d.release)
		} else {
			// Storage answers after a while; the deadline should come first.
			defer time.AfterFunc(2*time.Second, func() { close(d.release) }).Stop()
		}
		return key, <-done
	}

	t.Run("survives_cancel", func(t *testing.T) {
		key, err := move(t, true)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if a.row(key).found {
			t.Fatal("row kept: the copy was cancelled with the request")
		}
	})

	t.Run("own_deadline", func(t *testing.T) {
		e.svc.ArchiveMoveTimeout = 50 * time.Millisecond
		t.Cleanup(func() { e.svc.ArchiveMoveTimeout = 0 })
		key, err := move(t, false)
		if err == nil {
			t.Fatal("no error after the deadline")
		}
		if !a.row(key).found {
			t.Fatal("row dropped though the copy did not finish")
		}
	})
}

// failingTiering fails every call alike, as a bucket the drive may not use.
type failingTiering struct{ calls *atomic.Int32 }

func (f failingTiering) fail() error {
	f.calls.Add(1)
	return &smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"}
}
func (f failingTiering) Mark(context.Context, string, string) error { return f.fail() }
func (f failingTiering) Unmark(context.Context, string) error       { return f.fail() }
func (f failingTiering) State(context.Context, string, blob.Mark) (blob.ObjectState, error) {
	return blob.ObjectState{}, f.fail()
}
func (f failingTiering) Restore(context.Context, string, int, string) error { return f.fail() }
func (f failingTiering) ToStandard(context.Context, string) error           { return f.fail() }

// TestArchiveFailingBucket: a misconfigured bucket stops a chore run after
// failStreak (20) failures of the same code, with one error line.
func TestArchiveFailingBucket(t *testing.T) {
	e := setup(t, "")
	const rows = 60
	run := func(t *testing.T, chore func(context.Context) (int, error), seed string) {
		e.exec(`DELETE FROM object_tiers`)
		e.exec(seed, rows)
		var calls atomic.Int32
		old := e.svc.Tiering
		e.svc.Tiering = failingTiering{calls: &calls}
		t.Cleanup(func() { e.svc.Tiering = old })
		logs := e.captureLog(t)
		if _, err := chore(e.ctx); err != nil {
			t.Fatal(err)
		}
		if n := calls.Load(); n < 20 || n >= rows {
			t.Fatalf("%d storage calls for %d rows: the run did not stop after 20 failures", n, rows)
		}
		var errs []string
		for _, l := range strings.Split(logs(), "\n") {
			if strings.Contains(l, "level=ERROR") {
				errs = append(errs, l)
			}
		}
		if len(errs) != 1 || !strings.Contains(errs[0], "code=AccessDenied") || !strings.Contains(errs[0], "failures=") {
			t.Fatalf("error lines: %q", errs)
		}
		var tried int32
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM object_tiers WHERE attempted_at IS NOT NULL`).Scan(&tried); err != nil || tried < calls.Load() {
			t.Fatalf("rows stamped %d, calls %d (%v)", tried, calls.Load(), err)
		}
	}
	t.Run("sync", func(t *testing.T) {
		run(t, e.svc.SyncTiers, `INSERT INTO object_tiers (object_key, tier, reason)
			SELECT 'objects/fail-' || g, 'archive', 'policy' FROM generate_series(1, $1) g`)
	})
	t.Run("restores", func(t *testing.T) {
		run(t, e.svc.AdvanceRestores, `INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at, settled,
				restore_status, restore_requested_at, restore_days, restore_speed)
			SELECT 'objects/fail-' || g, 'deep', 'policy', 'DEEP_ARCHIVE', now(), true, 'requested', now(), 7, 'standard'
			FROM generate_series(1, $1) g`)
	})
}
