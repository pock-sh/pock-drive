package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// jobs sets the worker's jobs for a file's current version: the upload's
// queued extract becomes status, and extra jobs (kind, status, last_error)
// are added the way the worker leaves them.
func (e *env) jobs(nodeID, status string, extra ...[3]string) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, `UPDATE jobs SET status = $2, finished_at = now()
		WHERE payload->>'version_id' = (SELECT current_version_id::text FROM nodes WHERE id = $1)`, nodeID, status); err != nil {
		e.t.Fatal(err)
	}
	for _, j := range extra {
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO jobs (kind, payload, status, attempts, last_error)
			SELECT $2, jsonb_build_object('version_id', current_version_id), $3, 0, nullif($4, '') FROM nodes WHERE id = $1`,
			nodeID, j[0], j[1], j[2]); err != nil {
			e.t.Fatal(err)
		}
	}
}

func indexStates(page map[string]any) map[string]any {
	out := map[string]any{}
	for _, n := range list(page["items"]) {
		out[n["name"].(string)] = n["index_state"]
	}
	return out
}

func TestIndexState(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	root := ch.root()
	dir := ch.mkdir(root, "Index")
	up := func(name string) string {
		return ch.upload(dir, name, "application/pdf", []byte(name))["id"].(string)
	}
	queued := up("queued.pdf")
	deferred := up("deferred.pdf")
	indexed := up("indexed.pdf")
	scan := up("scan.pdf")
	movie := ch.upload(dir, "movie.mp4", "video/mp4", []byte("mp4"))["id"].(string)
	broken := up("broken.pdf")
	half := up("half.pdf")
	_ = queued // the upload's extract job is still queued

	v := unitVec(map[int]float32{0: 1})
	// Read and embedded, with a page of PDF drawing queued: that's not indexing.
	e.chunk(indexed, 0, "Fire-isolated stairs shall have a clear width of 1000 mm.", map[string]any{"page": 1}, &v)
	e.chunk(indexed, 1, "Handrails both sides.", map[string]any{"page": 2}, &v)
	e.jobs(indexed, "done", [3]string{"embed", "done", ""}, [3]string{"pages", "queued", ""})
	// Read, then the embedder went away: the embed job waits without using attempts.
	e.chunk(deferred, 0, "deferred text", map[string]any{"page": 1}, nil)
	e.jobs(deferred, "done", [3]string{"embed", "queued", "RetryLater: embedder returned 503"})
	// Nothing readable inside: the worker embeds the name.
	e.chunk(scan, 0, "scan.pdf", map[string]any{"filename": true}, &v)
	e.jobs(scan, "done", [3]string{"embed", "done", ""})
	// Video isn't read: extract finishes with no chunks.
	e.jobs(movie, "done")
	// Extract gave up on one; embedding gave up on the other.
	e.jobs(broken, "failed")
	e.chunk(half, 0, "half text", map[string]any{"page": 1}, nil)
	e.jobs(half, "done", [3]string{"embed", "failed", "EmbedderRejected: 413"})

	want := map[string]any{"queued.pdf": "pending", "deferred.pdf": "deferred", "indexed.pdf": "indexed", "scan.pdf": "name_only",
		"movie.mp4": "skipped", "broken.pdf": "failed", "half.pdf": "failed"}
	got := indexStates(ch.ok("GET", "/api/v1/nodes/"+dir+"/children", nil))
	for name, w := range want {
		if got[name] != w {
			t.Fatalf("children index_state of %s: %v, want %v (all: %v)", name, got[name], w, got)
		}
	}
	// The older coarse field still says what it did.
	coarse := map[string]string{}
	for _, n := range list(ch.ok("GET", "/api/v1/nodes/"+dir+"/children", nil)["items"]) {
		coarse[n["name"].(string)] = n["indexed"].(string)
	}
	if coarse["indexed.pdf"] != "semantic" || coarse["deferred.pdf"] != "pending" || coarse["half.pdf"] != "text" || coarse["movie.mp4"] != "none" {
		t.Fatalf("indexed: %v", coarse)
	}
	// Folders have none.
	if n := ch.ok("GET", "/api/v1/nodes/"+dir, nil)["node"].(map[string]any); n["index_state"] != nil {
		t.Fatalf("folder index_state: %v", n["index_state"])
	}
	// One file, as the details pane asks: how many passages it holds.
	n := ch.ok("GET", "/api/v1/nodes/"+indexed, nil)["node"].(map[string]any)
	if n["index_state"] != "indexed" || n["index_passages"] != float64(2) {
		t.Fatalf("indexed file: %v %v", n["index_state"], n["index_passages"])
	}
	for id, w := range map[string]string{broken: "failed", scan: "name_only", movie: "skipped"} {
		if n := ch.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any); n["index_state"] != w || n["index_passages"] != nil {
			t.Fatalf("%s: %v %v, want %s", n["name"], n["index_state"], n["index_passages"], w)
		}
	}
	// Search hits carry it too.
	hits := list(ch.ok("GET", "/api/v1/search?q=handrails", nil)["items"])
	if len(hits) == 0 || hits[0]["node"].(map[string]any)["index_state"] != "indexed" {
		t.Fatalf("search hit: %v", hits)
	}
	// A new version starts over.
	tk := ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": dir, "name": "indexed.pdf", "size": 3,
		"mime": "application/pdf", "conflict": "new_version"})
	ch.ok("POST", "/api/v1/uploads/"+tk["upload_id"].(string)+"/complete", map[string]any{"parts": putParts(t, tk, []byte("v2!"))})
	if got := indexStates(ch.ok("GET", "/api/v1/nodes/"+dir+"/children", nil)); got["indexed.pdf"] != "pending" {
		t.Fatalf("after a new version: %v", got["indexed.pdf"])
	}
}

func TestSimilar(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)
	root := ch.root()
	proj := ch.mkdir(root, "Proj")
	secret := ch.mkdir(proj, "Secret")
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})
	put := func(parent, name string, data []byte, axes map[int]float32) string {
		id := ch.upload(parent, name, "application/pdf", data)["id"].(string)
		e.hashed(id, data)
		if axes != nil {
			v := unitVec(axes)
			e.chunk(id, 0, name+" text", map[string]any{"page": 1}, &v)
			e.embedded(id)
		}
		return id
	}
	// Cosines to Spec A: B 0.86, C 0.82, the secret 0.89, the revision 0.995
	// (a near duplicate), the copy 1 (an exact one), far 0.71, invoice 0.
	a := put(proj, "Spec A.pdf", []byte("spec a"), map[int]float32{0: 1})
	put(proj, "Spec B.pdf", []byte("spec b"), map[int]float32{0: 1, 1: 0.6})
	put(proj, "Spec C.pdf", []byte("spec c"), map[int]float32{0: 1, 4: 0.7})
	put(secret, "Secret spec.pdf", []byte("secret"), map[int]float32{0: 1, 3: 0.5})
	put(proj, "Spec A rev.pdf", []byte("spec a rev"), map[int]float32{0: 1, 2: 0.1})
	put(proj, "Copy of Spec A.pdf", []byte("spec a"), map[int]float32{0: 1})
	put(proj, "Far.pdf", []byte("far"), map[int]float32{0: 1, 5: 1})
	put(proj, "Invoice.pdf", []byte("invoice"), map[int]float32{1: 1})
	nameOnly := put(proj, "IMG_0001.pdf", []byte("img"), nil)
	v := unitVec(map[int]float32{0: 1})
	e.chunk(nameOnly, 0, "IMG_0001.pdf", map[string]any{"filename": true}, &v)
	if _, _, err := e.svc.IndexSimilar(e.ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	similar := func(c *client, id, q string) (map[string]any, []string) {
		res := c.ok("GET", "/api/v1/nodes/"+id+"/similar"+q, nil)
		var names []string
		for _, it := range list(res["items"]) {
			names = append(names, it["node"].(map[string]any)["name"].(string))
		}
		return res, names
	}

	// Ben can't open Secret: only what he can read, most similar first.
	res, names := similar(br, a, "")
	if len(names) != 2 || names[0] != "Spec B.pdf" || names[1] != "Spec C.pdf" || res["semantic"] != true {
		t.Fatalf("ben's similar files: %v", res)
	}
	first := list(res["items"])[0]
	if s := first["similarity"].(float64); s < 0.85 || s > 0.87 || first["path"] != "/Drive/Proj/Spec B.pdf" ||
		first["location"].(map[string]any)["name"] != "Proj" {
		t.Fatalf("a similar file: %v", first)
	}
	// Carl can, and sees it first.
	if _, names := similar(ch, a, ""); len(names) != 3 || names[0] != "Secret spec.pdf" {
		t.Fatalf("carl's similar files: %v", names)
	}
	if _, names := similar(ch, a, "?k=1"); len(names) != 1 || names[0] != "Secret spec.pdf" {
		t.Fatalf("k=1: %v", names)
	}
	// Access is checked before the top k are taken: what Ben can't read
	// never takes a place.
	if _, names := similar(br, a, "?k=1"); len(names) != 1 || names[0] != "Spec B.pdf" {
		t.Fatalf("ben's k=1: %v", names)
	}
	// Nothing to compare: a file known only by its name.
	if res, names := similar(br, nameOnly, ""); res["semantic"] != false || len(names) != 0 {
		t.Fatalf("name-only file: %v", res)
	}
	br.expect(422, "GET", "/api/v1/nodes/"+proj+"/similar", nil)
	if status, _, _ := e.as(contractor).do("GET", "/api/v1/nodes/"+a+"/similar", nil); status != http.StatusNotFound {
		t.Fatalf("contractor: %d", status)
	}

	// Through MCP: a token sees what its person can.
	tok := br.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	out, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "find_similar", Arguments: map[string]any{"id": a, "k": 5}})
	if err != nil || out.IsError {
		t.Fatalf("find_similar: %v %v", err, out)
	}
	var got struct {
		Results []struct {
			Name       string  `json:"name"`
			Path       string  `json:"path"`
			Similarity float64 `json:"similarity"`
		} `json:"results"`
	}
	text := out.Content[0].(*mcp.TextContent).Text
	if err := json.Unmarshal([]byte(text), &got); err != nil || len(got.Results) != 2 || got.Results[0].Name != "Spec B.pdf" || got.Results[0].Path == "" {
		t.Fatalf("find_similar result: %v %s", err, text)
	}
}

// The event log is followed by seq, and seq is taken before commit: an
// event whose transaction commits after a later one's must still be read,
// not skipped because the cursor already passed its seq.
func TestSimilarFollowsLateCommits(t *testing.T) {
	e := setup(t, "")
	ch := e.as(member)
	proj := ch.mkdir(ch.root(), "Late")
	put := func(name string, axes map[int]float32) string {
		id := ch.upload(proj, name, "application/pdf", []byte(name))["id"].(string)
		e.hashed(id, []byte(name))
		v := unitVec(axes)
		e.chunk(id, 0, name+" text", map[string]any{"page": 1}, &v)
		return id
	}
	late := put("Late.pdf", map[int]float32{0: 1})
	early := put("Early.pdf", map[int]float32{0: 1, 1: 0.3})
	// Late's event takes its seq first, in a transaction that stays open
	// while Early's commits with a larger one.
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx) //nolint:errcheck
	if _, err := tx.Exec(e.ctx, `INSERT INTO events (id, type, routine, actor_kind, channel, node_id, data)
		SELECT gen_random_uuid(), 'file.indexed', true, 'system', 'system', id,
		       jsonb_build_object('version_id', current_version_id, 'stage', 'embedded') FROM nodes WHERE id = $1`, late); err != nil {
		t.Fatal(err)
	}
	e.embedded(early)
	if _, _, err := e.svc.IndexSimilar(e.ctx, 300*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.IndexSimilar(e.ctx, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{late, early} {
		var n int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM version_vectors WHERE node_id = $1`, id).Scan(&n); err != nil || n != 1 {
			t.Fatalf("vector for %s: %d %v (an event committed late was skipped)", id, n, err)
		}
	}
}
