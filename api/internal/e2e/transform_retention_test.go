package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
)

func TestTransformDeletePrefix(t *testing.T) {
	e := setup(t, "")
	for _, stmt := range []string{
		"INSERT INTO transform_objects(sha256,object_key,size) VALUES('foreign','versions/foreign',1)",
		"INSERT INTO transform_object_deletes(sha256,object_key) VALUES('foreign','versions/foreign')",
	} {
		_, err := e.pool.Exec(e.ctx, stmt)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23514" {
			t.Errorf("foreign object key: %v", err)
		}
	}
	// Simulate a damaged queue in this test's disposable database.
	e.exec("ALTER TABLE transform_object_deletes DROP CONSTRAINT IF EXISTS transform_object_deletes_object_key_check")
	key := "versions/" + uuid.NewString()
	if err := e.svc.Blob.PutSmall(e.ctx, key, "text/plain", []byte("source")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.svc.Blob.Delete(e.ctx, key) })
	e.exec("INSERT INTO transform_object_deletes(sha256,object_key) VALUES('test',$1)", key)
	logs := e.captureLog(t)
	if err := e.svc.ReapTransformRuns(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Blob.Size(e.ctx, key); err != nil || !strings.Contains(logs(), "level=ERROR") || !strings.Contains(logs(), key) {
		t.Errorf("foreign blob size error %v, log %s", err, logs())
	}
}

func TestTransformDeleteBackoff(t *testing.T) {
	e := setup(t, "")
	var denied, deleted atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "deny") {
			denied.Add(1)
			w.WriteHeader(403)
			return
		}
		deleted.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	store, err := blob.New(e.ctx, blob.Options{Endpoint: server.URL, Region: "local", Bucket: "test", PathStyle: true, AccessKey: "test", SecretKey: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var stuck float64
	s := &core.Service{DB: e.pool, Blob: store, Log: e.svc.Log, Hooks: core.Hooks{OnTransformStuckDeletes: func(count float64) { stuck = count }}}
	e.exec("INSERT INTO transform_object_deletes(sha256,object_key) VALUES('a','transforms/objects/deny'),('b','transforms/objects/delete')")
	for range 2 {
		if err := s.ReapTransformRuns(e.ctx); err != nil {
			t.Error(err)
		}
	}
	var scheduled bool
	if err := e.pool.QueryRow(e.ctx, "SELECT attempts=1 AND next_attempt_at>now() FROM transform_object_deletes WHERE sha256='a'").Scan(&scheduled); err != nil || !scheduled || denied.Load() != 1 || deleted.Load() != 1 || stuck != 1 {
		t.Fatal(scheduled, err, denied.Load(), deleted.Load(), stuck)
	}
}

func TestTransformRepublishDuringReap(t *testing.T) {
	e := setup(t, "")
	e.exec("INSERT INTO transform_objects(sha256,object_key,size) VALUES('reused','transforms/objects/reused',1)")
	if err := e.svc.ReapTransformRuns(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.exec("UPDATE transform_objects SET unreferenced_since=now()-interval '2 hours'")
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, "INSERT INTO transform_objects(sha256,object_key,size) VALUES('reused','transforms/objects/reused',1) ON CONFLICT DO NOTHING"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(e.ctx, 200*time.Millisecond)
	defer cancel()
	if err := e.svc.ReapTransformRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `INSERT INTO transform_results(key,provider_id,digest,outputs) VALUES('result','test','digest','[{"sha256":"reused"}]')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	var cleared bool
	if err := e.pool.QueryRow(e.ctx, "SELECT unreferenced_since IS NULL FROM transform_objects WHERE sha256='reused'").Scan(&cleared); err != nil || !cleared {
		t.Fatal(cleared, err)
	}
}

func TestGeneratedConcurrentRetentionReads(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	tag := f.read("FIRST")
	a := core.Actor{User: &core.User{ID: uuid.MustParse(f.reader.user["id"].(string)), BaseRole: "member", IsStaff: true}, Channel: "api"}
	n := core.Node{ID: uuid.MustParse(f.ref)}
	cfg := f.pool.PG().Config()
	cfg.MaxConns = 50
	pool, err := pgxpool.NewWithConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := &core.Service{DB: db.WrapPG(pool)}
	// Warm each connection and its prepared statements before measuring
	// steady-state reads of a popular file.
	var held []*pgxpool.Conn
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for range 50 {
		if _, err := svc.EnsureResult(f.ctx, a, n); err != nil {
			t.Fatal(err)
		}
		c, err := pool.Acquire(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	for _, c := range held {
		c.Release()
	}
	held = nil
	f.exec("UPDATE transform_results SET last_read_at=now()-interval '2 hours'")
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "SELECT key FROM transform_results FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	out := make(chan error, 50)
	for range 50 {
		go func() {
			<-start
			ctx, cancel := context.WithTimeout(f.ctx, 200*time.Millisecond)
			defer cancel()
			hit, err := svc.EnsureResult(ctx, a, n)
			if err == nil && hit.ETag() != tag {
				err = fmt.Errorf("wrong ETag %s", hit.ETag())
			}
			out <- err
		}()
	}
	close(start)
	for range 3 {
		if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
			t.Error(err)
		}
	}
	for range 50 {
		if err := <-out; err != nil {
			t.Error(err)
		}
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.read("FIRST")
	var touched time.Time
	if err := f.pool.QueryRow(f.ctx, "SELECT min(last_read_at) FROM transform_results").Scan(&touched); err != nil || time.Since(touched) > time.Minute {
		t.Fatal(touched, err)
	}
	f.read("FIRST")
	var unchanged bool
	if err := f.pool.QueryRow(f.ctx, "SELECT bool_and(last_read_at=$1) FROM transform_results", touched).Scan(&unchanged); err != nil || !unchanged {
		t.Fatal(unchanged, err)
	}
}

func TestTransformRunRedactedInputs(t *testing.T) {
	f := transformReadFixture(t)
	manager := grantTransforms(f.env, f.h, member)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	route := "/api/v1/transforms/runs/" + list(f.h.ok("GET", "/api/v1/transforms/runs", nil)["items"])[0]["id"].(string)
	input := func(c *client) map[string]any {
		detail := c.ok("GET", route, nil)
		return list(list(detail["plan"].(map[string]any)["steps"])[0]["inputs"])[0]
	}
	visible := input(manager)
	if visible["version_id"] == nil || visible["rel"] != "source/a.txt" {
		t.Fatal(visible)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	hidden := input(manager)
	if hidden["version_id"] != nil || hidden["rel"] != "[redacted]" || hidden["name"] != "[redacted]" {
		t.Error(hidden)
	}
	if got := fmt.Sprint(manager.ok("GET", route, nil)); strings.Contains(got, "source/a.txt") {
		t.Error("private path in step metadata")
	}
	if input(f.h)["version_id"] != visible["version_id"] {
		t.Fatal("admin lost run history")
	}
}

func TestTransformCachedStepTiming(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	f.exec("UPDATE transform_step_runs SET cache_hit=true WHERE step_id LIKE '%copy%'")
	var ops, hits []string
	svc := &core.Service{DB: f.pool, Hooks: core.Hooks{OnTransformStepCacheHit: func(provider, op string) { hits = append(hits, provider+"/"+op) }, OnTransformStep: func(_, op, _ string, _ float64) { ops = append(ops, op) }}}
	if _, err := svc.ObserveTransformRuns(f.ctx); err != nil || len(ops) != 1 || ops[0] != "test.upper" || len(hits) != 1 || hits[0] != "test/test.copy" {
		t.Fatal(ops, hits, err)
	}
}
