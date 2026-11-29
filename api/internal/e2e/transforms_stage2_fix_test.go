package e2e

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

func checkSQL(t *testing.T, f *readFixture, sql string) {
	t.Helper()
	var ok bool
	if err := f.pool.QueryRow(f.ctx, sql).Scan(&ok); err != nil || !ok {
		t.Errorf("%s: %v, %v", sql, ok, err)
	}
}

func TestEagerReview(t *testing.T) {
	for _, scenario := range []string{"retry", "promote", "cap", "off", "delete", "metadata", "outage"} {
		t.Run(scenario, func(t *testing.T) {
			f := transformReadFixture(t)
			f.rule["build"] = []string{"on_binding_change"}
			f.rule["on_miss"] = "fail"
			f.setRule()
			if scenario == "outage" {
				f.exec("DELETE FROM transform_workers")
			}
			if scenario == "cap" {
				f.h.upload(f.src, "b.txt", "text/plain", []byte("second"))
				f.h.ok("PATCH", "/api/v1/admin/settings", map[string]any{"transform_live_run_limit": 1})
			}
			runEager(t, f)
			switch scenario {
			case "retry":
				checkSQL(t, f, "SELECT count(*)=1 FROM transform_eager_items")
				f.exec("UPDATE transform_runs SET queued_at=now()-interval '11 minutes'")
				if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
					t.Fatal(err)
				}
				runEager(t, f)
				f.runs(1) // a cancellation backs off before retry
				f.exec("UPDATE transform_runs SET finished_at=now()-interval '10 minutes'")
				f.exec("UPDATE transform_eager_items SET due_at=now()")
				runEager(t, f)
				f.runs(2)
			case "promote":
				f.exec("UPDATE transform_runs SET queued_at=now()-interval '11 minutes'")
				f.reader.expect(503, "GET", f.download, nil)
				if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
					t.Fatal(err)
				}
				checkSQL(t, f, "SELECT state='queued' AND started_by IS NOT NULL FROM transform_runs")
			case "cap":
				a := f.reader.expect(202, "POST", f.build, nil)
				if a["remaining"] != float64(1) {
					t.Error(a)
				}
				var element string
				if err := f.pool.QueryRow(f.ctx, `SELECT plan->'steps'->0->>'element' FROM transform_runs WHERE started_by IS NULL LIMIT 1`).Scan(&element); err != nil {
					t.Fatal(err)
				}
				n := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/"+strings.TrimPrefix(element, "source/"), nil)
				f.reader.expect(429, "GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil)
			case "off", "delete":
				if scenario == "off" {
					f.rule["state"] = "off"
					f.setRule()
				} else {
					f.h.expect(204, "DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
				}
				checkSQL(t, f, "SELECT state='cancelled' FROM transform_runs")
			case "metadata":
				f.exec("UPDATE transforms SET name='new'")
				checkSQL(t, f, "SELECT count(*)=0 FROM transform_eager_scans")
				f.exec("DELETE FROM transform_eager_scans")
				f.rule["labels"] = map[string]string{"new": "label"}
				f.setRule()
				checkSQL(t, f, "SELECT count(*)=0 FROM transform_eager_scans")
			case "outage":
				for _, seconds := range []int{5, 10, 20, 40, 80, 160, 320, 600, 600} {
					checkSQL(t, f, fmt.Sprintf("SELECT seconds=%d FROM transform_eager_backoff", seconds))
					f.exec("UPDATE transform_eager_items SET due_at=now()")
					f.exec("UPDATE transform_eager_backoff SET retry_at=now()")
					runEager(t, f)
				}
				checkSQL(t, f, "SELECT count(*)=1 FROM transform_eager_backoff WHERE 'transform.inline'=ANY(kinds) AND retry_at>now()")
			}
		})
	}
}

func TestTransformAdminReview(t *testing.T) {
	f := transformReadFixture(t)
	ts := "/api/v1/transforms"
	tr := list(f.h.ok("GET", ts, nil)["items"])[0]
	if tr["binding_count"] != float64(1) {
		t.Error("binding count", tr["binding_count"])
	}
	b := list(f.h.ok("GET", ts+"/bindings", nil)["items"])[0]
	if !strings.HasSuffix(fmt.Sprint(b["anchor_path"]), "/Library") {
		t.Error("anchor path", b["anchor_path"])
	}
	used := f.h.expect(409, "DELETE", ts+"/"+f.rule["transform_id"].(string), nil)
	if used["error"] != "transform_in_use" || len(list(used["bindings"])) != 1 {
		t.Error(used)
	}
	f.h.expect(202, "POST", f.build, nil)
	r := list(f.h.ok("GET", ts+"/runs", nil)["items"])[0]
	if !strings.HasSuffix(fmt.Sprint(r["item_path"]), "/Library/Item") || r["binding_folder_name"] != "preview" || r["transform_name"] != "Upper" {
		t.Error(r)
	}
	f.rule["pattern"] = "../*"
	if bad := f.h.expect(422, "POST", ts+"/bindings/preview", f.rule); len(list(bad["problems"])) == 0 {
		t.Error(bad)
	}
	g := copyGraph()
	delete(g["inputs"].(map[string]any)["src"].(map[string]any), "kind")
	tr = f.h.expect(201, "POST", ts, map[string]any{"name": "Copy", "graph": g})
	if _, exists := tr["graph"].(map[string]any)["inputs"].(map[string]any)["src"].(map[string]any)["kind"]; exists {
		t.Error("serialized absent kind")
	}
	v := func(g any) map[string]any { return f.h.ok("POST", ts+"/validate", map[string]any{"graph": g}) }
	if len(list(v(map[string]any{})["problems"])) != 2 {
		t.Error("empty graph")
	}
	node := g["nodes"].([]any)[0].(map[string]any)
	node["settings"] = map[string]any{"quality": "bad", "other": 1}
	ps := fmt.Sprint(v(g)["problems"])
	for _, key := range []string{"quality", "other"} {
		if !strings.Contains(ps, "path:nodes[0].settings."+key) {
			t.Error(ps)
		}
	}
	node["typo"] = true
	if !strings.Contains(fmt.Sprint(v(g)["problems"]), "nodes[0].typo") {
		t.Error("unknown field")
	}
}

func TestEagerSmallTransactions(t *testing.T) {
	f := transformReadFixture(t)
	for i := range 12 {
		f.h.upload(f.src, fmt.Sprintf("%d.txt", i), "text/plain", []byte("test"))
	}
	f.rule["build"] = []string{"on_binding_change"}
	f.setRule()
	// Simulate ample worker capacity; one item's first transaction should still be short.
	f.exec("INSERT INTO transform_workers(id,kinds,providers) SELECT 'test-'||i,kinds,providers FROM transform_workers CROSS JOIN generate_series(1,5)i")
	runEager(t, f)
	checkSQL(t, f, "SELECT count(*) BETWEEN 1 AND 8 FROM transform_runs")
}

func TestCancelLocksJobFirst(t *testing.T) {
	f := transformReadFixture(t)
	f.reader.expect(202, "POST", f.build, nil)
	id := f.readerRun(f.h)["id"].(string)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, "SELECT id FROM transform_runs WHERE id=$1 FOR UPDATE", id); err != nil {
		t.Fatal(err)
	}
	result := make(chan int, 1)
	go func() {
		code, _, _ := f.h.raw("POST", "/api/v1/transforms/runs/"+id+"/cancel", nil, nil)
		result <- code
	}()
	var query string
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until) && query == ""; {
		if err := f.pool.QueryRow(f.ctx, `SELECT coalesce((SELECT query FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '%transform_runs%' LIMIT 1),'')`).Scan(&query); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(query, "FOR UPDATE") || strings.Contains(query, "FOR UPDATE OF j,r") {
		t.Error("expected a separate run lock, got", query)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if code := <-result; code != 204 {
		t.Fatal(code)
	}
}

func TestEagerIndependentFailures(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`INSERT INTO nodes(id,parent_id,kind,name,size,current_version_id) SELECT gen_random_uuid(),parent_id,'file',i||'.txt',size,current_version_id FROM nodes CROSS JOIN generate_series(1,10)i WHERE id=$1`, f.file)
	f.exec(`INSERT INTO node_paths SELECT p.ancestor_id,n.id,p.depth+1 FROM nodes n JOIN node_paths p ON p.descendant_id=n.parent_id WHERE n.parent_id=$1 ON CONFLICT DO NOTHING`, f.src)
	f.rule["build"] = []string{"on_binding_change"}
	f.setRule()
	f.h.expect(202, "POST", f.build, nil)
	// The first eight keys are in a long build back-off. The other three
	// should be eligible even when every failed key sorts before them.
	f.exec(`INSERT INTO transform_failures(key,step_id,error,retry_after) SELECT key,'upper','bad',now()+interval '1 hour' FROM transform_runs ORDER BY key LIMIT 8`)
	f.exec("UPDATE transform_runs SET state='cancelled',finished_at=now()")
	f.exec("DELETE FROM jobs WHERE kind='transform.inline'")
	for range 2 {
		runEager(t, f)
		f.exec("UPDATE transform_eager_items SET due_at=now()")
	}
	checkSQL(t, f, "SELECT count(*)=3 FROM transform_runs WHERE eager")
}

func TestBindingMoveSelector(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["pattern"] = "matched/*"
	f.rule["build"] = []string{"on_source_change"}
	f.setRule()
	dest := f.h.mkdir(f.rule["anchor_id"].(string), "matched")
	moved := f.h.mkdir(f.h.root(), "moved")
	child := f.h.mkdir(moved, "irrelevant")
	f.h.ok("PATCH", "/api/v1/nodes/"+moved, map[string]any{"parent_id": dest})
	f.exec("SELECT transform_eager_resolve(1000)")
	var matched, extra bool
	if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT FROM transform_eager_items WHERE item_id=$1),EXISTS(SELECT FROM transform_eager_items WHERE item_id=$2)`, moved, child).Scan(&matched, &extra); err != nil || !matched || extra {
		t.Fatal(matched, extra, err)
	}
}

func TestProbeCacheRepair(t *testing.T) {
	f := transformReadFixture(t)
	setupProbeGraph(f)
	dir := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)["id"].(string)
	children := "/api/v1/nodes/" + dir + "/children"
	member := "/api/v1/resolve?path=/Library/Item/preview/a/member.txt"
	f.reader.ok("GET", children, nil)
	fakeInlineWorker(f.env, nil)
	await := func() {
		t.Helper()
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
			c, _, _ := f.reader.raw("GET", member, nil, nil)
			if c == 200 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("probe did not rebuild")
	}
	await()
	f.exec("UPDATE transform_objects SET object_key='transforms/objects/missing-probe'")
	f.reader.ok("GET", member, nil) // a cached listing reads metadata only
	f.runs(1)
	f.exec("UPDATE transform_results SET probe_names='{}'") // legacy row needs the missing blob
	f.reader.ok("GET", children, nil)
	await()
	f.runs(2)
	f.exec("DELETE FROM transform_objects")
	f.reader.ok("GET", children, nil)
	await()
	f.runs(3)
}

func TestEagerFinishedItems(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["build"] = []string{"on_binding_change"}
	f.setRule()
	runEager(t, f)
	fakeInlineWorker(f.env, nil)
	for until := time.Now().Add(5 * time.Second); ; {
		var done bool
		if err := f.pool.QueryRow(f.ctx, "SELECT state='done' FROM transform_runs").Scan(&done); err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		if time.Now().After(until) {
			t.Fatal("eager run did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	runEager(t, f)
	checkSQL(t, f, "SELECT count(*)=0 FROM transform_eager_items")
}

func TestEagerDisabledDuringRun(t *testing.T) {
	for _, mode := range []string{"off", "delete", "foreground"} {
		t.Run(mode, func(t *testing.T) {
			f := transformReadFixture(t)
			// The sibling remains readable even after the owner of the eager job is removed.
			sibling := maps.Clone(f.rule)
			sibling["folder_name"] = "other"
			f.h.expect(201, "POST", "/api/v1/transforms/bindings", sibling)
			f.rule["build"] = []string{"on_binding_change"}
			f.setRule()
			runEager(t, f)
			if mode == "foreground" {
				f.reader.expect(202, "POST", f.build+"?path=other/a.txt", nil)
			}
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error {
				select {
				case entered <- struct{}{}:
				default:
				}
				return waitInlineStep(ctx, release)
			})
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("no worker claim")
			}
			if mode == "off" {
				f.rule["state"] = "off"
				f.setRule()
			} else {
				f.h.expect(204, "DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
			}
			close(release)
			released = true
			if mode == "foreground" {
				n := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/other/a.txt", nil)
				f.download = "/api/v1/nodes/" + n["id"].(string) + "/download"
				f.read("FIRST")
				f.runs(1)
			} else {
				checkSQL(t, f, "SELECT state='cancelled' FROM transform_runs")
				checkSQL(t, f, "SELECT count(*)=0 FROM transform_results")
			}
		})
	}
}

func TestTransformFailureNames(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, func(ctx context.Context, s inlineStep) error { return fmt.Errorf("bad conversion") })
	f.reader.expect(502, "GET", f.download, nil)
	row := list(f.h.ok("GET", "/api/v1/transforms/runs", nil)["items"])[0]
	if row["failed_step_op"] != "test.copy" {
		t.Error(row)
	}
	run := f.readerRun(f.h)
	history := list(run["steps"])[0]
	plan := list(run["plan"].(map[string]any)["steps"])[0]
	if history["step_id"] != "copy: source/a.txt" || plan["id"] != history["step_id"] {
		t.Error(history, plan)
	}
	caps := f.reader.user["capabilities"].(map[string]any)
	caps["manage_transforms"] = true
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.reader.user["id"].(string), map[string]any{"capabilities": caps})
	f.h.ok("PATCH", "/api/v1/nodes/"+f.item, map[string]any{"restricted": true})
	row = list(f.reader.ok("GET", "/api/v1/transforms/runs", nil)["items"])[0]
	if _, ok := row["item_path"]; ok {
		t.Fatal("hidden item path", row)
	}
	f.h.ok("PATCH", "/api/v1/nodes/"+f.rule["anchor_id"].(string), map[string]any{"restricted": true})
	res := f.reader.expect(409, "DELETE", "/api/v1/transforms/"+f.rule["transform_id"].(string), nil)
	if len(list(res["bindings"])) != 0 {
		t.Fatal("hidden rule", res)
	}
	tr := list(f.reader.ok("GET", "/api/v1/transforms", nil)["items"])[0]
	if tr["binding_count"] != float64(0) {
		t.Fatal("hidden rule count", tr)
	}
}
