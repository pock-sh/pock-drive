package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func hitPathNames(h map[string]any) []string {
	var out []string
	for _, s := range list(h["path"]) {
		out = append(out, s["name"].(string))
	}
	return out
}

// The Folders group: matching folders with their paths, best first, pinned
// before others of the same class, never repeated in items; the flat list
// keeps names first; scores never rise; name_match says how.
func TestSearchFoldersGroup(t *testing.T) {
	stub := nameEvalStub()
	defer stub.Close()
	e := setup(t, stub.URL)
	f := buildNameEval(t, e)
	ch := f.ch

	res := ch.ok("GET", "/api/v1/search?group=folders&q="+url.QueryEscape("avengers tower"), nil)
	folders := list(res["folders"])
	if len(folders) != 2 {
		t.Fatalf("folders group: %v", res["folders"])
	}
	first, second := folders[0], folders[1]
	if first["node"].(map[string]any)["name"] != "Avengers Tower" || first["name_match"] != "exact" ||
		strings.Join(hitPathNames(first), "/") != "Drive/Projects" {
		t.Fatalf("first folder: %v", first)
	}
	if second["node"].(map[string]any)["name"] != "Avengers Tower (2024)" || second["name_match"] != "prefix" {
		t.Fatalf("second folder: %v", second)
	}
	for _, it := range list(res["items"]) {
		if it["node"].(map[string]any)["kind"] == "folder" && strings.HasPrefix(it["node"].(map[string]any)["name"].(string), "Avengers Tower") {
			t.Fatalf("a grouped folder is repeated in items: %v", it["node"])
		}
		if len(hitPathNames(it)) == 0 {
			t.Fatalf("hit without a path: %v", it["node"])
		}
	}
	// Pinning the archived one puts it first within the same class? No: class
	// first (exact above prefix); pins break ties inside a class.
	ch.ok("PUT", "/api/v1/pins/"+f.ids["Avengers Tower (2024)"], nil)
	res = ch.ok("GET", "/api/v1/search?group=folders&q="+url.QueryEscape("avengers"), nil)
	folders = list(res["folders"])
	if len(folders) < 2 || folders[0]["node"].(map[string]any)["name"] != "Avengers Tower (2024)" || folders[0]["pinned"] != true {
		t.Fatalf("pinned first among prefix matches: %v", res["folders"])
	}
	// The pin is the caller's own: someone else sees the shallower, shorter one first.
	other := e.as(member2).ok("GET", "/api/v1/search?group=folders&q="+url.QueryEscape("avengers"), nil)
	if g := list(other["folders"]); len(g) < 2 || g[0]["node"].(map[string]any)["name"] != "Avengers Tower" || g[0]["pinned"] != nil {
		t.Fatalf("someone else's pin leaked into the order: %v", other["folders"])
	}

	// The flat list (no group): names first, scores never rise, the first is 1.
	res = ch.ok("GET", "/api/v1/search?q="+url.QueryEscape("avengers tower"), nil)
	items := list(res["items"])
	if items[0]["node"].(map[string]any)["name"] != "Avengers Tower" || items[0]["score"].(float64) != 1 {
		t.Fatalf("flat: %v", items[0])
	}
	for i := 1; i < len(items); i++ {
		if items[i]["score"].(float64) > items[i-1]["score"].(float64) {
			t.Fatalf("score rises at %d", i)
		}
	}
	if items[0]["relevance"].(float64) != 1 {
		t.Fatalf("an exact name reads as relevance 1: %v", items[0]["relevance"])
	}
	// A filter that excludes folders: no group.
	res = ch.ok("GET", "/api/v1/search?group=folders&type=pdf&q="+url.QueryEscape("avengers"), nil)
	if res["folders"] != nil {
		t.Fatalf("type=pdf has no folders: %v", res["folders"])
	}
	ch.expect(422, "GET", "/api/v1/search?group=files&q=x", nil)
	// The audit event counts the group.
	var data []byte
	if err := e.pool.QueryRow(e.ctx, `SELECT data FROM events WHERE type = 'search.performed' AND data->>'folders' IS NOT NULL ORDER BY seq DESC LIMIT 1`).Scan(&data); err != nil {
		t.Fatalf("search.performed with folders: %v", err)
	}
}

// Two folders of the same name: the one the person opens (their own
// "Recently opened", roadmap1/pins) leads the group; someone else's opens
// don't change their order.
func TestSearchFoldersFrecency(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	ch.mkdir(ch.mkdir(root, "Projects"), "Tower")
	b := ch.mkdir(ch.mkdir(root, "Library"), "Tower")
	first := func(c *client) any {
		g := list(c.ok("GET", "/api/v1/search?group=folders&q=tower", nil)["folders"])
		if len(g) != 2 {
			t.Fatalf("group: %v", g)
		}
		return g[0]["node"].(map[string]any)["id"]
	}
	before := first(br)
	ch.expect(204, "POST", "/api/v1/me/visits", map[string]any{"node_id": b})
	if got := first(ch); got != b {
		t.Fatalf("the folder opened should lead: %v", got)
	}
	if got := first(br); got != before {
		t.Fatalf("another person's opens changed my order: %v → %v", before, got)
	}
}

// Nothing a person can't read is returned, counted or named: not in the
// hits, the group, more_folders, or any path.
func TestSearchNamesPermissions(t *testing.T) {
	stub := nameEvalStub()
	defer stub.Close()
	e := setup(t, stub.URL)
	f := buildNameEval(t, e)
	ch := f.ch

	// A guest invited to Avengers Tower/Drawings only.
	guest := e.as(contractor)
	ch.ok("POST", "/api/v1/nodes/"+f.drawings+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	for _, q := range []string{"avengers tower", "floor atlas", "level 30"} {
		res := guest.ok("GET", "/api/v1/search?group=folders&q="+url.QueryEscape(q), nil)
		raw, _ := json.Marshal(res)
		if strings.Contains(string(raw), "Avengers Tower") || strings.Contains(string(raw), "Projects") {
			t.Fatalf("%q: the guest sees a name above their folder: %s", q, raw)
		}
		for _, it := range append(list(res["items"]), list(res["folders"])...) {
			for _, seg := range list(it["path"]) {
				if seg["name"] != "…" && seg["name"] != "Drawings" {
					t.Fatalf("%q: path names %v", q, seg)
				}
				if seg["name"] == "…" && seg["id"] != nil {
					t.Fatalf("an unreadable folder's id: %v", seg)
				}
			}
		}
	}
	res := guest.ok("GET", "/api/v1/search?q="+url.QueryEscape("floor atlas"), nil)
	if got := hitNames(res); len(got) == 0 || got[0] != "floor-atlas.pdf" {
		t.Fatalf("guest floor atlas: %v", got)
	}
	// The live box too.
	if got := hitNames(guest.ok("GET", "/api/v1/search?quick=1&q=avengers", nil)); len(got) != 0 {
		t.Fatalf("guest live box: %v", got)
	}

	// A restricted folder of the same name: not in another member's group,
	// not counted in more_folders.
	h := e.as(admin)
	secret := h.mkdir(f.archive, "Avengers Tower Board")
	h.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	for i := 0; i < 5; i++ {
		h.mkdir(secret, "Avengers Tower minutes "+string(rune('A'+i)))
	}
	br := e.as(member2)
	res = br.ok("GET", "/api/v1/search?group=folders&q=avengers", nil)
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "Board") || strings.Contains(string(raw), "minutes") || res["more_folders"] != nil {
		t.Fatalf("restricted folders leak into the group or its count: %s", raw)
	}
	if got := hitNames(br.ok("GET", "/api/v1/search?quick=1&q=avengers", nil)); contains(got, "Avengers Tower Board") {
		t.Fatalf("restricted in the live box: %v", got)
	}
	// Someone granted the restricted folder sees them, and more_folders
	// counts the ones the group leaves out.
	h.ok("POST", "/api/v1/nodes/"+secret+"/grants", map[string]any{"principal_type": "user", "principal_id": ch.user["id"], "role": "viewer"})
	if res := ch.ok("GET", "/api/v1/search?group=folders&q=avengers", nil); len(list(res["folders"])) != 5 || res["more_folders"].(float64) != 3 {
		t.Fatalf("granted: %d folders, more %v", len(list(res["folders"])), res["more_folders"])
	}

	// A token scoped to 890 Fifth Avenue: nothing about Avengers Tower,
	// and paths start at its root.
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "scoped", "read_only": true, "root_node_id": f.fifth})
	sc := ch.withToken(tok["token"].(string))
	if got := hitNames(sc.ok("GET", "/api/v1/search?group=folders&q="+url.QueryEscape("avengers tower"), nil)); len(got) != 0 {
		t.Fatalf("scoped token: %v", got)
	}
	res = sc.ok("GET", "/api/v1/search?q="+url.QueryEscape("site notes"), nil)
	if items := list(res["items"]); len(items) == 0 || strings.Join(hitPathNames(items[0]), "/") != "890 Fifth Avenue" {
		t.Fatalf("scoped path: %v", res["items"])
	}
}

// The live box ranks names by class with folders first on ties, finds
// names whatever their accents and punctuation, and shows paths; lite=1
// looks inside files without an audit event.
func TestSearchBoxNames(t *testing.T) {
	stub := nameEvalStub()
	defer stub.Close()
	e := setup(t, stub.URL)
	f := buildNameEval(t, e)
	ch := f.ch
	quick := func(q string) []map[string]any {
		return list(ch.ok("GET", "/api/v1/search?quick=1&q="+url.QueryEscape(q), nil)["items"])
	}
	for q, want := range map[string]string{"aven": "Avengers Tower", "890 fif": "890 Fifth Avenue", "cafe mjol": "Café Mjölnir",
		"fifth 890": "890 Fifth Avenue", "baxter building": "baxter-building-refurb", "floor-atlas": "floor-atlas.pdf"} {
		items := quick(q)
		if len(items) == 0 || items[0]["node"].(map[string]any)["name"] != want {
			t.Fatalf("quick %q: %v", q, hitNames(map[string]any{"items": anySlice(items)}))
		}
		if items[0]["name_match"] == nil || items[0]["path"] == nil {
			t.Fatalf("quick %q: name_match and path: %v", q, items[0])
		}
	}
	// lite: a few ranked hits from inside files. It returns what files say,
	// so it is audited like a full search (a routine search.performed, with
	// lite: true), once per distinct query: the box asking again for the same
	// words writes nothing more.
	liteEvents := func() (n int) {
		e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'search.performed' AND routine AND (data->>'lite')::boolean
			AND actor_id = $1`, ch.user["id"]).Scan(&n)
		return n
	}
	res := ch.ok("GET", "/api/v1/search?lite=1&q="+url.QueryEscape("loading dock"), nil)
	if got := hitNames(res); len(got) == 0 || len(got) > 3 || got[0] != "site-notes.md" || len(list(list(res["items"])[0]["snippets"])) == 0 {
		t.Fatalf("lite: %v", res["items"])
	}
	ch.ok("GET", "/api/v1/search?lite=1&q="+url.QueryEscape("loading dock"), nil)
	if n := liteEvents(); n != 1 {
		t.Fatalf("lite searches audited %d times, want once", n)
	}
	ch.ok("GET", "/api/v1/search?lite=1&q="+url.QueryEscape("loading"), nil)
	if n := liteEvents(); n != 2 {
		t.Fatalf("a new lite query: %d audited, want 2", n)
	}
	// macOS noise never shows.
	ch.upload(f.tower, "._Avengers Tower.png", "image/png", []byte("x"))
	ch.upload(f.tower, ".DS_Store", "application/octet-stream", []byte("x"))
	for _, it := range quick("avengers") {
		if n := it["node"].(map[string]any)["name"].(string); strings.HasPrefix(n, "._") || n == ".DS_Store" {
			t.Fatalf("mac noise: %s", n)
		}
	}
}

// Migration 0045 builds the folded-name trigram index concurrently, while
// the API may already serve: search must find accent-free matches without
// it (only slower), and the migration leaves it valid.
func TestSearchNamesWithoutFoldIndex(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	cafe := ch.mkdir(ch.root(), "Café Mjölnir")
	var valid bool
	if err := e.pool.QueryRow(e.ctx, `SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid
		WHERE c.relname = 'nodes_name_fold_trgm'`).Scan(&valid); err != nil || !valid {
		t.Fatalf("nodes_name_fold_trgm after migrating: valid=%v %v", valid, err)
	}
	if _, err := e.pool.Exec(e.ctx, `DROP INDEX nodes_name_fold_trgm`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/search?quick=1&q=cafe+mjol", "/api/v1/search?q=cafe+mjolnir"} {
		found := false
		for _, it := range list(ch.ok("GET", path, nil)["items"]) {
			found = found || it["node"].(map[string]any)["id"] == cafe
		}
		if !found {
			t.Fatalf("%s: no match without the index", path)
		}
	}
}

// Names uploaded from macOS arrive decomposed (NFD: "e" + U+0301). Accent
// folding puts names and queries in NFC first, in SQL and in Go alike, so
// either form finds the other.
func TestSearchNamesNFD(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	const nfd = "Cafe\u0301 Mjo\u0308lnir.txt"
	id := ch.upload(ch.root(), nfd, "text/plain", []byte("x"))["id"].(string)
	for _, q := range []string{"cafe mjol", "Caf\u00e9 Mj\u00f6l", "Cafe\u0301 Mjo\u0308l"} {
		for _, mode := range []string{"quick=1&", ""} {
			items := list(ch.ok("GET", "/api/v1/search?"+mode+"q="+url.QueryEscape(q), nil)["items"])
			if len(items) == 0 || items[0]["node"].(map[string]any)["id"] != id {
				t.Fatalf("%sq=%q: %v", mode, q, hitNames(map[string]any{"items": anySlice(items)}))
			}
			if mode != "" && items[0]["name_match"] != "prefix" {
				t.Fatalf("q=%q: name_match %v, want prefix", q, items[0]["name_match"])
			}
		}
	}
}

// The query-embedding cache is per person: how fast a search answers must
// not say whether someone else searched the same words lately. A person's
// own repeat is still served from their cache.
func TestSearchQueryEmbeddingPerUser(t *testing.T) {
	var calls atomic.Int64
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i, s := range in.Input {
			if strings.Contains(s, "loading dock") {
				calls.Add(1)
			}
			data = append(data, map[string]any{"index": i, "embedding": unitVec(map[int]float32{nameEvalAxis(s): 1}).Slice()})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch, br := e.as(member), e.as(member2)
	search := func(c *client) { c.ok("GET", "/api/v1/search?q="+url.QueryEscape("loading dock"), nil) }
	search(ch)
	search(ch)
	if n := calls.Load(); n != 1 {
		t.Fatalf("a person's repeat should be cached: %d embeddings", n)
	}
	search(br)
	if n := calls.Load(); n != 2 {
		t.Fatalf("another person's search was answered from the first one's cache: %d embeddings", n)
	}
}

// The box's budget: lite=1 waits at most 400 ms for the query's embedding,
// so a slow embedder costs the box contents by words, not seconds.
func TestSearchLiteEmbedBudget(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
		http.Error(w, "slow", http.StatusServiceUnavailable)
	}))
	defer slow.Close()
	e := setup(t, slow.URL)
	ch := e.as(member)
	id := ch.upload(ch.root(), "site-notes.md", "text/plain", []byte("x"))["id"].(string)
	e.chunk(id, 0, "deliveries to the loading dock", map[string]any{"char": 0}, nil)
	start := time.Now()
	res := ch.ok("GET", "/api/v1/search?lite=1&q="+url.QueryEscape("loading dock"), nil)
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("lite took %v with a slow embedder", took)
	}
	if res["semantic"] != false || len(hitNames(res)) != 1 {
		t.Fatalf("lite: %v", res)
	}
}

func anySlice(xs []map[string]any) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// MCP search: names first, with path, relevance and name_match; types
// narrows to folders.
func TestSearchNamesMCP(t *testing.T) {
	stub := nameEvalStub()
	defer stub.Close()
	e := setup(t, stub.URL)
	f := buildNameEval(t, e)
	tok := f.ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent", "read_only": true})
	sess := mcpSession(e, tok["token"].(string))
	call := func(args map[string]any) map[string]any {
		out, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "search", Arguments: args})
		if err != nil || out.IsError {
			t.Fatalf("search %v: %v %v", args, err, out)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	res := list(call(map[string]any{"query": "Avengers Tower"})["results"])
	if len(res) == 0 || res[0]["name"] != "Avengers Tower" || res[0]["path"] != "/Drive/Projects/Avengers Tower" ||
		res[0]["name_match"] != "exact" || res[0]["relevance"].(float64) != 1 {
		t.Fatalf("mcp first: %v", res)
	}
	only := list(call(map[string]any{"query": "avengers", "types": []string{"folder"}})["results"])
	if len(only) != 2 {
		t.Fatalf("types folder: %v", only)
	}
	for _, r := range only {
		if r["kind"] != "folder" {
			t.Fatalf("types folder: %v", r)
		}
	}
}

// The click log: the searcher's own routine event, with the node in its
// data (never the event's node, so it reaches no webhook or item activity);
// nothing for an item they can't read, and no error saying so.
func TestSearchResultOpened(t *testing.T) {
	e := setup(t, "")
	ch, br, h := e.as(member), e.as(member2), e.as(admin)
	root := ch.root()
	doc := ch.upload(root, "Avengers Tower brief.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	secret := h.mkdir(root, "Board")
	h.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	hidden := h.upload(secret, "minutes.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	// Carl's own restricted folder: the admin opens it only by override,
	// and an override is never a personal signal, so nothing is recorded.
	mine := ch.mkdir(root, "Private")
	ch.ok("PATCH", "/api/v1/nodes/"+mine, map[string]any{"restricted": true})
	salary := ch.upload(mine, "salary.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	h.ok("GET", "/api/v1/nodes/"+salary, nil) // reachable by override
	h.expect(204, "POST", "/api/v1/search/opened", map[string]any{"q": "salary", "node_id": salary, "rank": 1, "section": "files", "surface": "box"})

	ch.expect(204, "POST", "/api/v1/search/opened", map[string]any{"q": "avengers", "node_id": doc, "rank": 1, "section": "files", "surface": "box"})
	br.expect(204, "POST", "/api/v1/search/opened", map[string]any{"q": "minutes", "node_id": hidden, "rank": 1, "section": "results", "surface": "page"})
	br.expect(422, "POST", "/api/v1/search/opened", map[string]any{"q": "x", "node_id": doc, "rank": 0, "section": "files", "surface": "box"})
	br.expect(422, "POST", "/api/v1/search/opened", map[string]any{"q": "x", "node_id": doc, "rank": 1, "section": "nope", "surface": "box"})

	rows, err := e.pool.Query(e.ctx, `SELECT node_id IS NULL, routine, data->>'node', data->>'q', data->>'section' FROM events WHERE type = 'search.result_opened'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var noNode, routine bool
		var node, q, section string
		if err := rows.Scan(&noNode, &routine, &node, &q, &section); err != nil {
			t.Fatal(err)
		}
		n++
		if !noNode || !routine || node != doc || q != "avengers" || section != "files" {
			t.Fatalf("event: %v %v %s %s %s", noNode, routine, node, q, section)
		}
	}
	if n != 1 {
		t.Fatalf("want one event (none for the unreadable item), got %d", n)
	}
}

// The click log is bounded per person: at most 60 opened results a minute
// are recorded; more are accepted (204) and not recorded.
func TestSearchResultOpenedBounded(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	doc := ch.upload(ch.root(), "brief.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	for i := 0; i < 70; i++ {
		ch.expect(204, "POST", "/api/v1/search/opened", map[string]any{"q": "brief", "node_id": doc, "rank": 1, "section": "files", "surface": "box"})
	}
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'search.result_opened'`).Scan(&n); err != nil || n != 60 {
		t.Fatalf("want 60 recorded, got %d (%v)", n, err)
	}
}
