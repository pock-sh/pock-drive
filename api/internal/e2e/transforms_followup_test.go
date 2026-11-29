package e2e

import (
	"strings"
	"testing"
)

// Run JSON carries what the admin screens show: background work, the class,
// promotion, hand-off, the unserved interval and who started it.
func TestTransformRunFields(t *testing.T) {
	f := transformReadFixture(t)
	f.h.expect(202, "POST", f.build, nil)
	const runs = "/api/v1/transforms/runs"
	check := func(r map[string]any, eager bool, by any) {
		t.Helper()
		for _, k := range []string{"eager", "class", "promoted_at", "handed_off_at", "unserved_since", "started_by"} {
			if _, ok := r[k]; !ok {
				t.Errorf("run lacks %s: %v", k, r)
			}
		}
		if r["eager"] != eager || r["class"] != "inline" {
			t.Errorf("run: %v", r)
		}
		if by == nil {
			if r["started_by"] != nil {
				t.Errorf("started_by: %v", r["started_by"])
			}
			return
		}
		ref, _ := r["started_by"].(map[string]any)
		if ref == nil || ref["id"] != by || ref["name"] == "" || ref["name"] == nil {
			t.Errorf("started_by: %v", r["started_by"])
		}
	}
	listed := list(f.h.ok("GET", runs, nil)["items"])
	if len(listed) != 1 {
		t.Fatalf("runs: %v", listed)
	}
	id := listed[0]["id"].(string)
	check(listed[0], false, f.h.user["id"])
	check(f.h.ok("GET", runs+"/"+id, nil), false, f.h.user["id"])
	if listed[0]["promoted_at"] != nil || listed[0]["unserved_since"] != nil || listed[0]["handed_off_at"] != nil {
		t.Errorf("times: %v", listed[0])
	}

	// A background run has no reader behind it.
	f.exec(`UPDATE transform_runs SET eager=true,started_by=NULL,promoted_at=now(),unserved_since=now(),handed_off_at=now()`)
	ch := grantTransforms(f.env, f.h, member)
	for _, c := range []*client{f.h, ch} {
		listed = list(c.ok("GET", runs, nil)["items"])
		if len(listed) != 1 {
			t.Fatalf("runs: %v", listed)
		}
		for _, r := range []map[string]any{listed[0], c.ok("GET", runs+"/"+id, nil)} {
			check(r, true, nil)
			if r["promoted_at"] == nil || r["unserved_since"] == nil || r["handed_off_at"] == nil {
				t.Errorf("times: %v", r)
			}
		}
	}
	// Visibility is unchanged: an unreadable anchor hides the run.
	f.h.ok("PATCH", "/api/v1/nodes/"+f.rule["anchor_id"].(string), map[string]any{"restricted": true})
	if got := list(ch.ok("GET", runs, nil)["items"]); len(got) != 0 {
		t.Errorf("hidden run listed: %v", got)
	}
	ch.expect(404, "GET", runs+"/"+id, nil)
}

func TestTransformWorkers(t *testing.T) {
	f := transformReadFixture(t)
	const route = "/api/v1/transforms/workers"
	f.reader.expect(403, "GET", route, nil)
	f.exec(`INSERT INTO transform_workers(id,kinds,providers,seen_at) VALUES('gone',ARRAY['transform.dedicated.test'],'{"test":"old"}',now()-interval '3 minutes')`)
	f.exec(`INSERT INTO transform_workers(id,kinds,providers) VALUES('probe-only','{}','{"test":"test-digest-1"}')`)
	f.h.expect(202, "POST", f.build, nil)
	f.exec(`INSERT INTO transform_runs(id,key,class,state,plan,queued_at,started_at) VALUES(gen_random_uuid(),'k-running','job','running','{}',now(),now())`)
	f.exec(`INSERT INTO jobs(kind,payload,status) SELECT 'transform.job',jsonb_build_object('run_id',id::text),'running' FROM transform_runs WHERE key='k-running'`)
	f.exec(`INSERT INTO transform_runs(id,key,class,state,plan) VALUES(gen_random_uuid(),'k-dedicated','dedicated','queued','{}')`)
	f.exec(`INSERT INTO jobs(kind,payload) SELECT 'transform.dedicated.test',jsonb_build_object('run_id',id::text) FROM transform_runs WHERE key='k-dedicated'`)
	for _, c := range []*client{f.h, grantTransforms(f.env, f.h, member)} {
		got := c.ok("GET", route, nil)
		served, _ := got["served"].([]any)
		if len(served) != 2 || served[0] != "transform.inline" || served[1] != "transform.job" {
			t.Errorf("served: %v", got["served"])
		}
		workers := list(got["workers"])
		ids := []string{}
		for _, w := range workers {
			ids = append(ids, w["id"].(string))
		}
		if strings.Join(ids, ",") != "fake,probe-only" {
			t.Fatalf("workers: %v", workers)
		}
		w := workers[0]
		providers := list(w["providers"])
		if len(providers) != 1 || providers[0]["id"] != "test" || providers[0]["digest"] != "test-digest-1" ||
			w["started_at"] == nil || w["seen_at"] == nil || len(w["kinds"].([]any)) != 2 {
			t.Errorf("worker: %v", w)
		}
		kinds := map[string]map[string]any{}
		for _, k := range list(got["kinds"]) {
			kinds[k["kind"].(string)] = k
		}
		want := map[string][3]any{
			"transform.inline":         {true, float64(1), float64(0)},
			"transform.job":            {true, float64(0), float64(1)},
			"transform.dedicated.test": {false, float64(1), float64(0)},
		}
		if len(kinds) != len(want) {
			t.Errorf("kinds: %v", got["kinds"])
		}
		for kind, w := range want {
			k := kinds[kind]
			if k == nil || k["served"] != w[0] || k["queued"] != w[1] || k["running"] != w[2] {
				t.Errorf("%s: %v", kind, k)
			}
		}
	}
}

// Seal state comes with the node: who sealed the folder that carries it and
// when, and, below it, which folder that is (when the reader can open it).
func TestSealedNodeFields(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	lib := h.mkdir(h.root(), "Library")
	pub := h.mkdir(lib, "Release")
	inner := h.mkdir(pub, "inner")
	deep := h.mkdir(inner, "deep")
	h.upload(inner, "a.txt", "text/plain", []byte("a"))
	h.expect(204, "POST", "/api/v1/nodes/"+pub+"/seal", nil)
	node := func(c *client, id string) map[string]any {
		t.Helper()
		return c.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
	}
	own := func(n map[string]any) {
		t.Helper()
		by, _ := n["sealed_by"].(map[string]any)
		if n["sealed"] != true || n["sealed_at"] == nil || by == nil || by["id"] != h.user["id"] || by["name"] == "" || n["sealed_via"] != nil {
			t.Errorf("sealing folder: %v", n)
		}
	}
	via := func(n map[string]any, want bool) {
		t.Helper()
		v, _ := n["sealed_via"].(map[string]any)
		if n["sealed"] != true || n["sealed_at"] != nil || n["sealed_by"] != nil || want != (v != nil) || v != nil && (v["id"] != pub || v["name"] != "Release") {
			t.Errorf("inside: %v", n)
		}
	}
	own(node(h, pub))
	via(node(h, inner), true)
	via(node(h, deep), true)
	for _, n := range list(h.ok("GET", "/api/v1/nodes/"+lib+"/children", nil)["items"]) {
		own(n)
	}
	children := list(h.ok("GET", "/api/v1/nodes/"+inner+"/children", nil)["items"])
	if len(children) != 2 {
		t.Fatalf("children: %v", children)
	}
	for _, n := range children {
		via(n, true)
	}
	if n := node(h, lib); n["sealed"] != nil || n["sealed_at"] != nil || n["sealed_via"] != nil {
		t.Errorf("above: %v", n)
	}

	// A nested seal of its own still names the folder above that carries one.
	h.expect(204, "POST", "/api/v1/nodes/"+deep+"/seal", nil)
	n := node(h, deep)
	if v, _ := n["sealed_via"].(map[string]any); n["sealed_at"] == nil || v == nil || v["id"] != pub {
		t.Errorf("nested: %v", n)
	}

	// Someone who can open only the inner folder isn't told the sealed one's name.
	ch := e.as(member)
	h.ok("PATCH", "/api/v1/nodes/"+lib, map[string]any{"restricted": true})
	h.ok("POST", "/api/v1/nodes/"+inner+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "viewer"})
	via(node(ch, inner), false)
	for _, n := range list(ch.ok("GET", "/api/v1/nodes/"+inner+"/children", nil)["items"]) {
		if n["kind"] == "file" {
			via(n, false)
		}
	}
	// A token for the inner folder alone isn't either, even for an admin.
	tok := h.withToken(h.tokenFor("inner only", map[string]any{"root_node_id": inner}))
	via(node(tok, inner), false)
	for _, n := range list(tok.ok("GET", "/api/v1/nodes/"+inner+"/children", nil)["items"]) {
		if n["kind"] == "file" {
			via(n, false)
		}
	}
}

func problemAt(body map[string]any, path string) bool {
	for _, p := range list(body["problems"]) {
		if p["path"] == path {
			return true
		}
	}
	return false
}

// Every bad override key is reported where it is; folder-name parameter
// problems are always problems under params.<name>.
func TestBindingProblemPaths(t *testing.T) {
	e := setup(t, "")
	seedTestProvider(e)
	h := e.as(admin)
	tr := h.expect(201, "POST", "/api/v1/transforms", map[string]any{"name": "Copy", "graph": copyGraph()})
	base := func() map[string]any {
		return map[string]any{"anchor_id": h.root(), "pattern": "*", "folder_name": "out", "transform_id": tr["id"]}
	}
	b := base()
	b["settings"] = map[string]any{"copy": map[string]any{"quality": "high", "typo": 4, "other": true}}
	for _, suffix := range []string{"/preview", ""} {
		got := h.expect(422, "POST", "/api/v1/transforms/bindings"+suffix, b)
		for _, path := range []string{"settings.copy.quality", "settings.copy.typo", "settings.copy.other"} {
			if !problemAt(got, path) {
				t.Errorf("%s: no problem at %s: %v", suffix, path, got)
			}
		}
	}

	quality := func(extra map[string]any) map[string]any {
		p := map[string]any{"setting": "copy.quality", "values": []int{1, 2}}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	cases := []struct {
		name, folder string
		params       map[string]any
		want         []string
	}{
		{"unused", "out-{q}", map[string]any{"q": quality(nil), "extra": map[string]any{"setting": "copy.quality", "values": []int{3}}}, []string{"params.extra"}},
		{"unknown", "out-{nope}", map[string]any{"q": quality(nil)}, []string{"params.nope"}},
		{"duplicate setting", "out-{a}-{b}", map[string]any{"a": quality(nil), "b": quality(nil)}, []string{"params.b.setting"}},
		{"bad preset", "out-{q}", map[string]any{"q": quality(map[string]any{"presets": []int{9}})}, []string{"params.q.presets"}},
		{"bad setting path", "out-{q}", map[string]any{"q": map[string]any{"setting": "quality", "values": []int{1}}}, []string{"params.q.setting"}},
		{"bad range", "out-{q}", map[string]any{"q": map[string]any{"setting": "copy.quality", "min": 5, "max": 1}}, []string{"params.q.min"}},
	}
	for _, c := range cases {
		b := base()
		b["folder_name"], b["params"] = c.folder, c.params
		for _, suffix := range []string{"/preview", ""} {
			got := h.expect(422, "POST", "/api/v1/transforms/bindings"+suffix, b)
			if len(list(got["problems"])) == 0 {
				t.Errorf("%s%s: no problems: %v", c.name, suffix, got)
				continue
			}
			for _, p := range list(got["problems"]) {
				if path, _ := p["path"].(string); !strings.HasPrefix(path, "params.") {
					t.Errorf("%s%s: problem outside params: %v", c.name, suffix, p)
				}
			}
			for _, path := range c.want {
				if !problemAt(got, path) {
					t.Errorf("%s%s: no problem at %s: %v", c.name, suffix, path, got)
				}
			}
		}
	}
}
