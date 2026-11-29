package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestTagsMCP: a model reads the vocabulary, tags, and searches by tag.
func TestTagsMCP(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	proj := ch.mkdir(ch.root(), "MCP tags")
	file := func(name string) string {
		return ch.upload(proj, name, "text/plain", []byte(name))["id"].(string)
	}
	chair, table, other := file("chair.txt"), file("table.txt"), file("other.txt")
	ch.tag(other, map[string]any{"add": []string{"model.category.lighting"}})

	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	call := func(name string, args map[string]any) (map[string]any, string, bool) {
		t.Helper()
		out, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := out.Content[0].(*mcp.TextContent).Text
		var m map[string]any
		_ = json.Unmarshal([]byte(text), &m)
		return m, text, out.IsError
	}

	// tag_items writes, as a model.
	res, text, isErr := call("tag_items", map[string]any{"ids": []string{chair, table},
		"add": []string{"model.category.furniture.chair", "model.constructor:vitra"}})
	if isErr {
		t.Fatalf("tag_items: %s", text)
	}
	items := res["items"].(map[string]any)
	if got := strList(items[chair]); len(got) != 2 || !contains(got, "model.constructor:vitra") {
		t.Fatalf("tag_items result: %s", text)
	}
	if hs, _ := res["hints"].([]any); len(hs) != 0 {
		t.Fatalf("hints: %s", text)
	}
	row := tagNamed(tagsOf(ch, chair), "model.constructor:vitra")
	if row == nil || row["source"] != "model" {
		t.Fatalf("source of an MCP tag: %v", row)
	}

	// list_tags shows it, with the top values of a property.
	res, text, _ = call("list_tags", map[string]any{"prefix": "model"})
	top := byKey(list(res["items"]), "name")
	if top["model.category"] == nil || num(top["model.category"]["count"]) != 3 {
		t.Fatalf("list_tags prefix: %s", text)
	}
	if c := top["model.constructor"]; c == nil || c["has_values"] != true || len(list(c["top_values"])) != 1 {
		t.Fatalf("top_values: %s", text)
	}
	res, text, _ = call("list_tags", map[string]any{"q": "vitra"})
	if len(list(res["matches"])) == 0 {
		t.Fatalf("list_tags q: %s", text)
	}
	// Top values come for the first 20 properties only (one query each).
	var props []string
	for i := 1; i <= 22; i++ {
		props = append(props, fmt.Sprintf("many.p%02d:v", i))
	}
	ch.tag(other, map[string]any{"add": props})
	res, text, _ = call("list_tags", map[string]any{"prefix": "many"})
	withValues := 0
	for _, it := range list(res["items"]) {
		if len(list(it["top_values"])) > 0 {
			withValues++
		}
	}
	if len(list(res["items"])) != 22 || withValues != 20 {
		t.Fatalf("bounded top values: %d of %d: %s", withValues, len(list(res["items"])), text)
	}

	// search and list_folder by tag; items carry their tags.
	res, text, isErr = call("search", map[string]any{"tags": []string{"model.category.furniture"}})
	if isErr {
		t.Fatalf("search by tag: %s", text)
	}
	hits := list(res["results"])
	if len(hits) != 2 {
		t.Fatalf("search by tag: %s", text)
	}
	if got := strList(hits[0]["tags"]); !contains(got, "model.constructor:vitra") {
		t.Fatalf("hit tags: %s", text)
	}
	// Each hit says where it is, like find_similar and find_passages.
	for _, h := range hits {
		if h["path"] != "/Drive/MCP tags/"+h["name"].(string) {
			t.Fatalf("search hit path: %s", text)
		}
	}
	res, text, _ = call("list_folder", map[string]any{"folder_id": proj, "tags": []string{"model.constructor:vitra"}})
	if len(list(res["items"])) != 2 {
		t.Fatalf("list_folder by tag: %s", text)
	}
	// browse paging through the cursor
	res, text, _ = call("search", map[string]any{"tags": []string{"model.category"}, "limit": 1})
	cur, _ := res["next_cursor"].(string)
	if cur == "" {
		t.Fatalf("no next_cursor: %s", text)
	}
	res, text, _ = call("search", map[string]any{"tags": []string{"model.category"}, "limit": 1, "cursor": cur})
	if len(list(res["results"])) != 1 {
		t.Fatalf("second page: %s", text)
	}

	// strict: a near-duplicate is a tool error carrying the suggestions.
	_, text, isErr = call("tag_items", map[string]any{"ids": []string{other}, "strict": true,
		"add": []string{"model.category.furniture.chairs"}})
	if !isErr || !strings.Contains(text, "similar_tag_exists") || !strings.Contains(text, "did_you_mean") ||
		!strings.Contains(text, "model.category.furniture.chair") {
		t.Fatalf("strict refusal: %v %s", isErr, text)
	}
	if tagNamed(tagsOf(ch, other), "model.category.furniture.chairs") != nil {
		t.Fatal("strict refusal still wrote the tag")
	}
	// Without strict it is written, with the hint.
	res, text, isErr = call("tag_items", map[string]any{"ids": []string{other}, "add": []string{"model.category.furniture.chairs"}})
	if isErr || len(list(res["hints"])) != 1 {
		t.Fatalf("non-strict hint: %s", text)
	}

	// suggest_tags answers (nothing to suggest here).
	if res, text, isErr = call("suggest_tags", map[string]any{"id": table}); isErr || res["suggestions"] == nil {
		t.Fatalf("suggest_tags: %s", text)
	}
	// a bad tag is a readable error
	if _, text, isErr = call("tag_items", map[string]any{"ids": []string{table}, "add": []string{"Bad Tag"}}); !isErr || !strings.Contains(text, "invalid") {
		t.Fatalf("bad tag: %s", text)
	}
}
