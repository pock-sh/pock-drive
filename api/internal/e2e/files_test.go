package e2e

import (
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

// Files by path under a folder: the URL composes like a file system's, the
// bytes come the usual way (redirect, Range), and anything unreadable is 404.
func TestFilesByPath(t *testing.T) {
	e := setup(t, "")
	ch, br := e.as(member), e.as(member2)

	root := ch.root()
	projects := ch.mkdir(root, "Projects")
	a := ch.mkdir(projects, "A b")
	tex := ch.mkdir(a, "tex")
	ch.upload(a, "stage.usda", "text/plain", []byte("#usda 1.0\n(subLayers = [@./tex/../layer.usda@])\n"))
	wood := ch.upload(tex, "wood.png", "image/png", []byte("\x89PNG 0123456789"))
	secret := ch.mkdir(projects, "Secret")
	ch.upload(secret, "plan.usda", "text/plain", []byte("#usda 1.0\n"))
	ch.ok("PATCH", "/api/v1/nodes/"+secret, map[string]any{"restricted": true})

	files := "/api/v1/files/" + root
	if got := string(ch.fetch(files + "/Projects/A%20b/stage.usda")); got != "#usda 1.0\n(subLayers = [@./tex/../layer.usda@])\n" {
		t.Fatalf("stage: %q", got)
	}
	if got := string(ch.fetch(files + "/Projects/A%20b/tex/wood.png")); got != "\x89PNG 0123456789" {
		t.Fatalf("texture: %q", got)
	}
	// Under any readable folder, not just the root.
	if got := string(ch.fetch("/api/v1/files/" + a + "/tex/wood.png")); got != "\x89PNG 0123456789" {
		t.Fatalf("under a folder: %q", got)
	}

	// Range goes through to the bytes.
	_, _, hd := ch.do("GET", files+"/Projects/A%20b/tex/wood.png", nil)
	req, _ := http.NewRequest("GET", hd.Get("Location"), nil)
	req.Header.Set("Range", "bytes=5-7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || string(b) != "012" {
		t.Fatalf("range: %d %q", resp.StatusCode, b)
	}

	// Missing, a folder, unreadable, outside the route's names: all 404, alike.
	for _, p := range []string{
		files + "/Projects/A%20b/missing.png",
		files + "/Projects/A%20b/tex",
		files + "/Projects/A%20b%2Ftex/wood.png",
		files + "/Projects/A%20b/tex/..%2F..%2FSecret/plan.usda",
		"/api/v1/files/" + wood["id"].(string) + "/x.png",
		"/api/v1/files/" + uuid.NewString() + "/x.png",
		"/api/v1/files/not-an-id/x.png",
	} {
		if code, body, _ := ch.do("GET", p, nil); code != 404 || errCode(body) != "not_found" {
			t.Fatalf("%s: %d %s", p, code, body)
		}
	}
	// The restricted file: there for carl, 404 (not 403) for ben, like a missing one.
	ch.fetch(files + "/Projects/Secret/plan.usda")
	if code, body, _ := br.do("GET", files+"/Projects/Secret/plan.usda", nil); code != 404 || errCode(body) != "not_found" {
		t.Fatalf("restricted: %d %s", code, body)
	}
	if code, _, _ := br.do("GET", "/api/v1/files/"+secret+"/plan.usda", nil); code != 404 {
		t.Fatalf("restricted folder as the base: %d", code)
	}

	// Audited like any preview.
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE type = 'file.previewed' AND node_id = $1::uuid`, wood["id"]).Scan(&n); err != nil || n < 2 {
		t.Fatalf("previews of wood.png: %d %v", n, err)
	}
}
