package e2e

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const freezes = "/api/v1/transforms/freezes"

func publication(f *readFixture, name string) string {
	id := f.h.mkdir(f.h.root(), name)
	f.h.expect(201, "POST", "/api/v1/nodes/"+id+"/shortcuts", map[string]any{"target_id": f.item})
	return id
}

func waitFreeze(f *readFixture, id string, total int) {
	f.t.Helper()
	f.svc.FreezeEvery = 10 * time.Millisecond
	for until := time.Now().Add(20 * time.Second); ; {
		runFreezes(f)
		v := f.h.ok("GET", freezes+"/"+id, nil)
		if v["state"] == "ready" && v["built"] == float64(total) && v["total"] == float64(total) && v["failed"] == float64(0) {
			return
		}
		if v["state"] == "failed" || time.Now().After(until) {
			f.t.Fatalf("freeze progress: %v", v)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestTransformPublicationPaths(t *testing.T) {
	f := transformReadFixture(t)
	p := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	d := f.dav(f.reader.tokenFor("paths", nil))
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview/a.txt", nil)
	if n["id"] != f.ref {
		t.Fatal(n)
	}
	for rel, want := range map[string]string{"preview/a.txt": "FIRST", "source/a.txt": "first"} {
		if got := string(f.reader.fetch("/api/v1/files/n/" + p + "/Item/" + rel)); got != want {
			t.Fatal(got)
		}
		for _, prefix := range []string{"/dav/Release", "/dav/_id/" + p} {
			b, _ := d.expect(200, "GET", prefix+"/Item/"+rel, nil, nil)
			if string(b) != want {
				t.Fatal(string(b))
			}
		}
	}
	d.expect(404, "PROPFIND", "/dav/_id", nil, map[string]string{"Depth": "1"})
	f.h.expect(201, "POST", "/api/v1/nodes/"+f.item+"/shortcuts", map[string]any{"target_id": p})
	f.reader.expect(404, "GET", "/api/v1/resolve?path=/Release/Item/Release/Item/preview", nil)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.item, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", "/api/v1/files/n/"+p+"/Item/source/a.txt", nil)
	if n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item", nil); n["kind"] != "shortcut" || n["target"] != nil {
		t.Fatal(n)
	}
}

func TestTransformPublicationFreeze(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, nil)
	p := publication(f, "First")
	q := publication(f, "Next")
	f.read("FIRST")
	arg := freezeOf(p)
	f.reader.expect(403, "POST", freezes, arg)
	f.h.ok("PATCH", "/api/v1/admin/users/"+f.reader.user["id"].(string), map[string]any{"capabilities": map[string]bool{"manage_transforms": true}})
	secret := f.h.mkdir(f.h.root(), "Secret")
	f.h.ok("PATCH", "/api/v1/nodes/"+secret, map[string]bool{"restricted": true})
	f.reader.expect(404, "POST", freezes, freezeOf(secret))
	// Freezing needs Manager rank on the folder, as sealing does.
	f.reader.expect(403, "POST", freezes, arg)
	f.h.ok("POST", "/api/v1/nodes/"+p+"/grants", map[string]any{"principal_type": "user", "principal_id": f.reader.user["id"], "role": "manager"})
	id := f.reader.ok("POST", freezes, arg)["id"].(string)
	waitFreeze(f, id, 1)
	f.h.expect(409, "POST", freezes, arg)
	if n := f.h.ok("GET", "/api/v1/nodes/"+p, nil)["node"].(map[string]any); n["frozen_at"] == nil {
		t.Fatal(n)
	}
	d := f.dav(f.reader.tokenFor("frozen", nil))
	check := func(name, folder, want string) {
		t.Helper()
		n := f.reader.ok("GET", "/api/v1/resolve?path=/"+name+"/Item/preview/a.txt", nil)
		if n["frozen"] != true {
			t.Fatal(n)
		}
		info := f.reader.ok("GET", "/api/v1/transforms/resolve/"+n["id"].(string), nil)
		if info["binding"].(map[string]any)["id"] != f.binding {
			t.Fatal(info)
		}
		if got := string(f.reader.fetch("/api/v1/files/n/" + folder + "/Item/preview/a.txt")); got != want {
			t.Fatal(got)
		}
		for _, base := range []string{"/dav/" + name, "/dav/_id/" + folder} {
			b, _ := d.expect(200, "GET", base+"/Item/preview/a.txt", nil, nil)
			if string(b) != want {
				t.Fatal(string(b))
			}
		}
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("second"))
	f.read("SECOND")
	check("First", p, "FIRST")
	f.rule["settings"] = map[string]any{"upper": map[string]string{"suffix": "!"}}
	f.setRule()
	f.read("SECOND!")
	check("First", p, "FIRST")
	id2 := f.h.ok("POST", freezes, freezeOf(q))["id"].(string)
	waitFreeze(f, id2, 1)
	f.exec("UPDATE transform_providers SET digest='changed'")
	f.state("not_built")
	check("First", p, "FIRST")
	f.h.ok("DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
	f.exec("UPDATE transform_results SET created_at=now()-interval '2 years',last_read_at=NULL")
	for range 2 {
		if err := f.svc.ReapTransformRuns(f.ctx); err != nil {
			t.Fatal(err)
		}
		f.exec("UPDATE transform_objects SET unreferenced_since=now()-interval '2 days' WHERE unreferenced_since IS NOT NULL")
	}
	check("First", p, "FIRST")
	var retained int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM transform_frozen f JOIN transform_results r ON r.key=f.result_key JOIN transform_objects o ON o.sha256=f.sha256 WHERE f.kind='file' AND o.unreferenced_since IS NULL`).Scan(&retained); err != nil || retained != 2 {
		t.Fatal(retained, err)
	}
	check("Next", q, "SECOND!")
	l := list(f.h.ok("GET", freezes+"?folder_id="+p, nil)["items"])
	if len(l) != 1 || l[0]["id"] != id {
		t.Fatal(l)
	}
	f.reader.expect(403, "DELETE", freezes+"/"+id, nil)
	f.h.expect(204, "DELETE", freezes+"/"+id, nil)
	f.reader.expect(404, "GET", "/api/v1/resolve?path=/First/Item/preview/a.txt", nil)
	var audited bool
	if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT FROM events WHERE actor_id=$1 AND node_id=$2 AND data->>'freeze_id'=$3)", f.h.user["id"], p, id).Scan(&audited); err != nil || !audited {
		t.Fatal(audited, err)
	}
}

func TestTransformFreezeJobProgress(t *testing.T) {
	f := transformReadFixture(t)
	p := f.rule["anchor_id"].(string)
	for i := range 7 {
		item := f.h.mkdir(p, fmt.Sprintf("Item-%d", i))
		src := f.h.mkdir(item, "source")
		for j := range 10 {
			f.h.upload(src, fmt.Sprintf("%d.txt", j), "text/plain", []byte("more"))
		}
	}
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.rule["on_miss"] = "fail"
	f.setRule()
	v := f.h.ok("POST", freezes, freezeOf(p))
	if v["state"] != "building" || v["captured"] != false || v["total"] != float64(0) {
		t.Fatal(v)
	}
	// Capture is background work, in batches.
	f.svc.FreezeEvery = 10 * time.Millisecond
	runFreezes(f)
	if v = f.h.ok("GET", freezes+"/"+v["id"].(string), nil); v["state"] != "building" || v["captured"] != true || v["built"] != float64(0) || v["total"] != float64(71) {
		t.Fatal(v)
	}
	if c, _, h := f.reader.raw("GET", "/api/v1/files/n/"+p+"/Item/preview/a.txt", nil, nil); c != 503 || h.Get("Retry-After") == "" {
		t.Fatal(c, h)
	}
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("changed during freeze"))
	var steps atomic.Int32
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	fakeInlineWorker(f.env, func(ctx context.Context, _ inlineStep) error {
		if steps.Add(1) > 8 {
			return waitInlineStep(ctx, gate)
		}
		return nil
	})
	for limit := time.Now().Add(8 * time.Second); ; {
		runFreezes(f)
		progress := f.h.ok("GET", freezes+"/"+v["id"].(string), nil)
		built := progress["built"].(float64)
		if built > 0 && built < 71 && progress["state"] == "building" {
			break
		}
		if time.Now().After(limit) {
			t.Fatal(progress)
		}
		time.Sleep(25 * time.Millisecond)
	}
	release()
	waitFreeze(f, v["id"].(string), 71)
	if got := string(f.reader.fetch("/api/v1/files/n/" + p + "/Item/preview/a.txt")); got != "FIRST" {
		t.Fatal(got)
	}
}

func TestTransformMountPublicationParity(t *testing.T) {
	f := transformReadFixture(t)
	rule := maps.Clone(f.rule)
	rule["folder_name"] = "size-{q}"
	rule["params"] = map[string]any{"q": map[string]any{"setting": "copy.quality", "values": []int{1, 2, 3}, "presets": []int{1, 3}}}
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", rule)
	f.h.mkdir(f.item, "SIZE-1")
	outer := maps.Clone(f.rule)
	outer["anchor_id"] = f.h.root()
	outer["pattern"] = "Library/*"
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", outer)
	outer["folder_name"] = "disabled"
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", outer)
	outer["anchor_id"] = f.rule["anchor_id"]
	outer["pattern"] = "*"
	outer["state"] = "off"
	f.h.expect(201, "POST", "/api/v1/transforms/bindings", outer)
	m := f.linkMount(f.reader, "PARITY", false)
	got := map[string]string{}
	for path, n := range entries(m.ok("GET", "/api/mount/v1/manifest", nil)) {
		if n["generated"] == true {
			got[strings.TrimPrefix(path, "/Library/Item/")] = n["id"].(string)
		}
	}
	want := map[string]string{}
	for name, n := range byName(f.reader.ok("GET", "/api/v1/nodes/"+f.item+"/children", nil)) {
		if n["generated"] != nil {
			want[name] = n["id"].(string)
		}
	}
	if len(want) != 2 || want["size-3"] == "" || want["preview"] == "" || !maps.Equal(got, want) {
		t.Fatalf("manifest %v listing %v", got, want)
	}
	root := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/size-2", nil)
	children, _ := generatedListing(t, m, root["id"].(string))
	if children["a.txt"] == nil {
		t.Fatal(children)
	}
}

func TestTransformFreezeParameterNames(t *testing.T) {
	f := transformReadFixture(t)
	f.rule["folder_name"] = "size-{q}"
	f.rule["params"] = map[string]any{"q": map[string]any{"setting": "copy.quality", "values": []int{1, 2, 3, 4}, "presets": []int{1, 3}}}
	f.setRule()
	p := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	f.reader.expect(202, "POST", f.build+"?path=size-2", nil)
	for until := time.Now().Add(5 * time.Second); ; {
		var done bool
		if err := f.pool.QueryRow(f.ctx, "SELECT EXISTS(SELECT FROM transform_built_folders WHERE concrete_name='size-2')").Scan(&done); err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		if time.Now().After(until) {
			t.Fatal("concrete build never published")
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.exec("DELETE FROM transform_runs WHERE state='done'")
	f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/size-4/a.txt", nil)
	v := f.h.ok("POST", freezes, freezeOf(p))
	waitFreeze(f, v["id"].(string), 3)
	f.h.ok("DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
	for _, name := range []string{"size-1", "size-2", "size-3"} {
		if got := string(f.reader.fetch("/api/v1/files/n/" + p + "/Item/" + name + "/a.txt")); got != "FIRST" {
			t.Fatal(got)
		}
	}
	f.reader.expect(404, "GET", "/api/v1/files/n/"+p+"/Item/size-4/a.txt", nil)
}

func TestTransformFreezeProbe(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations}',(manifest->'operations')||
 '[{"id":"test.names","class":"inline","deterministic":true,"inputs":[{"name":"in","kind":"any"}],"outputs":[{"name":"list","kind":"json"}]},
 {"id":"test.extract","class":"job","inputs":[{"name":"in","kind":"any"}],"outputs":[{"name":"files","kind":"any","set":true}]}]')`)
	g := copyGraph()
	node := func(id, op string) map[string]any {
		return map[string]any{"id": id, "op": op, "each": "src", "in": map[string]any{"in": map[string]string{"input": "src"}}}
	}
	g["nodes"] = []any{node("p", "test.names"), node("n", "test.extract")}
	g["outputs"] = []any{map[string]any{"path": "{src.stem}/", "probe": map[string]string{"node": "p", "port": "list"}, "from": map[string]string{"node": "n", "port": "files"}}}
	f.h.ok("PUT", "/api/v1/transforms/"+f.rule["transform_id"].(string), map[string]any{"name": "probe", "graph": g})
	p := publication(f, "Release")
	v := f.h.ok("POST", freezes, freezeOf(p))
	runFreezes(f) // captured before the binding goes
	f.h.ok("DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
	fakeInlineWorker(f.env, nil)
	waitFreeze(f, v["id"].(string), 1)
	if b := string(f.reader.fetch("/api/v1/files/n/" + p + "/Item/preview/a/member.txt")); b != "first" {
		t.Fatal(b)
	}
	d := f.dav(f.reader.tokenFor("probe", nil))
	if names := davNames(d.propfind("/dav/Release/Item/preview/a", "1")); len(names) != 1 || names[0] != "member.txt" {
		t.Fatal(names)
	}
}

func TestTransformConcurrentFreeze(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	type result struct {
		code int
		body string
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			c, b, _ := f.h.do("POST", freezes, freezeOf(pub))
			results <- result{c, string(b)}
		}()
	}
	codes := map[int]int{}
	for range 2 {
		r := <-results
		codes[r.code]++
		if r.code != 201 && r.code != 409 {
			t.Fatal(r)
		}
	}
	if codes[201] != 1 || codes[409] != 1 {
		t.Fatal(codes)
	}
}

func TestTransformFreezeReadAccess(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	fakeInlineWorker(f.env, nil)
	v := f.h.ok("POST", freezes, freezeOf(pub))
	waitFreeze(f, v["id"].(string), 1)
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview/a.txt", nil)
	dl := "/api/v1/nodes/" + n["id"].(string) + "/download"
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", dl, nil)
	f.reader.expect(404, "GET", "/api/v1/resolve?path=/Release/Item/preview", nil)
	f.h.ok("PATCH", "/api/v1/nodes/"+f.src, map[string]any{"restricted": false})
	f.h.ok("PATCH", "/api/v1/nodes/"+pub, map[string]any{"restricted": true})
	f.reader.expect(404, "GET", dl, nil)
	f.reader.expect(404, "GET", "/api/v1/resolve?path=/Release/Item/preview", nil)
	f.read("FIRST")
}

func TestTransformFreezeFailure(t *testing.T) {
	f := transformReadFixture(t)
	fakeInlineWorker(f.env, func(context.Context, inlineStep) error { return errors.New("broken input") })
	v := f.h.ok("POST", freezes, freezeOf(f.item))
	got := settle(f, v["id"].(string))
	failures := list(got["failures"])
	if got["state"] != "failed" || got["total"] != float64(1) || got["failed"] != float64(1) || got["built"] != float64(0) || len(failures) != 1 || failures[0]["path"] != "preview/a.txt" {
		t.Fatal(got)
	}
	f.reader.expect(502, "GET", "/api/v1/files/n/"+f.item+"/preview/a.txt", nil)
}

func TestTransformMountFrozenFolder(t *testing.T) {
	f := transformReadFixture(t)
	m := f.linkMount(f.reader, "PUBLICATION", true)
	fakeInlineWorker(f.env, nil)
	v := f.h.ok("POST", freezes, freezeOf(f.rule["anchor_id"].(string)))
	waitFreeze(f, v["id"].(string), 1)
	f.h.ok("DELETE", "/api/v1/transforms/bindings/"+f.binding, nil)
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview", nil)
	manifest := entries(m.ok("GET", "/api/mount/v1/manifest", nil))
	if manifest["/Library/Item/preview"]["id"] != n["id"] {
		t.Fatal(manifest["/Library/Item/preview"], n)
	}
	children, _ := generatedListing(t, m, n["id"].(string))
	code, data, _ := m.mountRequest("GET", "/api/mount/v1/nodes/"+children["a.txt"]["id"].(string)+"/content", nil)
	if code != 200 || data != "FIRST" {
		t.Fatal(code, data)
	}
}

func TestTransformFreezeResumes(t *testing.T) {
	f := transformReadFixture(t)
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.exec("DELETE FROM transform_workers")
	v := f.h.ok("POST", freezes, freezeOf(f.item))
	if v["state"] != "building" {
		t.Fatal(v)
	}
	// Exercise the background scheduler, without a status request or open.
	f.svc.FreezeEvery = 10 * time.Millisecond
	fakeInlineWorker(f.env, nil)
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() { defer close(done); f.runner.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for until := time.Now().Add(8 * time.Second); ; {
		var state string
		if err := f.pool.QueryRow(f.ctx, "SELECT state FROM transform_freezes WHERE id=$1", v["id"]).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == "ready" {
			break
		}
		if time.Now().After(until) {
			t.Fatal(state)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := string(f.reader.fetch("/api/v1/files/n/" + f.item + "/preview/a.txt")); got != "FIRST" {
		t.Fatal(got)
	}
}

// Until a freeze is ready its folder serves live results: a reader during
// the build gets the live bytes, and the frozen ones once it is ready.
func TestTransformConcurrentFreezeRead(t *testing.T) {
	f := transformReadFixture(t)
	pub := publication(f, "Release")
	f.exec(`UPDATE transform_providers SET manifest=jsonb_set(manifest,'{operations,1,class}','"job"')`)
	f.exec("DELETE FROM transform_workers")
	v := f.h.ok("POST", freezes, freezeOf(pub))
	f.svc.FreezeEvery = 10 * time.Millisecond
	runFreezes(f)
	if got := f.h.ok("GET", freezes+"/"+v["id"].(string), nil); got["state"] != "building" || got["captured"] != true {
		t.Fatal(got)
	}
	if n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview/a.txt", nil); n["id"] != f.ref || n["frozen"] == true {
		t.Fatal(n)
	}
	if n := f.reader.ok("GET", "/api/v1/nodes/"+f.item+"?publication="+pub, nil)["node"].(map[string]any); n["publication_state"] != "building" {
		t.Fatal(n)
	}
	fakeInlineWorker(f.env, nil)
	waitFreeze(f, v["id"].(string), 1)
	f.h.uploadOver(f.src, "a.txt", "text/plain", []byte("new version"))
	n := f.reader.ok("GET", "/api/v1/resolve?path=/Release/Item/preview/a.txt", nil)
	if c, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil); n["id"] == f.ref || c != 200 || string(b) != "FIRST" {
		t.Fatal(n, c, string(b))
	}
}
