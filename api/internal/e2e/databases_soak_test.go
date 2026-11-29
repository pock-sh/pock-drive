package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// TestSoakDatabases hammers every database route and MCP tool at once with
// the hostile inputs reviewers found (column names of 8000 '<' that the
// encoders escape sixfold, a 1000x1000 result of NULLs or zeros, an
// operation whose `each` would fan a large parameter out, bulk param sets
// at the cap, statements that run past the time limit, settings and
// statement changes) and holds the API process's resident memory, and the
// whole container's unreclaimable (anon) memory when it can read its
// cgroup, under a target. With the container's --memory set to the target
// as well, surviving the run is the proof that the worst case fits.
//
// It is slow and needs the pod-like container to mean anything, so it runs
// only with DRIVE_SOAK=1:
//
//	DRIVE_SOAK=1 DRIVE_SOAK_SECONDS=60 DRIVE_SOAK_TARGET_MIB=307 go test -run TestSoakDatabases ./internal/e2e
//
// (307 MiB is 60% of the pod's 512 MiB limit.) Its name does not start
// with TestDatabase, so CI's count of database tests ignores the skip.
func TestSoakDatabases(t *testing.T) {
	if os.Getenv("DRIVE_SOAK") != "1" {
		t.Skip("DRIVE_SOAK=1 runs the soak")
	}
	secs := envInt("DRIVE_SOAK_SECONDS", 60)
	target := int64(envInt("DRIVE_SOAK_TARGET_MIB", 307)) << 20
	phase := func(name string) {
		fmt.Fprintf(os.Stderr, "soak phase %s: api_rss=%dMiB cgroup=%dMiB\n", name, vmRSS()>>20, cgroupCurrent()>>20)
	}
	phase("start")
	// DRIVE_SOAK_WRITES / _READS / _WORKER_MB try other slot and worker
	// budgets without a rebuild (0: the defaults).
	e := dbSetup(t, core.DatabaseLimits{Copies: envInt("DRIVE_SOAK_WRITES", 0), Reads: envInt("DRIVE_SOAK_READS", 0),
		WorkerBytes: int64(envInt("DRIVE_SOAK_WORKER_MB", 0)) << 20})
	ch, br, dir := twoWriters(e)
	phase("setup")
	ad := e.as(admin)

	// Hostile files, built here and uploaded as plain SQLite files.
	lt := hostileFile(t, ltSchema(4, 125, 8000))
	phase("hostile file built")
	ltID := ch.upload(dir, "lt.sqlite", "application/vnd.sqlite3", lt)["id"].(string)
	// A 48 MiB file of 4 KiB random rows: a GROUP BY over it drives a worker
	// to its whole budget (the watchdog stops it, not SQLite's heap limit).
	big := hostileFile(t, []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, x)",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12000) INSERT INTO t (x) SELECT hex(randomblob(2048)) FROM n"})
	bigID := ch.upload(dir, "big.sqlite", "application/vnd.sqlite3", big)["id"].(string)
	big = nil
	phase("uploaded")
	small := createDB(ch, dir, "soak.sqlite")["node_id"].(string)
	ch.ok("PUT", "/api/v1/nodes/"+small+"/database/statements", map[string]any{
		"statements": append(append([]map[string]any{}, todoStatements...),
			map[string]any{"name": "add_item", "sql": "INSERT INTO note (body) VALUES (:order || :x)", "internal": true}),
		"operations": []map[string]any{{"name": "add_items", "params": []string{"order", "items"},
			"steps": []map[string]any{{"statement": "add_item", "each": "items"}}}},
	})
	tokCh := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "soak"})["token"].(string)
	tokBr := br.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "soak"})["token"].(string)
	sessCh, sessBr := newRawMCP(e, tokCh), newRawMCP(e, tokBr)
	phase("sessions")

	// The change-log bomb (round 4): an operation of 100 `each` steps over
	// empty arrays, called 100 times a transaction, logs (or is refused
	// for) 10,000 64-character names a commit at no execution cost; then
	// the change log and the admin lists are read while it runs.
	names := createDB(ch, dir, "names.sqlite")["node_id"].(string)
	long := "s" + strings.Repeat("x", 63)
	op := "o" + strings.Repeat("y", 63)
	var opSteps []map[string]any
	for range 100 {
		opSteps = append(opSteps, map[string]any{"statement": long, "each": "items"})
	}
	ch.ok("PUT", "/api/v1/nodes/"+names+"/database/statements", map[string]any{
		"statements": append(append([]map[string]any{}, todoStatements...),
			map[string]any{"name": long, "sql": "INSERT INTO note (body) VALUES (:x)", "internal": true}),
		"operations": []map[string]any{{"name": op, "params": []string{"items"}, "steps": opSteps}},
	})
	var bombCalls []map[string]any
	for range 100 {
		bombCalls = append(bombCalls, map[string]any{"operation": op, "params": map[string]any{"items": []any{}}})
	}
	bomb := func(i int64) (int, []byte) {
		return stream(ch, "POST", "/api/v1/nodes/"+names+"/database/transactions", map[string]any{"operation_id": fmt.Sprintf("names-%d", i), "statements": bombCalls})
	}
	for i := range int64(100) {
		bomb(-i - 1)
	}
	phase("change-log bomb")

	// An 8 MiB MCP body (round 4): before the fix decoded whole into maps
	// before any check or slot.
	var mb bytes.Buffer
	mb.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"database_query","arguments":{"id":"` + small + `","sql":"select 1","params":{"p":[`)
	for mb.Len() < 8<<20-64 {
		mb.WriteString(`{},`)
	}
	mb.WriteString(`{}]}}}}`)
	mcpBomb := mb.Bytes()

	var cols []string
	for i := 0; i < 1000; i++ {
		cols = append(cols, fmt.Sprintf("NULL AS c%d", i))
	}
	nulls := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 1000) SELECT " + strings.Join(cols, ",") + " FROM n"
	zeros := strings.ReplaceAll(nulls, "NULL AS", "0 AS")
	forever := "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c"
	lim := e.svc.Databases.Limits
	bigOrder := strings.Repeat("a", lim.MaxParamsBytes-8*lim.MaxBulk-100)
	items := make([]map[string]any, lim.MaxBulk)
	for i := range items {
		items[i] = map[string]any{"x": 1}
	}
	sets := make([]map[string]any, lim.MaxBulk)
	for i := range sets {
		sets[i] = map[string]any{"title": strings.Repeat("t", 32)}
	}

	var stop atomic.Bool
	var mu sync.Mutex
	codes := map[string]map[int]int{}
	var bad []string
	firstRefusal := map[string]string{}
	note := func(kind string, code int, body []byte) {
		mu.Lock()
		defer mu.Unlock()
		if codes[kind] == nil {
			codes[kind] = map[int]int{}
		}
		codes[kind][code]++
		if code >= 300 && firstRefusal[kind] == "" {
			firstRefusal[kind] = fmt.Sprintf("%d %.160s", code, body)
		}
		if code >= 500 && len(bad) < 20 {
			bad = append(bad, fmt.Sprintf("%s: %d %.200s", kind, code, body))
		}
	}
	tool := func(s *rawMCP, kind, name string, args map[string]any) {
		code, body := s.call(name, args)
		note(kind, code, body)
	}
	seq := atomic.Int64{}
	const hog = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000) " +
		"SELECT x % 1000003 AS k, count(*), group_concat(hex(randomblob(16))) AS g FROM c GROUP BY k ORDER BY g DESC LIMIT 1"
	heavy := func(a *client, kind string) {
		c, b := stream(a, "POST", "/api/v1/nodes/"+small+"/database/query", map[string]any{"sql": hog})
		note(kind, c, b)
		c, b = stream(a, "POST", "/api/v1/nodes/"+bigID+"/database/query", map[string]any{"sql": "SELECT x, count(*) FROM t GROUP BY x ORDER BY 2"})
		note(kind, c, b)
	}
	work := map[string]func(){
		"describe-lt-http": func() {
			c, b := stream(ch, "GET", "/api/v1/nodes/"+ltID+"/database", nil)
			note("describe-lt-http", c, b)
		},
		"describe-lt-mcp": func() { tool(sessBr, "describe-lt-mcp", "database_describe", map[string]any{"id": ltID}) },
		"grid-lt-http": func() {
			c, b := stream(br, "POST", "/api/v1/nodes/"+ltID+"/database/rows", map[string]any{"table": "t0", "limit": 500})
			note("grid-lt-http", c, b)
		},
		"query-lt-mcp": func() {
			tool(sessCh, "query-lt-mcp", "database_query", map[string]any{"id": ltID, "sql": "SELECT * FROM t0, t1"})
		},
		"query-nulls-http": func() {
			c, b := stream(ad, "POST", "/api/v1/nodes/"+ltID+"/database/query", map[string]any{"sql": nulls})
			note("query-nulls-http", c, b)
		},
		"query-zeros-mcp": func() { tool(sessBr, "query-zeros-mcp", "database_query", map[string]any{"id": small, "sql": zeros}) },
		"query-forever": func() {
			c, b := stream(br, "POST", "/api/v1/nodes/"+small+"/database/query", map[string]any{"sql": forever})
			note("query-forever", c, b)
		},
		// Each worker driven to its memory budget (a GROUP BY whose groups
		// the heap can't hold), by three callers so every read slot is busy.
		"query-memory-ch":  func() { heavy(ch, "query-memory-ch") },
		"query-memory-br":  func() { heavy(br, "query-memory-br") },
		"query-memory-adm": func() { heavy(ad, "query-memory-adm") },
		"bulk-param-sets": func() {
			c, b := stream(ch, "POST", "/api/v1/nodes/"+small+"/database/transactions", map[string]any{
				"operation_id": fmt.Sprintf("bulk-%d", seq.Add(1)), "statements": []map[string]any{{"name": "add", "param_sets": sets}}})
			note("bulk-param-sets", c, b)
		},
		"each-fanout": func() {
			c, b := stream(br, "POST", "/api/v1/nodes/"+small+"/database/transactions", map[string]any{
				"operation_id": fmt.Sprintf("each-%d", seq.Add(1)), "statements": []map[string]any{{"operation": "add_items", "params": map[string]any{"order": bigOrder, "items": items}}}})
			note("each-fanout", c, b)
		},
		"run-mcp": func() {
			tool(sessCh, "run-mcp", "database_run", map[string]any{"id": small, "operation_id": fmt.Sprintf("mcp-%d", seq.Add(1)),
				"statements": []map[string]any{{"name": "add", "param_sets": sets[:500]}}})
		},
		"settings": func() {
			c, b := stream(ch, "PATCH", "/api/v1/nodes/"+small+"/database/settings", map[string]any{"editors_edit_rows": seq.Add(1)%2 == 0})
			note("settings", c, b)
			time.Sleep(time.Second)
		},
		"statements": func() {
			c, b := stream(ch, "PUT", "/api/v1/nodes/"+small+"/database/statements", map[string]any{"statements": append(append([]map[string]any{}, todoStatements...),
				map[string]any{"name": "add_item", "sql": "INSERT INTO note (body) VALUES (:order || :x)", "internal": true})})
			note("statements", c, b)
			// A registry change makes in-flight transactions conflict (409):
			// change it now and then so the writes do run.
			time.Sleep(3 * time.Second)
		},
		"changes": func() {
			c, b := stream(br, "GET", "/api/v1/nodes/"+small+"/database/changes?limit=1000", nil)
			note("changes", c, b)
		},
		"admin-drilldown": func() {
			c, b := stream(ad, "GET", "/api/v1/admin/databases/"+small, nil)
			note("admin-drilldown", c, b)
		},
		"mcp-8mib-body": func() {
			req, _ := http.NewRequestWithContext(e.ctx, "POST", e.ts.URL+"/mcp", bytes.NewReader(mcpBomb))
			req.Header.Set("Authorization", "Bearer "+tokBr)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			resp, err := e.anon().http.Do(req)
			if err != nil {
				note("mcp-8mib-body", 599, []byte(err.Error()))
				return
			}
			head := make([]byte, 300)
			n, _ := io.ReadFull(resp.Body, head)
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			note("mcp-8mib-body", resp.StatusCode, head[:n])
		},
		"changelog-bomb": func() {
			c, b := bomb(seq.Add(1))
			note("changelog-bomb", c, b)
		},
		"changes-names": func() {
			c, b := stream(br, "GET", "/api/v1/nodes/"+names+"/database/changes?limit=1000", nil)
			note("changes-names", c, b)
			c, b = stream(br, "GET", "/api/v1/nodes/"+names+"/database/changes", nil)
			note("changes-names", c, b)
		},
		"admin-ops-names": func() {
			c, b := stream(ad, "GET", "/api/v1/admin/databases/operations?limit=500", nil)
			note("admin-ops-names", c, b)
			c, b = stream(ad, "GET", "/api/v1/admin/databases/"+names, nil)
			note("admin-ops-names", c, b)
		},
	}

	// Setup built and uploaded files in this process: start VmHWM again
	// (clear_refs 5) so it measures the load, not the setup.
	debug.FreeOSMemory()
	if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0); err != nil && runtime.GOOS == "linux" {
		t.Logf("VmHWM includes setup (clear_refs: %v)", err)
	}
	var peakRSS, peakCG, peakAnon, peakWorkers atomic.Int64
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for !stop.Load() {
			if r := vmRSS(); r > peakRSS.Load() {
				peakRSS.Store(r)
			}
			if c := cgroupCurrent(); c > peakCG.Load() {
				peakCG.Store(c)
			}
			if a := cgroupStat("anon"); a > peakAnon.Load() {
				peakAnon.Store(a)
			}
			if w := workersRSS(); w > peakWorkers.Load() {
				peakWorkers.Store(w)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	// DRIVE_SOAK_ONLY (a regexp of kinds) measures cases alone for the table;
	// DRIVE_SOAK_COPIES is the goroutines per kind (default 2).
	if only := os.Getenv("DRIVE_SOAK_ONLY"); only != "" {
		re := regexp.MustCompile(only)
		for k := range work {
			if !re.MatchString(k) {
				delete(work, k)
			}
		}
	}
	copies := envInt("DRIVE_SOAK_COPIES", 2)
	var wg sync.WaitGroup
	for _, f := range work {
		for i := 0; i < copies; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stop.Load() {
					f()
				}
			}()
		}
	}
	// A line a second on stderr: if the container is killed, the last one
	// says how far memory had got.
	for i := 1; i <= secs; i++ {
		time.Sleep(time.Second)
		mu.Lock()
		done := 0
		for _, c := range codes {
			for _, n := range c {
				done += n
			}
		}
		mu.Unlock()
		fmt.Fprintf(os.Stderr, "soak t=%ds requests=%d api_rss=%dMiB api_peak=%dMiB cgroup=%dMiB cgroup_peak=%dMiB\n",
			i, done, vmRSS()>>20, peakRSS.Load()>>20, cgroupCurrent()>>20, peakCG.Load()>>20)
	}
	stop.Store(true)
	wg.Wait()
	<-sampled
	cgPeak := cgroupPeak()
	runtime.GC()
	for _, k := range sortedKeys(codes) {
		t.Logf("%-18s %v %s", k, codes[k], firstRefusal[k])
	}
	t.Logf("API process: peak RSS %d MiB (sampled), VmHWM %d MiB; workers: peak summed RSS %d MiB; container cgroup: peak %d MiB (memory.peak, page cache included), sampled %d MiB, anon peak %d MiB; target %d MiB",
		peakRSS.Load()>>20, vmHWM()>>20, peakWorkers.Load()>>20, cgPeak>>20, peakCG.Load()>>20, peakAnon.Load()>>20, target>>20)
	if len(bad) > 0 {
		t.Errorf("server errors:\n%s", strings.Join(bad, "\n"))
	}
	if peakRSS.Load() > target || vmHWM() > target {
		t.Errorf("the API process went over the target: RSS %d MiB, HWM %d MiB > %d MiB", peakRSS.Load()>>20, vmHWM()>>20, target>>20)
	}
	// Page cache (the cached version files, each write's copy) counts in
	// memory.peak but is given back before an OOM kill, so the bar is the
	// memory that can't be: anon. Run the container with --memory at the
	// target to prove it whole (docs/databases.md, "Memory").
	// Any process in the container the kernel killed for memory (a worker
	// included) is a failure: the budgets must stop work before that.
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.events"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "oom_kill "); ok {
				t.Logf("container OOM kills: %s", v)
				if v != "0" {
					t.Errorf("the kernel killed %s process(es) in the container for memory", v)
				}
			}
		}
	}
	if peakAnon.Load() > target {
		t.Errorf("the container's unreclaimable memory went over the target: anon %d MiB > %d MiB", peakAnon.Load()>>20, target>>20)
	}
	for k := range work {
		if codes[k][200]+codes[k][201] == 0 && k != "query-forever" && k != "each-fanout" && !strings.HasPrefix(k, "query-memory") {
			t.Logf("note: %s never succeeded (all refused): %v", k, codes[k])
		}
	}
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

func ltSchema(tables, cols, nameLen int) []string {
	var out []string
	for k := 0; k < tables; k++ {
		var cs []string
		for i := 0; i < cols; i++ {
			cs = append(cs, `"`+fmt.Sprintf("c%d_", i)+strings.Repeat("<", nameLen)+`"`)
		}
		out = append(out, fmt.Sprintf("CREATE TABLE t%d(%s)", k, strings.Join(cs, ",")), fmt.Sprintf("INSERT INTO t%d DEFAULT VALUES", k))
	}
	return out
}

// hostileFile makes a SQLite file from statements, outside the drive.
func hostileFile(t *testing.T, stmts []string) []byte {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "f.sqlite")
	d, err := sqlitedb.Open(ctx, path, sqlitedb.Manage, sqlitedb.Limits{MaxBytes: 64 << 20, Statement: time.Minute}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range stmts {
		if _, err := d.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%.60s: %v", q, err)
		}
	}
	if err := d.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func procStatus(key string) int64 {
	b, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			return kb << 10
		}
	}
	return 0
}

func vmRSS() int64 { return procStatus("VmRSS") }
func vmHWM() int64 { return procStatus("VmHWM") }

func cgroupFile(name string) int64 {
	b, err := os.ReadFile("/sys/fs/cgroup/" + name)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func cgroupCurrent() int64 { return cgroupFile("memory.current") }

// cgroupStat is one memory.stat counter (anon: memory that can't be
// reclaimed short of killing something; file: page cache, which can).
func cgroupStat(key string) int64 {
	b, _ := os.ReadFile("/sys/fs/cgroup/memory.stat")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+" "); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// workersRSS sums the resident memory of this process's children (the
// SQL workers the API starts).
func workersRSS() int64 {
	self := strconv.Itoa(os.Getpid())
	ents, _ := os.ReadDir("/proc")
	var sum int64
	for _, e := range ents {
		if e.Name()[0] < '0' || e.Name()[0] > '9' {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/status")
		if err != nil {
			continue
		}
		var ppid string
		var rss int64
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PPid:"); ok {
				ppid = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
				rss, _ = strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			}
		}
		if ppid == self {
			sum += rss << 10
		}
	}
	return sum
}
func cgroupPeak() int64 { return cgroupFile("memory.peak") }

func sortedKeys[V any](m map[string]V) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	for i := 1; i < len(ks); i++ {
		for j := i; j > 0 && ks[j] < ks[j-1]; j-- {
			ks[j], ks[j-1] = ks[j-1], ks[j]
		}
	}
	return ks
}

// stream is client.do that never holds the body: the soak measures the
// API's memory, so the client in the same process reads the response in
// 32 KiB pieces and keeps only its first bytes.
func stream(c *client, method, path string, body any) (int, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(c.e.ctx, method, c.e.ts.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf {
		req.Header.Set("X-Drive-Request", "1")
	}
	if c.bear != "" {
		req.Header.Set("Authorization", "Bearer "+c.bear)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 599, []byte(err.Error())
	}
	defer resp.Body.Close()
	head := make([]byte, 300)
	n, _ := io.ReadFull(resp.Body, head)
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, head[:n]
}

// rawMCP speaks MCP's streamable HTTP by hand, so the soak's client does
// not decode results (the SDK's would hold every result in the test
// process, whose memory the soak measures as the API's).
type rawMCP struct {
	e   *env
	tok string
	sid string
	id  atomic.Int64
	hc  *http.Client
}

func newRawMCP(e *env, tok string) *rawMCP {
	e.t.Helper()
	m := &rawMCP{e: e, tok: tok, hc: &http.Client{Transport: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	code, b, h := m.post(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "soak", "version": "1"}}})
	if code != 200 {
		e.t.Fatalf("mcp initialize: %d %s", code, b)
	}
	m.sid = h.Get("Mcp-Session-Id")
	if code, b, _ := m.post(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); code >= 300 {
		e.t.Fatalf("mcp initialized: %d %s", code, b)
	}
	return m
}

func (m *rawMCP) post(msg any) (int, []byte, http.Header) {
	b, _ := json.Marshal(msg)
	req, _ := http.NewRequestWithContext(m.e.ctx, "POST", m.e.ts.URL+"/mcp", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+m.tok)
	if m.sid != "" {
		req.Header.Set("Mcp-Session-Id", m.sid)
	}
	resp, err := m.hc.Do(req)
	if err != nil {
		return 599, []byte(err.Error()), nil
	}
	defer resp.Body.Close()
	head := make([]byte, 300)
	n, _ := io.ReadFull(resp.Body, head)
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, head[:n], resp.Header
}

// call runs a tool; 200 for a result, 400 for a tool error, 500 for an
// internal error (found in the stream without keeping it).
func (m *rawMCP) call(name string, args map[string]any) (int, []byte) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.id.Add(1), "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	req, _ := http.NewRequestWithContext(m.e.ctx, "POST", m.e.ts.URL+"/mcp", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+m.tok)
	req.Header.Set("Mcp-Session-Id", m.sid)
	resp, err := m.hc.Do(req)
	if err != nil {
		return 599, []byte(err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		head, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return resp.StatusCode, head
	}
	f := &finder{words: [][]byte{[]byte(`"isError":true`), []byte(`internal error`)}}
	_, _ = io.Copy(f, resp.Body)
	switch {
	case f.found[1]:
		return 500, f.head
	case f.found[0]:
		return 400, f.head
	}
	return 200, nil
}

// finder notes which words appear in what is written to it, keeping only
// the first bytes and a short overlap between writes.
type finder struct {
	words [][]byte
	found [2]bool
	tail  []byte
	head  []byte
}

func (f *finder) Write(p []byte) (int, error) {
	if len(f.head) < 300 {
		f.head = append(f.head, p[:min(len(p), 300-len(f.head))]...)
	}
	buf := append(append([]byte{}, f.tail...), p[:min(len(p), 64<<10)]...)
	for i, w := range f.words {
		if bytes.Contains(buf, w) {
			f.found[i] = true
		}
	}
	for off := 64 << 10; off < len(p); off += 64 << 10 {
		chunk := p[off-32 : min(len(p), off+64<<10)]
		for i, w := range f.words {
			if bytes.Contains(chunk, w) {
				f.found[i] = true
			}
		}
	}
	f.tail = append(f.tail[:0], p[max(0, len(p)-32):]...)
	return len(p), nil
}
