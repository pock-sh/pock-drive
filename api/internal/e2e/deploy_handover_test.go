package e2e

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A page from before a deploy asks for its old build files: a gone one is a
// 404, not index.html (which the browser refuses as a script).
func TestGoneBuildFileIsNotFound(t *testing.T) {
	e := setup(t, "")
	web := t.TempDir()
	if err := os.MkdirAll(filepath.Join(web, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "<!doctype html><title>Pock Drive</title>", "assets/index-new.js": "export {}"} {
		if err := os.WriteFile(filepath.Join(web, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.srv.Cfg.WebDir = web
	e.ts.Config.Handler = e.srv.Router()
	anon := e.anon()

	if code, b, hd := anon.do("GET", "/assets/RemovedPage-old.js", nil); code != 404 || strings.Contains(string(b), "Pock Drive") || hd.Get("Cache-Control") != "no-store" {
		t.Fatalf("gone asset: %d %v %s", code, hd, b)
	}
	if code, _, hd := anon.do("GET", "/assets/index-new.js", nil); code != 200 || !strings.Contains(hd.Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %v", code, hd)
	}
	// Client routes still get the app.
	if code, b, _ := anon.do("GET", "/drive/Test/Kitchen_set%202", nil); code != 200 || !strings.Contains(string(b), "Pock Drive") {
		t.Fatalf("client route: %d %s", code, b)
	}
}

// The viewer's big build files (rosetta's wasm) go out as their build-time
// brotli or gzip copy when the browser takes one, else as they are.
func TestPrecompressedBuildFile(t *testing.T) {
	e := setup(t, "")
	web := t.TempDir()
	if err := os.MkdirAll(filepath.Join(web, "assets/rosetta"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"index.html":                     "<!doctype html><title>Pock Drive</title>",
		"assets/rosetta/core.wasm":       "raw",
		"assets/rosetta/core.wasm.br":    "brotli",
		"assets/rosetta/core.wasm.gz":    "gzip",
		"assets/rosetta/only-gzip.js":    "raw js",
		"assets/rosetta/only-gzip.js.gz": "gzip js",
	} {
		if err := os.WriteFile(filepath.Join(web, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.srv.Cfg.WebDir = web
	e.ts.Config.Handler = e.srv.Router()

	get := func(path, accept string) (int, string, http.Header) {
		req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+path, nil)
		req.Header.Set("Accept-Encoding", accept)
		// The transport would add (and undo) gzip itself; DisableCompression keeps the raw bytes.
		tr := e.ts.Client().Transport.(*http.Transport).Clone()
		tr.DisableCompression = true
		resp, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	for _, c := range []struct{ path, accept, body, enc string }{
		{"/assets/rosetta/core.wasm", "gzip, deflate, br, zstd", "brotli", "br"},
		{"/assets/rosetta/core.wasm", "gzip", "gzip", "gzip"},
		{"/assets/rosetta/core.wasm", "br;q=0, gzip", "gzip", "gzip"},
		{"/assets/rosetta/core.wasm", "", "raw", ""},
		{"/assets/rosetta/only-gzip.js", "br, gzip", "gzip js", "gzip"},
	} {
		code, body, hd := get(c.path, c.accept)
		if code != 200 || body != c.body || hd.Get("Content-Encoding") != c.enc || !strings.Contains(hd.Get("Cache-Control"), "immutable") {
			t.Fatalf("%s (%q): %d %q %v", c.path, c.accept, code, body, hd)
		}
		// Every answer for a file with copies varies by Accept-Encoding, the plain one too (shared caches).
		if !strings.Contains(hd.Get("Vary"), "Accept-Encoding") {
			t.Fatalf("%s (%q): no Vary: %v", c.path, c.accept, hd)
		}
		if c.enc != "" && (hd.Get("Content-Type") == "" || strings.HasPrefix(hd.Get("Content-Type"), "application/x-")) {
			t.Fatalf("%s (%q): headers %v", c.path, c.accept, hd)
		}
	}
	if _, _, hd := get("/assets/rosetta/core.wasm", "br"); hd.Get("Content-Type") != "application/wasm" {
		t.Fatalf("wasm type: %v", hd)
	}
}

// When the server stops, live event streams end cleanly so the browser
// reconnects to the replica that stays, instead of being cut mid-stream.
func TestStreamEndsWhenServerStops(t *testing.T) {
	e := setup(t, "")
	e.srv.Stopping = make(chan struct{})
	e.ts.Config.Handler = e.srv.Router()
	c := e.as(member)

	req, _ := http.NewRequestWithContext(e.ctx, "GET", e.ts.URL+"/api/v1/stream", nil)
	resp, err := c.http.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", err, resp)
	}
	defer resp.Body.Close()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		done <- err
	}()
	close(e.srv.Stopping)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stream cut instead of ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open after stop")
	}
}
