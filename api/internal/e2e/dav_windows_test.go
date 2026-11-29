package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Windows' WebDAV client checks that the site root speaks WebDAV before it
// maps https://…/dav, so the root answers OPTIONS and PROPFIND as an empty
// collection instead of with the web app.
func TestDAVRootProbesForWindows(t *testing.T) {
	e := setup(t, "")
	web := t.TempDir()
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html><title>Pock Drive</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.srv.Cfg.WebDir = web
	e.ts.Config.Handler = e.srv.Router()
	anon := e.anon()

	code, _, hd := anon.do("OPTIONS", "/", nil)
	if code != 200 || hd.Get("DAV") != "1, 2" || hd.Get("MS-Author-Via") != "DAV" {
		t.Fatalf("OPTIONS /: %d %v", code, hd)
	}
	code, b, _ := anon.do("PROPFIND", "/", nil)
	if code != 207 || !strings.Contains(string(b), "<D:collection/>") || strings.Contains(string(b), "Pock Drive") {
		t.Fatalf("PROPFIND /: %d %s", code, b)
	}
	// The app itself is unchanged.
	if code, b, _ := anon.do("GET", "/", nil); code != 200 || !strings.Contains(string(b), "<title>Pock Drive</title>") {
		t.Fatalf("GET /: %d %s", code, b)
	}
	// Other paths aren't probes.
	if code, b, _ := anon.do("PROPFIND", "/drive", nil); code == 207 {
		t.Fatalf("PROPFIND /drive: %d %s", code, b)
	}
}
