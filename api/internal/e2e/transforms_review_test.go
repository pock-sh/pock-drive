package e2e

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGeneratedPrivateFailure(t *testing.T) {
	for _, msg := range []string{"secret source filename", ""} {
		t.Run(fmt.Sprintf("diagnostic_length_%d", len(msg)), func(t *testing.T) {
			f := transformReadFixture(t)
			f.rule["outputs_public"] = true
			f.setRule()
			f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
			stream := streamTransforms(t, f.reader)
			fakeInlineWorker(f.env, func(context.Context, inlineStep) error { return errors.New(msg) })
			for range 2 {
				r := f.reader.expect(502, "GET", f.download, nil)
				if r["step"] != "test.copy" || r["error"] != "Couldn't be generated" {
					t.Errorf("reader failure: %v", r)
				}
			}
			if g := f.state("failed"); g["error"] != "Couldn't be generated" {
				t.Error(g)
			}
			if g := f.h.expect(502, "GET", f.download, nil); g["error"] != msg {
				t.Error(g)
			}
			b, _ := f.dav(f.reader.tokenFor("failure", nil)).expect(502, "GET", "/dav/Library/Item/preview/a.txt", nil, nil)
			if strings.Contains(string(b), "secret") || !strings.Contains(string(b), "Couldn't be generated") {
				t.Errorf("DAV: %s", b)
			}
			timeout := time.After(3 * time.Second)
			for {
				select {
				case ev := <-stream:
					if ev["state"] == "failed" {
						if ev["error"] != "Couldn't be generated" {
							t.Error(ev)
						}
						return
					}
				case <-timeout:
					t.Fatal("no failed event")
				}
			}
		})
	}
}

func TestGeneratedDetailsAndHead(t *testing.T) {
	f := transformReadFixture(t)
	url := "/api/v1/nodes/" + f.ref
	code, _, h := f.reader.raw("HEAD", url+"/content", nil, nil)
	if code != 200 || h.Get("ETag") != "" || h.Get("Content-Length") != "" {
		t.Errorf("unbuilt HEAD %d %v", code, h)
	}
	f.runs(0)
	fakeInlineWorker(f.env, nil)
	tag := f.read("FIRST")
	code, _, h = f.reader.raw("HEAD", url+"/content", nil, nil)
	if code != 200 || h.Get("ETag") != tag || h.Get("Content-Length") != "5" {
		t.Error(code, h)
	}
	details := func() map[string]any {
		return f.reader.ok("GET", url, nil)["node"].(map[string]any)["generated"].(map[string]any)
	}
	g := details()
	src := list(g["sources"])
	if len(src) != 1 || src[0]["id"] != f.file || src[0]["name"] != "a.txt" || g["built_at"] == nil || g["build_ms"] == nil {
		t.Error(g)
	}
	originalMS := g["build_ms"]
	f.exec("UPDATE transform_runs SET finished_at=finished_at-interval '31 days'")
	if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
		t.Fatal(err)
	}
	if g = details(); g["build_ms"] == nil || g["build_ms"] != originalMS {
		t.Errorf("cached result lost its timing after history cleanup: %v", g)
	}
	if g = f.state("built"); g["sources"] != nil || g["built_at"] != nil || g["build_ms"] != nil {
		t.Error(g)
	}
	f.rule["outputs_public"] = true
	f.setRule()
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	if g = details(); g["sources"] == nil || len(list(g["sources"])) != 0 {
		t.Error(g)
	}
}

func TestTransformProviderHeartbeat(t *testing.T) {
	f := transformReadFixture(t)
	f.exec("UPDATE transform_providers SET seen_at=now()-interval '6 minutes'")
	f.rule["on_miss"] = "fail"
	f.setRule()
	r := f.reader.expect(503, "GET", f.download, nil)
	if r["message"] != "A provider required by this transform is offline. Check its status under Providers." {
		t.Error(r)
	}
	f.runs(0)
	if p := list(f.h.ok("GET", "/api/v1/transforms/providers", nil)["items"])[0]; p["available"] != false {
		t.Error(p)
	}
}

func TestTransformScannerLimits(t *testing.T) {
	f := transformReadFixture(t)
	if st := f.h.ok("GET", "/api/v1/admin/settings", nil); st["transform_live_run_limit"] != float64(32) {
		t.Fatal(st)
	}
	f.rule["wait_seconds"] = 500
	f.setRule()
	var w int
	if err := f.pool.QueryRow(f.ctx, "SELECT wait_seconds FROM transform_bindings WHERE id=$1", f.binding).Scan(&w); err != nil || w != 120 {
		t.Error(w, err)
	}
	f.rule["on_miss"] = "fail"
	f.setRule()
	f.h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"transform_live_run_limit": 1})
	f.h.upload(f.src, "b.txt", "text/plain", []byte("b"))
	r := f.reader.expect(202, "POST", f.build, nil)
	if r["started"] != float64(1) || r["remaining"] != float64(1) || r["failed"] != float64(0) {
		t.Fatal(r)
	}
	f.runs(1)
	r = f.reader.expect(202, "POST", f.build, nil)
	if r["started"] != float64(0) || r["remaining"] != float64(1) {
		t.Error(r)
	}
	f.exec("UPDATE transform_runs SET queued_at=now()-interval '1 minute'")
	c, _, h := f.reader.raw("GET", f.download, nil, nil)
	id := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/b.txt", nil)["id"].(string)
	other, _, oh := f.reader.raw("GET", "/api/v1/nodes/"+id+"/download", nil, nil)
	if other == 503 {
		c, other, h, oh = other, c, oh, h
	}
	if c != 503 || h.Get("Retry-After") != "10" || other != 429 || oh.Get("Retry-After") == "" {
		t.Error(c, h, other, oh)
	}
	f.runs(1)
}

func TestTransformWaiterConcurrentPool(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, "SELECT id FROM transform_runs").Scan(&id); err != nil {
		t.Fatal(err)
	}
	cfg := f.pool.PG().Config()
	cfg.MaxConns = 2
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	w := core.NewRunWaiter(db.WrapPG(pool))
	out := make(chan error, 500)
	for range 500 {
		go func() {
			s, e := w.Wait(f.ctx, id, 5*time.Second)
			if e == nil && s != "done" {
				e = fmt.Errorf("state %s", s)
			}
			out <- e
		}()
	}
	time.Sleep(1200 * time.Millisecond)
	acquires := pool.Stat().AcquireCount()
	f.exec("UPDATE transform_runs SET state='done'")
	w.Notify(id)
	for range 500 {
		if err := <-out; err != nil {
			t.Fatal(err)
		}
	}
	if acquires > 5 || pool.Stat().AcquireCount() > 8 {
		t.Fatalf("500 readers acquired %d connections before completion", acquires)
	}
}

func TestTransformHousekeeping(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	f.exec("UPDATE transform_runs SET queued_at=now()-interval '11 minutes'")
	f.exec("INSERT INTO transform_failures(key,step_id,error,retry_after) VALUES ('old','copy','failure',now()-interval '8 days')")
	conn, err := f.pool.PG().Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(f.ctx, "LISTEN drive_transform_done"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
		t.Fatal(err)
	}
	notify, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	var id string
	if err := f.pool.QueryRow(f.ctx, "SELECT id::text FROM transform_runs").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Conn().WaitForNotification(notify); err != nil || n.Payload != id {
		t.Fatalf("cancel notification %v %v", n, err)
	}
	var okState bool
	if err := f.pool.QueryRow(f.ctx, `SELECT state='cancelled' AND finished_at IS NOT NULL AND NOT EXISTS(SELECT FROM jobs WHERE kind='transform.inline') AND NOT EXISTS(SELECT FROM transform_failures) FROM transform_runs`).Scan(&okState); err != nil || !okState {
		t.Fatal(okState, err)
	}
	f.exec(`INSERT INTO transform_step_runs(run_id,step_id,key,provider_id,digest,state,finished_at)
 SELECT id,k,k,'test','test-digest-1','done',now()-age FROM transform_runs CROSS JOIN (VALUES ('old',interval '31 days'),('recent',interval '1 day')) steps(k,age)`)
	if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
		t.Fatal(err)
	}
	var kept []string
	if err := f.pool.QueryRow(f.ctx, "SELECT array_agg(step_id ORDER BY step_id) FROM transform_step_runs").Scan(&kept); err != nil || len(kept) != 1 || kept[0] != "recent" {
		t.Fatalf("retained steps %v: %v", kept, err)
	}
	f.exec("UPDATE transform_runs SET finished_at=now()-interval '31 days'")
	if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.runs(0)
}

func TestTransformConcurrentNotificationBacklog(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	f.exec(`INSERT INTO transform_runs(id,key,class,state,plan,item_id,binding_id) SELECT gen_random_uuid(),i::text,'inline','done',plan,item_id,binding_id FROM transform_runs CROSS JOIN generate_series(1,499)i`)
	received := make(chan struct{}, 20)
	refetch := make(chan struct{}, 20)
	for range 20 {
		req, _ := http.NewRequest("GET", f.ts.URL+"/api/v1/stream", nil)
		res, err := f.reader.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		go func() {
			scan := bufio.NewScanner(res.Body)
			seenRefetch := false
			for scan.Scan() {
				if strings.Contains(scan.Text(), `"type":"folder.changed"`) && !seenRefetch {
					refetch <- struct{}{}
					seenRefetch = true
				}
				if strings.Contains(scan.Text(), `"type":"folder.created"`) {
					received <- struct{}{}
				}
			}
		}()
	}
	for range 4 {
		f.exec("SELECT pg_notify('drive_transform_progress',id::text) FROM transform_runs")
	}
	start := time.Now()
	f.h.mkdir(f.item, "ordinary")
	timer := time.After(time.Until(start.Add(250 * time.Millisecond)))
	for range 20 {
		select {
		case <-received:
		case <-timer:
			t.Fatal("ordinary event delayed by transform backlog")
		}
	}
	timer = time.After(3 * time.Second)
	for range 20 {
		select {
		case <-refetch:
		case <-timer:
			t.Fatal("missing refetch on overflow")
		}
	}

}

func TestTransformBuildPage(t *testing.T) {
	for _, open := range []bool{false, true} {
		t.Run(fmt.Sprintf("open=%t", open), func(t *testing.T) {
			f := transformReadFixture(t)
			f.h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"transform_live_run_limit": 300})
			f.exec(`INSERT INTO nodes(id,parent_id,kind,name,size,current_version_id) SELECT gen_random_uuid(),parent_id,'file',i||'.txt',size,current_version_id FROM nodes CROSS JOIN generate_series(1,200)i WHERE id=$1`, f.file)
			f.exec(`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.parent_id=$1 ON CONFLICT DO NOTHING`, f.src)
			if open {
				trURL := "/api/v1/transforms/" + f.rule["transform_id"].(string)
				tr := f.h.ok("GET", trURL, nil)
				graph := tr["graph"].(map[string]any)
				graph["outputs"] = []any{map[string]any{"path": "{src.stem}/", "from": map[string]any{"node": "upper", "port": "out"}}}
				f.h.ok("PUT", trURL, map[string]any{"name": tr["name"], "graph": graph})
			}
			for i, want := range []int{200, 1} {
				r := f.reader.expect(202, "POST", f.build, nil)
				if r["started"] != float64(want) || r["remaining"] != float64(1-i) {
					t.Fatal(r)
				}
			}
			f.runs(201)
		})
	}
}

func TestTransformFailedWithoutBackoff(t *testing.T) {
	for _, msg := range []string{"provider unavailable", "provider digest changed", "unexpected exit"} {
		t.Run(msg, func(t *testing.T) {
			f := transformReadFixture(t)
			joined := make(chan uuid.UUID, 1)
			f.svc.Waiter = observingWaiter{f.svc.Waiter, joined}
			code := make(chan int, 1)
			go func() { c, _, _ := f.reader.raw("GET", f.download, nil, nil); code <- c }()
			id := <-joined
			f.exec("UPDATE transform_runs SET state='failed',error=$2,finished_at=now() WHERE id=$1", id, msg)
			f.exec("SELECT pg_notify('drive_transform_done',$1)", id.String())
			if c := <-code; c != 503 {
				t.Errorf("failed run without step: %d", c)
			}
			f.state("not_built")
			f.rule["on_miss"] = "fail"
			f.setRule()
			f.reader.expect(503, "GET", f.download, nil)
			f.runs(2)
		})
	}
}

func TestGeneratedConcurrentReadersSmallPool(t *testing.T) {
	f := transformReadFixture(t)
	cfg := f.pool.PG().Config()
	cfg.MaxConns = 3
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const readers = 500
	joined := make(chan uuid.UUID, readers)
	svc := &core.Service{DB: db.WrapPG(pool), Waiter: observingWaiter{core.NewRunWaiter(db.WrapPG(pool)), joined}}
	a := core.Actor{User: &core.User{ID: uuid.MustParse(f.reader.user["id"].(string)), BaseRole: "member", IsStaff: true}}
	id := uuid.MustParse(f.ref)
	ctx, cancel := context.WithTimeout(f.ctx, 25*time.Second)
	defer cancel()
	out := make(chan error, readers)
	for range readers {
		go func() {
			c, err := svc.Download(ctx, a, id, "")
			if err == nil && c.Size != 5 {
				err = fmt.Errorf("size %d", c.Size)
			}
			out <- err
		}()
	}
	var run uuid.UUID
	for range readers {
		select {
		case got := <-joined:
			if run != uuid.Nil && got != run {
				t.Fatal("readers joined different runs")
			}
			run = got
		case err := <-out:
			t.Fatalf("read returned before joining: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	start := pool.Stat().AcquireCount()
	time.Sleep(1100 * time.Millisecond)
	if queries := pool.Stat().AcquireCount() - start; queries > 3 || pool.Stat().AcquiredConns() > 1 {
		t.Fatalf("waiting readers: %d queries, %d connections in use", queries, pool.Stat().AcquiredConns())
	}
	fakeInlineWorker(f.env, nil)
	for range readers {
		if err := <-out; err != nil {
			t.Fatal(err)
		}
	}
	f.runs(1)
}

func TestGeneratedEgress(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	// The report rounds to hundredths of a GiB. Cost one large generated
	// object through the signed-content path without transferring it.
	f.exec("UPDATE transform_objects SET size=1073741824")
	f.reader.ok("GET", "/api/v1/nodes/"+f.ref+"/content?redirect=0", nil)
	cost := f.h.ok("GET", "/api/v1/admin/storage", nil)["cost"].(map[string]any)
	if cost["egress_gb_30d"] != float64(1) || cost["downloads_30d"] != float64(2) {
		t.Error(cost)
	}
}

func TestTransformMetricsAfterOverflow(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	// Complete more runs at once than the publisher can buffer. Each one
	// must still be observed exactly once by metrics across replicas.
	f.exec(`UPDATE transform_runs SET state='done',started_at=now()-interval '1 second',finished_at=now()`)
	f.exec(`INSERT INTO transform_runs(id,key,class,state,plan,started_at,finished_at)
 SELECT gen_random_uuid(),i::text,'inline','done',plan,started_at,finished_at FROM transform_runs CROSS JOIN generate_series(1,499)i`)
	f.exec(`INSERT INTO transform_step_runs(run_id,step_id,key,provider_id,digest,state,started_at,finished_at)
		SELECT r.id,p->>'id',p->>'key',p->>'node_id','digest','done',r.started_at,r.started_at+interval '0.5 seconds'
		FROM transform_runs r CROSS JOIN LATERAL jsonb_array_elements(r.plan->'steps') p WHERE r.binding_id IS NOT NULL`)
	steps := map[string]int{}
	var n int
	svc := &core.Service{DB: f.pool, Hooks: core.Hooks{OnTransformStep: func(provider, op, state string, seconds float64) {
		if op != "test."+provider || state != "done" || seconds != 0.5 {
			t.Errorf("step %s %s %s %f", provider, op, state, seconds)
		}
		steps[op]++
	}, OnTransformRun: func(state string, seconds float64) {
		if state != "done" || seconds != 1 {
			t.Errorf("measurement %s %f", state, seconds)
		}
		n++
	}}}
	for {
		more, err := svc.ObserveTransformRuns(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	if _, err := svc.ObserveTransformRuns(f.ctx); err != nil || n != 500 || steps["test.copy"] != 1 || steps["test.upper"] != 1 {
		t.Fatal(n, steps, err)
	}
}

func TestTransformDigestMismatchReplans(t *testing.T) {
	f := transformReadFixture(t)
	f.exec("UPDATE transform_providers SET digest='registry-ahead-of-worker'")
	fakeInlineWorker(f.env, nil)
	r := f.reader.expect(503, "GET", f.download, nil)
	if r["message"] != "The provider changed during this build. Try opening the file again." {
		t.Error(r)
	}
	f.state("not_built")
	f.exec("UPDATE transform_providers SET digest='test-digest-1'")
	f.read("FIRST")
	f.runs(2)
}

func TestTransformWorkerLostBackoff(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, func(context.Context, inlineStep) error { return errors.New("worker lost") })
	for range 2 {
		r := f.reader.expect(502, "GET", f.download, nil)
		if r["error"] != "worker lost" || r["step"] != "test.copy" {
			t.Error(r)
		}
	}
	f.runs(1)
}

type changingSettingsWaiter struct {
	f      *readFixture
	rounds int
}

func (w *changingSettingsWaiter) Wait(_ context.Context, _ uuid.UUID, _ time.Duration) (string, error) {
	w.rounds++
	w.f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": fmt.Sprint(w.rounds)}}
	w.f.setRule()
	return "done", nil
}

func TestGeneratedReplanBudget(t *testing.T) {
	f := transformReadFixture(t)
	w := &changingSettingsWaiter{f: f}
	f.svc.Waiter = w
	f.reader.expect(503, "GET", f.download, nil)
	if w.rounds != 3 {
		t.Fatalf("waited %d rounds", w.rounds)
	}
	f.runs(3)
}

// DAV carries a listing snapshot from the path walk through to the open.
func TestGeneratedReadAfterPathWalk(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	old := f.read("FIRST")
	a := core.Actor{User: &core.User{ID: uuid.MustParse(f.reader.user["id"].(string)), BaseRole: "member", IsStaff: true}, Channel: "dav"}
	ctx := f.svc.WithGeneratedListing(f.ctx, a)
	id := uuid.MustParse(f.ref)
	n, _, err := f.svc.Get(ctx, a, id)
	if err != nil {
		t.Fatal(err)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	result, err := f.svc.EnsureResult(ctx, a, *n)
	if err != nil || result.ETag() == old || result.Size != 6 {
		t.Fatalf("open reused outdated path walk: %v, %v", result, err)
	}
	c, err := f.svc.Download(ctx, a, id, "")
	if err != nil || c.ETag() != result.ETag() {
		t.Fatalf("download reused outdated path walk: %v, %v", c, err)
	}
}

func TestGeneratedHistoricalDownloadActivity(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	// Simulate an audit row written before generated downloads recorded bytes.
	f.exec(`UPDATE events SET data=(data-'bytes')||'{"path":"preview/private-name.txt"}'::jsonb WHERE type='file.downloaded' AND data ? 'generated_id'`)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	events := list(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/activity?type=file.downloaded", nil)["items"])
	for _, ev := range events {
		if ev["type"] != "file.downloaded" {
			continue
		}
		data := ev["data"].(map[string]any)
		if data["path"] != nil || data["generated_id"] != f.ref || data["binding_id"] != f.binding {
			t.Error(data)
		}
		return
	}
	t.Fatal("missing historical download")
}
