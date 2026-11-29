package e2e

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestArchiveVersions(t *testing.T) {
	a := newArchiveEnv(t, "Versions")
	e, h := a.e, a.h
	// twoVersions uploads v1, then v2 over it; returns the node id, the v1
	// version id and v1's object key.
	twoVersions := func(name string) (string, string, string) {
		folder := h.mkdir(a.proj, name)
		id := h.upload(folder, "v.bin", "application/octet-stream", randomBytes(200<<10))["id"].(string)
		key := e.objectKey(id)
		h.uploadOver(folder, "v.bin", "application/octet-stream", randomBytes(200<<10))
		vs := list(h.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if len(vs) != 2 {
			t.Fatalf("versions: %v", vs)
		}
		return id, vs[1]["id"].(string), key
	}
	count := func(id string) int {
		return len(list(h.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"]))
	}
	archiveOf := func(m map[string]any) map[string]any { a, _ := m["archive"].(map[string]any); return a }

	t.Run("restore_version_blocked", func(t *testing.T) {
		id, v1, key := twoVersions("blocked")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled)
			VALUES ($1, 'deep', 'manual', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true)`, key)
		h.errOf(409, "archived", "POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
		if n := count(id); n != 2 {
			t.Fatalf("versions after refusal: %d", n)
		}
	})
	t.Run("restore_version_after_restore", func(t *testing.T) {
		id, v1, key := twoVersions("restored")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled, restore_status, restore_expires_at)
			VALUES ($1, 'deep', 'manual', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true, 'ready', now() + interval '1 day')`, key)
		h.ok("POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
		if n := count(id); n != 3 {
			t.Fatalf("versions: %d", n)
		}
		var rows int
		if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM object_tiers WHERE object_key = $1`, key).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("object_tiers rows: %d %v", rows, err)
		}
		n := h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
		if archiveOf(n) != nil {
			t.Fatalf("node archive: %v", n["archive"])
		}
	})
	t.Run("restore_version_after_restore_off", func(t *testing.T) {
		// Switched back to off, the drive cannot move the object back to
		// Standard: it refuses and keeps the row (forgetting it would hand out
		// links to an object that is really in deep archive).
		id, v1, key := twoVersions("restored off")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled, restore_status, restore_expires_at)
			VALUES ($1, 'deep', 'manual', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true, 'ready', now() + interval '1 day')`, key)
		e.archiveOff(t)
		h.errOf(501, "not_configured", "POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
		if n := count(id); n != 2 {
			t.Fatalf("versions after refusal: %d", n)
		}
		var tier, status string
		if err := e.pool.QueryRow(e.ctx, `SELECT tier, restore_status FROM object_tiers WHERE object_key = $1`, key).Scan(&tier, &status); err != nil || tier != "deep" || status != "ready" {
			t.Fatalf("row after refusal: %q %q %v", tier, status, err)
		}
	})
	t.Run("restore_version_archive_tier", func(t *testing.T) {
		id, v1, key := twoVersions("archivetier")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled)
			VALUES ($1, 'archive', 'manual', now() - interval '1 hour', 'GLACIER_IR', now(), true)`, key)
		h.ok("POST", "/api/v1/nodes/"+id+"/versions/"+v1+"/restore", nil)
		n := h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any)
		if ar := archiveOf(n); ar == nil || ar["tier"] != "archive" {
			t.Fatalf("node archive: %v", n["archive"])
		}
	})
	t.Run("restore_version_refused_keeps_tier", func(t *testing.T) {
		folder := h.mkdir(a.proj, "managed")
		ci := h.withToken(h.tokenFor("archive CI", nil))
		data := randomBytes(200 << 10)
		id := ci.uploadWith(folder, "m.bin", data, map[string]any{"managed": true}, "")["id"].(string)
		key := e.objectKey(id)
		ci.uploadWith(folder, "m.bin", randomBytes(200<<10), map[string]any{"managed": true, "conflict": "new_version"}, "")
		vs := list(ci.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, set_at, confirmed_class, confirmed_at, settled, restore_status, restore_expires_at)
			VALUES ($1, 'deep', 'manual', now() - interval '1 hour', 'DEEP_ARCHIVE', now(), true, 'ready', now() + interval '1 day')`, key)
		h.refusedManaged("POST", "/api/v1/nodes/"+id+"/versions/"+vs[1]["id"].(string)+"/restore", nil)
		var tier string
		if err := e.pool.QueryRow(e.ctx, `SELECT tier FROM object_tiers WHERE object_key = $1`, key).Scan(&tier); err != nil || tier != "deep" {
			t.Fatalf("tier row after a refused restore: %q %v", tier, err)
		}
	})
	t.Run("history", func(t *testing.T) {
		id, _, key := twoVersions("history")
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at) VALUES ($1, 'archive', 'policy', 'GLACIER_IR', now())`, key)
		vs := list(h.ok("GET", "/api/v1/nodes/"+id+"/versions", nil)["items"])
		if archiveOf(vs[0]) != nil || archiveOf(vs[1]) == nil || archiveOf(vs[1])["tier"] != "archive" {
			t.Fatalf("history: %v", vs)
		}
	})
}

func TestArchiveStorageReport(t *testing.T) {
	a := newArchiveEnv(t, "Storage")
	e, h := a.e, a.h
	const sizeArch, sizeDeep, sizeStd, sizePair, sizeStray = 1000, 2000, 4000, 3000, 10
	mark := func(id, tier string) {
		class := map[string]string{"archive": "GLACIER_IR", "deep": "DEEP_ARCHIVE"}[tier]
		e.exec(`INSERT INTO object_tiers (object_key, tier, reason, confirmed_class, confirmed_at) VALUES ($1, $2, 'policy', $3, now())`, e.objectKey(id), tier, class)
	}
	mark(a.file(a.proj, sizeArch), "archive")
	mark(a.file(a.proj, sizeDeep), "deep")
	a.file(a.proj, sizeStd)
	// A restored-version pair shares one key (standard).
	pair := a.file(a.proj, sizePair)
	h.uploadOver(a.proj, "other.bin", "application/octet-stream", randomBytes(sizeStray)) // unrelated new file
	vs := list(h.ok("GET", "/api/v1/nodes/"+pair+"/versions", nil)["items"])
	if len(vs) != 1 {
		t.Fatalf("pair versions: %v", vs)
	}
	// Second upload of the pair's file to make v2, then restore v1 (v3 shares v1's key).
	n := h.ok("GET", "/api/v1/nodes/"+pair, nil)["node"].(map[string]any)
	h.uploadOver(a.proj, n["name"].(string), "application/octet-stream", randomBytes(sizePair))
	vs = list(h.ok("GET", "/api/v1/nodes/"+pair+"/versions", nil)["items"])
	h.ok("POST", "/api/v1/nodes/"+pair+"/versions/"+vs[1]["id"].(string)+"/restore", nil)

	rep := h.ok("GET", "/api/v1/admin/storage", nil)
	tot := rep["totals"].(map[string]any)
	tiers, _ := tot["tiers"].(map[string]any)
	if tiers == nil {
		t.Fatalf("no tiers: %v", tot)
	}
	arch, deep, std := tiers["archive_bytes"].(float64), tiers["deep_bytes"].(float64), tiers["standard_bytes"].(float64)
	// stored: the four files, the stray one and the pair's second object; the
	// restored third version shares the first one's key and counts once.
	stored := float64(sizeArch + sizeDeep + sizeStd + 2*sizePair + sizeStray)
	if arch != sizeArch || deep != sizeDeep || std != stored-sizeArch-sizeDeep || tot["versions_bytes"].(float64) != stored {
		t.Fatalf("tiers %v, totals %v", tiers, tot)
	}

	e.archiveOff(t)
	tot = h.ok("GET", "/api/v1/admin/storage", nil)["totals"].(map[string]any)
	if _, has := tot["tiers"]; has {
		t.Fatalf("tiers with the mode off: %v", tot)
	}
}

func TestArchiveMCP(t *testing.T) {
	a := newArchiveEnv(t, "MCP")
	e, h := a.e, a.h
	deepID, stdID := a.big(a.proj), a.big(a.proj)
	e.deep(deepID)
	tok := h.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "agent"})["token"].(string)
	httpc := &http.Client{Transport: &bearer{tok: tok, rt: &http.Transport{TLSClientConfig: e.tlsCfg}}}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(e.ctx,
		&mcp.StreamableClientTransport{Endpoint: e.ts.URL + "/mcp", HTTPClient: httpc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	get := func(id string) map[string]any {
		out, err := sess.CallTool(e.ctx, &mcp.CallToolParams{Name: "get_item", Arguments: map[string]any{"id": id}})
		if err != nil || out.IsError {
			t.Fatalf("get_item: %v %v", err, out)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &m)
		return m["item"].(map[string]any)
	}
	ar, _ := get(deepID)["archive"].(map[string]any)
	if ar == nil || ar["tier"] != "deep" || ar["state"] == nil {
		t.Fatalf("deep item: %v", ar)
	}
	if got := get(stdID)["archive"]; got != nil {
		t.Fatalf("standard item has archive: %v", got)
	}
	// No MCP tool reads original bytes (read_text serves extracted text), so
	// ErrArchived cannot be reached here; the state shown on get_item is what
	// an agent sees of a deep file.
}
