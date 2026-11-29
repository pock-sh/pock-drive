package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pgvector/pgvector-go"
)

// unitVec is a 768-d vector along the given axes (weights), normalised.
func unitVec(weights map[int]float32) pgvector.Vector {
	v := make([]float32, 768)
	var sum float64
	for i, w := range weights {
		v[i] = w
		sum += float64(w * w)
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / math.Sqrt(sum))
	}
	return pgvector.NewVector(v)
}

// hashed records the sha256 the worker would compute for a file's bytes.
func (e *env) hashed(nodeID string, data []byte) {
	e.t.Helper()
	sum := sha256.Sum256(data)
	if _, err := e.pool.Exec(e.ctx, `UPDATE versions SET sha256 = $2 FROM nodes n WHERE n.id = $1 AND versions.id = n.current_version_id`,
		nodeID, hex.EncodeToString(sum[:])); err != nil {
		e.t.Fatal(err)
	}
}

// chunk indexes one piece of a file the way the worker does.
func (e *env) chunk(nodeID string, ordinal int, content string, locator map[string]any, vec *pgvector.Vector) {
	e.t.Helper()
	e.chunkAs(nodeID, ordinal, "text", content, locator, vec)
}

// chunkAs indexes a piece of another modality (image, video, audio).
func (e *env) chunkAs(nodeID string, ordinal int, modality, content string, locator map[string]any, vec *pgvector.Vector) {
	e.t.Helper()
	loc, _ := json.Marshal(locator)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO chunks (node_id, version_id, ordinal, modality, content, locator, embedding)
		SELECT id, current_version_id, $2, $6, $3, $4, $5 FROM nodes WHERE id = $1`, nodeID, ordinal, content, loc, vec, modality); err != nil {
		e.t.Fatal(err)
	}
}

// embedded writes the worker's "embedded" file.indexed event for a file.
func (e *env) embedded(nodeID string) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO events (id, type, routine, actor_kind, channel, node_id, data)
		SELECT gen_random_uuid(), 'file.indexed', true, 'system', 'system', id,
		       jsonb_build_object('version_id', current_version_id, 'stage', 'embedded') FROM nodes WHERE id = $1`, nodeID); err != nil {
		e.t.Fatal(err)
	}
}

func groupNames(g map[string]any) []string {
	var out []string
	for _, it := range list(g["items"]) {
		out = append(out, it["node"].(map[string]any)["name"].(string))
	}
	return out
}

func TestSavedSearches(t *testing.T) {
	e := setup(t, "")
	ch, br, guest := e.as(member), e.as(member2), e.as(contractor)
	root := ch.root()
	cbus := ch.mkdir(root, "CBUS")
	ch.upload(cbus, "A-101 plan.dwg", "application/octet-stream", []byte("dwg"))
	old := ch.upload(cbus, "A-001 old.dwg", "application/octet-stream", []byte("old"))["id"].(string)
	ch.upload(cbus, "Spec.pdf", "application/pdf", []byte("%PDF"))
	ch.upload(root, "Elsewhere.dwg", "application/octet-stream", []byte("x"))
	secret := ch.mkdir(cbus, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	ch.upload(secret, "Secret plan.dwg", "application/octet-stream", []byte("s"))
	if _, err := e.pool.Exec(e.ctx, `UPDATE nodes SET updated_at = now() - interval '30 days' WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}

	// "All drawings modified this week in CBUS", pinned, shared with Ben.
	ss := ch.expect(201, "POST", "/api/v1/saved-searches", map[string]any{"name": "CBUS drawings this week", "type": []string{"drawing"},
		"modified_within_days": 7, "folder_id": cbus, "pinned": true,
		"shared_with": []map[string]any{{"principal_type": "user", "principal_id": br.user["id"]}}})
	id := ss["id"].(string)
	if ss["mine"] != true || ss["pinned"] != true || len(list(ss["shared_with"])) != 1 || ss["folder"].(map[string]any)["name"] != "CBUS" {
		t.Fatalf("created: %v", ss)
	}
	run := func(c *client, id string) []string {
		return hitNames(c.ok("GET", "/api/v1/saved-searches/"+id+"/results", nil))
	}
	if got := run(ch, id); len(got) != 2 || !contains(got, "A-101 plan.dwg") || !contains(got, "Secret plan.dwg") {
		t.Fatalf("owner's results: %v", got)
	}
	// Ben gets the definition, and his own results: not the restricted folder.
	if got := run(br, id); len(got) != 1 || got[0] != "A-101 plan.dwg" {
		t.Fatalf("ben's results: %v", got)
	}
	mine := list(br.ok("GET", "/api/v1/saved-searches", nil)["items"])
	if len(mine) != 1 || mine[0]["mine"] != false || mine[0]["pinned"] != false || mine[0]["shared_with"] != nil {
		t.Fatalf("ben's list: %v", mine)
	}
	br.expect(403, "PATCH", "/api/v1/saved-searches/"+id, map[string]any{"name": "mine now"})
	br.expect(403, "DELETE", "/api/v1/saved-searches/"+id, nil)
	guest.expect(404, "GET", "/api/v1/saved-searches/"+id, nil)
	guest.expect(404, "GET", "/api/v1/saved-searches/"+id+"/results", nil)
	// Pins are each person's own.
	br.expect(204, "PUT", "/api/v1/saved-searches/"+id+"/pin", nil)
	ch.expect(204, "DELETE", "/api/v1/saved-searches/"+id+"/pin", nil)
	if got := br.ok("GET", "/api/v1/saved-searches/"+id, nil); got["pinned"] != true {
		t.Fatalf("ben's pin: %v", got)
	}
	if got := ch.ok("GET", "/api/v1/saved-searches/"+id, nil); got["pinned"] != false {
		t.Fatalf("carl's unpin: %v", got)
	}

	// The window is relative: the same search, later, drops what aged out.
	if _, err := e.pool.Exec(e.ctx, `UPDATE nodes SET updated_at = now() - interval '10 days' WHERE name = 'A-101 plan.dwg'`); err != nil {
		t.Fatal(err)
	}
	if got := run(br, id); len(got) != 0 {
		t.Fatalf("after the window: %v", got)
	}

	// owner "me" is whoever runs it.
	mineID := ch.expect(201, "POST", "/api/v1/saved-searches", map[string]any{"name": "My PDFs", "type": []string{"pdf"}, "owner": "me",
		"shared_with": []map[string]any{{"principal_type": "all_staff"}}})["id"].(string)
	br.upload(root, "Ben notes.pdf", "application/pdf", []byte("%PDF"))
	if got := run(br, mineID); len(got) != 1 || got[0] != "Ben notes.pdf" {
		t.Fatalf("ben's own pdfs: %v", got)
	}
	if got := run(ch, mineID); len(got) != 1 || got[0] != "Spec.pdf" {
		t.Fatalf("carl's own pdfs: %v", got)
	}
	guest.expect(404, "GET", "/api/v1/saved-searches/"+mineID, nil) // all staff, not guests

	// Pinned first, in the order asked.
	ch.expect(204, "PUT", "/api/v1/saved-searches/"+id+"/pin", nil)
	ch.expect(204, "PUT", "/api/v1/saved-searches/"+mineID+"/pin", nil)
	ch.expect(204, "PUT", "/api/v1/saved-searches/pins", map[string]any{"ids": []string{mineID, id}})
	if got := list(ch.ok("GET", "/api/v1/saved-searches", nil)["items"]); len(got) != 2 || got[0]["id"] != mineID {
		t.Fatalf("order: %v", got)
	}

	// A folder the viewer can't open stays anonymous in the definition.
	sec := ch.expect(201, "POST", "/api/v1/saved-searches", map[string]any{"name": "Secret", "folder_id": secret,
		"shared_with": []map[string]any{{"principal_type": "user", "principal_id": br.user["id"]}}})["id"].(string)
	if f := br.ok("GET", "/api/v1/saved-searches/"+sec, nil)["folder"].(map[string]any); f["id"] != nil || f["name"] != "…" {
		t.Fatalf("hidden folder: %v", f)
	}
	if got := run(br, sec); len(got) != 0 {
		t.Fatalf("restricted folder through a shared search: %v", got)
	}

	// Edits, validation, unsharing and delete.
	upd := ch.ok("PATCH", "/api/v1/saved-searches/"+id, map[string]any{"name": "CBUS drawings", "modified_within_days": 0, "shared_with": []any{}})
	if upd["name"] != "CBUS drawings" || upd["modified_within_days"] != nil || len(list(upd["shared_with"])) != 0 {
		t.Fatalf("update: %v", upd)
	}
	br.expect(404, "GET", "/api/v1/saved-searches/"+id, nil)
	ch.expect(422, "POST", "/api/v1/saved-searches", map[string]any{"name": "Empty"})
	ch.expect(422, "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "type": []string{"drawings"}})
	ch.expect(422, "POST", "/api/v1/saved-searches", map[string]any{"name": "Bad", "q": "x", "modified_within_days": 9999})
	ch.expect(422, "POST", "/api/v1/saved-searches", map[string]any{"q": "x"})
	ch.expect(204, "DELETE", "/api/v1/saved-searches/"+id, nil)
	ch.expect(404, "GET", "/api/v1/saved-searches/"+id, nil)
}

func TestDuplicates(t *testing.T) {
	e := setup(t, "")
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	proj := ch.mkdir(root, "Proj")
	sub := ch.mkdir(proj, "Sub")
	secret := ch.mkdir(proj, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	big := []byte(strings.Repeat("drawing set ", 1000))
	small := []byte("meeting notes")
	put := func(parent, name string, data []byte) string {
		id := ch.upload(parent, name, "application/pdf", data)["id"].(string)
		e.hashed(id, data)
		return id
	}
	a := put(proj, "Set.pdf", big)
	put(proj, "Copy of Set.pdf", big)
	put(sub, "Set (2).pdf", big)
	put(secret, "Set secret.pdf", big)
	put(proj, "Notes.pdf", small)
	put(sub, "Notes copy.pdf", small)
	put(proj, "Unique.pdf", []byte("unique"))
	put(root, "Set outside.pdf", big)

	// Exact, biggest saving first, counting only what each person can read.
	res := ch.ok("GET", "/api/v1/duplicates?folder_id="+proj, nil)
	groups := list(res["groups"])
	if len(groups) != 2 || len(groupNames(groups[0])) != 4 || groups[0]["reclaimable"] != float64(3*len(big)) || groupNames(groups[0])[0] != "Set.pdf" {
		t.Fatalf("carl's duplicates: %v", res)
	}
	if loc := list(groups[0]["items"])[0]["location"].(map[string]any); loc["name"] != "Proj" {
		t.Fatalf("location: %v", loc)
	}
	res = br.ok("GET", "/api/v1/duplicates?folder_id="+proj, nil)
	groups = list(res["groups"])
	if len(groups) != 2 || contains(groupNames(groups[0]), "Set secret.pdf") || len(groupNames(groups[0])) != 3 ||
		res["total_reclaimable"] != float64(2*len(big)+len(small)) || res["total_files"] != float64(5) {
		t.Fatalf("ben's duplicates: %v", res)
	}
	if got := list(br.ok("GET", "/api/v1/duplicates?folder_id="+proj+"&limit=1", nil)["groups"]); len(got) != 1 {
		t.Fatalf("limit: %v", got)
	}
	// Site-wide is for admins, and still only over what they can read.
	br.expect(403, "GET", "/api/v1/duplicates", nil)
	res = h.ok("GET", "/api/v1/duplicates", nil)
	if g := groupNames(list(res["groups"])[0]); len(g) != 4 || contains(g, "Set secret.pdf") || !contains(g, "Set outside.pdf") {
		t.Fatalf("admin site-wide: %v", res)
	}
	// One file's copies, for the preview pane.
	of := br.ok("GET", "/api/v1/nodes/"+a+"/duplicates", nil)
	if got := names(map[string]any{"items": nodesOf(of["exact"])}); len(got) != 3 || contains(got, "Set secret.pdf") || of["reclaimable"] != float64(3*len(big)) {
		t.Fatalf("duplicates of Set.pdf: %v", of)
	}
	br.expect(422, "GET", "/api/v1/nodes/"+proj+"/duplicates", nil)
	br.expect(422, "GET", "/api/v1/duplicates?folder_id="+proj+"&kind=near&min_similarity=0.5", nil)

	// Near: revisions whose content vectors almost match.
	revA := put(proj, "Spec rev A.pdf", []byte("rev a"))
	revB := put(sub, "Spec rev B.pdf", []byte("rev b"))
	revC := put(secret, "Spec rev C.pdf", []byte("rev c"))
	other := put(proj, "Invoice.pdf", []byte("invoice"))
	photo := put(proj, "IMG_0001.pdf", []byte("img"))
	e0, e1 := unitVec(map[int]float32{0: 1}), unitVec(map[int]float32{1: 1})
	e.chunk(revA, 0, "fire stairs", map[string]any{"page": 1}, &e0)
	e.chunk(revA, 1, "fire stairs again", map[string]any{"page": 2}, &e0)
	b := unitVec(map[int]float32{0: 1, 2: 0.1})
	e.chunk(revB, 0, "fire stairs, wider", map[string]any{"page": 1}, &b)
	c := unitVec(map[int]float32{0: 1, 3: 0.15})
	e.chunk(revC, 0, "fire stairs, secret", map[string]any{"page": 1}, &c)
	e.chunk(other, 0, "invoice", map[string]any{"page": 1}, &e1)
	// A filename-only chunk says nothing about content.
	e.chunk(photo, 0, "IMG_0001.pdf", map[string]any{"filename": true}, &e0)
	for _, id := range []string{revA, revB, revC, other, photo} {
		e.embedded(id)
	}
	built, paired, err := e.svc.IndexSimilar(e.ctx, 10*time.Second)
	if err != nil || built != 4 || paired != 4 {
		t.Fatalf("index similar: built %d paired %d: %v", built, paired, err)
	}
	res = br.ok("GET", "/api/v1/duplicates?kind=near&folder_id="+proj, nil)
	groups = list(res["groups"])
	if len(groups) != 1 || len(groupNames(groups[0])) != 2 || contains(groupNames(groups[0]), "Spec rev C.pdf") || groups[0]["similarity"].(float64) < 0.99 {
		t.Fatalf("ben's near duplicates: %v", res)
	}
	if g := list(ch.ok("GET", "/api/v1/duplicates?kind=near&folder_id="+proj, nil)["groups"]); len(g) != 1 || len(groupNames(g[0])) != 3 {
		t.Fatalf("carl's near duplicates: %v", g)
	}
	of = br.ok("GET", "/api/v1/nodes/"+revA+"/duplicates", nil)
	near := list(of["near"])
	if of["semantic"] != true || len(near) != 1 || near[0]["node"].(map[string]any)["name"] != "Spec rev B.pdf" || near[0]["similarity"].(float64) < 0.99 {
		t.Fatalf("near of rev A: %v", of)
	}
	if of := br.ok("GET", "/api/v1/nodes/"+photo+"/duplicates", nil); of["semantic"] != false || len(list(of["near"])) != 0 {
		t.Fatalf("filename-only file: %v", of)
	}
	// A new version replaces the old vector and its pairs.
	tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": proj, "name": "Spec rev A.pdf", "size": 6,
		"mime": "application/pdf", "conflict": "new_version"})
	ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, []byte("rev a2"))})
	e.chunk(revA, 0, "invoice now", map[string]any{"page": 1}, &e1)
	e.embedded(revA)
	if _, _, err := e.svc.IndexSimilar(e.ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	var vectors int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM version_vectors WHERE node_id = $1`, revA).Scan(&vectors)
	g := list(br.ok("GET", "/api/v1/duplicates?kind=near&folder_id="+proj, nil)["groups"])
	if vectors != 1 || len(g) != 1 || !contains(groupNames(g[0]), "Invoice.pdf") || !contains(groupNames(g[0]), "Spec rev A.pdf") {
		t.Fatalf("after a new version: %d vectors, %v", vectors, g)
	}
}

func nodesOf(v any) []any {
	var out []any
	for _, it := range list(v) {
		out = append(out, it["node"])
	}
	return out
}

func TestPassages(t *testing.T) {
	// The stub embedder puts questions about stairs on axis 0, others on 5.
	var down atomic.Bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i, s := range in.Input {
			axis := 5
			if strings.Contains(s, "stair") {
				axis = 0
			}
			data = append(data, map[string]any{"index": i, "embedding": unitVec(map[int]float32{axis: 1}).Slice()})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	ch, br, guest := e.as(member), e.as(member2), e.as(contractor)
	root := ch.root()
	proj := ch.mkdir(root, "Proj")
	spec := ch.upload(proj, "Spec.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	notes := ch.upload(proj, "Notes.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", []byte("docx"))["id"].(string)
	secret := ch.mkdir(proj, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	hidden := ch.upload(secret, "Secret.pdf", "application/pdf", []byte("%PDF"))["id"].(string)
	e0, near0, e1, e2 := unitVec(map[int]float32{0: 1}), unitVec(map[int]float32{0: 1, 1: 0.3}), unitVec(map[int]float32{1: 1}), unitVec(map[int]float32{2: 1})
	e.chunk(spec, 0, "Facade: vertical timber cladding with black steel flashings.", map[string]any{"page": 3}, &e1)
	e.chunk(spec, 1, "Fire-isolated stairs shall have a clear width of at least 1000 mm.", map[string]any{"page": 12}, &e0)
	e.chunk(notes, 0, "Client asked whether the stair pressurisation fans can move to the roof.", map[string]any{"paragraph": 4}, &near0)
	e.chunk(hidden, 0, "The stairs hide a secret door.", map[string]any{"page": 1}, &e0)
	e.chunk(spec, 2, "Rainwater tank in the basement.", map[string]any{"page": 20}, &e2)
	e.pool.Exec(e.ctx, `DELETE FROM jobs`)

	ask := func(c *client, id, q string) map[string]any {
		return c.ok("GET", "/api/v1/nodes/"+id+"/passages?q="+url.QueryEscape(q), nil)
	}
	res := ask(br, proj, "how wide do the fire stairs need to be?")
	ps := list(res["passages"])
	if res["semantic"] != true || len(ps) == 0 {
		t.Fatalf("passages: %v", res)
	}
	top := ps[0]
	if top["name"] != "Spec.pdf" || top["page"] != float64(12) || top["path"] != "/Drive/Proj/Spec.pdf" || top["version"] != float64(1) ||
		!strings.HasSuffix(top["link"].(string), "/n/"+spec+"?page=12") || top["match"] != "both" || !strings.Contains(top["text"].(string), "1000 mm") {
		t.Fatalf("top passage: %v", top)
	}
	for _, p := range ps {
		if p["name"] == "Secret.pdf" {
			t.Fatalf("ben got a restricted passage: %v", p)
		}
		if p["name"] == "Notes.docx" && (p["page"] != nil || p["locator"].(map[string]any)["paragraph"] != float64(4)) {
			t.Fatalf("docx position: %v", p)
		}
	}
	if !containsPassage(ask(ch, proj, "fire stairs"), "Secret.pdf") {
		t.Fatal("carl can read the restricted folder")
	}
	// One file, and the embedder down: keyword passages still come back.
	down.Store(true)
	res = ask(br, spec, "what about the stairs?")
	ps = list(res["passages"])
	if res["semantic"] != false || len(ps) != 1 || ps[0]["page"] != float64(12) || ps[0]["match"] != "keyword" {
		t.Fatalf("keyword fallback in one file: %v", res)
	}
	down.Store(false)
	guest.expect(404, "GET", "/api/v1/nodes/"+proj+"/passages?q=stairs", nil)
	// The top level is everything the caller can read, even without the root.
	if ps := list(ask(guest, root, "fire stairs")["passages"]); len(ps) != 0 {
		t.Fatalf("guest passages: %v", ps)
	}
	ch.ok("POST", "/api/v1/nodes/"+spec+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	if ps := list(ask(guest, root, "fire stairs")["passages"]); len(ps) == 0 || ps[0]["name"] != "Spec.pdf" || containsPassage(map[string]any{"passages": ps}, "Notes.docx") {
		t.Fatalf("guest with one file: %v", ps)
	}
	br.expect(422, "GET", "/api/v1/nodes/"+proj+"/passages?q=", nil)

	// Through MCP, as the person's own model would ask.
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tools, err := sess.ListTools(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "find_passages" && !strings.Contains(tool.Description, "Cite") {
			t.Fatalf("find_passages should ask for citations: %s", tool.Description)
		}
	}
	out, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "find_passages", Arguments: map[string]any{"question": "stair width", "folder_id": proj, "k": 2}})
	if err != nil || out.IsError {
		t.Fatalf("find_passages: %v %v", err, out)
	}
	var got struct {
		Passages []struct {
			Name string `json:"name"`
			Page int    `json:"page"`
			Link string `json:"link"`
		} `json:"passages"`
	}
	if err := json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &got); err != nil || len(got.Passages) != 2 || got.Passages[0].Link == "" {
		t.Fatalf("find_passages result: %v %s", err, out.Content[0].(*mcp.TextContent).Text)
	}
}

func containsPassage(res map[string]any, name string) bool {
	for _, p := range list(res["passages"]) {
		if p["name"] == name {
			return true
		}
	}
	return false
}
