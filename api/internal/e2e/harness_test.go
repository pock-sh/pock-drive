// Package e2e drives the real HTTP API against local Postgres and RustFS
// (scripts/dev-services.sh). Each run gets a throwaway database; objects go
// to the drive-test bucket under fresh ids.
package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// unavailable skips locally but fails in CI (DRIVE_TEST_REQUIRE=1, or any
// CI runner: CI or GITHUB_ACTIONS set), where a missing service means the
// pipeline is broken, not that nobody started it. DRIVE_TEST_REQUIRE=0
// opts a CI-like shell back into skipping.
func unavailable(t *testing.T, format string, args ...any) {
	t.Helper()
	if requireServices() {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

func requireServices() bool {
	switch os.Getenv("DRIVE_TEST_REQUIRE") {
	case "0", "false":
		return false
	case "":
		return os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != ""
	}
	return true
}

type env struct {
	t      *testing.T
	ctx    context.Context
	ts     *httptest.Server
	srv    *httpapi.Server
	svc    *core.Service
	pool   *db.Pool
	runner *core.JobRunner
	// tiering is the emulated archive storage; tests set its durations.
	tiering *blob.Emulated
	tlsCfg  *tls.Config
	// logs is where the service's log goes (discarded unless captured).
	logs *logTap
}

// logTap is the service's log writer: io.Discard (or stderr with
// DRIVE_TEST_LOG and -v), plus a buffer while a test captures it.
type logTap struct {
	mu  sync.Mutex
	out io.Writer
	buf *bytes.Buffer
}

func (l *logTap) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf != nil {
		l.buf.Write(p)
	}
	return l.out.Write(p)
}

// captureLog records the service's log lines until the test ends; the
// returned func reads what was logged so far.
func (e *env) captureLog(t *testing.T) func() string {
	e.logs.mu.Lock()
	e.logs.buf = &bytes.Buffer{}
	e.logs.mu.Unlock()
	t.Cleanup(func() { e.logs.mu.Lock(); e.logs.buf = nil; e.logs.mu.Unlock() })
	return func() string {
		e.logs.mu.Lock()
		defer e.logs.mu.Unlock()
		return e.logs.buf.String()
	}
}

// setup builds the whole API the way main does, on a fresh database.
// embedURL may be "" (keyword search only).
func setup(t *testing.T, embedURL string) *env {
	t.Helper()
	return setupPeople(t, embedURL, "testdata/access-fixture.json")
}

// setupPeople is setup with another access fixture (the people who may
// sign in through the dev login).
func setupPeople(t *testing.T, embedURL, fixture string) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	adminURL := getenv("DRIVE_TEST_DATABASE_URL", "postgres://drive:drive-local@127.0.0.1:51045/drive?sslmode=disable")
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		unavailable(t, "local Postgres not reachable (run scripts/dev-services.sh up): %v", err)
	}
	name := "drive_test_" + randHex(6)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), adminURL)
		if err == nil {
			_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			c.Close(context.Background())
		}
	})
	admin.Close(ctx)
	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	if n := os.Getenv("DRIVE_TEST_POOL_MAX_CONNS"); n != "" {
		q := u.Query()
		q.Set("pool_max_conns", n)
		u.RawQuery = q.Encode()
	}
	pool, err := db.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(cancel) // runs before pool.Close: stops the hub's LISTEN conn
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}

	store, err := blob.New(ctx, blob.Options{Endpoint: getenv("DRIVE_TEST_S3_ENDPOINT", "https://drive-s3.pock.test"), Region: "us-east-1",
		Bucket: "drive-test", AccessKey: "drive-local", SecretKey: "drive-local-secret-change-me", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}

	// TLS so Secure cookies flow; trust both the test cert and the system
	// store (gerry's local CA, for presigned RustFS URLs).
	e := &env{t: t, ctx: ctx, pool: pool}
	m := metrics.New()
	e.logs = &logTap{out: io.Discard}
	if testing.Verbose() && os.Getenv("DRIVE_TEST_LOG") != "" {
		e.logs.out = os.Stderr
	}
	log := slog.New(slog.NewTextHandler(e.logs, nil))
	svc := &core.Service{DB: pool, Blob: store, Embed: embed.New(embedURL, "test-key", "test"), Log: log,
		Secret: []byte(randHex(32)), URLTTL: 5 * time.Minute, Hooks: core.Hooks{OnEvent: m.OnEvent}, ArchiveMode: "emulated"}
	e.tiering = &blob.Emulated{}
	svc.Tiering = e.tiering
	e.ts = httptest.NewUnstartedServer(nil)
	e.ts.StartTLS()
	t.Cleanup(e.ts.Close)
	svc.PublicURL = e.ts.URL
	if err := store.EnsureBucket(ctx, []string{e.ts.URL}); err != nil {
		unavailable(t, "local RustFS not reachable through gerry: %v", err)
	}
	if _, err := svc.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	dev, err := auth.LoadDev(pool, fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := dev.Seed(ctx, svc); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Env: "local", PublicURL: e.ts.URL, AuthMode: "dev", ServeWeb: true, StaffDomains: []string{"pock.example"},
		SessionLifetime: time.Hour, SignedURLTTL: 5 * time.Minute, PublicRatePerMin: 1000, Archive: "emulated"}
	srv := &httpapi.Server{S: svc, Cfg: cfg, Log: log, Metrics: m, Hub: httpapi.NewHub(svc, log),
		Dev: dev, Decider: dev, Granter: dev, Webhooks: core.WebhookPolicy{AllowHTTP: true, AllowLoopback: true}}
	srv.MCP = mcpserver.Handler(svc, srv.VerifyToken)
	go srv.Hub.Run(ctx)
	e.ts.Config.Handler = srv.Router()
	e.srv, e.svc = srv, svc
	e.runner = &core.JobRunner{S: svc, Webhooks: srv.Webhooks, Worker: "test"}

	roots, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(e.ts.Certificate())
	e.tlsCfg = &tls.Config{RootCAs: roots}
	return e
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- clients ----

type client struct {
	e    *env
	http *http.Client
	user map[string]any
	csrf bool   // send X-Drive-Request (the SPA always does)
	bear string // bearer token instead of the cookie
}

func (e *env) anon() *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, csrf: true, http: &http.Client{Jar: jar, Transport: &http.Transport{TLSClientConfig: e.tlsCfg},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// as signs in through the dev login as the fixture person with this email.
func (e *env) as(email string) *client {
	e.t.Helper()
	c := e.anon()
	users := c.ok("GET", "/api/v1/dev/users", nil)
	for _, u := range list(users["items"]) {
		if u["email"] == email {
			c.user = c.ok("POST", "/api/v1/dev/login", map[string]any{"user_id": u["id"]})["user"].(map[string]any)
			return c
		}
	}
	e.t.Fatalf("no dev user %s", email)
	return nil
}

func (c *client) withToken(tok string) *client {
	return &client{e: c.e, http: c.e.anon().http, bear: tok}
}

func (c *client) do(method, path string, body any) (int, []byte, http.Header) {
	c.e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	target := path
	if strings.HasPrefix(path, "/") {
		target = c.e.ts.URL + path
	}
	req, _ := http.NewRequestWithContext(c.e.ctx, method, target, rd)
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
		c.e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

// expect asserts the status and decodes a JSON object body (if any).
func (c *client) expect(want int, method, path string, body any) map[string]any {
	c.e.t.Helper()
	code, b, _ := c.do(method, path, body)
	if code != want {
		c.e.t.Fatalf("%s %s: got %d, want %d: %s", method, path, code, want, b)
	}
	out := map[string]any{}
	if len(b) > 0 && b[0] == '{' {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func (c *client) ok(method, path string, body any) map[string]any {
	c.e.t.Helper()
	code, b, _ := c.do(method, path, body)
	if code < 200 || code > 299 {
		c.e.t.Fatalf("%s %s: got %d: %s", method, path, code, b)
	}
	out := map[string]any{}
	if len(b) > 0 && b[0] == '{' {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func list(v any) []map[string]any {
	xs, _ := v.([]any)
	out := make([]map[string]any, 0, len(xs))
	for _, x := range xs {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func names(page map[string]any) []string {
	var out []string
	for _, n := range list(page["items"]) {
		out = append(out, n["name"].(string))
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func (c *client) root() string {
	return c.ok("GET", "/api/v1/me", nil)["root_id"].(string)
}

func (c *client) mkdir(parent, name string) string {
	c.e.t.Helper()
	return c.expect(201, "POST", "/api/v1/nodes/"+parent+"/folders", map[string]any{"name": name})["id"].(string)
}

// upload runs the full browser flow: ticket, PUT(s) straight to S3, complete.
func (c *client) upload(parent, name, mime string, data []byte) map[string]any {
	c.e.t.Helper()
	t := c.expect(201, "POST", "/api/v1/uploads", map[string]any{"parent_id": parent, "name": name, "size": len(data), "mime": mime})
	parts := putParts(c.e.t, t, data)
	return c.ok("POST", "/api/v1/uploads/"+t["upload_id"].(string)+"/complete", map[string]any{"parts": parts})
}

// storagePut PUTs body to a signed storage URL the way the web client does
// (web/src/lib/upload.ts): no HTTP answer at all (a connection error) is
// retried a bounded number of times, with a fresh connection and the whole
// body again; any HTTP answer, a 4xx included, is returned as it is, never
// retried. attempts says how many requests it took.
//
// Why: storage answers a part PUT to a multipart upload that no longer
// exists with 404 as soon as it has read the headers, then closes the
// connection without reading the body. A client still writing a 16 MiB part
// can then see the write fail ("broken pipe", "use of closed network
// connection") instead of the 404 that was sent; Go's transport reports the
// write error. A browser reports the same as a network error (status 0),
// which the web client retries. Other transient connection errors under load
// (a reused connection the server had closed) are the same case.
func storagePut(t *testing.T, u string, body []byte, headers map[string]any) (code int, h http.Header, b []byte, attempts int) {
	t.Helper()
	const maxAttempts = 12
	var last error
	for attempts = 1; attempts <= maxAttempts; attempts++ {
		if attempts > 1 {
			time.Sleep(time.Duration(attempts-1) * 25 * time.Millisecond)
		}
		req, err := http.NewRequest("PUT", u, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("PUT to S3: %v", err)
		}
		for k, v := range headers {
			req.Header.Set(k, v.(string))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Logf("PUT to S3: attempt %d had no answer, retrying: %v", attempts, err)
			last = err
			continue
		}
		b, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, resp.Header, b, attempts
	}
	t.Fatalf("PUT to S3: no answer in %d attempts: %v", maxAttempts, last)
	return 0, nil, nil, maxAttempts
}

// storagePutExpect PUTs body with "Expect: 100-continue" and waits for
// storage's word before sending any of it. A part PUT that storage refuses
// on its headers alone (404 NoSuchUpload: the upload was completed or
// aborted) is then answered before the body is sent, so the answer is
// always read. Without it the body races storage closing the connection:
// the client is still writing megabytes when the 404 arrives and Go
// reports the broken pipe instead, every retry alike.
func storagePutExpect(t *testing.T, u string, body []byte) (code int, b []byte) {
	t.Helper()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ExpectContinueTimeout = time.Minute // never send the body on a guess
	defer tr.CloseIdleConnections()
	req, err := http.NewRequest("PUT", u, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("PUT to S3: %v", err)
	}
	req.Header.Set("Expect", "100-continue")
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatalf("PUT to S3 (Expect: 100-continue): %v", err)
	}
	defer resp.Body.Close()
	b, _ = io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func putParts(t *testing.T, ticket map[string]any, data []byte) []map[string]any {
	t.Helper()
	put := func(u string, body []byte, headers map[string]any) string {
		code, h, b, attempts := storagePut(t, u, body, headers)
		if code == http.StatusPreconditionFailed && attempts > 1 && headers["If-None-Match"] == "*" {
			// A single PUT whose answer was lost landed after all: the
			// retry finds the object there. The web client goes straight
			// to complete, which checks the object and its length.
			return ""
		}
		if code != 200 {
			t.Fatalf("PUT to S3: %d %s", code, b)
		}
		return h.Get("ETag")
	}
	if ticket["method"] == "single" {
		h, _ := ticket["headers"].(map[string]any)
		put(ticket["url"].(string), data, h)
		return nil
	}
	size := int(ticket["part_size"].(float64))
	var parts []map[string]any
	for _, p := range list(ticket["parts"]) {
		n := int(p["number"].(float64))
		end := min(n*size, len(data))
		etag := put(p["url"].(string), data[(n-1)*size:end], nil)
		parts = append(parts, map[string]any{"number": n, "etag": etag})
	}
	return parts
}

// fetch follows a 302 to a signed URL and returns the bytes.
func (c *client) fetch(path string) []byte {
	c.e.t.Helper()
	code, b, h := c.do("GET", path, nil)
	if code != http.StatusFound {
		c.e.t.Fatalf("GET %s: got %d, want 302: %s", path, code, b)
	}
	resp, err := http.Get(h.Get("Location"))
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		c.e.t.Fatalf("signed GET: %d %s", resp.StatusCode, body)
	}
	return body
}

// archiveOff turns the archive mode off for one test, the way main does it:
// no storage tiering at all (Service.Tiering is nil).
func (e *env) archiveOff(t *testing.T) {
	t.Helper()
	tiering := e.svc.Tiering
	e.svc.ArchiveMode, e.svc.Tiering = "off", nil
	e.srv.Cfg.Archive = "off"
	t.Cleanup(func() { e.svc.ArchiveMode, e.svc.Tiering = "emulated", tiering; e.srv.Cfg.Archive = "emulated" })
}

// siteArchiveDays sets the two site defaults directly, so a test does not
// depend on what the migration installs.
func (e *env) siteArchiveDays(archive, deep int) {
	e.t.Helper()
	e.exec(`INSERT INTO settings (key, value) VALUES ('archive_after_days', to_jsonb($1::int)), ('deep_archive_after_days', to_jsonb($2::int))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, archive, deep)
}

func (c *client) raw(method, path string, body []byte, h map[string]string) (int, []byte, http.Header) {
	c.e.t.Helper()
	req, _ := http.NewRequestWithContext(c.e.ctx, method, c.e.ts.URL+path, bytes.NewReader(body))
	req.Header.Set("X-Drive-Request", "1")
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func share(c *client, node, principalType string, principalID any, role string) {
	c.e.t.Helper()
	c.ok("POST", "/api/v1/nodes/"+node+"/grants", map[string]any{"principal_type": principalType, "principal_id": principalID, "role": role})
}

func errCode(b []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(b, &e)
	return e.Error
}
