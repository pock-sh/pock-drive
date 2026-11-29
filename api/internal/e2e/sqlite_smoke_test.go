package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/pock-sh/pock-drive/api/internal/mcpserver"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
	"github.com/pock-sh/pock-drive/api/migrations"
)

func TestSQLiteDiskLocalAuthEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	pool, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(tmp, "pock-drive.db"))
	if err != nil {
		t.Fatalf("db.Open sqlite: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("db.Migrate sqlite: %v", err)
	}

	secret := []byte("0123456789abcdef0123456789abcdef")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var srv *httpapi.Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.Router().ServeHTTP(w, r)
	}))
	defer ts.Close()

	store, err := blob.NewDisk(blob.DiskOptions{
		Dir:       filepath.Join(tmp, "blobs"),
		PublicURL: ts.URL,
		Secret:    secret,
	})
	if err != nil {
		t.Fatalf("blob.NewDisk: %v", err)
	}

	svc := &core.Service{
		DB:        pool,
		Blob:      store,
		Embed:     embed.New("", "", ""),
		Log:       log,
		PublicURL: ts.URL,
		Secret:    secret,
		URLTTL:    5 * time.Minute,
	}
	if _, err := svc.EnsureRoot(ctx); err != nil {
		t.Fatalf("EnsureRoot: %v", err)
	}

	hash, err := auth.HashPassword("super-secret-admin-pw")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if _, err := svc.UpsertLocalUser(ctx, "harrison", "harrison@pock.local", "Harrison", "admin", hash); err != nil {
		t.Fatalf("UpsertLocalUser: %v", err)
	}

	loc := auth.NewLocal(pool)
	srv = &httpapi.Server{
		S: svc,
		Cfg: config.Config{
			Env:              "local",
			PublicURL:        ts.URL,
			BrandName:        "Pock Drive",
			MCPName:          "pock-drive",
			DAVRealm:         "Pock Drive",
			AuthMode:         "local",
			SessionLifetime:  24 * time.Hour,
			SignedURLTTL:     5 * time.Minute,
			PublicRatePerMin: 120,
		},
		Log:     log,
		Metrics: metrics.New(),
		Decider: loc,
		Granter: loc,
		Hub:     httpapi.NewHub(svc, log),
	}
	srv.MCP = mcpserver.Handler(svc, srv.VerifyToken, mcpserver.Options{Name: "pock-drive", Title: "Pock Drive"})

	router := srv.Router()
	ts.Config.Handler = router

	jar, _ := cookiejar.New(nil)
	hc := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	doJSON := func(method, path string, body any) (int, map[string]any, http.Header) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Drive-Request", "1")
		if false {
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if resp.StatusCode >= 500 {
			t.Fatalf("%s %s -> %d: %s", method, path, resp.StatusCode, string(raw))
		}
		return resp.StatusCode, m, resp.Header
	}

	// 1. Config exposes Pock Drive white-label brand & local auth
	code, cfg, _ := doJSON("GET", "/api/v1/config", nil)
	if code != 200 || cfg["auth_mode"] != "local" {
		t.Fatalf("config: %d %v", code, cfg)
	}
	brand := cfg["brand"].(map[string]any)
	if brand["name"] != "Pock Drive" || brand["mcp_name"] != "pock-drive" {
		t.Fatalf("brand: %v", brand)
	}

	// 2. Wrong password fails with 401
	code, _, _ = doJSON("POST", "/auth/login", map[string]any{"identifier": "harrison", "password": "wrong-password"})
	if code != 401 {
		t.Fatalf("expected 401 for wrong password, got %d", code)
	}

	// 3. Valid username + password login succeeds
	code, _, _ = doJSON("POST", "/auth/login", map[string]any{"identifier": "harrison", "password": "super-secret-admin-pw"})
	if code != 200 {
		t.Fatalf("expected 200 for login, got %d", code)
	}

	// 4. GET /api/v1/me returns admin + root_id
	code, me, _ := doJSON("GET", "/api/v1/me", nil)
	if code != 200 {
		t.Fatalf("me: %d %v", code, me)
	}
	rootID := me["root_id"].(string)
	user := me["user"].(map[string]any)
	if user["username"] != "harrison" || user["base_role"] != "admin" {
		t.Fatalf("me user: %v", user)
	}

	// 5. Create folder
	code, folder, _ := doJSON("POST", "/api/v1/nodes/"+rootID+"/folders", map[string]any{"name": "Projects"})
	if code != 201 {
		t.Fatalf("create folder: %d %v", code, folder)
	}
	folderID := folder["id"].(string)

	// 6. Upload file via DiskStore signed URL
	content := []byte("hello from pock-drive on sqlite + disk!")
	code, up, _ := doJSON("POST", "/api/v1/uploads", map[string]any{
		"parent_id": folderID,
		"name":      "readme.txt",
		"size":      len(content),
		"mime":      "text/plain",
	})
	if code != 201 {
		t.Fatalf("start upload: %d %v", code, up)
	}
	putURL := up["url"].(string)
	putReq, _ := http.NewRequest(http.MethodPut, putURL, bytes.NewReader(content))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != 200 {
		t.Fatalf("PUT blob: %v %v", putResp, err)
	}
	_ = putResp.Body.Close()

	code, fileNode, _ := doJSON("POST", "/api/v1/uploads/"+up["upload_id"].(string)+"/complete", map[string]any{})
	if code != 200 && code != 201 {
		t.Fatalf("complete upload: %d %v", code, fileNode)
	}
	fileID := fileNode["id"].(string)

	// 7. List folder children
	code, children, _ := doJSON("GET", "/api/v1/nodes/"+folderID+"/children", nil)
	if code != 200 {
		t.Fatalf("children: %d %v", code, children)
	}
	items := children["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "readme.txt" {
		t.Fatalf("children items: %v", items)
	}

	// 8. Download via redirect + Range request
	code, _, hd := doJSON("GET", "/api/v1/nodes/"+fileID+"/content", nil)
	if code != 302 {
		t.Fatalf("download redirect: %d", code)
	}
	dlReq, _ := http.NewRequest(http.MethodGet, hd.Get("Location"), nil)
	dlReq.Header.Set("Range", "bytes=0-4")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil || dlResp.StatusCode != 206 {
		t.Fatalf("range download: %v %v", dlResp, err)
	}
	part, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if string(part) != "hello" {
		t.Fatalf("range bytes: %q", part)
	}

	// 9. Public share link
	code, link, _ := doJSON("POST", "/api/v1/nodes/"+fileID+"/links", map[string]any{"mode": "download"})
	if code != 201 {
		t.Fatalf("create link: %d %v", code, link)
	}
	urlStr, _ := link["url"].(string)
	_, tok, ok := strings.Cut(urlStr, "/s/")
	if !ok || tok == "" {
		t.Fatalf("unexpected link url: %v", link)
	}
	code, pub, _ := doJSON("GET", "/api/public/links/"+tok, nil)
	if code != 200 || pub["node"].(map[string]any)["name"] != "readme.txt" {
		t.Fatalf("public link: %d %v", code, pub)
	}

	// 10. Tags & Pins
	code, tagRes, _ := doJSON("POST", "/api/v1/nodes/"+fileID+"/tags", map[string]any{"add": []string{"project:alpha", "important"}})
	if code != 200 && code != 201 && code != 204 {
		t.Fatalf("tag node: %d %v", code, tagRes)
	}
	code, tagsList, _ := doJSON("GET", "/api/v1/nodes/"+fileID+"/tags", nil)
	if code != 200 {
		t.Fatalf("get node tags: %d %v", code, tagsList)
	}
	code, pinRes, _ := doJSON("PUT", "/api/v1/pins/"+folderID, nil)
	if code != 200 && code != 204 {
		t.Fatalf("pin folder: %d %v", code, pinRes)
	}
	code, pinsRes, _ := doJSON("GET", "/api/v1/pins", nil)
	if code != 200 {
		t.Fatalf("list pins: %d %v", code, pinsRes)
	}

	// 11. Search
	code, searchRes, _ := doJSON("GET", "/api/v1/search?q=readme", nil)
	if code != 200 {
		t.Fatalf("search: %d %v", code, searchRes)
	}
	if items, _ := searchRes["items"].([]any); len(items) == 0 {
		t.Fatalf("search returned no items: %v", searchRes)
	}

	// 12. Trash & Restore
	code, delRes, _ := doJSON("DELETE", "/api/v1/nodes/"+fileID, nil)
	if code != 200 && code != 204 {
		t.Fatalf("trash file: %d %v", code, delRes)
	}
	code, restRes, _ := doJSON("POST", "/api/v1/nodes/"+fileID+"/restore", nil)
	if code != 200 {
		t.Fatalf("restore file: %d %v", code, restRes)
	}

	// 13. API token + WebDAV PROPFIND + MCP initialize
	code, tokRes, _ := doJSON("POST", "/api/v1/tokens", map[string]any{"name": "cli-test"})
	if code != 201 {
		t.Fatalf("create token: %d %v", code, tokRes)
	}
	apiToken, _ := tokRes["token"].(string)
	if apiToken == "" {
		t.Fatalf("empty api token: %v", tokRes)
	}
	davReq, _ := http.NewRequest("PROPFIND", ts.URL+"/dav/", nil)
	davReq.SetBasicAuth("token", apiToken)
	davReq.Header.Set("Depth", "1")
	davResp, err := http.DefaultClient.Do(davReq)
	if err != nil || davResp.StatusCode != 207 {
		t.Fatalf("webdav propfind: %v %v", davResp, err)
	}
	_ = davResp.Body.Close()

	mcpBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	mcpReq, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(mcpBody))
	mcpReq.Header.Set("Authorization", "Bearer "+apiToken)
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Accept", "application/json, text/event-stream")
	mcpResp, err := http.DefaultClient.Do(mcpReq)
	if err != nil || mcpResp.StatusCode != 200 {
		t.Fatalf("mcp initialize: %v %v", mcpResp, err)
	}
	_ = mcpResp.Body.Close()

	// 14. Create second local user via admin API, change own password, login as invited user
	code, invited, _ := doJSON("POST", "/api/v1/admin/invites", map[string]any{
		"username":  "alex",
		"email":     "alex@pock.local",
		"name":      "Alex",
		"password":  "alex-initial-pw",
		"base_role": "member",
	})
	if code != 201 || invited["username"] != "alex" {
		t.Fatalf("admin invite: %d %v", code, invited)
	}
	code, _, _ = doJSON("POST", "/api/v1/me/password", map[string]any{
		"current_password": "super-secret-admin-pw",
		"new_password":     "new-super-secret-pw",
	})
	if code != 204 {
		t.Fatalf("change password: %d", code)
	}

	jar2, _ := cookiejar.New(nil)
	client2 := &http.Client{Jar: jar2}
	loginReq, _ := http.NewRequest("POST", ts.URL+"/auth/login", strings.NewReader(`{"username":"alex","password":"alex-initial-pw"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := client2.Do(loginReq)
	if err != nil || loginResp.StatusCode != 200 {
		t.Fatalf("alex login: %v %v", loginResp, err)
	}
	_ = loginResp.Body.Close()
}
