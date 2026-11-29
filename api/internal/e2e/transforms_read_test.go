package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/google/uuid"
)

type readFixture struct {
	*env
	h, reader                                               *client
	src, file, item, binding, download, build, itemURL, ref string
	rule                                                    map[string]any
}

func transformReadFixture(t *testing.T) *readFixture {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	item := h.mkdir(lib, "Item")
	src := h.mkdir(item, "source")
	file := h.upload(src, "a.txt", "text/plain", []byte("first"))["id"].(string)
	g := copyGraph()
	g["nodes"] = append(g["nodes"].([]any), map[string]any{"id": "upper", "op": "test.upper", "in": map[string]any{"in": map[string]any{"node": "copy", "port": "out"}}})
	g["outputs"] = []any{map[string]any{"path": "{src.name}", "from": map[string]any{"node": "upper", "port": "out"}}}
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Upper", "graph": g})
	rule := map[string]any{"anchor_id": lib, "pattern": "*", "transform_id": tr["id"], "folder_name": "preview", "labels": map[string]string{"use": "preview"}}
	b := h.expect(201, "POST", "/api/v1/transforms/bindings", rule)
	ref := h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a.txt", nil)["id"].(string)
	itemURL := "/api/v1/transforms/items/" + item
	return &readFixture{env: e, h: h, reader: e.as(member), src: src, file: file, item: item, binding: b["id"].(string), ref: ref, rule: rule,
		download: "/api/v1/nodes/" + ref + "/download", build: itemURL + "/build", itemURL: itemURL}
}

func (f *readFixture) setRule() { f.h.ok("PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule) }

func (f *readFixture) runs(want int) {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_runs").Scan(&n); err != nil || n != want {
		f.t.Fatalf("runs=%d want %d: %v", n, want, err)
	}
}

func (f *readFixture) read(want string) string {
	f.t.Helper()
	c, b, h := f.reader.raw("GET", f.download, nil, nil)
	if c != 200 || string(b) != want || !strings.HasPrefix(h.Get("ETag"), `"r-`) || h.Get("Cache-Control") != "private, no-cache" {
		f.t.Fatalf("read: %d %s %v", c, b, h)
	}
	return h.Get("ETag")
}

func (f *readFixture) state(want string) map[string]any {
	f.t.Helper()
	bindings := list(f.reader.ok("GET", f.itemURL, nil)["items"])
	for _, b := range bindings {
		for _, n := range list(b["outputs"]) {
			g := n["generated"].(map[string]any)
			if g["path"] == "preview/a.txt" {
				if g["state"] != want {
					f.t.Fatalf("state: %v", g)
				}
				return g
			}
		}
	}
	f.t.Fatalf("missing output: %v", bindings)
	return nil
}

func TestGeneratedRead(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.state("not_built")
	tag := f.read("FIRST")
	if want := fmt.Sprintf(`"r-%x"`, sha256.Sum256([]byte("FIRST"))); tag != want {
		t.Errorf("tag %s want %s", tag, want)
	}
	f.state("built")
	code, data, hd := f.reader.raw("GET", f.download, nil, map[string]string{"Range": "bytes=1-3", "If-Range": tag})
	if code != 206 || string(data) != "IRS" || hd.Get("Content-Range") != "bytes 1-3/5" {
		t.Fatalf("range: %d %s %v", code, data, hd)
	}
	if f.read("FIRST") != tag {
		t.Fatal("cache hit changed ETag")
	}
	f.runs(1)
	var audits int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM events WHERE type='file.downloaded' AND node_id=$1 AND actor_id=$2 AND data->>'generated_id'=$3 AND data->>'binding_id'=$4 AND NOT data ? 'path' AND data->>'bytes'='5'`, f.item, f.reader.user["id"], f.ref, f.binding).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audits=%d %v", audits, err)
	}
	f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": "!"}}
	f.setRule()
	if f.read("FIRST!") == tag {
		t.Fatal("settings didn't change ETag")
	}
	f.rule["folder_name"] = "sibling"
	f.rule["settings"] = map[string]any{"upper": map[string]any{"suffix": "?"}}
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", f.rule)
	sibling := f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/sibling/a.txt", nil)["id"].(string)
	c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+sibling+"/download", nil, nil)
	if c != 200 || string(b) != "FIRST?" {
		t.Fatalf("sibling: %d %s", c, b)
	}
	var copies int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM transform_step_runs WHERE step_id LIKE '%copy%' AND bytes_in IS NOT NULL").Scan(&copies); err != nil || copies != 1 {
		t.Fatalf("copy executions=%d %v", copies, err)
	}
	ri := f.reader.ok("GET", "/api/v1/transforms/resolve/"+f.ref, nil)
	if ri["item_id"] != f.item || len(list(ri["siblings"])) != 1 || list(ri["siblings"])[0]["labels"].(map[string]any)["use"] != "preview" {
		t.Fatalf("resolve: %v", ri)
	}
	f.h.mkdir(f.item, "sibling")
	var clash bool
	for _, b := range list(f.reader.ok("GET", f.itemURL, nil)["items"]) {
		clash = clash || b["clash"] == true
	}
	if !clash {
		t.Fatal("missing clash")
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", f.download, nil)
	f.reader.expect(404, "POST", f.build+"?path=preview/a.txt", nil)
}

func TestGeneratedReadFailure(t *testing.T) {
	f := transformReadFixture(t)
	var broken atomic.Bool
	broken.Store(true)
	fakeInlineWorker(f.env, func(_ context.Context, s inlineStep) error {
		if s.Op == "test.copy" && broken.Load() {
			return errors.New("bad input")
		}
		return nil
	})
	for range 2 {
		r := f.reader.expect(502, "GET", f.download, nil)
		if r["step"] != "test.copy" || r["error"] != "bad input" {
			t.Fatal(r)
		}
	}
	f.runs(1)
	g := f.state("failed")
	if g["error_step"] != "test.copy" || g["error"] != "bad input" || g["can_retry"] == true {
		t.Fatal(g)
	}
	info := f.h.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a.txt", nil)["generated"].(map[string]any)
	if info["can_retry"] != true {
		t.Fatal(info)
	}
	run := "/api/v1/transforms/runs/" + g["run_id"].(string)
	f.h.ok("GET", run, nil)
	f.reader.expect(403, "POST", run+"/retry", nil)
	broken.Store(false)
	f.h.ok("POST", run+"/retry", nil)
	f.runs(2) // Try again starts a build without a subsequent open
	f.read("FIRST")
	f.runs(2)
}

type observingWaiter struct {
	core.Waiter
	joined chan uuid.UUID
}

func (w observingWaiter) Wait(ctx context.Context, id uuid.UUID, d time.Duration) (string, error) {
	w.joined <- id
	return w.Waiter.Wait(ctx, id, d)
}

func TestGeneratedConcurrentRead(t *testing.T) {
	f := transformReadFixture(t)
	joined := make(chan uuid.UUID, 2)
	f.svc.Waiter = observingWaiter{f.svc.Waiter, joined}
	started := make(chan bool, 1)
	release := make(chan struct{})
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if s.Op == "test.copy" {
			started <- true
			return waitInlineStep(ctx, release)
		}
		return nil
	})
	reply := make(chan string, 2)
	get := func() { c, b, _ := f.reader.raw("GET", f.download, nil, nil); reply <- fmt.Sprintf("%d %s", c, b) }
	go get()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	go get()
	var ids []uuid.UUID
	for range 2 {
		select {
		case id := <-joined:
			ids = append(ids, id)
		case <-time.After(3 * time.Second):
			t.Fatal("both readers did not join")
		}
	}
	if ids[0] != ids[1] {
		t.Fatalf("readers joined different runs %v", ids)
	}
	g := f.state("building")
	p := g["progress"].(map[string]any)
	if p["step"] != float64(1) || p["steps"] != float64(2) || p["label"] != "test.copy" || p["run_id"] != g["run_id"] || p["percent"] != nil {
		t.Fatal(g)
	}
	close(release)
	for range 2 {
		if s := <-reply; s != "200 FIRST" {
			t.Fatal(s)
		}
	}
	f.runs(1)
}

func TestGeneratedConcurrentReplace(t *testing.T) {
	f := transformReadFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var first atomic.Bool
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if first.CompareAndSwap(false, true) {
			close(started)
			return waitInlineStep(ctx, release)
		}
		return nil
	})
	result := make(chan string, 1)
	go func() {
		c, b, h := f.reader.raw("GET", f.download, nil, nil)
		result <- fmt.Sprintf("%d %s %s", c, b, h.Get("ETag"))
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	tag := f.read("SECOND")
	close(release)
	if got := <-result; got != "200 SECOND "+tag {
		t.Fatalf("reader that waited on replaced source got %s", got)
	}
	f.read("SECOND")
	f.runs(2)
}

func TestGeneratedMissPolicies(t *testing.T) {
	for _, policy := range []string{"wait", "fail"} {
		t.Run(policy, func(t *testing.T) {
			f := transformReadFixture(t)
			release := make(chan struct{})
			fakeInlineWorker(f.env, func(ctx context.Context, _ inlineStep) error { return waitInlineStep(ctx, release) })
			// wait waits its wait_seconds (1 s) before 503; fail answers at
			// once even with a long one (60 s, so "did not wait" holds on any
			// machine).
			f.rule["on_miss"] = policy
			f.rule["wait_seconds"] = map[string]int{"wait": 1, "fail": 60}[policy]
			f.setRule()
			start := time.Now()
			c, _, h := f.reader.raw("GET", f.download, nil, nil)
			elapsed := time.Since(start)
			if c != 503 || h.Get("Retry-After") == "" || policy == "wait" && elapsed < time.Second || policy == "fail" && elapsed >= 30*time.Second {
				t.Fatalf("miss %d %v (%s)", c, h, elapsed)
			}
			close(release)
			f.rule["on_miss"] = "wait"
			f.rule["wait_seconds"] = 5
			f.setRule()
			f.read("FIRST")
			f.runs(1)
		})
	}
}

func streamTransforms(t *testing.T, c *client) <-chan map[string]any {
	req, _ := http.NewRequest("GET", c.e.ts.URL+"/api/v1/stream", nil)
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan map[string]any, 16)
	t.Cleanup(func() { res.Body.Close() })
	go func() {
		defer close(ch)
		s := bufio.NewScanner(res.Body)
		var kind string
		for s.Scan() {
			line := s.Text()
			if strings.HasPrefix(line, "event: ") {
				kind = strings.TrimPrefix(line, "event: ")
			}
			if kind == "transform.run" && strings.HasPrefix(line, "data: ") {
				var v map[string]any
				if json.Unmarshal([]byte(line[6:]), &v) == nil {
					ch <- v
				}
			}
		}
	}()
	return ch
}

func TestTransformLiveProgress(t *testing.T) {
	f := transformReadFixture(t)
	release := make(chan struct{})
	fakeInlineWorker(f.env, func(ctx context.Context, _ inlineStep) error { return waitInlineStep(ctx, release) })
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	hidden := streamTransforms(t, f.reader)
	visible := streamTransforms(t, f.h)
	f.h.expect(202, "POST", f.build+"?path=preview/a.txt", nil)
	timeout := time.After(5 * time.Second)
	released := false
	for {
		select {
		case v := <-hidden:
			t.Fatalf("private progress leaked: %v", v)
		case v := <-visible:
			if v["item_id"] != f.item || v["binding_id"] != f.binding || v["path"] != "preview/a.txt" {
				t.Fatal(v)
			}
			if p, _ := v["progress"].(map[string]any); !released && p["label"] == "test.copy" && p["step"] == float64(1) {
				close(release)
				released = true
			}
			if v["state"] == "built" && v["size"] == float64(5) {
				return
			}
		case <-timeout:
			t.Fatal("missing transform.run event")
		}
	}
}

func TestGeneratedBuildSelection(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.h.upload(f.src, "b.txt", "text/plain", []byte("second"))
	readonly := f.env.anon().withToken(f.reader.tokenFor("warm", map[string]any{"read_only": true}))
	readonly.expect(202, "POST", f.build+"?path=preview/a.txt", nil)
	f.read("FIRST")
	f.runs(1)
	f.h.expect(404, "POST", f.build+"?path=preview/missing.txt", nil)
	f.reader.expect(202, "POST", f.build+"?path=preview", nil)
	f.runs(2)
	f.reader.expect(202, "POST", f.build, nil)
	f.runs(2)
	got := f.h.ok("GET", "/api/v1/transforms/runs?provider=test&binding_id="+f.binding, nil)
	if len(list(got["items"])) != 2 {
		t.Fatal(got)
	}
	f.reader.expect(403, "GET", "/api/v1/transforms/runs", nil)
}

func TestGeneratedContentAndArchive(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.deep(f.file)
	for _, url := range []string{f.download, "/api/v1/nodes/" + f.ref + "/content?redirect=0"} {
		c, b, _ := f.reader.do("GET", url, nil)
		wantArchived(t, c, b)
	}
	f.runs(0)
	f.exec("DELETE FROM object_tiers WHERE object_key=$1", f.objectKey(f.file))
	tag := f.read("FIRST")
	f.deep(f.file)
	f.reader.expect(200, "GET", "/api/v1/nodes/"+f.ref+"/content?redirect=0", nil)
	c, _, _ := f.reader.raw("GET", f.download, nil, map[string]string{"If-None-Match": tag})
	if c != 304 {
		t.Fatalf("cached conditional read: %d", c)
	}
	f.runs(1)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", "/api/v1/nodes/"+f.ref+"/content?redirect=0", nil)
	f.rule["outputs_public"] = true
	f.setRule()
	f.read("FIRST")
}

func TestGeneratedUpstreamBackoff(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, func(_ context.Context, s inlineStep) error {
		if s.Op == "test.copy" {
			return errors.New("bad copy")
		}
		return nil
	})
	f.reader.expect(502, "GET", f.download, nil)
	// Move the entire previous window into the past, retaining its duration.
	f.exec("UPDATE transform_failures SET failed_at=failed_at-interval '2 minutes',retry_after=retry_after-interval '2 minutes'")
	f.state("not_built")
	f.reader.expect(502, "GET", f.download, nil)
	f.runs(2)
	var seconds float64
	if err := f.pool.QueryRow(f.ctx, `SELECT extract(epoch FROM retry_after-failed_at) FROM transform_failures WHERE key=(SELECT key FROM transform_step_runs WHERE state='failed' LIMIT 1)`).Scan(&seconds); err != nil || seconds != 120 {
		t.Fatalf("second failure: %f seconds %v", seconds, err)
	}
}

func TestTransformWirePlan(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	got := list(f.h.ok("GET", "/api/v1/transforms/runs", nil)["items"])[0]
	detail := f.h.ok("GET", "/api/v1/transforms/runs/"+got["id"].(string), nil)
	plan := detail["plan"].(map[string]any)
	steps := list(plan["steps"])
	outputs := list(plan["outputs"])
	if len(plan) != 3 || len(steps) != 2 || len(outputs) != 1 || len(list(detail["steps"])) != 2 || plan["key"] != detail["key"] {
		t.Fatal(detail)
	}
	for _, step := range steps {
		for _, k := range []string{"id", "node_id", "op", "provider_id", "digest", "key", "settings", "element", "inputs"} {
			if _, ok := step[k]; !ok {
				t.Fatalf("missing %q: %v", k, step)
			}
		}
		if len(step) != 9 || step["provider_id"] != "test" || step["digest"] != "test-digest-1" || step["element"] != "source/a.txt" {
			t.Fatal(step)
		}
	}
	source := list(steps[0]["inputs"])[0]
	up := list(steps[1]["inputs"])[0]
	o := outputs[0]
	if len(source) != 4 || source["port"] != "in" || source["rel"] != "source/a.txt" || source["name"] != "a.txt" || source["version_id"] == nil ||
		len(up) != 4 || up["port"] != "in" || up["name"] != "out" || up["step_key"] != steps[0]["key"] || up["output"] != "out" ||
		len(o) != 4 || o["step_key"] != steps[1]["key"] || o["path"] != "a.txt" || o["output"] != "out" || o["open"] != false {
		t.Fatal(plan)
	}
}

func TestTransformWorkerReclaimsRun(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	f.exec("UPDATE jobs SET status='running',locked_at=now()-interval '121 seconds',locked_by='lost' WHERE kind='transform.inline'")
	f.exec("UPDATE transform_runs SET state='running',worker='lost',started_at=now()")
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	f.runs(1)
}

func TestGeneratedPublishedOpenOutput(t *testing.T) {
	f := transformReadFixture(t)
	f.h.upload(f.src, "b.txt", "text/plain", []byte("second"))
	fakeInlineWorker(f.env, func(_ context.Context, s inlineStep) error {
		if s.Element == "source/b.txt" {
			return errors.New("bad second source")
		}
		return nil
	})
	f.read("FIRST")
	id := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/b.txt", nil)["id"].(string)
	f.reader.expect(502, "GET", "/api/v1/nodes/"+id+"/download", nil)
	trURL := "/api/v1/transforms/" + f.rule["transform_id"].(string)
	tr := f.h.ok("GET", trURL, nil)
	graph := tr["graph"].(map[string]any)
	graph["outputs"] = []any{map[string]any{"path": "{src.stem}/", "from": map[string]any{"node": "upper", "port": "out"}}}
	f.h.ok("PUT", trURL, map[string]any{"name": tr["name"], "graph": graph})
	// A published open name identifies its producer even with a failing sibling.
	out := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a/out", nil)
	if out["generated"].(map[string]any)["state"] != "built" {
		t.Fatalf("wrong open state: %v", out["generated"])
	}
	code, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+out["id"].(string)+"/download", nil, nil)
	if code != 200 || string(b) != "FIRST" {
		t.Fatalf("open read: %d %s", code, b)
	}
}
