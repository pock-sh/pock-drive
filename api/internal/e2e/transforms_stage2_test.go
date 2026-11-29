package e2e

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
)

func TestTransformBackgroundCancellation(t *testing.T) {
	e := setup(t, "")
	svc := *e.svc
	hub := httpapi.NewHub(&svc, svc.Log)
	ctx, cancel := context.WithCancel(e.ctx)
	var wg sync.WaitGroup
	wg.Go(func() { hub.Run(ctx) })
	wg.Go(func() { (&core.JobRunner{S: &svc}).Run(ctx) })
	time.Sleep(50 * time.Millisecond)
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("background loops did not stop")
	}
}

func TestGeneratedParameterFolders(t *testing.T) {
	f := transformReadFixture(t)
	params := map[string]any{"q": map[string]any{"setting": "copy.quality", "values": []int{1, 2, 3}, "presets": []int{1, 3}}}
	f.rule["folder_name"], f.rule["params"] = "preview-{q}", params
	f.setRule()
	preview := f.h.ok("POST", "/api/v1/transforms/bindings/preview", f.rule)
	if fmt.Sprint(list(preview["matches"])[0]["folders"]) != "[preview-1 preview-3]" {
		t.Fatal(preview)
	}
	listed := names(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil))
	if !contains(listed, "preview-1") || !contains(listed, "preview-3") || contains(listed, "preview-2") {
		t.Fatal(listed)
	}
	prefix := "/api/v1/resolve?path=/Library/Item/"
	f.reader.expect(404, "GET", prefix+"preview-4/a.txt", nil)
	var refs int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM generated_refs WHERE rel_path LIKE 'preview-4%'").Scan(&refs); err != nil || refs != 0 {
		t.Fatal(refs, err)
	}
	f.runs(0)
	n := f.reader.ok("GET", prefix+"PREVIEW-2/a.txt", nil)
	f.ref = n["id"].(string)
	f.download = "/api/v1/nodes/" + f.ref + "/download"
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	dav := f.dav(f.h.tokenFor("Reader", nil))
	code, _, _ := dav.do("PROPFIND", "/dav/Library/Item/preview-2/a.txt", nil, map[string]string{"Depth": "0"})
	if code != 207 {
		t.Fatal(code)
	}
	f.reader.ok("GET", "/api/v1/transforms/resolve/"+f.ref, nil)
	f.reader.ok("GET", "/api/v1/nodes/"+f.ref, nil)
	literal := maps.Clone(f.rule)
	delete(literal, "params")
	literal["folder_name"] = "preview-2"
	f.h.expect(409, "POST", "/api/v1/transforms/bindings", literal)
	// A more distant literal can meet the template after an item moves.
	literal["anchor_id"], literal["pattern"] = f.h.root(), "Library/*"
	f.h.expect(409, "POST", "/api/v1/transforms/bindings", literal)
	anchorURL := "/api/v1/nodes/" + f.rule["anchor_id"].(string)
	f.h.ok("PATCH", anchorURL, map[string]any{"name": "Staging"})
	lit := f.h.expect(201, "POST", "/api/v1/transforms/bindings", literal)
	f.h.ok("PATCH", anchorURL, map[string]any{"name": "Library"})
	if got := f.reader.ok("GET", prefix+"preview-2", nil)["generated"].(map[string]any)["binding_id"]; got != lit["id"] {
		t.Fatal(got)
	}
	f.rule["settings"] = map[string]any{"copy": map[string]int{"quality": 2}}
	f.h.expect(422, "PUT", "/api/v1/transforms/bindings/"+f.binding, f.rule)
}

func TestTransformServedClass(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.rule["on_miss"] = "fail"
	f.setRule()
	f.exec("DELETE FROM transform_workers")
	res := f.reader.expect(503, "GET", f.download, nil)
	if res["message"] != "No worker is online for this build. Check the workers assigned to this transform." || res["error"] != "query_timeout" {
		t.Fatal(res)
	}
	f.runs(0)
	f.exec(`INSERT INTO transform_workers(id,kinds,providers) VALUES('slot',ARRAY['transform.job'],'{}')`)
	f.reader.expect(503, "GET", f.download, nil)
	var ok bool
	if err := f.pool.QueryRow(f.ctx, `SELECT kind='transform.job' AND max_attempts=3 AND r.class='job' FROM jobs JOIN transform_runs r ON payload->>'run_id'=r.id::text`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	fakeInlineWorker(f.env, nil)
	f.rule["on_miss"] = "wait"
	f.setRule()
	f.read("FIRST")
	f.exec("DELETE FROM transform_workers")
	f.read("FIRST")
}

func TestGeneratedModifiedTime(t *testing.T) {
	f := transformReadFixture(t)
	f.exec("UPDATE nodes SET updated_at=now()+interval '2 seconds' WHERE id=$1", f.file)
	check := func(query string) {
		t.Helper()
		var want time.Time
		if err := f.pool.QueryRow(f.ctx, query).Scan(&want); err != nil {
			t.Fatal(err)
		}
		n := f.reader.ok("GET", "/api/v1/nodes/"+f.ref, nil)["node"].(map[string]any)
		got, err := time.Parse(time.RFC3339Nano, n["updated_at"].(string))
		if err != nil || !got.Equal(want) {
			t.Fatalf("updated_at %s want %s", got, want)
		}
	}
	check("SELECT updated_at FROM nodes WHERE id='" + f.file + "'")
	fakeInlineWorker(f.env, nil)
	f.read("FIRST")
	check("SELECT greatest((SELECT max(created_at) FROM transform_results),(SELECT updated_at FROM nodes WHERE id='" + f.file + "'))")
}

func setupProbeGraph(f *readFixture) {
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations}',(manifest->'operations')||
 '[{"id":"test.names","class":"inline","deterministic":true,"inputs":[{"name":"in","kind":"any"}],"outputs":[{"name":"list","kind":"json"}]},
 {"id":"test.extract","class":"job","inputs":[{"name":"in","kind":"any"}],"outputs":[{"name":"files","kind":"any","set":true}]}]')`)
	g := copyGraph()
	node := func(id, op string) map[string]any {
		return map[string]any{"id": id, "op": op, "each": "src", "in": map[string]any{"in": map[string]string{"input": "src"}}}
	}
	g["nodes"] = []any{node("p", "test.names"), node("n", "test.extract"), map[string]any{
		"id": "upper", "op": "test.upper", "each": "n.files", "in": map[string]any{"in": map[string]string{"node": "n", "port": "files"}},
	}}
	g["outputs"] = []any{
		map[string]any{"path": "{src.stem}/", "probe": map[string]string{"node": "p", "port": "list"}, "from": map[string]string{"node": "n", "port": "files"}},
		map[string]any{"path": "upper/{src.stem}/{n.files.name}", "from": map[string]string{"node": "upper", "port": "out"}},
	}
	f.h.ok("PUT", "/api/v1/transforms/"+f.rule["transform_id"].(string), map[string]any{"name": "probe", "graph": g})
}

func TestGeneratedConcurrentProbeListing(t *testing.T) {
	f := transformReadFixture(t)
	setupProbeGraph(f)
	id := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	for _, table := range []string{"transform_workers", "transform_providers"} {
		f.exec("UPDATE " + table + " SET seen_at=now()-interval '10 minutes'")
		f.reader.ok("GET", "/api/v1/nodes/"+id+"/children", nil)
		f.runs(0)
		f.exec("UPDATE " + table + " SET seen_at=now()")
	}
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			code, _, _ := f.reader.raw(http.MethodGet, "/api/v1/nodes/"+id+"/children", nil, nil)
			if code != 200 {
				t.Errorf("listing %d", code)
			}
		})
	}
	wg.Wait()
	f.runs(1)
	var only bool
	if err := f.pool.QueryRow(f.ctx, `SELECT class='inline' AND jsonb_array_length(plan->'steps')=1 AND plan->'steps'->0->>'op'='test.names' FROM transform_runs`).Scan(&only); err != nil || !only {
		t.Fatal(only, err)
	}
	pending := f.reader.expect(202, "POST", f.build, nil)
	if pending["remaining"] != float64(1) || pending["started"] != float64(0) {
		t.Fatalf("build while discovery is pending: %v", pending)
	}
	fakeInlineWorker(f.env, nil)
	for limit := time.Now().Add(5 * time.Second); ; {
		code, _, _ := f.reader.raw("GET", "/api/v1/resolve?path=/Library/Item/preview/a/member.txt", nil, nil)
		if code == 200 {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("probe never expanded")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var cached bool
	if err := f.pool.QueryRow(f.ctx, `SELECT probe_names->'list'='["member.txt"]'::jsonb FROM transform_results`).Scan(&cached); err != nil || !cached {
		t.Fatal(cached, err)
	}
	f.runs(1)
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a/member.txt", nil)
	code, data, _ := f.reader.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil)
	if code != 200 || string(data) != "first" {
		t.Fatalf("%d %s", code, data)
	}
	upper := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/upper/a/member.txt", nil)
	code, data, _ = f.reader.raw("GET", "/api/v1/nodes/"+upper["id"].(string)+"/download", nil, nil)
	if code != 200 || string(data) != "FIRST" {
		t.Fatalf("set member fan-out: %d %s", code, data)
	}
	f.h.upload(f.src, "bad.txt", "text/plain", []byte("invalid probe"))
	for limit := time.Now().Add(5 * time.Second); ; {
		code, _, _ := f.reader.raw("GET", "/api/v1/resolve?path=/Library/Item/preview/bad", nil, nil)
		if code == 200 {
			bad := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/bad", nil)
			gen := bad["generated"].(map[string]any)
			if gen["state"] == "failed" && gen["error"] == "Couldn't be generated" {
				break
			}
		}
		if time.Now().After(limit) {
			t.Fatal("missing failed probe folder")
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/a/member.txt", nil)
}

func runEager(t *testing.T, f *readFixture) {
	t.Helper()
	if err := f.svc.RunEagerTransforms(f.ctx); err != nil {
		t.Fatal(err)
	}
}
func TestTransformEagerDebounce(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["build"] = []string{"on_source_change"}
	f.setRule()
	f.h.upload(f.src, "b.txt", "text/plain", []byte("second"))
	runEager(t, f)
	f.runs(0)
	f.exec("UPDATE transform_eager_items SET due_at=now()-interval '1 second'")
	f.h.upload(f.src, "c.txt", "text/plain", []byte("third"))
	// The chore turns the noted change into the item's new due time before
	// it dispatches anything: the item waits again.
	runEager(t, f)
	f.runs(0)
	var seconds float64
	if err := f.pool.QueryRow(f.ctx, "SELECT extract(epoch FROM (due_at-now())) FROM transform_eager_items").Scan(&seconds); err != nil || seconds < 28 || seconds > 30 {
		t.Fatal(seconds, err)
	}
	f.exec("UPDATE transform_eager_items SET due_at=now()-interval '1 second'")
	runEager(t, f)
	f.runs(3)
	var n int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM jobs JOIN transform_runs r ON r.id::text=payload->>'run_id' WHERE payload->>'priority'='eager' AND started_by IS NULL").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestTransformEagerLibrary(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,0,class}','"job"')`)
	anchor := f.rule["anchor_id"]
	// Give each item a distinct source identity while sharing immutable fixture bytes.
	f.exec("INSERT INTO nodes(id,parent_id,kind,name) SELECT gen_random_uuid(),$1,'folder','item-'||i FROM generate_series(1,5000) i", anchor)
	f.exec("INSERT INTO nodes(id,parent_id,kind,name,current_version_id) SELECT gen_random_uuid(),n.id,'file',n.name||'.txt',v.current_version_id FROM nodes n,nodes v WHERE n.parent_id=$1 AND n.name LIKE 'item-%' AND v.id=$2", anchor, f.file)
	for _, kind := range []string{"folder", "file"} {
		f.exec(`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.kind=$1 AND NOT EXISTS(SELECT FROM node_paths WHERE descendant_id=n.id)`, kind)
		f.exec("INSERT INTO node_paths SELECT id,id,0 FROM nodes WHERE kind=$1 ON CONFLICT DO NOTHING", kind)
	}
	g := copyGraph()
	g["inputs"] = map[string]any{"src": map[string]any{"match": "*.txt", "min": 1}}
	tr := f.h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "bulk", "graph": g})
	rule := maps.Clone(f.rule)
	rule["transform_id"], rule["folder_name"], rule["build"] = tr["id"], "bulk", []string{"on_binding_change"}
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", rule)
	for range 12 {
		runEager(t, f)
	}
	var n int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM jobs WHERE payload->>'priority'='eager'").Scan(&n); err != nil || n != 4 {
		t.Fatalf("enqueued %d eager jobs: %v", n, err)
	}
	busy := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if strings.HasPrefix(s.Element, "item-") {
			select {
			case busy <- struct{}{}:
			default:
			}
			return waitInlineStep(ctx, release)
		}
		return nil
	})
	select {
	case <-busy:
	case <-time.After(3 * time.Second):
		t.Fatal("no eager claim")
	}

	stream, err := f.reader.http.Get(f.ts.URL + "/api/v1/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	created := make(chan struct{})
	go func() {
		scan := bufio.NewScanner(stream.Body)
		for scan.Scan() {
			if strings.Contains(scan.Text(), `"type":"folder.created"`) {
				close(created)
				return
			}
		}
	}()
	// The eager steps above hold every eager slot until the test ends, so
	// work queued behind them would never finish: generous limits tell
	// "independent" from "blocked" on any machine.
	f.h.mkdir(f.item, "ordinary")
	select {
	case <-created:
	case <-time.After(15 * time.Second):
		t.Fatal("folder change delayed by eager library work")
	}

	started := time.Now()
	f.read("FIRST")
	if time.Since(started) > 15*time.Second {
		t.Fatal("foreground queued behind eager work")
	}
}

func TestTransformDedicatedValidation(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,0,class}','"dedicated"')`)
	f.exec(`INSERT INTO transform_providers(id,digest,manifest) SELECT 'other',digest,jsonb_build_object('operations',jsonb_build_array(jsonb_set(manifest->'operations'->0,'{id}','"other.copy"'))) FROM transform_providers WHERE id='test'`)
	g := copyGraph()
	g["nodes"] = append(g["nodes"].([]any), map[string]any{"id": "twice", "op": "other.copy", "in": map[string]any{"in": map[string]string{"node": "copy", "port": "out"}}})
	g["outputs"] = []any{map[string]any{"path": "{src.name}", "from": map[string]string{"node": "twice", "port": "out"}}}
	f.h.expect(422, "POST", "/api/v1/transforms", map[string]any{"name": "two pods", "graph": g})
}

func TestTransformStaleJobQueue(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.h.expect(202, "POST", f.build, nil)
	reap := func() {
		t.Helper()
		if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	state := func(want string) {
		t.Helper()
		var got string
		if err := f.pool.QueryRow(f.ctx, "SELECT state FROM transform_runs").Scan(&got); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	f.exec("UPDATE transform_runs SET queued_at=now()-interval '20 hours'")
	reap()
	state("queued")
	f.exec("UPDATE transform_workers SET seen_at=now()-interval '3 minutes'")
	reap()
	state("queued")
	f.exec("UPDATE transform_runs SET unserved_since=now()-interval '11 minutes'")
	f.exec("UPDATE transform_workers SET seen_at=now()")
	reap()
	state("queued")
	f.exec("UPDATE transform_workers SET seen_at=now()-interval '3 minutes'")
	reap()
	state("queued")
	f.exec("UPDATE transform_runs SET unserved_since=now()-interval '11 minutes'")
	reap()
	state("cancelled")
}

func TestGeneratedThumbnail(t *testing.T) {
	f := transformReadFixture(t)
	trURL := "/api/v1/transforms/" + f.rule["transform_id"].(string)
	f.h.ok("PUT", trURL, map[string]any{"name": "copy", "graph": copyGraph()})
	pic := func(width int) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, 16))); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	small := pic(512)
	f.h.upload(f.src, "small.png", "image/png", small)
	f.h.upload(f.src, "large.png", "image/png", pic(513))
	fakeInlineWorker(f.env, nil)
	path := "/api/v1/resolve?path=/Library/Item/preview/"
	for _, name := range []string{"small.png", "large.png"} {
		n := f.reader.ok("GET", path+name, nil)
		url := "/api/v1/nodes/" + n["id"].(string)
		f.reader.expect(404, "GET", url+"/thumbnail", nil)
		code, _, _ := f.reader.raw("GET", url+"/download", nil, nil)
		if code != 200 {
			t.Fatal(code)
		}
	}
	parent := f.reader.ok("GET", path+"small.png", nil)["parent_id"].(string)
	for _, n := range list(f.reader.ok("GET", "/api/v1/nodes/"+parent+"/children", nil)["items"]) {
		want := n["name"] == "small.png"
		if (n["thumbnail"] == true) != want {
			t.Fatal(n)
		}
		url := "/api/v1/nodes/" + n["id"].(string) + "/thumbnail"
		if want {
			if data := f.reader.fetch(url); !bytes.Equal(data, small) {
				t.Fatal("thumbnail bytes differ")
			}
		} else {
			f.reader.expect(404, "GET", url, nil)
		}
	}
	var downloads int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM events WHERE type='file.downloaded' AND data ? 'generated_id'").Scan(&downloads); err != nil || downloads != 2 {
		t.Fatal(downloads, err)
	}
	n := f.h.ok("GET", path+"small.png", nil)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.h.fetch("/api/v1/nodes/" + n["id"].(string) + "/thumbnail")
	var audited bool
	if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT FROM events WHERE type='file.previewed' AND actor_kind='admin_override' AND data->>'generated_id'=$1)`, n["id"]).Scan(&audited); err != nil || !audited {
		t.Fatal(audited, err)
	}

}

func TestTransformHandOffProgress(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{inline_budget_seconds}','1')`)
	release := make(chan struct{})
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if s.Op == "test.copy" {
			time.Sleep(1050 * time.Millisecond)
			return nil
		}
		return waitInlineStep(ctx, release)
	})
	events := streamTransforms(t, f.reader)
	f.reader.expect(202, "POST", f.build, nil)
	for timeout := time.After(6 * time.Second); ; {
		select {
		case <-timeout:
			t.Fatal("missing job progress")
		case ev := <-events:
			p, _ := ev["progress"].(map[string]any)
			if p["label"] == "test.upper" && p["percent"] == float64(42) {
				if fg := f.state("building")["progress"].(map[string]any); fg["percent"] != float64(42) {
					t.Fatal(fg)
				}
				run := f.readerRun(f.h)
				if run["class"] != "job" || run["handed_off_at"] == nil {
					t.Fatal(run)
				}
				close(release)
				f.read("FIRST")
				f.runs(1)
				return
			}
		}
	}
}
func (f *readFixture) readerRun(c *client) map[string]any {
	id := list(c.ok("GET", "/api/v1/transforms/runs", nil)["items"])[0]["id"].(string)
	return c.ok("GET", "/api/v1/transforms/runs/"+id, nil)
}
func TestTransformCancelDedicated(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"dedicated"')`)
	f.exec(`INSERT INTO transform_workers(id,kinds,providers) VALUES ('pod',ARRAY['transform.dedicated.test'],'{}')`)
	f.reader.expect(202, "POST", f.build, nil)
	run := f.readerRun(f.h)
	if run["class"] != "dedicated" {
		t.Fatal(run)
	}
	route := "/api/v1/transforms/runs/" + run["id"].(string) + "/cancel"
	f.reader.expect(403, "POST", route, nil)
	f.h.expect(204, "POST", route, nil)
	if run := f.readerRun(f.h); run["state"] != "cancelled" {
		t.Fatal(run)
	}
	fakeTransformWorker(f.env, nil, "test")
	f.read("FIRST")
	f.runs(2)
}

func TestTransformJobRecovery(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	stuck := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var copies, uppers atomic.Int32
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
		if s.Op == "test.copy" {
			copies.Add(1)
		}
		if s.Op == "test.upper" && uppers.Add(1) == 1 {
			close(stuck)
			return waitInlineStep(ctx, release)
		}
		return nil
	})
	f.h.expect(202, "POST", f.build, nil)
	select {
	case <-stuck:
	case <-time.After(3 * time.Second):
		t.Fatal("job never started")
	}
	f.exec("UPDATE jobs SET locked_at=now()-interval '31 minutes' WHERE kind='transform.job'")
	f.read("FIRST")
	if copies.Load() != 1 || uppers.Load() != 2 {
		t.Fatal(copies.Load(), uppers.Load())
	}
	f.runs(1)
}
func TestTransformThreeLostClaims(t *testing.T) {
	f := transformReadFixture(t)
	f.h.expect(202, "POST", f.build, nil)
	f.exec("UPDATE jobs SET status='running',attempts=3,locked_by='lost',locked_at=now()-interval '121 seconds' WHERE kind='transform.inline'")
	f.exec("UPDATE transform_runs SET state='running',started_at=now(),worker='lost'")
	fakeInlineWorker(f.env, nil)
	for until := time.Now().Add(4 * time.Second); ; {
		if r := f.readerRun(f.h); r["state"] == "failed" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("lost run never failed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r := f.reader.expect(502, "GET", f.download, nil)
	if r["error"] != "worker lost" || r["step"] != "test.copy" {
		t.Fatal(r)
	}
	f.runs(1)
}
