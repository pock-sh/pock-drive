package e2e

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestTagFilters(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	top := ch.mkdir(root, "Tag filters")
	file := func(parent, name string, tags ...string) string {
		e.t.Helper()
		id := ch.upload(parent, name, "application/octet-stream", []byte("x"))["id"].(string)
		if len(tags) > 0 {
			ch.tag(id, map[string]any{"add": tags})
		}
		return id
	}
	// search runs GET /search in a folder with repeated tag filters.
	search := func(c *client, folder string, extra url.Values, filters ...string) map[string]any {
		e.t.Helper()
		v := url.Values{"folder_id": {folder}}
		for k, xs := range extra {
			v[k] = xs
		}
		for _, f := range filters {
			v.Add("tag", f)
		}
		return c.ok("GET", "/api/v1/search?"+v.Encode(), nil)
	}
	names := func(c *client, folder string, filters ...string) []string {
		e.t.Helper()
		got := hitNames(search(c, folder, nil, filters...))
		slices.Sort(got)
		return got
	}
	want := func(t *testing.T, label string, got []string, exp ...string) {
		t.Helper()
		slices.Sort(exp)
		if !slices.Equal(got, exp) {
			t.Fatalf("%s: got %v, want %v", label, got, exp)
		}
	}
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}

	run("under", func(t *testing.T) {
		d := ch.mkdir(top, "under")
		file(d, "furniture", "model.category.furniture")
		file(d, "chair", "model.category.furniture.chair")
		file(d, "sized", "model.category.size:3")
		file(d, "exact", "model.category")
		file(d, "sibling", "model.categoryx")
		file(d, "other", "model.make:x")
		want(t, "prefix", names(ch, d, "model.category"), "furniture", "chair", "sized", "exact")
		want(t, "deeper", names(ch, d, "model.category.furniture"), "furniture", "chair")
	})

	run("like_escape", func(t *testing.T) {
		d := ch.mkdir(top, "like")
		file(d, "underscore", "a_b")
		file(d, "x", "axb")
		file(d, "below", "axb.c")
		want(t, "a_b", names(ch, d, "a_b"), "underscore")
		want(t, "-a_b", names(ch, d, "-a_b"), "x", "below")
	})

	run("eq_case_insensitive", func(t *testing.T) {
		d := ch.mkdir(top, "eq")
		file(d, "vitra", "maker:Vitra")
		file(d, "hay", "maker:HAY")
		file(d, "spaced", "maker:Herman Miller")
		file(d, "dotted", "ref:a:b.c")
		want(t, "upper", names(ch, d, "maker:VITRA"), "vitra")
		want(t, "lower", names(ch, d, "maker:hay"), "hay")
		want(t, "partial", names(ch, d, "maker:vit"))
		want(t, "spaces", names(ch, d, "maker:herman miller"), "spaced")
		want(t, "colons", names(ch, d, "ref:a:b.c"), "dotted")
	})

	run("any", func(t *testing.T) {
		d := ch.mkdir(top, "any")
		file(d, "one", "maker:vitra")
		file(d, "two", "maker:hay")
		file(d, "label", "maker")
		file(d, "none", "other")
		want(t, "any", names(ch, d, "maker:*"), "one", "two")
	})

	run("numeric", func(t *testing.T) {
		d := ch.mkdir(top, "numeric")
		file(d, "w50", "model.width:50")
		file(d, "w100", "model.width:100")
		file(d, "w120", "model.width:120.0")
		file(d, "wide", "model.width:wide")
		want(t, ">", names(ch, d, "model.width:>100"), "w120")
		want(t, ">=", names(ch, d, "model.width:>=100"), "w100", "w120")
		want(t, "<", names(ch, d, "model.width:<100"), "w50")
		want(t, "<=", names(ch, d, "model.width:<=100"), "w50", "w100")
		want(t, "..", names(ch, d, "model.width:50..100"), "w50", "w100")
		want(t, "text", names(ch, d, "model.width:wide"), "wide")
	})

	run("or_same_name_and_across", func(t *testing.T) {
		d := ch.mkdir(top, "orand")
		file(d, "vitra chair", "maker:vitra", "kind:chair")
		file(d, "hay chair", "maker:hay", "kind:chair")
		file(d, "vitra table", "maker:vitra", "kind:table")
		file(d, "muuto chair", "maker:muuto", "kind:chair")
		want(t, "or", names(ch, d, "maker:vitra", "maker:hay"), "vitra chair", "hay chair", "vitra table")
		want(t, "and", names(ch, d, "maker:vitra", "maker:hay", "kind:chair"), "vitra chair", "hay chair")
		want(t, "numeric or", names(ch, d, "maker:vitra", "maker:*", "kind:table"), "vitra table")
	})

	run("sibling_labels_or", func(t *testing.T) {
		d := ch.mkdir(top, "siblings")
		file(d, "chair", "cat.chair", "room.office")
		file(d, "table", "cat.table")
		file(d, "lamp", "cat.lamp", "room.office")
		file(d, "top", "cat")
		want(t, "siblings or", names(ch, d, "cat.chair", "cat.table"), "chair", "table")
		want(t, "groups and", names(ch, d, "cat.chair", "cat.table", "room.office"), "chair")
		// A top-level label is its own group: two of them AND.
		want(t, "top-level and", names(ch, d, "cat", "room"), "chair", "lamp")
	})

	run("negation", func(t *testing.T) {
		d := ch.mkdir(top, "negation")
		file(d, "vitra", "maker:vitra", "kind:chair")
		file(d, "hay", "maker:hay")
		file(d, "plain")
		want(t, "one", names(ch, d, "-maker:vitra"), "hay", "plain")
		want(t, "two and", names(ch, d, "-maker:vitra", "-maker:hay"), "plain")
		want(t, "with positive", names(ch, d, "maker:*", "-kind"), "hay")
	})

	run("inherited_matches", func(t *testing.T) {
		d := ch.mkdir(top, "inherited")
		proj := ch.mkdir(d, "Project")
		ch.tag(proj, map[string]any{"add": []string{"project.cbus", "status:draft"}})
		file(proj, "draft")
		file(proj, "done", "status:done")
		file(d, "outside")
		want(t, "label", names(ch, d, "project.cbus"), "Project", "draft", "done")
		// The file's own status shadows the folder's.
		want(t, "shadowed", names(ch, d, "status:draft"), "Project", "draft")
		want(t, "own", names(ch, d, "status:done"), "done")
		want(t, "negated shadow", names(ch, d, "-status:draft"), "done", "outside")
		want(t, "inside", names(ch, proj, "project.cbus"), "draft", "done")
	})

	run("with_q", func(t *testing.T) {
		d := ch.mkdir(top, "withq")
		file(d, "report alpha.bin", "k:1")
		file(d, "report beta.bin")
		file(d, "summary.bin", "k:1")
		got := hitNames(search(ch, d, url.Values{"q": {"report"}}, "k:1"))
		want(t, "narrowed", got, "report alpha.bin")
	})

	run("tag_token_in_q", func(t *testing.T) {
		d := ch.mkdir(top, "tokens")
		file(d, "report alpha.bin", "k:1")
		file(d, "report beta.bin")
		file(d, "summary.bin", "k:1")
		got := hitNames(search(ch, d, url.Values{"q": {"report tag:k:1"}}))
		want(t, "word and token", got, "report alpha.bin")
		got = hitNames(search(ch, d, url.Values{"q": {"tag:k:1"}}))
		slices.Sort(got)
		want(t, "token only browses", got, "report alpha.bin", "summary.bin")
		got = hitNames(search(ch, d, url.Values{"q": {"-tag:k"}}))
		want(t, "negated token", got, "report beta.bin")
		ch.errOf(422, "invalid", "GET", "/api/v1/search?q="+url.QueryEscape("tag:Bad..name"), nil)
		// The live box runs while a token is half typed: it is a word then.
		ch.errOf(422, "invalid", "GET", "/api/v1/search?q="+url.QueryEscape("tag:status:"), nil)
		ch.ok("GET", "/api/v1/search?quick=1&q="+url.QueryEscape("tag:status:"), nil)
		ch.ok("GET", "/api/v1/search?quick=1&q="+url.QueryEscape("report tag:Bad..name"), nil)
		got = hitNames(search(ch, d, url.Values{"q": {"report tag:k:1"}, "quick": {"1"}}))
		want(t, "quick token", got, "report alpha.bin")
	})

	run("too_many", func(t *testing.T) {
		v := url.Values{}
		for i := 0; i < 21; i++ {
			v.Add("tag", "n"+strings.Repeat("x", i))
		}
		ch.errOf(422, "invalid", "GET", "/api/v1/search?"+v.Encode(), nil)
		v.Del("tag")
		for i := 0; i < 20; i++ {
			v.Add("tag", "n"+strings.Repeat("x", i))
		}
		ch.ok("GET", "/api/v1/search?"+v.Encode(), nil)
		ch.errOf(422, "invalid", "GET", "/api/v1/search?tag="+url.QueryEscape("a:>x"), nil)
		ch.errOf(422, "invalid", "GET", "/api/v1/search?tag=", nil)
	})

	run("sort", func(t *testing.T) {
		d := ch.mkdir(top, "sort")
		file(d, "w100", "model.width:100", "s")
		file(d, "none", "s")
		file(d, "w50", "model.width:50", "s")
		file(d, "wide", "model.width:wide", "s")
		file(d, "w120", "model.width:120", "s")
		asc := hitNames(search(ch, d, url.Values{"sort": {"tag:model.width"}}, "s"))
		if !slices.Equal(asc, []string{"w50", "w100", "w120", "wide", "none"}) {
			t.Fatalf("asc: %v", asc)
		}
		desc := hitNames(search(ch, d, url.Values{"sort": {"tag:model.width"}, "order": {"desc"}}, "s"))
		if !slices.Equal(desc, []string{"w120", "w100", "w50", "wide", "none"}) {
			t.Fatalf("desc: %v", desc)
		}
		ch.errOf(422, "invalid", "GET", "/api/v1/search?q=w&sort=tag:model.width", nil)
		ch.errOf(422, "invalid", "GET", "/api/v1/search?tag=s&sort=name", nil)
		ch.errOf(422, "invalid", "GET", "/api/v1/search?tag=s&sort=tag:Bad..x", nil)
		ch.errOf(422, "invalid", "GET", "/api/v1/search?tag=s&sort=tag:model.width&order=sideways", nil)
	})

	run("sort_inherited", func(t *testing.T) {
		// The nearest value sorts: one file inherits 70 from its folder,
		// another's own 10 shadows it.
		d := ch.mkdir(top, "sortinh")
		f := ch.mkdir(d, "F")
		ch.tag(f, map[string]any{"add": []string{"w:70"}})
		file(f, "inherits", "srt")
		file(f, "own", "srt", "w:10")
		file(d, "outside", "srt", "w:40")
		file(d, "none", "srt")
		got := hitNames(search(ch, d, url.Values{"sort": {"tag:w"}}, "srt"))
		if !slices.Equal(got, []string{"own", "outside", "inherits", "none"}) {
			t.Fatalf("asc: %v", got)
		}
		got = hitNames(search(ch, d, url.Values{"sort": {"tag:w"}, "order": {"desc"}}, "srt"))
		if !slices.Equal(got, []string{"inherits", "outside", "own", "none"}) {
			t.Fatalf("desc: %v", got)
		}
	})

	run("keyword_finds_tag", func(t *testing.T) {
		d := ch.mkdir(top, "keyword")
		file(d, "a.bin", "model.constructor:vitra")
		file(d, "b.bin", "brand.knoll")
		inside := ch.mkdir(d, "Inside")
		ch.tag(inside, map[string]any{"add": []string{"maker:Zanotta"}})
		file(inside, "c.bin")
		file(d, "d.bin")
		got := hitNames(search(ch, d, url.Values{"q": {"vitra"}}))
		want(t, "value", got, "a.bin")
		got = hitNames(search(ch, d, url.Values{"q": {"knoll"}}))
		want(t, "last segment", got, "b.bin")
		got = hitNames(search(ch, d, url.Values{"q": {"zanotta"}}))
		slices.Sort(got)
		want(t, "inherited", got, "Inside", "c.bin")
		// The live box searches names only.
		got = hitNames(search(ch, d, url.Values{"q": {"vitra"}, "quick": {"1"}}))
		want(t, "quick", got)
	})

	run("keyword_tag_multiword", func(t *testing.T) {
		// One word of several matching an inherited tag is no exact hit:
		// "model invoice" in a folder tagged model finds the invoice, not
		// every file below the folder.
		d := ch.mkdir(top, "multiword")
		ch.tag(d, map[string]any{"add": []string{"kind.model"}})
		file(d, "model invoice.bin")
		for i := 1; i <= 5; i++ {
			file(d, fmt.Sprintf("q%d.bin", i))
		}
		got := hitNames(search(ch, d, url.Values{"q": {"model invoice"}}))
		want(t, "multi-word", got, "model invoice.bin")
		// A single word still finds them all.
		got = hitNames(search(ch, d, url.Values{"q": {"model"}}))
		slices.Sort(got)
		want(t, "single word", got, "model invoice.bin", "q1.bin", "q2.bin", "q3.bin", "q4.bin", "q5.bin")
		// A whole query that is a tag's value still counts as exact.
		file(d, "hm.bin", "maker:Herman Miller")
		got = hitNames(search(ch, d, url.Values{"q": {"herman miller"}}))
		want(t, "whole value", got, "hm.bin")

		// Tags that hold every word find the file, whatever its name; tags
		// holding only some of them don't.
		c := ch.mkdir(top, "covered")
		file(c, "zq-a.bin", "model.maker:vitra", "model.category.furniture.chair")
		file(c, "zq-b.bin", "model.maker:vitra")
		file(c, "zq-c.bin", "maker:Herman Miller", "model.category.furniture.chair")
		file(c, "zq-d.bin")
		got = hitNames(search(ch, c, url.Values{"q": {"vitra chair"}}))
		want(t, "all words in tags", got, "zq-a.bin")
		got = hitNames(search(ch, c, url.Values{"q": {"herman miller chair"}}))
		want(t, "words of a value", got, "zq-c.bin")
		got = hitNames(search(ch, c, url.Values{"q": {"chair vitra"}}))
		want(t, "any order", got, "zq-a.bin")
	})

	run("unreadable_excluded", func(t *testing.T) {
		d := ch.mkdir(top, "unreadable")
		secret := ch.mkdir(d, "Secret")
		ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
		file(secret, "hidden", "conf:yes")
		file(d, "open", "conf:yes")
		want(t, "owner", names(ch, d, "conf:yes"), "hidden", "open")
		want(t, "other", names(br, d, "conf:yes"), "open")
		got := hitNames(search(br, d, url.Values{"q": {"yes"}}))
		want(t, "keyword", got, "open")
	})

	// pages walks a browse two at a time, failing on more than want pages.
	pages := func(t *testing.T, folder, filter string, wantPages int, extra url.Values) []string {
		t.Helper()
		var all []string
		cursor := ""
		for i := 0; ; i++ {
			v := url.Values{"limit": {"2"}}
			for k, xs := range extra {
				v[k] = xs
			}
			if cursor != "" {
				v.Set("cursor", cursor)
			}
			res := search(ch, folder, v, filter)
			got := hitNames(res)
			if len(got) > 2 {
				t.Fatalf("page over the limit: %v", got)
			}
			all = append(all, got...)
			next, _ := res["next_cursor"].(string)
			if next == "" {
				if i+1 != wantPages {
					t.Fatalf("pages: %d, want %d (%v)", i+1, wantPages, all)
				}
				return all
			}
			if i+1 >= wantPages {
				t.Fatalf("more than %d pages: %v", wantPages, all)
			}
			cursor = next
		}
	}
	noRepeats := func(t *testing.T, all []string, n int) {
		t.Helper()
		seen := map[string]bool{}
		for _, x := range all {
			if seen[x] {
				t.Fatalf("repeat: %v", all)
			}
			seen[x] = true
		}
		if len(all) != n {
			t.Fatalf("paged %d, want %d: %v", len(all), n, all)
		}
	}

	run("browse_paging", func(t *testing.T) {
		d := ch.mkdir(top, "paging")
		for _, n := range []string{"p1", "p2", "p3", "p4", "p5"} {
			file(d, n, "pg", "rank:"+n[1:])
		}
		noRepeats(t, pages(t, d, "pg", 3, nil), 5)
		sorted := pages(t, d, "pg", 3, url.Values{"sort": {"tag:rank"}, "order": {"desc"}})
		if !slices.Equal(sorted, []string{"p5", "p4", "p3", "p2", "p1"}) {
			t.Fatalf("sorted pages: %v", sorted)
		}
		ch.errOf(422, "invalid", "GET", "/api/v1/search?q=p1&cursor=Mg", nil)
		// A crafted negative offset ("-2") starts from the top, not a 500.
		if got := hitNames(search(ch, d, url.Values{"limit": {"2"}, "cursor": {"LTI"}}, "pg")); len(got) != 2 {
			t.Fatalf("negative cursor: %v", got)
		}
	})

	run("browse_paging_ties", func(t *testing.T) {
		// Same updated_at everywhere: the id decides, page after page.
		d := ch.mkdir(top, "ties")
		for _, n := range []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7"} {
			file(d, n, "tie", "same:1")
		}
		if _, err := e.pool.Exec(e.ctx, `UPDATE nodes SET updated_at = '2026-01-01T00:00:00Z' WHERE parent_id = $1`, d); err != nil {
			t.Fatal(err)
		}
		noRepeats(t, pages(t, d, "tie", 4, nil), 7)
		noRepeats(t, pages(t, d, "tie", 4, url.Values{"sort": {"tag:same"}}), 7)
	})

	run("browse_big_page", func(t *testing.T) {
		// A browse page goes past the ranked 100: 105 folders below a
		// tagged one.
		d := ch.mkdir(top, "big")
		ch.tag(d, map[string]any{"add": []string{"bulk"}})
		for i := 0; i < 105; i++ {
			ch.mkdir(d, fmt.Sprintf("b%03d", i))
		}
		res := search(ch, d, url.Values{"limit": {"200"}}, "bulk")
		if n := len(hitNames(res)); n != 105 || res["next_cursor"] != nil {
			t.Fatalf("big page: %d %v", n, res["next_cursor"])
		}
		res = search(ch, d, url.Values{"limit": {"104"}}, "bulk")
		if n := len(hitNames(res)); n != 104 || res["next_cursor"] == nil {
			t.Fatalf("page of 104: %d %v", n, res["next_cursor"])
		}
		if _, ok := res["capped"]; ok {
			t.Fatalf("capped without a full window: %v", res["capped"])
		}
	})

	run("exact_escape", func(t *testing.T) {
		// `=` matches the rest as a value, even one that looks like a comparison.
		d := ch.mkdir(top, "exact")
		file(d, "literal", "spec:>5")
		file(d, "nine", "spec:9")
		want(t, "escaped", names(ch, d, "spec:=>5"), "literal")
		want(t, "comparison", names(ch, d, "spec:>5"), "nine")
	})

	run("browse_capped", func(t *testing.T) {
		d := ch.mkdir(top, "capped")
		for _, n := range []string{"c1", "c2", "c3", "c4", "c5"} {
			file(d, n, "cap")
		}
		prev := e.svc.BrowseCandidates
		e.svc.BrowseCandidates = 3
		defer func() { e.svc.BrowseCandidates = prev }()
		res := search(ch, d, url.Values{"limit": {"10"}}, "cap")
		if n := len(hitNames(res)); n != 3 || res["capped"] != true || res["next_cursor"] != nil {
			t.Fatalf("capped window: %d %v %v", n, res["capped"], res["next_cursor"])
		}
		e.svc.BrowseCandidates = 5
		if res := search(ch, d, url.Values{"limit": {"10"}}, "cap"); res["capped"] != true {
			t.Fatalf("a window exactly full is capped: %v", res["capped"])
		}
		e.svc.BrowseCandidates = 6
		if res := search(ch, d, url.Values{"limit": {"10"}}, "cap"); res["capped"] != nil || len(hitNames(res)) != 5 {
			t.Fatalf("not capped: %v", res)
		}
	})

	run("saved", func(t *testing.T) {
		d := ch.mkdir(top, "saved")
		file(d, "vitra chair", "maker:vitra", "kind:chair", "model.width:60")
		file(d, "hay chair", "maker:hay", "kind:chair", "model.width:40")
		file(d, "vitra table", "maker:vitra", "kind:table")
		ss := ch.expect(201, "POST", "/api/v1/saved-searches", map[string]any{"name": "Chairs", "folder_id": d,
			"tags": []string{"kind:chair", " Maker:Vitra ", "maker:hay"}, "columns": []string{"maker", "Model.Width"}, "group_by": "maker"})
		id := ss["id"].(string)
		if got := strList(ss["tags"]); !slices.Equal(got, []string{"kind:chair", "maker:Vitra", "maker:hay"}) {
			t.Fatalf("tags: %v", ss["tags"])
		}
		if got := strList(ss["columns"]); !slices.Equal(got, []string{"maker", "model.width"}) || ss["group_by"] != "maker" {
			t.Fatalf("columns/group_by: %v", ss)
		}
		res := ch.ok("GET", "/api/v1/saved-searches/"+id+"/results", nil)
		got := hitNames(res)
		slices.Sort(got)
		want(t, "results", got, "hay chair", "vitra chair")
		sorted := hitNames(ch.ok("GET", "/api/v1/saved-searches/"+id+"/results?sort=tag:model.width&order=desc", nil))
		if !slices.Equal(sorted, []string{"vitra chair", "hay chair"}) {
			t.Fatalf("sorted run: %v", sorted)
		}
		page := ch.ok("GET", "/api/v1/saved-searches/"+id+"/results?limit=1", nil)
		if len(hitNames(page)) != 1 || page["next_cursor"] == nil {
			t.Fatalf("paged run: %v", page)
		}
		// Tags alone are enough of a filter.
		ch.expect(201, "POST", "/api/v1/saved-searches", map[string]any{"name": "Only tags", "tags": []string{"kind:chair"}})
		ch.errOf(422, "invalid", "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "tags": []string{"a:>x"}})
		ch.errOf(422, "invalid", "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "folder_id": d, "columns": []string{"maker:vitra"}})
		ch.errOf(422, "invalid", "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "folder_id": d, "group_by": "Bad..name"})
		many := make([]string, 13)
		for i := range many {
			many[i] = "c" + strings.Repeat("x", i)
		}
		ch.errOf(422, "invalid", "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "folder_id": d, "columns": many})
		// tag: tokens in q are checked and counted as filters.
		ch.errOf(422, "invalid", "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "q": "chairs tag:status:"})
		ch.errOf(422, "invalid", "PATCH", "/api/v1/saved-searches/"+id, map[string]any{"q": "tag:Bad..name"})
		toks := make([]string, 18)
		for i := range toks {
			toks[i] = "tag:q" + strings.Repeat("x", i)
		}
		ch.errOf(422, "invalid", "PATCH", "/api/v1/saved-searches/"+id, map[string]any{"q": strings.Join(toks, " ")})
		ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"q": strings.Join(toks[:17], " ")})
		ch.errOf(422, "invalid", "PATCH", "/api/v1/saved-searches/"+id, map[string]any{"tags": []string{"a", "b", "c", "d"}})
		ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"q": ""})
		// PATCH clears with [] and "".
		up := ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"tags": []string{}, "columns": []string{}, "group_by": ""})
		if len(strList(up["tags"])) != 0 || len(strList(up["columns"])) != 0 || up["group_by"] != "" {
			t.Fatalf("cleared: %v", up)
		}
		got = hitNames(ch.ok("GET", "/api/v1/saved-searches/"+id+"/results", nil))
		slices.Sort(got)
		want(t, "unfiltered", got, "hay chair", "vitra chair", "vitra table")
		// Without the folder nothing is left to filter on.
		ch.errOf(422, "invalid", "PATCH", "/api/v1/saved-searches/"+id, map[string]any{"folder_id": ""})
		// A rename leaves the rest alone.
		ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"tags": []string{"kind:table"}, "group_by": "kind"})
		up = ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"name": "Tables"})
		if !slices.Equal(strList(up["tags"]), []string{"kind:table"}) || up["group_by"] != "kind" {
			t.Fatalf("rename kept: %v", up)
		}
	})
}
