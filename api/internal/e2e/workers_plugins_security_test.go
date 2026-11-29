package e2e

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// workerClient turns the worker token on and answers a client that sends it.
func (e *env) workerClient() *client {
	tok := "worker-" + randHex(16)
	e.srv.Cfg.WorkerToken = tok
	return e.anon().withToken(tok)
}

// pluginFixture: the built-in media downloader bound to /Downloads, which
// Carl may add to (editor) and Ben may only read (viewer); the contractor
// has no access. Worker w1 can run the plugin's jobs.
type pluginFixture struct {
	*env
	h, carl, ben, casey *client
	worker              *client
	folder              string
}

func newPluginFixture(t *testing.T) *pluginFixture {
	e := setup(t, "")
	f := &pluginFixture{env: e, h: e.as(admin), carl: e.as(member), ben: e.as(member2), casey: e.as(contractor)}
	f.folder = f.h.mkdir(f.h.root(), "Downloads")
	f.h.ok("PATCH", "/api/v1/nodes/"+f.folder, map[string]any{"restricted": true}) // only the grants below give access
	share(f.h, f.folder, "user", f.carl.user["id"], "editor")
	share(f.h, f.folder, "user", f.ben.user["id"], "viewer")
	f.h.expect(201, "POST", "/api/v1/plugins/bindings", map[string]any{"id": "dl", "plugin_id": "pock.media-downloader",
		"scope_path": "/Downloads", "config": map[string]any{"cookies_file": "/srv/secret/cookies.txt", "max_height": 720}})
	f.worker = e.workerClient()
	f.worker.ok("POST", "/api/worker/v1/register", map[string]any{"id": "worker-w1", "capabilities": []string{"psychoscript.v1", "media.download"}})
	return f
}

// start runs the download action as c and claims its job as w1.
func (f *pluginFixture) start(c *client) (run, job map[string]any) {
	f.t.Helper()
	run = c.expect(202, "POST", "/api/v1/plugins/dl/actions/download", map[string]any{"url": "https://example.com/clip"})
	job = f.worker.expect(200, "POST", "/api/worker/v1/claim", map[string]any{"worker_id": "worker-w1", "wait_seconds": 2})
	if job["job_id"] != run["worker_job_id"] {
		f.t.Fatalf("claimed %v, the run's job is %v", job["job_id"], run["worker_job_id"])
	}
	return run, job
}

// put writes body to a plugin upload URL (full or path) as the worker does.
func (f *pluginFixture) put(u string, body []byte) (int, []byte) {
	f.t.Helper()
	code, b, _ := f.anon().raw("PUT", strings.TrimPrefix(u, f.ts.URL), body, map[string]string{"X-Pock-Filename": "clip.mp4", "Content-Type": "video/mp4"})
	return code, b
}

// A plugin's upload URL is bound to its run and to the person who started
// it, expires, works once, and only while the run is unfinished. It used to
// be an HMAC of the run id alone: valid for ever, any number of times.
func TestPluginUploadURLIsSingleUseAndSavesAsTheRunner(t *testing.T) {
	f := newPluginFixture(t)
	run, job := f.start(f.carl)
	runID, out := run["id"].(string), job["output_url"].(string)

	mac := hmac.New(sha256.New, f.svc.Secret)
	mac.Write([]byte("plugin-upload:" + runID))
	if code, b := f.put("/api/worker/v1/plugin-uploads/"+runID+"?token="+hex.EncodeToString(mac.Sum(nil)), []byte("x")); code != 401 {
		t.Fatalf("the old run-only token: %d %s", code, b)
	}
	u, _ := url.Parse(out)
	exp, sig, _ := strings.Cut(u.Query().Get("token"), ".")
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || n <= time.Now().Unix() || n > time.Now().Add(24*time.Hour).Unix() {
		t.Fatalf("token expiry %q", exp)
	}
	if code, b := f.put(u.Path+"?token="+strconv.FormatInt(n+86400, 10)+"."+sig, []byte("x")); code != 401 {
		t.Fatalf("a lengthened expiry: %d %s", code, b)
	}
	other, _ := f.start(f.carl)
	if code, b := f.put("/api/worker/v1/plugin-uploads/"+other["id"].(string)+"?"+u.RawQuery, []byte("x")); code != 401 {
		t.Fatalf("another run's URL with this token: %d %s", code, b)
	}

	code, b := f.put(out, []byte("clip bytes"))
	if code != 200 {
		t.Fatalf("upload: %d %s", code, b)
	}
	node := f.carl.ok("GET", "/api/v1/nodes/"+f.folder+"/children", nil)
	if got := names(node); len(got) != 1 || got[0] != "clip.mp4" {
		t.Fatalf("folder holds %v", got)
	}
	var by string
	if err := f.pool.QueryRow(f.ctx, "SELECT created_by::text FROM nodes WHERE name = 'clip.mp4'").Scan(&by); err != nil || by != f.carl.user["id"] {
		t.Fatalf("saved by %q, not the runner: %v", by, err)
	}
	if code, b := f.put(out, []byte("clip bytes again")); code != 410 {
		t.Fatalf("a second use: %d %s", code, b)
	}
	if got := names(f.carl.ok("GET", "/api/v1/nodes/"+f.folder+"/children", nil)); len(got) != 1 {
		t.Fatalf("folder holds %v", got)
	}
}

// The file a plugin upload writes goes through the checks an upload by the
// person who started the run would: their permission, the seal, quotas,
// and a size limit.
func TestPluginUploadIsCheckedLikeAnUpload(t *testing.T) {
	f := newPluginFixture(t)
	_, job := f.start(f.carl)
	out := job["output_url"].(string)

	f.h.expect(204, "POST", "/api/v1/nodes/"+f.folder+"/seal", nil)
	if code, b := f.put(out, []byte("clip bytes")); code != 403 || errCode(b) != "sealed" {
		t.Fatalf("into a sealed folder: %d %s", code, b)
	}
	f.h.expect(204, "DELETE", "/api/v1/nodes/"+f.folder+"/seal", nil)

	f.h.ok("PUT", "/api/v1/admin/folders/"+f.folder+"/quota", map[string]any{"bytes": 20})
	if code, b := f.put(out, bytes.Repeat([]byte("q"), 100)); code != 413 {
		t.Fatalf("over the folder's quota: %d %s", code, b)
	}
	f.h.ok("PUT", "/api/v1/admin/folders/"+f.folder+"/quota", map[string]any{"bytes": nil})

	was := core.PluginUploadMax
	core.PluginUploadMax = 50
	code, b := f.put(out, bytes.Repeat([]byte("s"), 100))
	core.PluginUploadMax = was
	if code != 413 {
		t.Fatalf("over the plugin upload limit: %d %s", code, b)
	}

	// Refused writes saved nothing, so the URL still works once.
	if code, b := f.put(out, []byte("clip bytes")); code != 200 {
		t.Fatalf("after the refusals: %d %s", code, b)
	}

	_, job = f.start(f.carl)
	share(f.h, f.folder, "user", f.carl.user["id"], "viewer")
	if code, b := f.put(job["output_url"].(string), []byte("more")); code != 403 {
		t.Fatalf("after the runner lost the right to add files: %d %s", code, b)
	}
}

// A plugin run writes into its folder, so it needs the right to add files
// there; reading is not enough.
func TestPluginActionsNeedTheRightToAddFiles(t *testing.T) {
	f := newPluginFixture(t)
	body := map[string]any{"url": "https://example.com/clip"}
	f.ben.expect(403, "POST", "/api/v1/plugins/dl/actions/download", body)
	f.ben.expect(403, "POST", "/api/v1/p/dl/download", body)
	f.casey.expect(404, "POST", "/api/v1/plugins/dl/actions/download", body)
	f.carl.expect(202, "POST", "/api/v1/plugins/dl/actions/download", body)
	var n int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM plugin_runs").Scan(&n); err != nil || n != 1 {
		t.Fatalf("runs: %d %v", n, err)
	}
}

// A binding's status (its config and recent runs), its runs and the binding
// itself are for people who can open its folder; secret-looking config
// values are only for admins.
func TestPluginStatusRunsAndBindingsNeedFolderAccess(t *testing.T) {
	f := newPluginFixture(t)
	run, _ := f.start(f.carl)
	runID := run["id"].(string)

	f.casey.expect(404, "GET", "/api/v1/p/dl/status", nil)
	f.casey.expect(404, "GET", "/api/v1/plugins/runs/"+runID, nil)
	if items := list(f.casey.ok("GET", "/api/v1/plugins/bindings", nil)["items"]); len(items) != 0 {
		t.Fatalf("bindings shown without access: %v", items)
	}
	if items := list(f.casey.ok("GET", "/api/v1/plugins/runs", nil)["items"]); len(items) != 0 {
		t.Fatalf("runs shown without access: %v", items)
	}
	ov := f.casey.ok("GET", "/api/v1/plugins", nil)
	if len(list(ov["bindings"])) != 0 || len(list(ov["runs"])) != 0 {
		t.Fatalf("overview without access: %v", ov)
	}

	st := f.ben.ok("GET", "/api/v1/p/dl/status", nil)
	cfg := st["binding"].(map[string]any)["config"].(map[string]any)
	if cfg["cookies_file"] != core.PluginConfigHidden || cfg["max_height"] != 720.0 {
		t.Fatalf("config shown to a reader: %v", cfg)
	}
	if len(list(st["recent_runs"])) != 1 {
		t.Fatalf("recent runs: %v", st["recent_runs"])
	}
	f.ben.ok("GET", "/api/v1/plugins/runs/"+runID, nil)
	for _, b := range list(f.ben.ok("GET", "/api/v1/plugins/bindings", nil)["items"]) {
		if b["config"].(map[string]any)["cookies_file"] != core.PluginConfigHidden {
			t.Fatalf("binding config shown to a reader: %v", b)
		}
	}
	for _, b := range list(f.h.ok("GET", "/api/v1/plugins/bindings", nil)["items"]) {
		if b["config"].(map[string]any)["cookies_file"] != "/srv/secret/cookies.txt" {
			t.Fatalf("admin's view of the config: %v", b)
		}
	}
	f.ben.expect(404, "POST", "/api/v1/p/dl/status", nil) // the status route is a GET
}

// Plugin routes that run an action are POSTs, which the CSRF check covers:
// a manifest can't declare a GET one, and one stored before that rule is
// refused when asked.
func TestPluginActionRoutesArePosts(t *testing.T) {
	f := newPluginFixture(t)
	def := func(method string) map[string]any {
		return map[string]any{"id": "custom.ping", "name": "Ping", "runtime": "webhook", "webhook_url": "https://example.com/hook",
			"routes": []map[string]any{{"method": method, "path": "/go", "kind": "api", "action_id": "ping"}}}
	}
	f.h.expect(422, "POST", "/api/v1/plugins", def("GET"))
	f.h.ok("POST", "/api/v1/plugins", def(""))
	f.exec(`UPDATE plugins SET routes_json = $1 WHERE id = 'custom.ping'`,
		`[{"method":"GET","path":"/go","kind":"api","action_id":"ping"},{"method":"","path":"/go","kind":"web","action_id":"ping"}]`)
	f.h.expect(201, "POST", "/api/v1/plugins/bindings", map[string]any{"id": "ping", "plugin_id": "custom.ping", "scope_path": "/Downloads"})
	f.carl.expect(405, "GET", "/api/v1/p/ping/go", nil)
	if code, b, _ := f.carl.raw("GET", "/p/ping/go", nil, nil); code != 405 {
		t.Fatalf("GET web action: %d %s", code, b)
	}
	var n int
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM plugin_runs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("runs: %d %v", n, err)
	}
}

// The built-in plugin form works with the CSRF check: its page sends the
// form with X-Drive-Request, and a plain cross-site form post is refused.
func TestPluginWebFormSendsTheCSRFHeader(t *testing.T) {
	f := newPluginFixture(t)
	code, page, _ := f.carl.raw("GET", "/p/dl/", nil, nil)
	if code != 200 || !bytes.Contains(page, []byte(`"X-Drive-Request": "1"`)) || !bytes.Contains(page, []byte("fetch(form.action")) {
		t.Fatalf("form page: %d %s", code, page)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if env, err := f.svc.ClaimWorkerJob(ctx, "worker-w1", nil, 15*time.Second); err == nil && env != nil {
			_ = f.svc.FailWorkerJob(ctx, env.JobID, "worker-w1", env.LeaseToken, "no network here", nil)
		}
	}()
	form := []byte("url=" + url.QueryEscape("https://example.com/clip"))
	hdr := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	code, page, _ = f.carl.raw("POST", "/p/dl/submit", form, hdr)
	if code != 200 || !bytes.Contains(page, []byte("status: failed")) {
		t.Fatalf("form submit: %d %s", code, page)
	}
	req, _ := http.NewRequestWithContext(f.ctx, "POST", f.ts.URL+"/p/dl/submit", bytes.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.carl.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("a form post without the header: %d", resp.StatusCode)
	}
}

type denyAccess struct{}

func (denyAccess) Check(context.Context, *core.User) (auth.Decision, error) {
	return auth.Decision{}, nil
}

// An admin's session cookie on the worker routes goes through the checks
// every cookie request does: X-Drive-Request on writes and central access
// control.
func TestWorkerRoutesCheckAdminCookiesLikeOtherRoutes(t *testing.T) {
	e := setup(t, "")
	h := e.as(admin)
	body := map[string]any{"id": "browser-tab-1", "kind": "browser", "capabilities": []string{"psychoscript.v1"}}
	h.csrf = false
	h.expect(403, "POST", "/api/worker/v1/register", body)
	h.csrf = true
	h.ok("POST", "/api/worker/v1/register", body)
	e.as(member).expect(401, "POST", "/api/worker/v1/register", body)
	e.srv.Decider = denyAccess{}
	h.expect(401, "POST", "/api/worker/v1/register", body)
}

// Only the worker holding a job's current lease (the claiming worker_id
// with the claim's lease_token) may report progress on it, complete,
// suspend or fail it.
func TestWorkerJobAnswersComeOnlyFromTheLeaseHolder(t *testing.T) {
	e := setup(t, "")
	w := e.workerClient()
	for _, id := range []string{"worker-wa", "worker-wb"} {
		w.ok("POST", "/api/worker/v1/register", map[string]any{"id": id, "capabilities": []string{"psychoscript.v1"}})
	}
	job := e.as(admin).expect(202, "POST", "/api/v1/admin/jobs/run-script", map[string]any{"script": "return 1"})["job_id"].(string)
	env := w.expect(200, "POST", "/api/worker/v1/claim", map[string]any{"worker_id": "worker-wa", "wait_seconds": 2})
	lease, _ := env["lease_token"].(string)
	if env["job_id"] != job || lease == "" {
		t.Fatalf("claim: %v", env)
	}
	p := "/api/worker/v1/jobs/" + job
	for _, step := range []struct {
		path string
		body map[string]any
	}{
		{"/complete", map[string]any{"worker_id": "worker-wb"}},
		{"/complete", map[string]any{"worker_id": "worker-wa"}},
		{"/complete", map[string]any{"worker_id": "worker-wb", "lease_token": lease}},
		{"/complete", map[string]any{"worker_id": "worker-wa", "lease_token": "0" + lease[1:]}},
		{"/fail", map[string]any{"worker_id": "worker-wb", "error": "x"}},
		{"/fail", map[string]any{"worker_id": "worker-wa", "error": "x"}},
		{"/suspend", map[string]any{"worker_id": "worker-wb", "snapshot_b64": "AA=="}},
		{"/suspend", map[string]any{"worker_id": "worker-wa", "snapshot_b64": "AA=="}},
		{"/progress", map[string]any{"worker_id": "worker-wa", "progress": 50}},
	} {
		w.expect(404, "POST", p+step.path, step.body)
	}
	status := func() string {
		t.Helper()
		var s string
		if err := e.pool.QueryRow(e.ctx, "SELECT status FROM worker_jobs WHERE id = $1", job).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := status(); s != "running" {
		t.Fatalf("after the refused answers the job is %s", s)
	}
	w.expect(204, "POST", p+"/progress", map[string]any{"worker_id": "worker-wa", "lease_token": lease, "progress": 50})
	w.expect(204, "POST", p+"/complete", map[string]any{"worker_id": "worker-wa", "lease_token": lease, "result": map[string]any{"ok": true}})
	if s := status(); s != "done" {
		t.Fatalf("completed job is %s", s)
	}
	w.expect(404, "POST", p+"/complete", map[string]any{"worker_id": "worker-wa", "lease_token": lease})
}

// A push endpoint a worker registers is an http(s) URL the server calls
// only on allowed addresses (checked where it dials, after DNS), never
// following redirects; an admin may register one on this machine.
func TestPushWorkerEndpointsAreGuarded(t *testing.T) {
	e := setup(t, "")
	hits := make(chan string, 16)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","result":{"pushed":true}}`))
	}))
	defer target.Close()
	bounce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/redirected", http.StatusTemporaryRedirect)
	}))
	defer bounce.Close()
	port := target.URL[strings.LastIndex(target.URL, ":")+1:]

	w := e.workerClient()
	reg := func(id, endpoint string, caps ...string) map[string]any {
		return map[string]any{"id": id, "kind": "lambda", "endpoint_url": endpoint, "capabilities": append([]string{"psychoscript.v1"}, caps...)}
	}
	for _, u := range []string{"file:///etc/passwd", "gopher://127.0.0.1:70/", "ftp://example.com/", "http://169.254.169.254/latest/meta-data/", target.URL + "/run"} {
		w.expect(422, "POST", "/api/worker/v1/register", reg("bad-endpoint", u))
	}
	// A name is checked where it is dialled: localhost resolves to loopback.
	w.ok("POST", "/api/worker/v1/register", reg("pushwkr-1", "http://localhost:"+port+"/run", "cap.p1"))

	a := e.as(admin)
	queue := func(capability string) string {
		return a.expect(202, "POST", "/api/v1/admin/jobs/run-script", map[string]any{"script": "return 1", "required_caps": []string{capability}})["job_id"].(string)
	}
	settle := func(job string) (string, string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var status, msg string
			if err := e.pool.QueryRow(e.ctx, "SELECT status, error_msg FROM worker_jobs WHERE id = $1", job).Scan(&status, &msg); err != nil {
				t.Fatal(err)
			}
			if status == "done" || msg != "" || time.Now().After(deadline) {
				return status, msg
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if status, msg := settle(queue("cap.p1")); status == "done" || !strings.Contains(msg, "not allowed") {
		t.Fatalf("push to localhost: %s %q", status, msg)
	}
	select {
	case p := <-hits:
		t.Fatalf("the worker-registered loopback endpoint was called: %s", p)
	default:
	}

	a.expect(201, "POST", "/api/v1/admin/workers/push", map[string]any{"id": "pushwkr-2", "endpoint_url": target.URL + "/admin", "capabilities": []string{"psychoscript.v1", "cap.p2"}})
	if status, msg := settle(queue("cap.p2")); status != "done" {
		t.Fatalf("push to an admin's endpoint: %s %q", status, msg)
	}
	if p := <-hits; p != "/admin" {
		t.Fatalf("called %s", p)
	}

	a.expect(201, "POST", "/api/v1/admin/workers/push", map[string]any{"id": "pushwkr-3", "endpoint_url": bounce.URL + "/go", "capabilities": []string{"psychoscript.v1", "cap.p3"}})
	if status, msg := settle(queue("cap.p3")); status == "done" || !strings.Contains(msg, "HTTP 307") {
		t.Fatalf("push answered with a redirect: %s %q", status, msg)
	}
	select {
	case p := <-hits:
		t.Fatalf("a redirect was followed to %s", p)
	default:
	}
}

// Asking for a thumbnail never builds a generated file, whether or not a
// mesh worker is online to make extension thumbnails; nor does warming a
// folder's thumbnails.
func TestThumbnailsNeverBuildGeneratedFiles(t *testing.T) {
	f := transformReadFixture(t)
	f.h.upload(f.src, "b.png", "image/png", []byte("not really a png"))
	if _, err := f.svc.RegisterWorker(f.ctx, core.WorkerRegisterIn{ID: "thumbs-worker",
		Capabilities: []string{"psychoscript.v1", "image.thumb", "pdf.render", "media.frame", "quicklook.thumb"}}); err != nil {
		t.Fatal(err)
	}
	fakeInlineWorker(f.env, nil)
	f.runs(0)
	if code, b, _ := f.reader.raw("GET", "/api/v1/nodes/"+f.ref+"/thumbnail", nil, nil); code == 200 || code == 202 {
		t.Fatalf("thumbnail of an unbuilt generated file: %d %s", code, b)
	}
	f.runs(0)
	png := f.reader.ok("GET", "/api/v1/resolve?path=/Library/Item/preview/b.png", nil)
	f.reader.raw("GET", "/api/v1/nodes/"+png["id"].(string)+"/thumbnail", nil, nil)
	f.runs(0)
	f.reader.ok("POST", "/api/v1/nodes/"+png["parent_id"].(string)+"/warm-thumbnails", nil)
	f.runs(0)
}
