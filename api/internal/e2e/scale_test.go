package e2e

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestScale seeds a drive the size of a busy practice (≈120k files, 1k
// project folders, a 20k-file folder, extracted text, finished jobs) and
// times the hot read paths. Opt-in: DRIVE_TEST_SCALE=1. It reports p50/max
// over a few runs and fails only on budgets that a person would notice.
func TestScale(t *testing.T) {
	if os.Getenv("DRIVE_TEST_SCALE") == "" {
		t.Skip("set DRIVE_TEST_SCALE=1 to run")
	}
	// The embedder stays down until the semantic passages timings, so the
	// search timings above them measure what they always have.
	var embedOn atomic.Bool
	query := make([]float32, 768)
	for g := range query {
		query[g] = float32(math.Sin(float64(g+1) * 7.3))
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !embedOn.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": query}}})
	}))
	defer stub.Close()
	e := setup(t, stub.URL)
	h, ch, br := e.as(admin), e.as(member), e.as(member2)
	root := ch.root()
	projects, big := ch.mkdir(root, "Projects"), ch.mkdir(root, "Big")
	uid := ch.user["id"].(string)

	start := time.Now()
	seed := []string{
		// 1,000 project folders, every 20th restricted to its creator.
		`INSERT INTO nodes (id, parent_id, kind, name, created_by, restricted)
		 SELECT gen_random_uuid(), $1::uuid, 'folder', 'Project ' || lpad(i::text, 4, '0'), $3::uuid, i % 20 = 0
		 FROM generate_series(1, 1000) i`,
		// 100 files in each project, 20,000 directly in Big.
		`INSERT INTO nodes (id, parent_id, kind, name, size, mime, created_by, updated_at)
		 SELECT gen_random_uuid(), p.id, 'file',
		        (ARRAY['Plan','Section','Report','Photo','Survey','Invoice'])[1 + i % 6] || ' ' || p.name || ' ' || i ||
		        (ARRAY['.pdf','.dwg','.docx','.jpg','.e57','.xlsx'])[1 + i % 6],
		        1000 + i, (ARRAY['application/pdf','image/vnd.dwg','application/vnd.openxmlformats-officedocument.wordprocessingml.document','image/jpeg','application/octet-stream','application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'])[1 + i % 6],
		        $3::uuid, now() - (i || ' minutes')::interval
		 FROM nodes p, generate_series(1, 100) i WHERE p.parent_id = $1::uuid`,
		`INSERT INTO nodes (id, parent_id, kind, name, size, mime, created_by, updated_at)
		 SELECT gen_random_uuid(), $2::uuid, 'file', 'IMG_' || lpad(i::text, 5, '0') || '.jpg', 2000000, 'image/jpeg', $3::uuid, now() - (i || ' seconds')::interval
		 FROM generate_series(1, 20000) i`,
		// Closure rows: each new node's ancestors are its parent's plus itself.
		`INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		 SELECT np.ancestor_id, n.id, np.depth + 1 FROM nodes n JOIN node_paths np ON np.descendant_id = n.parent_id
		 WHERE NOT EXISTS (SELECT 1 FROM node_paths x WHERE x.descendant_id = n.id) AND n.kind = 'folder'`,
		`INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		 SELECT id, id, 0 FROM nodes n WHERE n.kind = 'folder' AND NOT EXISTS (SELECT 1 FROM node_paths x WHERE x.descendant_id = n.id AND x.depth = 0)`,
		`INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		 SELECT np.ancestor_id, n.id, np.depth + 1 FROM nodes n JOIN node_paths np ON np.descendant_id = n.parent_id
		 WHERE NOT EXISTS (SELECT 1 FROM node_paths x WHERE x.descendant_id = n.id) AND n.kind = 'file'`,
		`INSERT INTO node_paths (ancestor_id, descendant_id, depth)
		 SELECT id, id, 0 FROM nodes n WHERE NOT EXISTS (SELECT 1 FROM node_paths x WHERE x.descendant_id = n.id AND x.depth = 0)`,
		`INSERT INTO grants (id, node_id, principal_type, principal_id, role, created_by)
		 SELECT gen_random_uuid(), id, 'user', $3::uuid, 'manager', $3::uuid FROM nodes WHERE restricted AND parent_id = $1::uuid`,
		// A ready version per file; a third have thumbnails.
		`INSERT INTO versions (id, node_id, number, object_key, size, mime, status, created_by)
		 SELECT gen_random_uuid(), id, 1, 'objects/' || id, size, mime, 'ready', created_by FROM nodes WHERE kind = 'file' AND current_version_id IS NULL`,
		`UPDATE nodes n SET current_version_id = v.id FROM versions v WHERE v.node_id = n.id AND n.current_version_id IS NULL`,
		`INSERT INTO derivatives (version_id, kind, object_key, mime, size)
		 SELECT current_version_id, 'thumbnail', 'derived/' || current_version_id, 'image/webp', 1 FROM nodes
		 WHERE kind = 'file' AND current_version_id IS NOT NULL AND abs(hashtext(id::text)) % 3 = 0`,
		// Extracted text for 40k files, and the finished jobs that made it.
		`INSERT INTO chunks (node_id, version_id, ordinal, modality, content)
		 SELECT id, current_version_id, 0, 'text', name || ' ' || md5(id::text) || ' level ' || (abs(hashtext(id::text)) % 40) ||
		        (ARRAY[' structural steel connection detail',' fire egress strategy',' facade glazing schedule',' mechanical riser',' tenancy fitout budget'])[1 + abs(hashtext(id::text)) % 5]
		 FROM nodes WHERE kind = 'file' AND abs(hashtext(id::text)) % 3 = 1`,
		`INSERT INTO jobs (kind, payload, status, finished_at)
		 SELECT k, jsonb_build_object('version_id', current_version_id), 'done', now() FROM nodes, unnest(ARRAY['extract','embed']) k
		 WHERE kind = 'file'`,
		// Far more failed extracts than a real drive keeps (~10k, from before
		// the last day so live activity stays as it was), so index
		// states pay for telling failed from skipped.
		`INSERT INTO jobs (kind, payload, status, attempts, last_error, finished_at)
		 SELECT 'extract', jsonb_build_object('version_id', current_version_id), 'failed', 8, 'PermanentError: object is 0 bytes', now() - interval '3 days'
		 FROM nodes WHERE kind = 'file' AND abs(hashtext(id::text)) % 3 <> 1 AND abs(hashtext(id::text)) % 8 = 0`,
		// Content hashes: unique, but a tenth of the files are copies (three
		// sets per project folder).
		`UPDATE versions v SET sha256 = CASE WHEN abs(hashtext(n.id::text)) % 10 = 0
		        THEN md5(n.parent_id::text || (abs(hashtext(n.id::text)) % 3)) ELSE md5(n.id::text) END
		 FROM nodes n WHERE n.current_version_id = v.id`,
		// Vectors on 10k of the extracted chunks.
		`UPDATE chunks SET embedding = (SELECT array_agg(random() - 0.5 + 0 * g + 0 * id) FROM generate_series(1, 768) g)::vector WHERE id % 4 = 0`,
		// Content vectors for 20k project files, in ~6k sets of near copies
		// (a shared base per set, plus noise: cosine ~0.98 within a set).
		`INSERT INTO version_vectors (version_id, node_id, embedding)
		 SELECT n.current_version_id, n.id, l2_normalize((SELECT array_agg(
		        (abs(hashtext(n.parent_id::text || (abs(hashtext(n.id::text)) % 6) || ':' || g)) % 2001) / 1000.0 - 1 + 0.3 * (random() - 0.5))
		        FROM generate_series(1, 768) g)::vector)
		 FROM nodes n WHERE n.kind = 'file' AND n.parent_id <> $2::uuid AND abs(hashtext(n.id::text)) % 5 = 0`,
		`ANALYZE`,
	}
	vars := map[string]string{"$1": projects, "$2": big, "$3": uid}
	for i, q := range seed {
		for k, v := range vars { // literal ids: some statements use only some of them
			q = strings.ReplaceAll(q, k+"::uuid", "'"+v+"'::uuid")
		}
		if _, err := e.pool.Exec(e.ctx, q); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	var files int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM nodes WHERE kind = 'file'`).Scan(&files)
	t.Logf("seeded %d files in %s", files, time.Since(start).Round(time.Millisecond))

	if q := os.Getenv("DRIVE_TEST_EXPLAIN"); q != "" {
		bid := br.user["id"].(string)
		q = strings.NewReplacer("$USER", "'"+bid+"'::uuid", "$BIG", "'"+big+"'::uuid", "$PROJECTS", "'"+projects+"'::uuid").Replace(q)
		rows, err := e.pool.Query(e.ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			t.Log(line)
		}
		rows.Close()
		return
	}
	type result struct {
		name     string
		p50, max time.Duration
		budget   time.Duration
	}
	var results []result
	timeIt := func(name string, budget time.Duration, c *client, path string) {
		var ds []time.Duration
		for range 5 {
			t0 := time.Now()
			c.ok("GET", path, nil)
			ds = append(ds, time.Since(t0))
		}
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		results = append(results, result{name, ds[2], ds[4], budget})
	}
	cursor := func(c *client, path string) string {
		p := c.ok("GET", path, nil)
		return url.QueryEscape(*strPtr(p["next_cursor"]))
	}

	timeIt("children Big (20k) first page", 300*time.Millisecond, br, "/api/v1/nodes/"+big+"/children?limit=200")
	timeIt("children Big sorted by modified", 300*time.Millisecond, br, "/api/v1/nodes/"+big+"/children?limit=200&sort=updated&order=desc")
	timeIt("children Big page 2", 300*time.Millisecond, br, "/api/v1/nodes/"+big+"/children?limit=200&cursor="+cursor(br, "/api/v1/nodes/"+big+"/children?limit=200"))
	timeIt("children Projects (1k folders, previews)", 500*time.Millisecond, br, "/api/v1/nodes/"+projects+"/children?limit=200")
	timeIt("children Projects as admin", 500*time.Millisecond, h, "/api/v1/nodes/"+projects+"/children?limit=200")
	timeIt("search name 'Invoice Project 0042'", 500*time.Millisecond, br, "/api/v1/search?q="+url.QueryEscape("Invoice Project 0042"))
	timeIt("search text 'glazing schedule'", 500*time.Millisecond, br, "/api/v1/search?q="+url.QueryEscape("glazing schedule"))
	timeIt("search broad 'plan'", 500*time.Millisecond, br, "/api/v1/search?q=plan")
	timeIt("search as admin 'survey'", 500*time.Millisecond, h, "/api/v1/search?q=survey")
	timeIt("quick 'pl'", 150*time.Millisecond, br, "/api/v1/search?quick=1&q=pl")
	timeIt("quick 'invoice 0042'", 150*time.Millisecond, br, "/api/v1/search?quick=1&q="+url.QueryEscape("invoice 0042"))
	timeIt("browse type=pdf", 300*time.Millisecond, br, "/api/v1/search?type=pdf")
	// A contractor who can see one project: the narrowest access.
	var p7 string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM nodes WHERE name = 'Project 0007'`).Scan(&p7); err != nil {
		t.Fatal(err)
	}
	guest := e.as(contractor)
	ch.ok("POST", "/api/v1/nodes/"+p7+"/grants", map[string]any{"principal_type": "user", "principal_id": guest.user["id"], "role": "viewer"})
	timeIt("contractor quick 'plan'", 150*time.Millisecond, guest, "/api/v1/search?quick=1&q=plan")
	timeIt("contractor search 'plan'", 500*time.Millisecond, guest, "/api/v1/search?q=plan")
	timeIt("contractor recent", 300*time.Millisecond, guest, "/api/v1/recent")
	if got := hitNames(guest.ok("GET", "/api/v1/search?quick=1&q=plan", nil)); len(got) == 0 || !strings.Contains(got[0], "Project 0007") {
		t.Fatalf("contractor sees: %v", got)
	}
	timeIt("recent", 300*time.Millisecond, br, "/api/v1/recent")
	timeIt("live activity", 300*time.Millisecond, ch, "/api/v1/activity/live")

	// Governance: the storage report and access reviews read the whole drive;
	// a quota is checked on every upload into its folder.
	timeIt("storage by project (admin)", 1000*time.Millisecond, h, "/api/v1/admin/storage")
	timeIt("access review people (admin)", 500*time.Millisecond, h, "/api/v1/admin/access-review/people")
	timeIt("access review one person (admin)", 300*time.Millisecond, h, "/api/v1/admin/access-review/people/"+uid)
	timeIt("access review stale guests (admin)", 300*time.Millisecond, h, "/api/v1/admin/access-review/stale")
	timeIt("folder policy deep inside (admin)", 300*time.Millisecond, h, "/api/v1/admin/folders/"+p7+"/policy")
	h.ok("PUT", "/api/v1/admin/folders/"+projects+"/quota", map[string]any{"bytes": int64(1) << 40})
	var ds []time.Duration
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		t0 := time.Now()
		ch.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": p7, "name": "quota-" + n + ".txt", "size": 1, "mime": "text/plain"})
		ds = append(ds, time.Since(t0))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	results = append(results, result{"upload start under a quota (100k files)", ds[2], ds[4], 300 * time.Millisecond})
	g0 := time.Now()
	if _, err := e.svc.DetectIncidents(e.ctx); err != nil {
		t.Fatal(err)
	}
	results = append(results, result{"guard detection pass", time.Since(g0), time.Since(g0), 500 * time.Millisecond})

	// Near-duplicate pairs are built in the background; time that too.
	t0 := time.Now()
	pairedTotal := 0
	for {
		_, n, err := e.svc.IndexSimilar(e.ctx, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if pairedTotal += n; n == 0 {
			break
		}
	}
	var pairs int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM near_duplicates`).Scan(&pairs)
	_, _ = e.pool.Exec(e.ctx, `ANALYZE near_duplicates`)
	t.Logf("paired %d vectors (%d pairs) in %s (%.0f vectors/s)", pairedTotal, pairs, time.Since(t0).Round(time.Millisecond),
		float64(pairedTotal)/time.Since(t0).Seconds())
	var withVector string
	if err := e.pool.QueryRow(e.ctx, `SELECT vv.node_id::text FROM version_vectors vv JOIN chunks c ON c.version_id = vv.version_id
		AND c.embedding IS NOT NULL JOIN nodes n ON n.id = vv.node_id WHERE NOT n.restricted LIMIT 1`).Scan(&withVector); err != nil {
		t.Fatal(err)
	}
	timeIt("duplicates exact, whole drive (admin)", 500*time.Millisecond, h, "/api/v1/duplicates")
	timeIt("duplicates exact in Projects", 500*time.Millisecond, br, "/api/v1/duplicates?folder_id="+projects)
	timeIt("duplicates near, whole drive (admin)", 500*time.Millisecond, h, "/api/v1/duplicates?kind=near")
	timeIt("duplicates near in Projects", 500*time.Millisecond, br, "/api/v1/duplicates?kind=near&folder_id="+projects)
	timeIt("duplicates near in one project", 300*time.Millisecond, br, "/api/v1/duplicates?kind=near&folder_id="+p7)
	timeIt("contractor duplicates in their project", 300*time.Millisecond, guest, "/api/v1/duplicates?folder_id="+p7)
	timeIt("duplicates of one file", 300*time.Millisecond, br, "/api/v1/nodes/"+withVector+"/duplicates")
	timeIt("similar files of one file", 300*time.Millisecond, br, "/api/v1/nodes/"+withVector+"/similar")
	timeIt("similar files, k=30", 300*time.Millisecond, br, "/api/v1/nodes/"+withVector+"/similar?k=30")
	timeIt("one file with its index state", 300*time.Millisecond, br, "/api/v1/nodes/"+withVector)
	states := map[any]int{}
	for _, n := range list(br.ok("GET", "/api/v1/nodes/"+big+"/children?limit=200", nil)["items"]) {
		states[n["index_state"]]++
	}
	t.Logf("index states in Big's first page: %v", states)
	if states["failed"] == 0 || states["skipped"] == 0 || states["indexed"] == 0 {
		t.Fatalf("index states: %v", states)
	}
	if g := list(h.ok("GET", "/api/v1/duplicates?kind=near", nil)["groups"]); len(g) == 0 || len(list(g[0]["items"])) > 12 {
		t.Fatalf("near groups should be small sets: %d groups", len(g))
	}
	ask := "/passages?q=" + url.QueryEscape("what is the fire egress strategy?")
	timeIt("passages keyword in Projects", 500*time.Millisecond, br, "/api/v1/nodes/"+projects+ask)
	embedOn.Store(true)
	timeIt("passages semantic in Projects", 500*time.Millisecond, br, "/api/v1/nodes/"+projects+ask)
	timeIt("passages semantic in one project", 500*time.Millisecond, br, "/api/v1/nodes/"+p7+ask)
	timeIt("contractor passages from the top", 500*time.Millisecond, guest, "/api/v1/nodes/"+root+ask)
	if ps := list(br.ok("GET", "/api/v1/nodes/"+projects+ask, nil)["passages"]); len(ps) == 0 {
		t.Fatal("no passages")
	}

	failed := false
	for _, r := range results {
		mark := ""
		if r.p50 > r.budget {
			mark, failed = "  OVER BUDGET", true
		}
		t.Logf("%-42s p50 %6s  max %6s  (budget %s)%s", r.name, r.p50.Round(time.Millisecond), r.max.Round(time.Millisecond), r.budget, mark)
	}
	if failed {
		t.Fail()
	}
}

func strPtr(v any) *string {
	s, _ := v.(string)
	return &s
}
