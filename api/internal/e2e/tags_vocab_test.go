package e2e

import (
	"fmt"
	"net/url"
	"testing"
	"time"
)

// byKey indexes a JSON list of objects by one string field.
func byKey(xs []map[string]any, key string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range xs {
		s, _ := x[key].(string)
		out[s] = x
	}
	return out
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// valueCounts reads a TagValues object as value → count.
func valueCounts(tv map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, v := range list(tv["values"]) {
		out[v["value"].(string)] = num(v["count"])
	}
	return out
}

func sameCounts(got map[string]float64, want map[string]float64) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

func TestTagVocabulary(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	top := ch.mkdir(root, "Vocabulary")
	file := func(parent, name string, tags ...string) string {
		e.t.Helper()
		id := ch.upload(parent, name, "application/octet-stream", []byte(name))["id"].(string)
		if len(tags) > 0 {
			ch.tag(id, map[string]any{"add": tags})
		}
		return id
	}
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}
	get := func(c *client, path string, v url.Values) map[string]any {
		e.t.Helper()
		return c.ok("GET", path+"?"+v.Encode(), nil)
	}

	// Library: Chairs (tagged as a folder) holds three chairs; Tables two files.
	lib := ch.mkdir(top, "Library")
	chairs := ch.mkdir(lib, "Chairs")
	ch.tag(chairs, map[string]any{"add": []string{"model.category.furniture.chair"}})
	file(chairs, "a.glb", "model.constructor:Vitra", "model.width:50")
	file(chairs, "b.glb", "model.constructor:vitra", "model.width:80")
	file(chairs, "c.glb", "model.constructor:hay", "model.width:120")
	tables := ch.mkdir(lib, "Tables")
	file(tables, "t1.glb", "model.category.furniture.table", "model.constructor:hay", "model.width:200")
	file(tables, "t2.glb", "model.material:oak", "client.acme")

	run("tree", func(t *testing.T) {
		items := byKey(list(get(ch, "/api/v1/tags", url.Values{"prefix": {"model"}, "folder_id": {lib}})["items"]), "name")
		if len(items) != 4 {
			t.Fatalf("children of model: %v", items)
		}
		cat := items["model.category"]
		// The Chairs folder and its three files, and t1.
		if num(cat["count"]) != 5 || cat["segment"] != "category" || cat["has_children"] != true || cat["has_values"] != false {
			t.Fatalf("model.category: %v", cat)
		}
		if c := items["model.constructor"]; num(c["count"]) != 4 || c["has_values"] != true || c["has_children"] != false {
			t.Fatalf("model.constructor: %v", c)
		}
		if c := items["model.material"]; num(c["count"]) != 1 {
			t.Fatalf("model.material: %v", c)
		}
		topItems := byKey(list(get(ch, "/api/v1/tags", url.Values{"folder_id": {lib}})["items"]), "name")
		if m := topItems["model"]; m == nil || num(m["count"]) != 6 || m["has_children"] != true {
			t.Fatalf("top level: %v", topItems)
		}
		ch.errOf(422, "invalid", "GET", "/api/v1/tags?prefix="+url.QueryEscape("Not A Name!"), nil)
	})

	run("counts_inherit", func(t *testing.T) {
		items := byKey(list(get(ch, "/api/v1/tags", url.Values{"prefix": {"model.category.furniture"}, "folder_id": {lib}})["items"]), "name")
		if c := items["model.category.furniture.chair"]; c == nil || num(c["count"]) != 4 || c["has_children"] != false {
			t.Fatalf("a folder tag counts the folder and its files: %v", items)
		}
		if c := items["model.category.furniture.table"]; c == nil || num(c["count"]) != 1 {
			t.Fatalf("table: %v", items)
		}
		// In the Chairs folder itself only its files count.
		in := byKey(list(get(ch, "/api/v1/tags", url.Values{"prefix": {"model.category.furniture"}, "folder_id": {chairs}})["items"]), "name")
		if len(in) != 1 || num(in["model.category.furniture.chair"]["count"]) != 3 {
			t.Fatalf("inside chairs: %v", in)
		}
	})

	// Secret: restricted, Ben can read one file in it. Hidden: restricted,
	// Ben can read nothing in it.
	secret := ch.mkdir(top, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	ch.tag(secret, map[string]any{"add": []string{"secret.label"}})
	shared := file(secret, "shared.txt")
	file(secret, "private.txt")
	ch.ok("POST", "/api/v1/nodes/"+shared+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
	hidden := ch.mkdir(top, "Hidden")
	ch.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
	file(hidden, "plans.txt", "codename.zephyr", "codename.phase:zephyr-two")

	run("hidden", func(t *testing.T) {
		for _, tc := range []struct {
			c     *client
			who   string
			sees  bool
			label float64
		}{{br, "outsider", false, 1}, {ch, "owner", true, 3}} {
			v := url.Values{"folder_id": {top}}
			tree := byKey(list(get(tc.c, "/api/v1/tags", v)["items"]), "name")
			if (tree["codename"] != nil) != tc.sees {
				t.Fatalf("%s tree: %v", tc.who, tree)
			}
			// Review Focus 2: the readable file inherits secret.label from a
			// folder Ben can't open; the count is that file only.
			if s := tree["secret"]; s == nil || num(s["count"]) != tc.label {
				t.Fatalf("%s secret count: %v", tc.who, tree["secret"])
			}
			matches := byKey(list(get(tc.c, "/api/v1/tags", url.Values{"q": {"zeph"}})["matches"]), "tag")
			if (matches["codename.zephyr"] != nil) != tc.sees || (matches["codename.phase:zephyr-two"] != nil) != tc.sees {
				t.Fatalf("%s autocomplete: %v", tc.who, matches)
			}
			vals := get(tc.c, "/api/v1/tags/values", url.Values{"name": {"codename.phase"}})
			if (len(list(vals["values"])) == 1) != tc.sees {
				t.Fatalf("%s values: %v", tc.who, vals)
			}
			f := get(tc.c, "/api/v1/tags/facets", url.Values{"folder_id": {top}})
			labels := byKey(list(f["labels"]), "name")
			props := byKey(list(f["properties"]), "name")
			if (labels["codename"] != nil) != tc.sees || (props["codename.phase"] != nil) != tc.sees {
				t.Fatalf("%s facets: %v", tc.who, f)
			}
			if s := labels["secret"]; s == nil || num(s["count"]) != tc.label {
				t.Fatalf("%s facet secret: %v", tc.who, labels)
			}
		}
	})

	run("autocomplete", func(t *testing.T) {
		m := byKey(list(get(ch, "/api/v1/tags", url.Values{"q": {"cha"}, "folder_id": {lib}})["matches"]), "tag")
		if c := m["model.category.furniture.chair"]; c == nil || num(c["count"]) != 4 {
			t.Fatalf("q=cha: %v", m)
		}
		m = byKey(list(get(ch, "/api/v1/tags", url.Values{"q": {"vit"}, "folder_id": {lib}})["matches"]), "tag")
		// The first spelling of a value is the one shown.
		if c := m["model.constructor:Vitra"]; c == nil || num(c["count"]) != 2 {
			t.Fatalf("q=vit: %v", m)
		}
		// A middle segment, from three characters or with a dot.
		for _, q := range []string{"furniture", "category.furniture"} {
			m = byKey(list(get(ch, "/api/v1/tags", url.Values{"q": {q}, "folder_id": {lib}})["matches"]), "tag")
			if m["model.category.furniture.chair"] == nil || m["model.category.furniture.table"] == nil {
				t.Fatalf("q=%s: %v", q, m)
			}
		}
		// name:value narrows to one property's values.
		m = byKey(list(get(ch, "/api/v1/tags", url.Values{"q": {"constructor:ha"}, "folder_id": {lib}})["matches"]), "tag")
		if len(m) != 1 || num(m["model.constructor:hay"]["count"]) != 2 {
			t.Fatalf("q=constructor:ha: %v", m)
		}
	})

	run("values", func(t *testing.T) {
		v := get(ch, "/api/v1/tags/values", url.Values{"name": {"model.constructor"}, "folder_id": {lib}})
		if got := valueCounts(v); !sameCounts(got, map[string]float64{"Vitra": 2, "hay": 2}) || v["numeric"] != false {
			t.Fatalf("constructor values: %v", v)
		}
		w := get(ch, "/api/v1/tags/values", url.Values{"name": {"model.width"}, "folder_id": {lib}})
		if got := valueCounts(w); len(got) != 4 || w["numeric"] != true || num(w["min"]) != 50 || num(w["max"]) != 200 {
			t.Fatalf("width values: %v", w)
		}
		n := get(ch, "/api/v1/tags/values", url.Values{"name": {"model.constructor"}, "q": {"vi"}, "folder_id": {lib}})
		if got := valueCounts(n); !sameCounts(got, map[string]float64{"Vitra": 2}) {
			t.Fatalf("q narrows: %v", n)
		}
		ch.errOf(422, "invalid", "GET", "/api/v1/tags/values", nil)
	})

	run("facets", func(t *testing.T) {
		f := get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}})
		// Chairs, Tables and five files.
		if num(f["total"]) != 7 || f["capped"] != false {
			t.Fatalf("total: %v", f)
		}
		props := byKey(list(f["properties"]), "name")
		if got := valueCounts(props["model.constructor"]); !sameCounts(got, map[string]float64{"Vitra": 2, "hay": 2}) {
			t.Fatalf("constructor facet: %v", props["model.constructor"])
		}
		wd := props["model.width"]
		if wd["numeric"] != true || num(wd["min"]) != 50 || num(wd["max"]) != 200 {
			t.Fatalf("numeric facet: %v", wd)
		}
		labels := byKey(list(f["labels"]), "name")
		if num(labels["model"]["count"]) != 5 || num(labels["model.category"]["count"]) != 5 || labels["model.category"]["has_children"] != true {
			t.Fatalf("labels: %v", labels)
		}
		// Choosing a maker keeps the other makers listed with their counts
		// and narrows everything else.
		f = get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}, "tag": {"model.constructor:vitra"}})
		if num(f["total"]) != 2 {
			t.Fatalf("filtered total: %v", f)
		}
		props = byKey(list(f["properties"]), "name")
		if got := valueCounts(props["model.constructor"]); !sameCounts(got, map[string]float64{"Vitra": 2, "hay": 2}) {
			t.Fatalf("own group left out: %v", props["model.constructor"])
		}
		wd = props["model.width"]
		if got := valueCounts(wd); !sameCounts(got, map[string]float64{"50": 1, "80": 1}) || num(wd["min"]) != 50 || num(wd["max"]) != 80 {
			t.Fatalf("width narrowed: %v", wd)
		}
		if props["model.material"] != nil {
			t.Fatalf("material should be gone: %v", props)
		}
		labels = byKey(list(f["labels"]), "name")
		if num(labels["model.category"]["count"]) != 2 || labels["model.category"]["has_children"] != true {
			t.Fatalf("labels narrowed: %v", labels)
		}
		// A label filter narrows the label tree (its group is
		// model.category.furniture, deeper than the tree shows).
		f = get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}, "tag": {"model.category.furniture.chair"}})
		labels = byKey(list(f["labels"]), "name")
		if num(f["total"]) != 4 || num(labels["model"]["count"]) != 4 || num(labels["model.category"]["count"]) != 4 || labels["client"] != nil {
			t.Fatalf("label filter: %v", f)
		}
		// Sibling labels OR: chair or table.
		f = get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}, "tag": {"model.category.furniture.chair", "model.category.furniture.table"}})
		labels = byKey(list(f["labels"]), "name")
		if num(f["total"]) != 5 || num(labels["model.category"]["count"]) != 5 || num(labels["model"]["count"]) != 5 {
			t.Fatalf("sibling labels: %v", f)
		}
		// A level-two label's group is its top-level name: model's entries
		// count without it (client.acme's t2 is outside the result).
		f = get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}, "tag": {"model.category"}})
		labels = byKey(list(f["labels"]), "name")
		if num(f["total"]) != 5 || num(labels["model"]["count"]) != 5 || labels["client"] != nil {
			t.Fatalf("label group left out: %v", f)
		}
		// With words, facets count over the hits search returns.
		f = get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {lib}, "q": {"glb"}, "tag": {"model.constructor:hay"}})
		props = byKey(list(f["properties"]), "name")
		if num(f["total"]) != 2 || f["capped"] != false || !sameCounts(valueCounts(props["model.constructor"]), map[string]float64{"Vitra": 2, "hay": 2}) {
			t.Fatalf("with q: %v", f)
		}
	})

	run("facets_query_group_cap", func(t *testing.T) {
		// With words each re-counted group is another full search, so only
		// the first six groups are; the rest count over the filtered hits.
		d := ch.mkdir(top, "facet cap")
		groups := func(odd int, v string) []string {
			var out []string
			for g := 1; g <= 7; g++ {
				val := "a"
				if g == odd {
					val = v
				}
				out = append(out, fmt.Sprintf("g%d:%s", g, val))
			}
			return out
		}
		file(d, "capq all.bin", groups(0, "")...)
		file(d, "capq first.bin", groups(1, "b")...)
		file(d, "capq last.bin", groups(7, "b")...)
		f := get(ch, "/api/v1/tags/facets", url.Values{"folder_id": {d}, "q": {"capq"}, "tag": groups(0, "")})
		props := byKey(list(f["properties"]), "name")
		if num(f["total"]) != 1 || !sameCounts(valueCounts(props["g1"]), map[string]float64{"a": 1, "b": 1}) {
			t.Fatalf("first group re-counted: %v", f)
		}
		if !sameCounts(valueCounts(props["g7"]), map[string]float64{"a": 1}) {
			t.Fatalf("seventh group counted over the filtered hits: %v", props["g7"])
		}
	})

	run("scope_token", func(t *testing.T) {
		tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "chairs only", "root_node_id": chairs})["token"].(string)
		sc := ch.withToken(tok)
		items := byKey(list(get(sc, "/api/v1/tags", url.Values{"prefix": {"model"}})["items"]), "name")
		if len(items) != 3 || num(items["model.category"]["count"]) != 3 || num(items["model.constructor"]["count"]) != 3 || items["model.material"] != nil {
			t.Fatalf("scoped tree: %v", items)
		}
		if m := list(get(sc, "/api/v1/tags", url.Values{"q": {"table"}})["matches"]); len(m) != 0 {
			t.Fatalf("scoped autocomplete leaks: %v", m)
		}
		if top := byKey(list(get(sc, "/api/v1/tags", url.Values{})["items"]), "name"); top["secret"] != nil || top["codename"] != nil {
			t.Fatalf("scoped top level: %v", top)
		}
		v := get(sc, "/api/v1/tags/values", url.Values{"name": {"model.constructor"}})
		if got := valueCounts(v); !sameCounts(got, map[string]float64{"Vitra": 2, "hay": 1}) {
			t.Fatalf("scoped values: %v", v)
		}
		f := get(sc, "/api/v1/tags/facets", url.Values{})
		if num(f["total"]) != 3 {
			t.Fatalf("scoped facets: %v", f)
		}
		// Naming a folder outside the root is not found, never a way out.
		for _, p := range []string{
			"/api/v1/tags/facets?q=glb&folder_id=" + tables,
			"/api/v1/tags/facets?folder_id=" + tables,
			"/api/v1/tags?folder_id=" + tables,
			"/api/v1/tags?q=table&folder_id=" + tables,
			"/api/v1/tags/values?name=model.constructor&folder_id=" + tables,
		} {
			sc.errOf(404, "not_found", "GET", p, nil)
		}
	})

	run("cap", func(t *testing.T) {
		prev := e.svc.TagCountCap
		e.svc.TagCountCap = 2
		defer func() { e.svc.TagCountCap = prev }()
		items := byKey(list(get(ch, "/api/v1/tags", url.Values{"prefix": {"model.category.furniture"}, "folder_id": {lib}})["items"]), "name")
		if c := items["model.category.furniture.chair"]; num(c["count"]) != 2 || c["more"] != true {
			t.Fatalf("capped tree: %v", items)
		}
		if c := items["model.category.furniture.table"]; num(c["count"]) != 1 || c["more"] != nil {
			t.Fatalf("under the cap: %v", items)
		}
		m := byKey(list(get(ch, "/api/v1/tags", url.Values{"q": {"cha"}, "folder_id": {lib}})["matches"]), "tag")
		if c := m["model.category.furniture.chair"]; num(c["count"]) != 2 || c["more"] != true {
			t.Fatalf("capped autocomplete: %v", m)
		}
		v := list(get(ch, "/api/v1/tags/values", url.Values{"name": {"model.constructor"}, "folder_id": {top}})["values"])
		for _, x := range v {
			if num(x["count"]) != 2 || x["more"] != nil {
				t.Fatalf("values at the cap are exact: %v", v)
			}
		}
	})

	run("unreadable_carriers", func(t *testing.T) {
		// Carriers Ben can't read come first in the walk (a restricted
		// folder, made earlier, and its five files); his one file is after
		// them. With the cap at 2 the walk pages past them to find it.
		prev := e.svc.TagCountCap
		e.svc.TagCountCap = 2
		defer func() { e.svc.TagCountCap = prev }()
		vault := ch.mkdir(top, "Vault")
		ch.ok("PATCH", "/api/v1/nodes/"+vault, map[string]any{"restricted": true})
		ch.tag(vault, map[string]any{"add": []string{"carrier.mark"}})
		for i := 0; i < 5; i++ {
			file(vault, "v"+string(rune('0'+i))+".txt")
		}
		file(top, "open.txt", "carrier.mark")
		for _, tc := range []struct {
			c     *client
			who   string
			count float64
			more  any
		}{{br, "outsider", 1, nil}, {ch, "owner", 2, true}} {
			tree := byKey(list(get(tc.c, "/api/v1/tags", url.Values{"prefix": {"carrier"}, "folder_id": {top}})["items"]), "name")
			if c := tree["carrier.mark"]; c == nil || num(c["count"]) != tc.count || c["more"] != tc.more {
				t.Fatalf("%s tree: %v", tc.who, tree)
			}
			m := byKey(list(get(tc.c, "/api/v1/tags", url.Values{"q": {"mark"}, "folder_id": {top}})["matches"]), "tag")
			if c := m["carrier.mark"]; c == nil || num(c["count"]) != tc.count || c["more"] != tc.more {
				t.Fatalf("%s autocomplete: %v", tc.who, m)
			}
		}
	})

	run("candidate_pages", func(t *testing.T) {
		// Three names only in a folder Ben can't read are tagged more
		// often than his one, so they rank first; with limit 1 (three
		// candidates a page) the next page still finds his.
		zoo := ch.mkdir(top, "Zoo")
		ch.ok("PATCH", "/api/v1/nodes/"+zoo, map[string]any{"restricted": true})
		for i := 0; i < 3; i++ {
			file(zoo, "z"+string(rune('0'+i))+".txt", "animal.zebra1", "animal.zebra2", "animal.zebra3")
		}
		file(top, "zebra.txt", "animal.zebra4")
		m := list(get(br, "/api/v1/tags", url.Values{"q": {"zeb"}, "limit": {"1"}})["matches"])
		if len(m) != 1 || m[0]["tag"] != "animal.zebra4" {
			t.Fatalf("autocomplete: %v", m)
		}
		items := list(get(br, "/api/v1/tags", url.Values{"prefix": {"animal"}, "limit": {"1"}})["items"])
		if len(items) != 1 || items[0]["name"] != "animal.zebra4" {
			t.Fatalf("tree: %v", items)
		}
		if m := list(get(ch, "/api/v1/tags", url.Values{"q": {"zeb"}, "limit": {"1"}})["matches"]); len(m) != 1 || m[0]["tag"] == "animal.zebra4" {
			t.Fatalf("owner sees the most used first: %v", m)
		}
	})

	run("trashed_only", func(t *testing.T) {
		d := ch.mkdir(top, "Bin")
		gone := file(d, "gone.txt", "trashed.only")
		ch.expect(204, "DELETE", "/api/v1/nodes/"+gone, nil)
		if tree := byKey(list(get(ch, "/api/v1/tags", url.Values{"folder_id": {top}})["items"]), "name"); tree["trashed"] != nil {
			t.Fatalf("trashed carrier counted: %v", tree)
		}
		if m := list(get(ch, "/api/v1/tags", url.Values{"q": {"trashed"}})["matches"]); len(m) != 0 {
			t.Fatalf("trashed carrier matched: %v", m)
		}
	})

	run("unreadable_folder", func(t *testing.T) {
		// A tagged folder Ben can't open, and nothing below it he can.
		x := ch.mkdir(top, "Veiled")
		ch.ok("PATCH", "/api/v1/nodes/"+x, map[string]any{"restricted": true})
		ch.tag(x, map[string]any{"add": []string{"veiled.tag"}})
		file(x, "inside.txt")
		file(ch.mkdir(x, "deeper"), "deep.txt")
		if tree := byKey(list(get(br, "/api/v1/tags", url.Values{})["items"]), "name"); tree["veiled"] != nil {
			t.Fatalf("outsider tree: %v", tree)
		}
		if m := list(get(br, "/api/v1/tags", url.Values{"q": {"veil"}})["matches"]); len(m) != 0 {
			t.Fatalf("outsider autocomplete: %v", m)
		}
		if l := byKey(list(get(br, "/api/v1/tags/facets", url.Values{"folder_id": {top}})["labels"]), "name"); l["veiled"] != nil {
			t.Fatalf("outsider facets: %v", l)
		}
		// The owner counts the folder, its subfolder and both files.
		if tree := byKey(list(get(ch, "/api/v1/tags", url.Values{"folder_id": {top}})["items"]), "name"); num(tree["veiled"]["count"]) != 4 {
			t.Fatalf("owner tree: %v", tree["veiled"])
		}
	})
}

func TestTagSuggestions(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	root := ch.root()
	top := ch.mkdir(root, "Suggestions")
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}
	suggest := func(c *client, id string) map[string]map[string]any {
		e.t.Helper()
		return byKey(list(c.ok("GET", "/api/v1/nodes/"+id+"/tag-suggestions", nil)["items"]), "tag")
	}

	run("from_folder", func(t *testing.T) {
		d := ch.mkdir(top, "Siblings")
		target := ch.upload(d, "target.txt", "text/plain", []byte("target"))["id"].(string)
		ch.tag(target, map[string]any{"add": []string{"present"}})
		sibling := map[int][]string{
			0: {"x.y", "present", "ruled.a", "lonely"},
			1: {"x.y", "present", "ruled.a"},
			2: {"x.y", "present", "ruled.a"},
			3: {},
			4: {},
		}
		var sibs []string
		for i := 0; i < 5; i++ {
			id := ch.upload(d, "s"+string(rune('0'+i))+".txt", "text/plain", []byte{byte(i)})["id"].(string)
			if len(sibling[i]) > 0 {
				ch.tag(id, map[string]any{"add": sibling[i]})
			}
			sibs = append(sibs, id)
		}
		e.exec(`INSERT INTO tag_rules (prefix, write) VALUES ('ruled', 'admins')`)
		got := suggest(ch, target)
		s := got["x.y"]
		if s == nil || num(s["support"]) != 3 || num(s["of"]) != 5 || s["from"] != "folder" {
			t.Fatalf("x.y: %v", got)
		}
		for _, no := range []string{"lonely", "present", "ruled.a"} {
			if got[no] != nil {
				t.Fatalf("%s suggested: %v", no, got)
			}
		}
		// A single name the target already has a value for isn't offered
		// another; a many-valued one is.
		e.exec(`INSERT INTO tag_rules (prefix, single) VALUES ('status', true)`)
		ch.tag(target, map[string]any{"add": []string{"status:draft", "finish:matte"}})
		for _, sid := range sibs[:3] {
			ch.tag(sid, map[string]any{"add": []string{"status:done", "finish:gloss"}})
		}
		got = suggest(ch, target)
		if got["status:done"] != nil || got["finish:gloss"] == nil {
			t.Fatalf("single: %v", got)
		}
		// An admin may write under ruled.
		if s := suggest(h, target)["ruled.a"]; s == nil || num(s["support"]) != 3 {
			t.Fatalf("admin: %v", suggest(h, target))
		}
	})

	run("from_similar", func(t *testing.T) {
		put := func(parent, name string, axes map[int]float32, tags ...string) string {
			data := []byte(name)
			id := ch.upload(parent, name, "application/pdf", data)["id"].(string)
			e.hashed(id, data)
			v := unitVec(axes)
			e.chunk(id, 0, name+" text", map[string]any{"page": 1}, &v)
			e.embedded(id)
			if len(tags) > 0 {
				ch.tag(id, map[string]any{"add": tags})
			}
			return id
		}
		// Each in its own folder: only similarity links them. Cosines to A:
		// B 0.86, C 0.82, D 0.89.
		a := put(ch.mkdir(top, "A"), "Spec A.pdf", map[int]float32{0: 1})
		put(ch.mkdir(top, "B"), "Spec B.pdf", map[int]float32{0: 1, 1: 0.6}, "sim.tag")
		put(ch.mkdir(top, "C"), "Spec C.pdf", map[int]float32{0: 1, 4: 0.7}, "sim.tag")
		put(ch.mkdir(top, "D"), "Spec D.pdf", map[int]float32{0: 1, 3: 0.5}, "other")
		if _, _, err := e.svc.IndexSimilar(e.ctx, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		got := suggest(ch, a)
		s := got["sim.tag"]
		if s == nil || num(s["support"]) != 2 || num(s["of"]) != 3 || s["from"] != "similar" {
			t.Fatalf("sim.tag: %v", got)
		}
		if got["other"] != nil {
			t.Fatalf("one file is not evidence: %v", got)
		}
	})
}
