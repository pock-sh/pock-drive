package e2e

import (
	"fmt"
	"net/url"
	"testing"
	"time"
)

// Heavy tag reads run with a time budget: out of time they answer 503
// query_timeout, never a 500, and a tagging request goes ahead without its
// hints unless it was strict.
func TestTagReadsAreBounded(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	proj := ch.mkdir(ch.root(), "Bounded")
	var files []string
	for i := 0; i < 3; i++ {
		id := ch.upload(proj, fmt.Sprintf("f%d.txt", i), "text/plain", []byte("x"))["id"].(string)
		ch.tag(id, map[string]any{"add": []string{"stage:draft", "kind.drawing"}})
		files = append(files, id)
	}
	heavy := []string{
		"/api/v1/tags",
		"/api/v1/tags?q=stage",
		"/api/v1/tags/values?name=stage",
		"/api/v1/tags/facets?folder_id=" + proj,
		"/api/v1/tags/facets?folder_id=" + proj + "&tag=stage:draft",
		"/api/v1/nodes/" + files[0] + "/tag-suggestions",
		"/api/v1/search?folder_id=" + proj + "&sort=tag:stage",
	}
	for _, p := range heavy {
		ch.ok("GET", p, nil)
	}
	// No time at all: every one with a budget is cut short, cleanly (the
	// sort is one statement, with the statement's timeout only: below).
	e.svc.TagQueryTimeout = time.Nanosecond
	for _, p := range heavy[:len(heavy)-1] {
		if msg := ch.errOf(503, "query_timeout", "GET", p, nil); msg == "" {
			t.Fatalf("%s: no message", p)
		}
	}
	// A browse without a tag sort is not one of them.
	ch.ok("GET", "/api/v1/search?folder_id="+proj, nil)
	// Tagging goes ahead without hints; strict, which relies on them, doesn't.
	res := ch.tag(files[0], map[string]any{"add": []string{"kind.drawingz"}})
	if hints := list(res["hints"]); len(hints) != 0 || !contains(tagStrings(list(res["tags"])), "kind.drawingz") {
		t.Fatalf("write without hints: %v", res)
	}
	ch.errOf(503, "query_timeout", "POST", "/api/v1/nodes/"+files[1]+"/tags", map[string]any{"add": []string{"kind.drawinge"}, "strict": true})
	if contains(tagStrings(tagsOf(ch, files[1])), "kind.drawinge") {
		t.Fatal("a strict request that couldn't be checked wrote its tag")
	}

	// A real statement cut short by Postgres: a tag sort over many nodes
	// with a millisecond to spare.
	e.exec(`WITH made AS (
			INSERT INTO nodes (id, parent_id, kind, name) SELECT gen_random_uuid(), $1, 'folder', 'bulk ' || g FROM generate_series(1, 20000) g RETURNING id)
		INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		SELECT p.ancestor_id, m.id, p.depth + 1 FROM made m CROSS JOIN node_paths p WHERE p.descendant_id = $1
		UNION ALL SELECT id, id, 0 FROM made`, proj)
	e.svc.TagQueryTimeout = time.Millisecond
	ch.errOf(503, "query_timeout", "GET", "/api/v1/search?folder_id="+proj+"&sort=tag:stage&limit=200", nil)
	e.svc.TagQueryTimeout = 0
	ch.ok("GET", "/api/v1/search?folder_id="+proj+"&sort=tag:stage", nil)
	// Strict checks a bounded number of new names for near-duplicates.
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, fmt.Sprintf("fresh%d.name", i))
	}
	ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+files[2]+"/tags", map[string]any{"add": many, "strict": true})
	ch.tag(files[2], map[string]any{"add": many})
	hinted := ch.tag(files[2], map[string]any{"add": []string{"kind.drawings"}})
	if len(list(hinted["hints"])) == 0 {
		t.Fatalf("hints are back: %v", hinted)
	}
}

// Without words too, facets re-count at most six filter groups; a group
// past those lists only the values already chosen.
func TestTagFacetRecountCap(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	proj := ch.mkdir(ch.root(), "Facet cap")
	const groups = 7
	// One file with every property at "a"; for each property one more file
	// that differs only there ("b").
	var filters []string
	for k := 0; k <= groups; k++ {
		var tags []string
		for p := 1; p <= groups; p++ {
			v := "a"
			if p == k {
				v = "b"
			}
			tags = append(tags, fmt.Sprintf("p%d:%s", p, v))
		}
		id := ch.upload(proj, fmt.Sprintf("f%d.txt", k), "text/plain", []byte("x"))["id"].(string)
		ch.tag(id, map[string]any{"add": tags})
		if k == 0 {
			filters = tags
		}
	}
	f := ch.ok("GET", "/api/v1/tags/facets?"+url.Values{"folder_id": {proj}, "tag": filters}.Encode(), nil)
	if num(f["total"]) != 1 {
		t.Fatalf("total: %v", f)
	}
	props := byKey(list(f["properties"]), "name")
	for p := 1; p <= groups; p++ {
		got := valueCounts(props[fmt.Sprintf("p%d", p)])
		want := map[string]float64{"a": 1, "b": 1}
		if p > 6 {
			want = map[string]float64{"a": 1}
		}
		if !sameCounts(got, want) {
			t.Fatalf("p%d: got %v, want %v", p, got, want)
		}
	}
}
