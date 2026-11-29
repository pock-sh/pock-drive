package e2e

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func tagsOf(c *client, id string) []map[string]any {
	c.e.t.Helper()
	return list(c.ok("GET", "/api/v1/nodes/"+id+"/tags", nil)["tags"])
}

func tagStrings(ts []map[string]any) []string {
	out := []string{}
	for _, t := range ts {
		out = append(out, t["tag"].(string))
	}
	return out
}

func tagNamed(ts []map[string]any, tag string) map[string]any {
	for _, t := range ts {
		if t["tag"] == tag {
			return t
		}
	}
	return nil
}

// strList reads a JSON string array; nil when absent.
func strList(v any) []string {
	xs, _ := v.([]any)
	var out []string
	for _, x := range xs {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func (c *client) tag(id string, body map[string]any) map[string]any {
	c.e.t.Helper()
	return c.ok("POST", "/api/v1/nodes/"+id+"/tags", body)
}

// hintFor finds the hint about one tag in a tagging response or error body.
func hintFor(res map[string]any, tag string) map[string]any {
	for _, h := range list(res["hints"]) {
		if h["tag"] == tag {
			return h
		}
	}
	return nil
}

func TestTags(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	proj := ch.mkdir(root, "Tag project") // ch manages it
	file := func(parent, name string) string {
		e.t.Helper()
		return ch.upload(parent, name, "text/plain", []byte(name))["id"].(string)
	}
	// Subtests share one database; each points the harness at itself.
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}

	run("syntax", func(t *testing.T) {
		f := file(proj, "syntax.txt")
		bad := []string{"", ".a", "a..b", "a.-b", "A B", "a.b.c.d.e.f.g.h.i",
			strings.Repeat("a", 41), strings.Repeat("a.", 59) + "aaaa", "a:", "a:   ",
			"a:" + strings.Repeat("v", 201), "a:x\ny"}
		for _, in := range bad {
			ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{in}})
		}
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{})
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"a"}, "colour": "red"})
		// Input is lower-cased and trimmed.
		if got := tagStrings(list(ch.tag(f, map[string]any{"add": []string{"  Model.Category  "}})["tags"])); len(got) != 1 || got[0] != "model.category" {
			t.Fatalf("normalised: %v", got)
		}
		// 100 own tags fit; the 101st doesn't.
		var many []string
		for i := 0; i < 99; i++ {
			many = append(many, fmt.Sprintf("bulk.l%d", i))
		}
		ch.tag(f, map[string]any{"add": many})
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"one.too.many"}})
		if got := tagsOf(ch, f); len(got) != 100 || tagNamed(got, "one.too.many") != nil {
			t.Fatalf("101st written: %d", len(got))
		}
	})

	run("add_remove_set", func(t *testing.T) {
		f := file(proj, "chair.txt")
		res := ch.tag(f, map[string]any{"add": []string{"model.material:oak", "model.material:leather", "model.category.furniture.chair"}})
		if got := tagStrings(list(res["tags"])); len(got) != 3 || !contains(got, "model.material:oak") || !contains(got, "model.material:leather") {
			t.Fatalf("multi-value add: %v", got)
		}
		if hs := list(res["hints"]); len(hs) != 0 {
			t.Fatalf("hints on a fresh vocabulary: %v", hs)
		}
		got := tagStrings(list(ch.tag(f, map[string]any{"set": []string{"model.material:walnut"}})["tags"]))
		if contains(got, "model.material:oak") || contains(got, "model.material:leather") || !contains(got, "model.material:walnut") || !contains(got, "model.category.furniture.chair") {
			t.Fatalf("set replaces the name's values only: %v", got)
		}
		got = tagStrings(list(ch.tag(f, map[string]any{"remove": []string{"model.material:walnut", "model.category.furniture.chair"}})["tags"]))
		if len(got) != 0 {
			t.Fatalf("remove: %v", got)
		}
		// Values compare case-insensitively; the first spelling stays.
		ch.tag(f, map[string]any{"add": []string{"maker:Vitra"}})
		got = tagStrings(list(ch.tag(f, map[string]any{"add": []string{"maker:vitra"}})["tags"]))
		if len(got) != 1 || got[0] != "maker:Vitra" {
			t.Fatalf("value case: %v", got)
		}
		got = tagStrings(list(ch.tag(f, map[string]any{"remove": []string{"maker:VITRA"}})["tags"]))
		if len(got) != 0 {
			t.Fatalf("remove by value in any case: %v", got)
		}
		// With a label, set is add.
		ch.tag(f, map[string]any{"add": []string{"draft"}})
		got = tagStrings(list(ch.tag(f, map[string]any{"set": []string{"approved"}})["tags"]))
		if len(got) != 2 {
			t.Fatalf("label set: %v", got)
		}
		// A single rule makes add replace.
		e.exec(`INSERT INTO tag_rules (prefix, single) VALUES ('size', true)`)
		ch.tag(f, map[string]any{"add": []string{"size.width:100"}})
		got = tagStrings(list(ch.tag(f, map[string]any{"add": []string{"size.width:120"}})["tags"]))
		if contains(got, "size.width:100") || !contains(got, "size.width:120") {
			t.Fatalf("single: %v", got)
		}
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"size.depth:1", "size.depth:2"}})
	})

	run("roundtrip", func(t *testing.T) {
		f := file(proj, "values.txt")
		in := []string{"model.size:1.5", "ref:a:b", "maker:Herman Miller"}
		ch.tag(f, map[string]any{"add": in})
		got := tagsOf(ch, f)
		for _, s := range in {
			if tagNamed(got, s) == nil {
				t.Fatalf("%q lost: %v", s, tagStrings(got))
			}
		}
		if tg := tagNamed(got, "model.size:1.5"); tg["value"] != "1.5" || tg["num"] != 1.5 || tg["name"] != "model.size" {
			t.Fatalf("number: %v", tg)
		}
		if tg := tagNamed(got, "ref:a:b"); tg["name"] != "ref" || tg["value"] != "a:b" || tg["num"] != nil {
			t.Fatalf("colon: %v", tg)
		}
		if tg := tagNamed(got, "maker:Herman Miller"); tg["value"] != "Herman Miller" {
			t.Fatalf("space: %v", tg)
		}
		// Removing by the canonical string from a URL round-trips too.
		q := url.QueryEscape("maker:Herman Miller")
		back, _ := url.QueryUnescape(q)
		ch.tag(f, map[string]any{"remove": []string{back}})
		if tagNamed(tagsOf(ch, f), "maker:Herman Miller") != nil {
			t.Fatal("remove after URL round trip")
		}
	})

	run("inheritance", func(t *testing.T) {
		fold := ch.mkdir(proj, "Alpha")
		ch.tag(fold, map[string]any{"add": []string{"project:alpha", "client.acme"}})
		f := file(fold, "brief.txt")
		got := tagsOf(ch, f)
		tg := tagNamed(got, "project:alpha")
		if tg == nil || tg["inherited_from"].(map[string]any)["id"] != fold || tg["inherited_from"].(map[string]any)["name"] != "Alpha" {
			t.Fatalf("inherited: %v", got)
		}
		// An own duplicate collapses to the own one.
		ch.tag(f, map[string]any{"add": []string{"client.acme"}})
		got = tagsOf(ch, f)
		n := 0
		for _, x := range got {
			if x["tag"] == "client.acme" {
				n++
				if x["inherited_from"] != nil {
					t.Fatalf("own wins: %v", x)
				}
			}
		}
		if n != 1 {
			t.Fatalf("duplicate: %v", got)
		}
		if got[0]["tag"] != "client.acme" {
			t.Fatalf("own first: %v", tagStrings(got))
		}
		// The node payload carries them too.
		node := ch.ok("GET", "/api/v1/nodes/"+f, nil)["node"].(map[string]any)
		if len(list(node["tags"])) != 2 {
			t.Fatalf("node payload: %v", node["tags"])
		}
		// Moving out changes what it inherits; the move response says so.
		moved := ch.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"parent_id": proj})
		if got := tagStrings(list(moved["tags"])); len(got) != 1 || got[0] != "client.acme" {
			t.Fatalf("after move: %v", got)
		}
		if tagNamed(tagsOf(ch, f), "project:alpha") != nil {
			t.Fatal("still inherited after the move")
		}
	})

	run("shadowing", func(t *testing.T) {
		fold := ch.mkdir(proj, "Drafts")
		ch.tag(fold, map[string]any{"add": []string{"status:draft", "team.design"}})
		done := file(fold, "done.txt")
		ch.tag(done, map[string]any{"add": []string{"status:done", "team.build"}})
		got := tagStrings(tagsOf(ch, done))
		if contains(got, "status:draft") || !contains(got, "status:done") || !contains(got, "team.design") || !contains(got, "team.build") {
			t.Fatalf("own values shadow, labels accumulate: %v", got)
		}
		plain := file(fold, "plain.txt")
		got2 := tagsOf(ch, plain)
		if tg := tagNamed(got2, "status:draft"); tg == nil || tg["inherited_from"] == nil {
			t.Fatalf("inherited value: %v", tagStrings(got2))
		}
	})

	run("unreadable_ancestor", func(t *testing.T) {
		secret := ch.mkdir(proj, "Secret")
		ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
		ch.tag(secret, map[string]any{"add": []string{"secret.label"}})
		x := file(secret, "shared.txt")
		ch.ok("POST", "/api/v1/nodes/"+x+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
		br.expect(404, "GET", "/api/v1/nodes/"+secret, nil)
		tg := tagNamed(tagsOf(br, x), "secret.label")
		if tg == nil {
			t.Fatal("the file's classification is the file's: tag missing")
		}
		from, ok := tg["inherited_from"].(map[string]any)
		if !ok || len(from) != 0 {
			t.Fatalf("unreadable folder must serialise as {}: %v", tg["inherited_from"])
		}
		node := br.ok("GET", "/api/v1/nodes/"+x, nil)["node"].(map[string]any)
		if tg := tagNamed(list(node["tags"]), "secret.label"); tg == nil || len(tg["inherited_from"].(map[string]any)) != 0 {
			t.Fatalf("node payload: %v", node["tags"])
		}
	})

	run("permissions", func(t *testing.T) {
		view := ch.mkdir(proj, "Look only")
		ch.ok("PATCH", "/api/v1/nodes/"+view, map[string]any{"restricted": true})
		ch.ok("POST", "/api/v1/nodes/"+view+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
		v := file(view, "v.txt")
		br.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+v+"/tags", map[string]any{"add": []string{"nope"}})
		ro := ch.withToken(ch.tokenFor("reader", map[string]any{"read_only": true}))
		ro.expect(403, "POST", "/api/v1/nodes/"+v+"/tags", map[string]any{"add": []string{"nope"}})
		if len(tagsOf(ro, v)) != 0 {
			t.Fatal("refused writes landed")
		}

		// The managed lock doesn't cover classification.
		edit := ch.mkdir(proj, "Edited")
		ch.ok("POST", "/api/v1/nodes/"+edit+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
		ci := ch.withToken(ch.tokenFor("ci", nil))
		m := ci.uploadWith(edit, "Report.pdf", []byte("%PDF"), map[string]any{"managed": true}, "")["id"].(string)
		br.refusedManaged("PATCH", "/api/v1/nodes/"+m, map[string]any{"name": "x.pdf"})
		if got := tagStrings(list(br.tag(m, map[string]any{"add": []string{"doc.report"}})["tags"])); !contains(got, "doc.report") {
			t.Fatalf("editor tags a managed file: %v", got)
		}
	})

	run("bulk", func(t *testing.T) {
		b := ch.mkdir(proj, "Bulk")
		ch.ok("POST", "/api/v1/nodes/"+b+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "editor"})
		a1, a2 := file(b, "a1.txt"), file(b, "a2.txt")
		view := ch.mkdir(proj, "Bulk view")
		ch.ok("PATCH", "/api/v1/nodes/"+view, map[string]any{"restricted": true})
		ch.ok("POST", "/api/v1/nodes/"+view+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
		ro := file(view, "ro.txt")

		msg := br.errOf(403, "forbidden", "POST", "/api/v1/tags/apply", map[string]any{"ids": []string{a1, ro, a2}, "add": []string{"bulk.x"}})
		code, body, _ := br.do("POST", "/api/v1/tags/apply", map[string]any{"ids": []string{a1, ro, a2}, "add": []string{"bulk.x"}})
		if code != 403 || !strings.Contains(string(body), ro) || !strings.Contains(msg, "ro.txt") {
			t.Fatalf("names the offender: %d %s", code, body)
		}
		if len(tagsOf(ch, a1)) != 0 || len(tagsOf(ch, a2)) != 0 {
			t.Fatal("bulk wrote part of a refused request")
		}
		// Unreadable ids are not found, also with nothing written.
		code, body, _ = br.do("POST", "/api/v1/tags/apply", map[string]any{"ids": []string{a1, uuid.NewString()}, "add": []string{"bulk.x"}})
		if code != 404 || len(tagsOf(ch, a1)) != 0 {
			t.Fatalf("unknown id: %d %s", code, body)
		}
		res := br.ok("POST", "/api/v1/tags/apply", map[string]any{"ids": []string{a1, a2}, "add": []string{"bulk.x"}})
		items := list(res["items"])
		if len(items) != 2 || items[0]["id"] != a1 || !contains(tagStrings(list(items[1]["tags"])), "bulk.x") {
			t.Fatalf("apply: %v", res)
		}
		// Overlapping bulk requests in opposite order take row locks in one
		// order, so they can't deadlock.
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			ids := []string{a1, a2}
			if i%2 == 1 {
				ids = []string{a2, a1}
			}
			wg.Add(1)
			go func(i int, ids []string) {
				defer wg.Done()
				code, body, _ := br.do("POST", "/api/v1/tags/apply", map[string]any{"ids": ids, "add": []string{fmt.Sprintf("bulk.c%d", i)}})
				if code != 200 {
					t.Errorf("concurrent bulk %d: %d %s", i, code, body)
				}
			}(i, ids)
		}
		wg.Wait()
		if got := tagsOf(ch, a1); len(got) != 9 {
			t.Fatalf("concurrent bulk: %v", tagStrings(got))
		}
		var many []string
		for i := 0; i < 501; i++ {
			many = append(many, uuid.NewString())
		}
		br.errOf(422, "invalid", "POST", "/api/v1/tags/apply", map[string]any{"ids": many, "add": []string{"bulk.x"}})
		br.errOf(422, "invalid", "POST", "/api/v1/tags/apply", map[string]any{"ids": []string{}, "add": []string{"bulk.x"}})
	})

	run("hints", func(t *testing.T) {
		h1, h2 := file(proj, "h1.txt"), file(proj, "h2.txt")
		ch.tag(h1, map[string]any{"add": []string{"model.category.furniture.chair", "model.constructor.vitra", "maker:Vitra"}})
		res := ch.tag(h2, map[string]any{"add": []string{"model.category.furniture.chaire"}})
		hint := hintFor(res, "model.category.furniture.chaire")
		if hint == nil || hint["reason"] != "similar_name" || !contains(strList(hint["did_you_mean"]), "model.category.furniture.chair") {
			t.Fatalf("did you mean: %v", res["hints"])
		}
		if !contains(tagStrings(list(res["tags"])), "model.category.furniture.chaire") {
			t.Fatal("not strict: written anyway")
		}
		// Once it exists it is not new any more: no hint.
		if hs := list(ch.tag(h1, map[string]any{"add": []string{"model.category.furniture.chaire"}})["hints"]); len(hs) != 0 {
			t.Fatalf("existing tag hinted: %v", hs)
		}
		// Strict refuses, says why, and writes nothing.
		code, body, _ := ch.do("POST", "/api/v1/nodes/"+h2+"/tags", map[string]any{"add": []string{"model.category.furniture.chairs", "fine.label"}, "strict": true})
		var e409 map[string]any
		_ = json.Unmarshal(body, &e409)
		if code != 409 || e409["error"] != "similar_tag_exists" || hintFor(e409, "model.category.furniture.chairs") == nil {
			t.Fatalf("strict: %d %s", code, body)
		}
		ch.errOf(409, "similar_tag_exists", "POST", "/api/v1/nodes/"+h2+"/tags?strict=true", map[string]any{"add": []string{"model.category.furniture.chairs"}})
		if got := tagStrings(tagsOf(ch, h2)); contains(got, "model.category.furniture.chairs") || contains(got, "fine.label") {
			t.Fatalf("strict wrote: %v", got)
		}
		// Label and property twins.
		res = ch.tag(h2, map[string]any{"add": []string{"model.constructor:vitra"}})
		hint = hintFor(res, "model.constructor:vitra")
		if hint == nil || hint["reason"] != "label_or_property" || !contains(strList(hint["did_you_mean"]), "model.constructor.vitra") {
			t.Fatalf("twin: %v", res["hints"])
		}
		// A near value of a known property.
		res = ch.tag(h2, map[string]any{"add": []string{"maker:Vitraa"}})
		hint = hintFor(res, "maker:Vitraa")
		if hint == nil || hint["reason"] != "similar_value" || !contains(strList(hint["did_you_mean"]), "maker:Vitra") {
			t.Fatalf("value: %v", res["hints"])
		}
		// Tags that exist only on trashed nodes are not suggested.
		tr := file(proj, "trashed.txt")
		ch.tag(tr, map[string]any{"add": []string{"gone.thing", "gone.maker:Fritz"}})
		ch.expect(204, "DELETE", "/api/v1/nodes/"+tr, nil)
		res = ch.tag(h2, map[string]any{"add": []string{"gone.thingy", "gone.maker:Fritzz"}})
		if hs := list(res["hints"]); len(hs) != 0 {
			t.Fatalf("hinted a tag that lives only in the trash: %v", hs)
		}
		// Tags only on nodes the caller can't read are not suggested.
		hidden := ch.mkdir(proj, "Hidden vocabulary")
		ch.ok("PATCH", "/api/v1/nodes/"+hidden, map[string]any{"restricted": true})
		ch.tag(file(hidden, "x.txt"), map[string]any{"add": []string{"codename.zephyr"}})
		bf := br.upload(root, "ben.txt", "text/plain", []byte("b"))["id"].(string)
		if hs := list(br.tag(bf, map[string]any{"add": []string{"codename.zephyrs"}})["hints"]); len(hs) != 0 {
			t.Fatalf("hint leaked an unreadable tag: %v", hs)
		}
	})

	run("source", func(t *testing.T) {
		f := file(proj, "source.txt")
		ch.tag(f, map[string]any{"add": []string{"by.session"}})
		tok := ch.withToken(ch.tokenFor("integration", nil))
		tok.tag(f, map[string]any{"add": []string{"by.token"}})
		sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": "Converter"})["id"].(string)
		ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
		svc := e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "k"})["token"].(string))
		svc.tag(f, map[string]any{"add": []string{"by.service"}})
		got := tagsOf(ch, f)
		person := tagNamed(got, "by.session")
		if person["source"] != "person" || person["set_by"].(map[string]any)["id"] != ch.user["id"] || person["at"] == nil {
			t.Fatalf("session: %v", person)
		}
		if tg := tagNamed(got, "by.token"); tg["source"] != "integration" {
			t.Fatalf("token: %v", tg)
		}
		if tg := tagNamed(got, "by.service"); tg["source"] != "integration" || tg["set_by"].(map[string]any)["name"] != "Converter" {
			t.Fatalf("service: %v", tg)
		}
	})

	run("events", func(t *testing.T) {
		f := file(proj, "events.txt")
		ch.tag(f, map[string]any{"add": []string{"ev.a", "ev.b"}})
		ch.tag(f, map[string]any{"remove": []string{"ev.a"}, "add": []string{"ev.a"}}) // no-op net, still recorded
		ch.tag(f, map[string]any{"remove": []string{"ev.b", "ev.missing"}})
		var tagged, untagged []map[string]any
		for _, ev := range list(ch.ok("GET", "/api/v1/nodes/"+f+"/activity", nil)["items"]) {
			switch ev["type"] {
			case "node.tagged":
				tagged = append(tagged, ev)
			case "node.untagged":
				untagged = append(untagged, ev)
			}
		}
		if len(tagged) != 2 || len(untagged) != 2 {
			t.Fatalf("one event per kind per request: %d tagged, %d untagged", len(tagged), len(untagged))
		}
		last := untagged[0] // newest first
		if got := strList(last["data"].(map[string]any)["tags"]); len(got) != 1 || got[0] != "ev.b" || last["routine"] != false || last["data"].(map[string]any)["via"] != "web" {
			t.Fatalf("untagged: %v", last)
		}
		first := tagged[len(tagged)-1]
		if got := strList(first["data"].(map[string]any)["tags"]); len(got) != 2 {
			t.Fatalf("tagged: %v", first)
		}
	})

	run("activity_access", func(t *testing.T) {
		// Ben reads the folder but not the restricted area inside it: the
		// folder's activity must not show what happens in there.
		open := ch.mkdir(proj, "Activity open")
		ch.ok("POST", "/api/v1/nodes/"+open+"/grants", map[string]any{"principal_type": "user", "principal_id": br.user["id"], "role": "viewer"})
		secret := ch.mkdir(open, "Activity secret")
		ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
		f := file(secret, "plans.txt")
		ch.tag(f, map[string]any{"add": []string{"deal.codename:falcon"}})
		ch.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"name": "falcon plans.txt"})
		br.expect(404, "GET", "/api/v1/nodes/"+secret, nil)
		kinds := func(c *client) map[string]bool {
			seen := map[string]bool{}
			for _, ev := range list(c.ok("GET", "/api/v1/nodes/"+open+"/activity", nil)["items"]) {
				if id, _ := ev["node_id"].(string); id == f {
					seen[ev["type"].(string)] = true
				}
			}
			return seen
		}
		if got := kinds(ch); !got["node.tagged"] || !got["node.renamed"] {
			t.Fatalf("owner misses the events: %v", got)
		}
		if got := kinds(br); len(got) != 0 {
			t.Fatalf("restricted child's events leak to a parent viewer: %v", got)
		}
		if b := br.ok("GET", "/api/v1/nodes/"+open+"/activity", nil); strings.Contains(fmt.Sprint(b), "falcon") {
			t.Fatalf("restricted names or tags leak: %v", b)
		}
		// An admin reads it all, as opening the nodes would (the override),
		// on the restricted folder itself and from its parent.
		for _, where := range []string{secret, open} {
			var got bool
			for _, ev := range list(h.ok("GET", "/api/v1/nodes/"+where+"/activity", nil)["items"]) {
				got = got || (ev["node_id"] == f && ev["type"] == "node.tagged")
			}
			if !got {
				t.Fatalf("admin misses the restricted events under %s", where)
			}
		}

		// Paging stays bounded and still reaches older readable events when
		// the newest windows are all unreadable: limit 2 scans 20 at a time.
		for i := 0; i < 45; i++ {
			ch.tag(f, map[string]any{"add": []string{fmt.Sprintf("busy.l%d", i)}})
		}
		seenOpen, pages, cursor := false, 0, ""
		for {
			pages++
			if pages > 40 {
				t.Fatal("paging doesn't end")
			}
			path := "/api/v1/nodes/" + open + "/activity?limit=2"
			if cursor != "" {
				path += "&cursor=" + cursor
			}
			res := br.ok("GET", path, nil)
			items := list(res["items"])
			if len(items) > 2 {
				t.Fatalf("page over the limit: %d", len(items))
			}
			for _, ev := range items {
				if ev["node_id"] == f {
					t.Fatalf("restricted event on page %d", pages)
				}
				seenOpen = seenOpen || ev["node_id"] == open
			}
			next, _ := res["next_cursor"].(string)
			if next == "" {
				break
			}
			cursor = next
		}
		if !seenOpen || pages < 3 {
			t.Fatalf("older readable events: seen %v after %d pages", seenOpen, pages)
		}
	})

	run("upload", func(t *testing.T) {
		n := ch.uploadWith(proj, "tagged.pdf", []byte("%PDF 1"), map[string]any{"tags": []string{"Upload.Label", "maker:Vitra"}}, "")
		id := n["id"].(string)
		if got := tagStrings(tagsOf(ch, id)); !contains(got, "upload.label") || !contains(got, "maker:Vitra") {
			t.Fatalf("upload tags: %v", got)
		}
		// A bad tag is refused before any bytes move.
		ch.errOf(422, "invalid", "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "bad.pdf", "size": 1, "mime": "application/pdf", "tags": []string{"Bad Tag!"}})
		if got := names(ch.ok("GET", "/api/v1/nodes/"+proj+"/children", nil)); contains(got, "bad.pdf") {
			t.Fatal("refused upload left a file")
		}
		// A new version adds its tags when it completes, not before.
		tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "tagged.pdf", "size": 6, "mime": "application/pdf",
			"conflict": "new_version", "tags": []string{"upload.v2"}})
		if contains(tagStrings(tagsOf(ch, id)), "upload.v2") {
			t.Fatal("tagged before the bytes landed")
		}
		parts := putParts(t, tk, []byte("%PDF 2"))
		ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
		if got := tagStrings(tagsOf(ch, id)); !contains(got, "upload.v2") || !contains(got, "upload.label") {
			t.Fatalf("new version tags: %v", got)
		}
		// A new start overwrites the stored tags, clearing them when it sends none.
		fp := map[string]any{"parent_id": proj, "name": "resumed.pdf", "size": 6, "mime": "application/pdf", "fingerprint": "resumed.pdf|6|1", "tags": []string{"stale.tag"}}
		ch.expect(201, "POST", "/api/v1/uploads", fp)
		delete(fp, "tags")
		rt := ch.expect(201, "POST", "/api/v1/uploads", fp)
		if rt["resumed"] != true {
			t.Fatalf("not resumed: %v", rt)
		}
		done := ch.ok("POST", "/api/v1/uploads/"+rt["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, rt, []byte("%PDF 3"))})
		if got := tagsOf(ch, done["id"].(string)); len(got) != 0 {
			t.Fatalf("stale upload tags survived the restart: %v", tagStrings(got))
		}
		fp["tags"], fp["name"], fp["fingerprint"] = []string{"fresh.tag"}, "resumed2.pdf", "resumed2.pdf|6|1"
		ch.expect(201, "POST", "/api/v1/uploads", fp)
		fp["tags"] = []string{"newer.tag"}
		rt = ch.expect(201, "POST", "/api/v1/uploads", fp)
		done = ch.ok("POST", "/api/v1/uploads/"+rt["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, rt, []byte("%PDF 4"))})
		if got := tagStrings(tagsOf(ch, done["id"].(string))); len(got) != 1 || got[0] != "newer.tag" {
			t.Fatalf("latest start's tags: %v", got)
		}
		// Share-link uploads can't tag.
		inbox := ch.mkdir(proj, "Inbox")
		ul := ch.expect(201, "POST", "/api/v1/nodes/"+inbox+"/links", map[string]any{"mode": "upload"})
		ub := "/api/public/links/" + ul["url"].(string)[strings.LastIndex(ul["url"].(string), "/s/")+3:]
		e.anon().errOf(422, "invalid", "POST", ub+"/uploads", map[string]any{"name": "in.pdf", "size": 1, "mime": "application/pdf", "tags": []string{"x"}})
	})

	run("listings", func(t *testing.T) {
		fold := ch.mkdir(proj, "Listed")
		ch.tag(fold, map[string]any{"add": []string{"listed.folder"}})
		f := file(fold, "zanzibar listing.txt")
		ch.tag(f, map[string]any{"add": []string{"listed.file"}})
		var item map[string]any
		for _, x := range list(ch.ok("GET", "/api/v1/nodes/"+fold+"/children", nil)["items"]) {
			if x["id"] == f {
				item = x
			}
		}
		if got := tagStrings(list(item["tags"])); len(got) != 2 || got[0] != "listed.file" {
			t.Fatalf("children: %v", got)
		}
		var folder map[string]any
		for _, x := range list(ch.ok("GET", "/api/v1/nodes/"+proj+"/children", nil)["items"]) {
			if x["id"] == fold {
				folder = x
			}
		}
		if got := tagStrings(list(folder["tags"])); len(got) != 1 || got[0] != "listed.folder" {
			t.Fatalf("folder in children: %v", got)
		}
		hits := list(ch.ok("GET", "/api/v1/search?quick=1&q=zanzibar", nil)["items"])
		if len(hits) != 1 || len(list(hits[0]["node"].(map[string]any)["tags"])) != 2 {
			t.Fatalf("search: %v", hits)
		}
		recent := list(ch.ok("GET", "/api/v1/recent", nil)["items"])
		for _, x := range recent {
			if x["id"] == f && len(list(x["tags"])) != 2 {
				t.Fatalf("recent: %v", x["tags"])
			}
		}
	})

	run("public_link", func(t *testing.T) {
		fold := ch.mkdir(proj, "Published")
		ch.tag(fold, map[string]any{"add": []string{"internal.only:yes"}})
		f := file(fold, "public.txt")
		ch.tag(f, map[string]any{"add": []string{"internal.file"}})
		for _, target := range []string{fold, f} {
			l := ch.expect(201, "POST", "/api/v1/nodes/"+target+"/links", map[string]any{"mode": "view"})
			base := "/api/public/links/" + l["url"].(string)[strings.LastIndex(l["url"].(string), "/s/")+3:]
			paths := []string{base}
			if target == fold {
				paths = append(paths, base+"/children")
			}
			for _, p := range paths {
				code, b, _ := e.anon().do("GET", p, nil)
				if code != 200 || !strings.Contains(string(b), `"name"`) {
					t.Fatalf("public %s: %d %s", p, code, b)
				}
				if strings.Contains(string(b), `"tags"`) || strings.Contains(string(b), "internal.") {
					t.Fatalf("public link shows tags: %s", b)
				}
			}
		}
	})

	run("sidecar", func(t *testing.T) {
		fold := ch.mkdir(proj, "Sidecar")
		ch.tag(fold, map[string]any{"add": []string{"project:beta"}})
		f := file(fold, "model.usd")
		ch.tag(f, map[string]any{"add": []string{"model.category.chair", "maker:Herman Miller"}})
		got := strList(ch.ok("GET", "/api/v1/nodes/"+f+"/tags?format=sidecar", nil)["tags"])
		if len(got) != 3 || got[2] != "project:beta" || !contains(got, "maker:Herman Miller") {
			t.Fatalf("sidecar: %v", got)
		}
	})

	run("shortcut_refused", func(t *testing.T) {
		f := file(proj, "target.txt")
		sc := ch.expect(201, "POST", "/api/v1/nodes/"+proj+"/shortcuts", map[string]any{"target_id": f, "name": "Shortcut to target"})["id"].(string)
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+sc+"/tags", map[string]any{"add": []string{"nope"}})
		ch.errOf(422, "invalid", "POST", "/api/v1/tags/apply", map[string]any{"ids": []string{f, sc}, "add": []string{"nope"}})
		if len(tagsOf(ch, f)) != 0 {
			t.Fatal("refused bulk wrote")
		}
	})
}

func TestTagRules(t *testing.T) {
	e := setup(t, "")
	h, ch := e.as(admin), e.as(member)
	proj := ch.mkdir(ch.root(), "Rules project")
	file := func(name string) string {
		e.t.Helper()
		return ch.upload(proj, name, "text/plain", []byte(name))["id"].(string)
	}
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}
	rule := func(body map[string]any) map[string]any { return h.expect(200, "PUT", "/api/v1/admin/tag-rules", body) }
	add := func(c *client, id string, tags ...string) { c.tag(id, map[string]any{"add": tags}) }

	run("non_admin_cannot_manage", func(t *testing.T) {
		ch.expect(403, "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "x", "write": "admins"})
		ch.expect(403, "DELETE", "/api/v1/admin/tag-rules?prefix=x", nil)
		ch.expect(403, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "a", "to": "b"})
		ch.expect(403, "POST", "/api/v1/admin/tags/delete", map[string]any{"name": "a"})
		// Anyone signed in reads the rules.
		ch.ok("GET", "/api/v1/tag-rules", nil)
		h.errOf(422, "invalid", "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "Bad Prefix", "write": "admins"})
		h.errOf(422, "invalid", "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "x", "write": "nobody"})
		h.errOf(422, "invalid", "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "x", "write": "service"})
		h.errOf(404, "not_found", "DELETE", "/api/v1/admin/tag-rules?prefix=nothing.here", nil)
	})

	run("admins_only", func(t *testing.T) {
		f := file("rev.txt")
		rule(map[string]any{"prefix": "review", "write": "admins", "description": "Reviewers only"})
		for _, tag := range []string{"review.status:ok", "review"} {
			msg := ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{tag}})
			if !strings.Contains(msg, "review") {
				t.Fatalf("refusal names the prefix: %q", msg)
			}
		}
		ch.errOf(403, "forbidden", "POST", "/api/v1/tags/apply", map[string]any{"ids": []string{f}, "set": []string{"review.x"}})
		ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"remove": []string{"review.status:ok"}})
		// Uploads carry the rule too.
		ch.errOf(403, "forbidden", "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "r.pdf", "size": 1, "mime": "application/pdf", "tags": []string{"review.up"}})
		// Not covered: a different name that merely starts with the prefix.
		add(ch, f, "reviewer.x")
		// Admins may.
		hf := h.tag(f, map[string]any{"add": []string{"review.status:ok"}})
		if !contains(tagStrings(list(hf["tags"])), "review.status:ok") {
			t.Fatalf("admin write: %v", hf)
		}
		got := list(ch.ok("GET", "/api/v1/tag-rules", nil)["items"])
		if len(got) != 1 || got[0]["prefix"] != "review" || got[0]["write"] != "admins" || got[0]["description"] != "Reviewers only" || got[0]["single"] != false {
			t.Fatalf("rules: %v", got)
		}
		// Deleting the rule opens the namespace again.
		h.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix=review", nil)
		add(ch, f, "review.again")
	})

	run("upload_tags_refused", func(t *testing.T) {
		// The cap is checked at start for a new version, before any bytes.
		full := ch.upload(proj, "full.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
		var many []string
		for i := 0; i < 100; i++ {
			many = append(many, fmt.Sprintf("cap.l%d", i))
		}
		add(ch, full, many...)
		ch.errOf(422, "invalid", "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "full.pdf", "size": 5, "mime": "application/pdf",
			"conflict": "new_version", "tags": []string{"cap.extra"}})
		// Tags already on it don't count twice.
		ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "full.pdf", "size": 5, "mime": "application/pdf",
			"conflict": "new_version", "tags": []string{"cap.l1"}})

		// A rule that tightens between start and complete: the file still
		// lands, without the tags, and the response says why.
		tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "late.pdf", "size": 6, "mime": "application/pdf",
			"tags": []string{"tight.x", "loose.y"}})
		rule(map[string]any{"prefix": "tight", "write": "admins"})
		done := ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, []byte("%PDF 1"))})
		msg, _ := done["tags_refused"].(string)
		if done["id"] == nil || !strings.Contains(msg, "tight") {
			t.Fatalf("completion: %v", done)
		}
		if got := tagsOf(ch, done["id"].(string)); len(got) != 0 {
			t.Fatalf("refused tags written: %v", tagStrings(got))
		}
		// A completion whose tags all apply says nothing.
		ok := ch.uploadWith(proj, "fine.pdf", []byte("%PDF 2"), map[string]any{"tags": []string{"loose.y"}}, "")
		if _, has := ok["tags_refused"]; has || !contains(tagStrings(tagsOf(ch, ok["id"].(string))), "loose.y") {
			t.Fatalf("clean completion: %v", ok)
		}
		h.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix=tight", nil)
	})

	run("service", func(t *testing.T) {
		f := file("svc.txt")
		mk := func(name string) (string, *client) {
			sid := h.expect(201, "POST", "/api/v1/admin/services", map[string]any{"name": name})["id"].(string)
			ch.ok("POST", "/api/v1/nodes/"+proj+"/grants", map[string]any{"principal_type": "user", "principal_id": sid, "role": "editor"})
			return sid, e.anon().withToken(h.expect(201, "POST", "/api/v1/admin/services/"+sid+"/tokens", map[string]any{"name": "k"})["token"].(string))
		}
		sid, catalog := mk("Catalog")
		_, other := mk("Other")
		r := rule(map[string]any{"prefix": "catalog", "write": "service", "service_id": sid})
		if r["service"].(map[string]any)["name"] != "Catalog" {
			t.Fatalf("rule: %v", r)
		}
		add(catalog, f, "catalog.material:oak")
		other.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"catalog.x"}})
		ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"catalog.x"}})
		add(h, f, "catalog.by-admin")
		// A user id that is not a service account is refused.
		h.errOf(422, "invalid", "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "catalog2", "write": "service", "service_id": ch.user["id"]})
	})

	run("longest_prefix", func(t *testing.T) {
		f := file("lp.txt")
		rule(map[string]any{"prefix": "lp", "write": "admins"})
		rule(map[string]any{"prefix": "lp.open", "write": "anyone"})
		ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"lp.closed"}})
		add(ch, f, "lp.open.x", "lp.open")
		// One closed name in a request refuses the lot.
		ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"lp.open.y", "lp.shut"}})
		if contains(tagStrings(tagsOf(ch, f)), "lp.open.y") {
			t.Fatal("partial write")
		}
	})

	run("single", func(t *testing.T) {
		fold := ch.mkdir(proj, "Single")
		f := ch.upload(fold, "s.txt", "text/plain", []byte("s"))["id"].(string)
		rule(map[string]any{"prefix": "stage", "single": true})
		add(ch, f, "stage:draft")
		got := tagStrings(list(ch.tag(f, map[string]any{"add": []string{"stage:final"}})["tags"]))
		if len(got) != 1 || got[0] != "stage:final" {
			t.Fatalf("second add replaces: %v", got)
		}
		ch.errOf(422, "invalid", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"stage:a", "stage:b"}})
		// Folder and file both set it: only the nearest shows.
		add(ch, fold, "stage:folder")
		got = tagStrings(tagsOf(ch, f))
		if len(got) != 1 || got[0] != "stage:final" {
			t.Fatalf("nearest only: %v", got)
		}
		// Labels under the name are untouched.
		add(ch, f, "stage.note")
		got = tagStrings(list(ch.tag(f, map[string]any{"add": []string{"stage:last"}})["tags"]))
		if len(got) != 2 || !contains(got, "stage.note") || !contains(got, "stage:last") {
			t.Fatalf("labels stay: %v", got)
		}
	})

	run("rename_subtree", func(t *testing.T) {
		f1, f2 := file("m1.txt"), file("m2.txt")
		add(ch, f1, "model.constructor.vitra", "model.constructor:hay", "model.constructorx.keep")
		add(ch, f2, "model.constructor.vitra")
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "model.constructor", "to": "model.maker"})
		if res["changed"] != 3.0 {
			t.Fatalf("changed: %v", res)
		}
		got := tagStrings(tagsOf(ch, f1))
		if len(got) != 3 || !contains(got, "model.maker.vitra") || !contains(got, "model.maker:hay") || !contains(got, "model.constructorx.keep") {
			t.Fatalf("renamed: %v", got)
		}
		if got := tagStrings(tagsOf(ch, f2)); len(got) != 1 || got[0] != "model.maker.vitra" {
			t.Fatalf("second node: %v", got)
		}
		// Below itself, onto itself, or to a bad name: refused.
		h.errOf(422, "invalid", "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "a", "to": "a.b"})
		h.errOf(422, "invalid", "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "a", "to": "a"})
		h.errOf(422, "invalid", "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "a", "to": "Bad Name"})
		h.errOf(422, "invalid", "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "model.maker", "to": "a.b.c.d.e.f.g.h"})
		// One event for the action, not tied to a node.
		var ev map[string]any
		for _, x := range list(h.ok("GET", "/api/v1/admin/events", nil)["items"]) {
			if x["type"] == "tags.renamed" {
				ev = x
				break
			}
		}
		if ev == nil || ev["routine"] != false || ev["data"].(map[string]any)["from"] != "model.constructor" || ev["data"].(map[string]any)["changed"] != 3.0 {
			t.Fatalf("event: %v", ev)
		}
	})

	run("rename_moves_rules", func(t *testing.T) {
		// A protected namespace stays protected under its new name.
		f := file("vault.txt")
		rule(map[string]any{"prefix": "vault", "write": "admins"})
		rule(map[string]any{"prefix": "vault.inner", "write": "admins", "single": true})
		rule(map[string]any{"prefix": "vaultx", "write": "admins"})
		rule(map[string]any{"prefix": "safe.inner", "write": "anyone", "description": "kept"})
		h.tag(f, map[string]any{"add": []string{"vault.inner:a"}})
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "vault", "to": "safe"})
		if res["changed"] != 1.0 || res["rules_moved"] != 1.0 {
			t.Fatalf("rename result: %v", res)
		}
		rules := map[string]map[string]any{}
		for _, r := range list(ch.ok("GET", "/api/v1/tag-rules", nil)["items"]) {
			rules[r["prefix"].(string)] = r
		}
		if rules["safe"] == nil || rules["safe"]["write"] != "admins" || rules["vault"] != nil {
			t.Fatalf("vault rule not moved: %v", rules)
		}
		// safe.inner already had a rule: it wins, and vault.inner stays put.
		if rules["safe.inner"]["description"] != "kept" || rules["vault.inner"] == nil || rules["vaultx"] == nil {
			t.Fatalf("collision or sibling: %v", rules)
		}
		ch.errOf(403, "forbidden", "POST", "/api/v1/nodes/"+f+"/tags", map[string]any{"add": []string{"safe.other"}})
		var ev map[string]any
		for _, x := range list(h.ok("GET", "/api/v1/admin/events", nil)["items"]) {
			if x["type"] == "tags.renamed" {
				ev = x
				break
			}
		}
		if ev == nil || ev["data"].(map[string]any)["rules_moved"] != 1.0 {
			t.Fatalf("event: %v", ev)
		}
		// Moving up one level: chain.x.x lands where chain.x moved away from.
		rule(map[string]any{"prefix": "chain.x", "write": "admins"})
		rule(map[string]any{"prefix": "chain.x.x", "write": "admins", "description": "deep"})
		if res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "chain.x", "to": "chain"}); res["rules_moved"] != 2.0 {
			t.Fatalf("chain: %v", res)
		}
		rules = map[string]map[string]any{}
		for _, r := range list(ch.ok("GET", "/api/v1/tag-rules", nil)["items"]) {
			rules[r["prefix"].(string)] = r
		}
		if rules["chain"] == nil || rules["chain.x"]["description"] != "deep" || rules["chain.x.x"] != nil {
			t.Fatalf("chain rules: %v", rules)
		}
		for _, p := range []string{"safe", "safe.inner", "vault.inner", "vaultx", "chain", "chain.x"} {
			h.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix="+p, nil)
		}
	})

	run("merge_into_single", func(t *testing.T) {
		rule(map[string]any{"prefix": "phase", "single": true})
		both, one := file("single-both.txt"), file("single-one.txt")
		add(ch, both, "phase:design", "fase:build")
		add(ch, one, "fase:build")
		msg := h.errOf(409, "name_conflict", "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "fase", "to": "phase"})
		if !strings.Contains(msg, "phase") || !strings.Contains(msg, "1 item") {
			t.Fatalf("refusal: %q", msg)
		}
		// Rolled back: nothing moved.
		if got := tagStrings(tagsOf(ch, one)); len(got) != 1 || got[0] != "fase:build" {
			t.Fatalf("after the refusal: %v", got)
		}
		// Once the values agree the merge goes through.
		ch.tag(both, map[string]any{"remove": []string{"phase:design"}})
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "fase", "to": "phase"})
		if got := tagStrings(tagsOf(ch, both)); len(got) != 1 || got[0] != "phase:build" {
			t.Fatalf("merged: %v", got)
		}
		h.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix=phase", nil)
	})

	run("folder_token_cannot_administer", func(t *testing.T) {
		scoped := e.anon().withToken(h.tokenFor("folder only", map[string]any{"root_node_id": proj}))
		for _, c := range []struct {
			method, path string
			body         map[string]any
		}{
			{"PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "scoped", "write": "admins"}},
			{"DELETE", "/api/v1/admin/tag-rules?prefix=scoped", nil},
			{"POST", "/api/v1/admin/tags/rename", map[string]any{"from": "phase", "to": "stage2"}},
			{"POST", "/api/v1/admin/tags/rename", map[string]any{"name": "phase", "from_value": "build", "to_value": "built"}},
			{"POST", "/api/v1/admin/tags/delete", map[string]any{"name": "phase"}},
		} {
			if msg := scoped.errOf(403, "forbidden", c.method, c.path, c.body); !strings.Contains(msg, "limited to a folder") {
				t.Fatalf("%s %s: %q", c.method, c.path, msg)
			}
		}
		// The same admin's unscoped token may.
		whole := e.anon().withToken(h.tokenFor("whole drive", nil))
		whole.expect(200, "PUT", "/api/v1/admin/tag-rules", map[string]any{"prefix": "scoped", "write": "admins"})
		whole.expect(204, "DELETE", "/api/v1/admin/tag-rules?prefix=scoped", nil)
	})

	run("merge", func(t *testing.T) {
		both, only, a := file("both.txt"), file("only.txt"), file("a.txt")
		add(ch, both, "chaire", "chair")
		add(ch, only, "chaire")
		add(ch, a, "chair")
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "chaire", "to": "chair"})
		if res["changed"] != 2.0 {
			t.Fatalf("changed: %v", res)
		}
		if got := tagStrings(tagsOf(ch, both)); len(got) != 1 || got[0] != "chair" {
			t.Fatalf("one row survives: %v", got)
		}
		if got := tagStrings(tagsOf(ch, only)); len(got) != 1 || got[0] != "chair" {
			t.Fatalf("renamed: %v", got)
		}
		// Properties merge on equal values too.
		x, y := file("x.txt"), file("y.txt")
		add(ch, x, "colour:Red", "color:red")
		add(ch, y, "colour:blue")
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "colour", "to": "color"})
		if got := tagStrings(tagsOf(ch, x)); len(got) != 1 || got[0] != "color:red" {
			t.Fatalf("property merge keeps the first: %v", got)
		}
	})

	run("rename_up_into_own_subtree", func(t *testing.T) {
		// up.x becomes up and up.x.x becomes up.x: a new name that was
		// itself an old one. Nothing may be lost.
		f := file("up.txt")
		add(ch, f, "up.x", "up.x.x", "up.x.y:1")
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "up.x", "to": "up"})
		if res["changed"] != 3.0 {
			t.Fatalf("changed: %v", res)
		}
		got := tagStrings(tagsOf(ch, f))
		slices.Sort(got)
		if !slices.Equal(got, []string{"up", "up.x", "up.y:1"}) {
			t.Fatalf("renamed up: %v", got)
		}
	})

	run("rename_value", func(t *testing.T) {
		f1, f2 := file("v1.txt"), file("v2.txt")
		add(ch, f1, "supplier:Vitra AG", "supplier:Hay")
		add(ch, f2, "supplier:Vitra AG")
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"name": "supplier", "from_value": "vitra ag", "to_value": "Vitra"})
		if res["changed"] != 2.0 {
			t.Fatalf("changed: %v", res)
		}
		if got := tagStrings(tagsOf(ch, f1)); len(got) != 2 || !contains(got, "supplier:Vitra") || !contains(got, "supplier:Hay") {
			t.Fatalf("renamed value: %v", got)
		}
		// Onto a value the node already has: one row.
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"name": "supplier", "from_value": "Hay", "to_value": "vitra"})
		if got := tagStrings(tagsOf(ch, f1)); len(got) != 1 || got[0] != "supplier:Vitra" {
			t.Fatalf("merged value: %v", got)
		}
		// Numbers keep their numeric form.
		add(ch, f2, "width:100")
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"name": "width", "from_value": "100", "to_value": "120"})
		if tg := tagNamed(tagsOf(ch, f2), "width:120"); tg == nil || tg["num"] != 120.0 {
			t.Fatalf("num: %v", tg)
		}
		// Only the spelling changes.
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"name": "supplier", "from_value": "vitra", "to_value": "VITRA"})
		if got := tagStrings(tagsOf(ch, f1)); len(got) != 1 || got[0] != "supplier:VITRA" {
			t.Fatalf("respelled: %v", got)
		}
		h.errOf(422, "invalid", "POST", "/api/v1/admin/tags/rename", map[string]any{"name": "supplier", "from_value": "VITRA", "to_value": ""})
	})

	run("delete", func(t *testing.T) {
		f := file("d.txt")
		add(ch, f, "junk", "junk.sub", "junk:one", "junkyard", "keep:1")
		res := h.expect(200, "POST", "/api/v1/admin/tags/delete", map[string]any{"name": "junk", "value": "ONE"})
		if res["changed"] != 1.0 {
			t.Fatalf("value only: %v", res)
		}
		if got := tagStrings(tagsOf(ch, f)); len(got) != 4 || contains(got, "junk:one") {
			t.Fatalf("after value delete: %v", got)
		}
		res = h.expect(200, "POST", "/api/v1/admin/tags/delete", map[string]any{"name": "junk"})
		if res["changed"] != 2.0 {
			t.Fatalf("name and below: %v", res)
		}
		if got := tagStrings(tagsOf(ch, f)); len(got) != 2 || !contains(got, "junkyard") || !contains(got, "keep:1") {
			t.Fatalf("after delete: %v", got)
		}
		// The admin rewrite's table lock is gone with its transaction: tagging goes on.
		add(ch, f, "after.lock")
		if got := tagStrings(tagsOf(ch, f)); !contains(got, "after.lock") {
			t.Fatalf("tagging after an admin rewrite: %v", got)
		}
		var ev map[string]any
		for _, x := range list(h.ok("GET", "/api/v1/admin/events", nil)["items"]) {
			if x["type"] == "tags.deleted" {
				ev = x
				break
			}
		}
		if ev == nil || ev["data"].(map[string]any)["name"] != "junk" || ev["data"].(map[string]any)["changed"] != 2.0 {
			t.Fatalf("event: %v", ev)
		}
		// LIKE characters are literal.
		g := file("g.txt")
		add(ch, g, "a_b", "axb")
		h.expect(200, "POST", "/api/v1/admin/tags/delete", map[string]any{"name": "a_b"})
		if got := tagStrings(tagsOf(ch, g)); len(got) != 1 || got[0] != "axb" {
			t.Fatalf("underscore literal: %v", got)
		}
	})

	run("admin_acts_on_every_node", func(t *testing.T) {
		// The admin can't read this folder, and the rename still reaches it.
		secret := ch.mkdir(proj, "Hidden")
		ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
		hf := ch.upload(secret, "h.txt", "text/plain", []byte("h"))["id"].(string)
		add(ch, hf, "hidden.tag")
		res := h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "hidden.tag", "to": "hidden.renamed"})
		if res["changed"] != 1.0 {
			t.Fatalf("changed: %v", res)
		}
		if got := tagStrings(tagsOf(ch, hf)); len(got) != 1 || got[0] != "hidden.renamed" {
			t.Fatalf("hidden node: %v", got)
		}
	})

	run("rename_into_ruled_namespace_allowed_for_admin", func(t *testing.T) {
		f := file("ruled.txt")
		add(ch, f, "plain.thing")
		rule(map[string]any{"prefix": "locked", "write": "admins"})
		h.expect(200, "POST", "/api/v1/admin/tags/rename", map[string]any{"from": "plain.thing", "to": "locked.thing"})
		if got := tagStrings(tagsOf(ch, f)); len(got) != 1 || got[0] != "locked.thing" {
			t.Fatalf("renamed into rules: %v", got)
		}
		// The rule change is in the audit trail.
		var seen bool
		for _, x := range list(h.ok("GET", "/api/v1/admin/events", nil)["items"]) {
			if x["type"] == "tag_rule.changed" {
				seen = true
			}
		}
		if !seen {
			t.Fatal("no tag_rule.changed event")
		}
	})
}

// TestTagsOnEveryNodeResponse: a node returned to a signed-in caller carries
// its effective tags, whichever endpoint returned it.
func TestTagsOnEveryNodeResponse(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	proj := ch.mkdir(root, "Every response")
	run := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(st *testing.T) {
			prev := e.t
			e.t = st
			defer func() { e.t = prev }()
			fn(st)
		})
	}
	has := func(t *testing.T, what string, n map[string]any, want ...string) {
		t.Helper()
		got := tagStrings(list(n["tags"]))
		for _, w := range want {
			if !contains(got, w) {
				t.Fatalf("%s: tags %v lack %s", what, got, w)
			}
		}
	}

	run("resolve", func(t *testing.T) {
		f := ch.mkdir(proj, "Resolved")
		ch.tag(f, map[string]any{"add": []string{"resolve.own", "status:draft"}})
		n := ch.ok("GET", "/api/v1/resolve?path="+url.QueryEscape("/Every response/Resolved"), nil)
		has(t, "resolve by path", n, "resolve.own", "status:draft")
		n = ch.ok("GET", "/api/v1/resolve?uri="+url.QueryEscape("https://drive.test/n/"+f), nil)
		has(t, "resolve by uri", n, "resolve.own")
	})

	run("create_folder_inherits", func(t *testing.T) {
		f := ch.mkdir(proj, "Tagged parent")
		ch.tag(f, map[string]any{"add": []string{"project:alpha"}})
		n := ch.expect(201, "POST", "/api/v1/nodes/"+f+"/folders", map[string]any{"name": "Child"})
		has(t, "new folder", n, "project:alpha")
		if got := list(n["tags"]); len(got) == 0 || got[0]["inherited_from"] == nil {
			t.Fatalf("inheritance not marked: %v", got)
		}
	})

	run("upload_complete", func(t *testing.T) {
		fold := ch.mkdir(proj, "Upload parent")
		ch.tag(fold, map[string]any{"add": []string{"project:beta"}})
		n := ch.uploadWith(fold, "up.pdf", []byte("%PDF 1"), map[string]any{"tags": []string{"Upload.Own"}}, "")
		has(t, "new file", n, "upload.own", "project:beta")
		// A new version of the same file (no tags sent) still carries them.
		v2 := ch.uploadWith(fold, "up.pdf", []byte("%PDF 22"), map[string]any{"conflict": "new_version"}, "")
		has(t, "new version", v2, "upload.own", "project:beta")
	})

	run("rename_and_move", func(t *testing.T) {
		a := ch.mkdir(proj, "Move from")
		b := ch.mkdir(proj, "Move to")
		ch.tag(b, map[string]any{"add": []string{"dest.tag"}})
		f := ch.mkdir(a, "Mover")
		ch.tag(f, map[string]any{"add": []string{"mover.own"}})
		n := ch.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"name": "Renamed"})
		has(t, "rename", n, "mover.own")
		if contains(tagStrings(list(n["tags"])), "dest.tag") {
			t.Fatal("inherits before the move")
		}
		n = ch.ok("PATCH", "/api/v1/nodes/"+f, map[string]any{"parent_id": b})
		has(t, "move", n, "mover.own", "dest.tag")
	})

	run("restore_from_trash", func(t *testing.T) {
		p := ch.mkdir(proj, "Trash parent")
		ch.tag(p, map[string]any{"add": []string{"trash.parent"}})
		f := ch.upload(p, "gone.txt", "text/plain", []byte("x"))["id"].(string)
		ch.tag(f, map[string]any{"add": []string{"trash.own"}})
		ch.expect(204, "DELETE", "/api/v1/nodes/"+f, nil)
		n := ch.ok("POST", "/api/v1/nodes/"+f+"/restore", nil)
		has(t, "restore", n, "trash.own", "trash.parent")
	})

	run("restore_version", func(t *testing.T) {
		p := ch.mkdir(proj, "Version parent")
		ch.tag(p, map[string]any{"add": []string{"version.parent"}})
		f := ch.upload(p, "v.txt", "text/plain", []byte("one"))["id"].(string)
		ch.uploadWith(p, "v.txt", []byte("two"), map[string]any{"conflict": "new_version"}, "")
		vs := list(ch.ok("GET", "/api/v1/nodes/"+f+"/versions", nil)["items"])
		old := vs[len(vs)-1]["id"].(string)
		n := ch.ok("POST", "/api/v1/nodes/"+f+"/versions/"+old+"/restore", nil)
		has(t, "restore version", n, "version.parent")
	})

	run("listings", func(t *testing.T) {
		p := ch.mkdir(proj, "Listed")
		ch.tag(p, map[string]any{"add": []string{"listed.tag"}})
		f := ch.upload(p, "l.txt", "text/plain", []byte("l"))["id"].(string)
		ch.expect(204, "DELETE", "/api/v1/nodes/"+f, nil)
		for _, n := range list(ch.ok("GET", "/api/v1/trash", nil)["items"]) {
			if n["id"] == f {
				has(t, "trash", n, "listed.tag")
				return
			}
		}
		t.Fatal("trashed file not listed")
	})

	run("shortcut_target_tags", func(t *testing.T) {
		br := e.as(member2)
		home := ch.mkdir(proj, "Shortcut home")
		src := ch.mkdir(proj, "Shortcut source")
		ch.tag(src, map[string]any{"add": []string{"src.folder"}})
		f := ch.upload(src, "t.txt", "text/plain", []byte("t"))["id"].(string)
		ch.tag(f, map[string]any{"add": []string{"src.file"}})
		sc := ch.expect(201, "POST", "/api/v1/nodes/"+home+"/shortcuts", map[string]any{"target_id": f})
		sid := sc["id"].(string)
		check := func(what string, n map[string]any) {
			t.Helper()
			if len(list(n["tags"])) != 0 {
				t.Fatalf("%s: shortcut has tags of its own", what)
			}
			tg, _ := n["target"].(map[string]any)
			if tg == nil {
				t.Fatalf("%s: no target", what)
			}
			has(t, what+" target", tg, "src.file", "src.folder")
		}
		check("get", ch.ok("GET", "/api/v1/nodes/"+sid, nil)["node"].(map[string]any))
		var found bool
		for _, n := range list(ch.ok("GET", "/api/v1/nodes/"+home+"/children", nil)["items"]) {
			if n["id"] == sid {
				found = true
				check("children", n)
			}
		}
		if !found {
			t.Fatal("shortcut not listed")
		}
		// A target the caller cannot read stays hidden and leaks nothing.
		secret := ch.mkdir(proj, "Shortcut secret")
		ch.tag(secret, map[string]any{"add": []string{"leak.secret"}})
		ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
		hs := ch.expect(201, "POST", "/api/v1/nodes/"+home+"/shortcuts", map[string]any{"target_id": secret})
		code, b, _ := br.do("GET", "/api/v1/nodes/"+home+"/children", nil)
		if code != 200 || strings.Contains(string(b), "leak.secret") {
			t.Fatalf("leak: %d %s", code, b)
		}
		code, b, _ = br.do("GET", "/api/v1/nodes/"+hs["id"].(string), nil)
		if strings.Contains(string(b), "leak.secret") || strings.Contains(string(b), `"target"`) {
			t.Fatalf("unreadable target shown: %d %s", code, b)
		}
	})

	run("public_link_no_tags", func(t *testing.T) {
		fold := ch.mkdir(proj, "Public")
		ch.tag(fold, map[string]any{"add": []string{"internal.only"}})
		f := ch.upload(fold, "p.txt", "text/plain", []byte("p"))["id"].(string)
		l := ch.expect(201, "POST", "/api/v1/nodes/"+fold+"/links", map[string]any{"mode": "view"})
		base := "/api/public/links/" + l["url"].(string)[strings.LastIndex(l["url"].(string), "/s/")+3:]
		_ = f
		for _, p := range []string{base, base + "/children"} {
			code, b, _ := e.anon().do("GET", p, nil)
			if code != 200 || strings.Contains(string(b), `"tags"`) || strings.Contains(string(b), "internal.") {
				t.Fatalf("public %s: %d %s", p, code, b)
			}
		}
	})
}
