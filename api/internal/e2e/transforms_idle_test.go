package e2e

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pock-sh/pock-drive/api/internal/db"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

type choreQueries struct{ n atomic.Int64 }

func (q *choreQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if sql := strings.ToLower(data.SQL); strings.Contains(sql, "transform_eager") || strings.Contains(sql, "transform_freezes") {
		q.n.Add(1)
	}
	return ctx
}
func (q *choreQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestTransformChoresIdle: with no eager work and no freeze being built,
// the API's transform chores check once and then sleep (they ran 5-6
// queries a second per replica before); NOTIFY wakes them at once.
func TestTransformChoresIdle(t *testing.T) {
	f := transformReadFixture(t)
	counter := new(choreQueries)
	cfg := f.pool.PG().Config()
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := *f.svc
	svc.DB = db.WrapPG(pool)
	ctx, cancel := context.WithCancel(f.ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() { (&core.JobRunner{S: &svc, Worker: "idle-test", IdlePoll: time.Hour}).Run(ctx) })

	// Start-up checks once (and once more after the listener connects);
	// after that, nothing.
	time.Sleep(time.Second)
	settled := counter.n.Load()
	time.Sleep(3 * time.Second)
	if n := counter.n.Load() - settled; n > 0 {
		t.Fatalf("idle transform chores ran %d queries in 3 s", n)
	}

	// A binding that builds on change queues a scan and wakes the chore.
	f.rule["build"] = []string{"on_binding_change"}
	f.setRule()
	waitFor(t, "eager scan picked up", func() bool {
		var left bool
		if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT FROM transform_eager_scans)").Scan(&left); err != nil {
			t.Fatal(err)
		}
		return !left
	})

	// A building freeze wakes the freeze chore (this one fails at once: it
	// has no creator).
	f.exec("INSERT INTO transform_freezes(id,folder_id,state) VALUES(gen_random_uuid(),$1,'building')", f.item)
	waitFor(t, "freeze picked up", func() bool {
		var building bool
		if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT FROM transform_freezes WHERE state='building')").Scan(&building); err != nil {
			t.Fatal(err)
		}
		return !building
	})
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for until := time.Now().Add(5 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal(what + ": not within 5 s")
		}
	}
}

// TestEagerSourceChangesResolved: writes to nodes only note what changed;
// the eager chore resolves the notes into items with the old trigger's
// rules: input files and folders inside an item count, other files don't,
// trash and restore count, and a shortcut counts where it is when its target
// changes.
func TestEagerSourceChangesResolved(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["build"] = []string{"on_source_change"}
	f.setRule()
	queued := func(want ...string) {
		t.Helper()
		f.exec("SELECT transform_eager_resolve(100000)")
		var got []string
		rows, err := f.pool.Query(f.ctx, "SELECT item_id::text FROM transform_eager_items ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			got = append(got, id)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("queued %v, want %v", got, want)
		}
		f.exec("DELETE FROM transform_eager_items")
		checkSQL(t, f, "SELECT NOT EXISTS(SELECT FROM transform_eager_changes)")
	}
	other := f.h.mkdir(f.item, "other")
	f.h.upload(other, "x.txt", "text/plain", []byte("not an input"))
	queued()
	f.h.upload(f.src, "b.txt", "text/plain", []byte("input"))
	queued(f.item)
	f.h.ok("DELETE", "/api/v1/nodes/"+f.src, nil)
	queued(f.item)
	f.h.ok("POST", "/api/v1/nodes/"+f.src+"/restore", nil)
	queued(f.item)
	elsewhere := f.h.mkdir(f.h.root(), "Elsewhere")
	f.h.upload(elsewhere, "z.txt", "text/plain", []byte("one"))
	queued()
	target := f.h.ok("GET", "/api/v1/resolve?path=/Elsewhere/z.txt", nil)["id"].(string)
	f.h.expect(201, "POST", "/api/v1/nodes/"+f.src+"/shortcuts", map[string]any{"target_id": target})
	queued(f.item)
	f.h.uploadOver(elsewhere, "z.txt", "text/plain", []byte("two"))
	queued(f.item)
}
