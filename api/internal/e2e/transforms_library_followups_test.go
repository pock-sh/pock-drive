package e2e

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// After a build the listing says built: the probed folder's children, the
// item's outputs (transforms/items/{id}).
func TestGeneratedProbedStatesAfterBuild(t *testing.T) {
	e, h, variant := materialLibrary(t)
	fakeInlineWorker(e, nil)
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	folder := h.ok("GET", prefix+"revit-512", nil)["id"].(string)
	waitNames(t, h, folder, []string{"base_color.jpg", "glossiness.png", "revit-material.json"})
	for name, st := range generatedStates(h, folder) {
		if st != "not_built" {
			t.Fatalf("%s before the export: %s", name, st)
		}
	}
	n := h.ok("GET", prefix+"revit-512/base_color.jpg", nil)
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+n["id"].(string)+"/download", nil, nil); code != 200 || string(data) != "base 512" {
		t.Fatalf("%d %s", code, data)
	}
	// One export made every file of the folder.
	states := generatedStates(h, folder)
	if len(states) != 3 {
		t.Fatalf("states: %v", states)
	}
	for name, st := range states {
		if st != "built" {
			t.Fatalf("%s after the export: %s (%v)", name, st, states)
		}
	}
	// The folder itself says built in its parent's listing; the other size
	// and the preview (whose probe hasn't run) don't.
	if st := generatedStates(h, variant); st["revit-512"] != "built" || st["revit-2048"] != "not_built" || st["preview"] != "not_built" {
		t.Fatalf("folders: %v", st)
	}
	if st := h.ok("GET", prefix+"revit-512", nil)["generated"].(map[string]any)["state"]; st != "built" {
		t.Fatalf("resolved folder: %v", st)
	}
	if st := h.ok("GET", prefix+"revit-512/glossiness.png", nil)["generated"].(map[string]any)["state"]; st != "built" {
		t.Fatalf("resolve after the export: %v", st)
	}
	// The item's view of its outputs.
	found := 0
	for _, b := range list(h.ok("GET", "/api/v1/transforms/items/"+variant, nil)["items"]) {
		want := map[string]string{"revit-512": "built", "revit-2048": "not_built", "preview": "not_built"}[b["folder_name"].(string)]
		if b["state"] != want {
			t.Fatalf("item binding %v: state %v want %s", b["folder_name"], b["state"], want)
		}
		for _, o := range list(b["outputs"]) {
			g := o["generated"].(map[string]any)
			p, _ := g["path"].(string)
			if !strings.HasPrefix(p, "revit-512/") {
				continue
			}
			found++
			if g["state"] != "built" {
				t.Fatalf("item output %s: %v", p, g)
			}
		}
	}
	if found != 3 {
		t.Fatalf("item outputs under revit-512: %d", found)
	}
}

// Opening a probed output by path before anything listed it runs the probe
// as a listing would, then reads (waiting per the rule's on_miss).
func TestGeneratedProbedReadByPathFirst(t *testing.T) {
	e, h, variant := materialLibrary(t)
	fakeInlineWorker(e, nil)
	code, data, hd := h.raw("GET", "/api/v1/files/n/"+variant+"/preview/preview.jpg", nil, nil)
	if loc, _ := url.Parse(hd.Get("Location")); code != 302 || loc == nil || loc.Query().Get("response-content-type") != "image/jpeg" {
		t.Fatalf("first read by path: %d %s %v", code, data, hd)
	}
	n0 := h.ok("GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/preview/preview.jpg", nil)
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+n0["id"].(string)+"/download", nil, nil); code != 200 || string(data) != "preview" {
		t.Fatalf("built by the read: %d %s", code, data)
	}
	// By path through the API and WebDAV, on a size never listed.
	n := h.ok("GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/revit-1024/base_color.jpg", nil)
	if n["generated"] == nil {
		t.Fatalf("resolve: %v", n)
	}
	d := e.dav(h.tokenFor("Finder", nil))
	if b, _ := d.expect(200, "GET", "/dav/Library/Chairs/Oak/Natural/revit-1536/base_color.jpg", nil, nil); string(b) != "base 1536" {
		t.Fatalf("dav first read: %s", b)
	}
	// A name the component doesn't give is still 404.
	h.expect(404, "GET", "/api/v1/files/n/"+variant+"/preview/base_color.jpg", nil)
}

// With on_miss fail, a content read by path before the probe ran is 503
// building (the probe started); a lookup is the old 404 (it starts the probe
// too, without waiting), then the names are there.
func TestGeneratedProbedReadByPathOnMissFail(t *testing.T) {
	e, h, variant := materialLibrary(t)
	e.exec(`UPDATE transform_bindings SET on_miss='fail' WHERE folder_name='preview'`)
	if code, b, hd := h.raw("GET", "/api/v1/files/n/"+variant+"/preview/preview.jpg", nil, nil); code != 503 || !strings.Contains(string(b), "building") || hd.Get("Retry-After") == "" {
		t.Fatalf("on_miss fail, content: %d %s %v", code, b, hd)
	}
	p := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/preview/swatch.jpg"
	h.expect(404, "GET", p, nil)
	fakeInlineWorker(e, nil)
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if code, _, _ := h.raw("GET", p, nil, nil); code == 200 {
			break
		} else if time.Now().After(limit) {
			t.Fatalf("never listed: %d", code)
		}
	}
}

// A lookup never surfaces a probe that can't start (rate limit) as 429, waits
// only briefly for one that runs long, and never waits on the names Finder,
// Explorer and Office look for.
func TestGeneratedProbedLookupFallbacks(t *testing.T) {
	e, h, variant := materialLibrary(t)
	release := make(chan struct{})
	defer close(release)
	fakeInlineWorker(e, func(ctx context.Context, s inlineStep) error {
		if s.Op == "test.material_files" {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil
	})
	e.exec(`UPDATE transform_bindings SET on_miss='wait', wait_seconds=60`)
	d := e.dav(h.tokenFor("Finder", nil))
	start := time.Now()
	h.expect(404, "GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/revit-512/base_color.jpg", nil)
	d.expect(404, "PROPFIND", "/dav/Library/Chairs/Oak/Natural/revit-1024/base_color.jpg", nil, map[string]string{"Depth": "0"})
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("lookups waited %v", took)
	}
	start = time.Now()
	for _, name := range []string{".hidden", ".DS_Store", "~$Report.docx", "desktop.ini", ".git", "Thumbs.db"} {
		h.expect(404, "GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/revit-1536/"+url.PathEscape(name), nil)
		d.expect(404, "PROPFIND", "/dav/Library/Chairs/Oak/Natural/revit-1536/"+url.PathEscape(name), nil, map[string]string{"Depth": "0"})
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("junk lookups waited %v", took)
	}
	// No room for another run: the old answer, never 429.
	e.exec(`INSERT INTO settings(key,value) VALUES('governance','{"transform_live_run_limit":0}')
	 ON CONFLICT (key) DO UPDATE SET value=settings.value||'{"transform_live_run_limit":0}'`)
	h.expect(404, "GET", "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/preview/preview.jpg", nil)
	d.expect(404, "PROPFIND", "/dav/Library/Chairs/Oak/Natural/preview/preview.jpg", nil, map[string]string{"Depth": "0"})
	h.expect(404, "GET", "/api/v1/files/n/"+variant+"/preview/preview.jpg", nil)
}

// Reading a built generated file's content doesn't work out the states of
// its folders (keyed queries, but a listing's cost, not a read's).
func TestGeneratedContentReadSkipsStates(t *testing.T) {
	e, h, variant := materialLibrary(t)
	fakeInlineWorker(e, nil)
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	waitNames(t, h, h.ok("GET", prefix+"revit-512", nil)["id"].(string), []string{"base_color.jpg", "glossiness.png", "revit-material.json"})
	id := h.ok("GET", prefix+"revit-512/base_color.jpg", nil)["id"].(string)
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+id+"/download", nil, nil); code != 200 || string(data) != "base 512" {
		t.Fatalf("%d %s", code, data)
	}
	var calls atomic.Int32
	e.svc.Hooks.OnGeneratedStates = func() { calls.Add(1) }
	defer func() { e.svc.Hooks.OnGeneratedStates = nil }()
	if code, data, _ := h.raw("GET", "/api/v1/nodes/"+id+"/download", nil, nil); code != 200 || string(data) != "base 512" {
		t.Fatalf("%d %s", code, data)
	}
	if code, _, _ := h.raw("GET", "/api/v1/files/n/"+variant+"/revit-512/base_color.jpg", nil, nil); code != 302 {
		t.Fatalf("by path: %d", code)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("content reads worked out states %d times", n)
	}
	if st := generatedStates(h, variant); st["revit-512"] != "built" || calls.Load() == 0 {
		t.Fatalf("listing: %v (%d)", st, calls.Load())
	}
}

// A folder whose step failed says failed (not not_built), and still lists
// its files.
func TestGeneratedFolderFailedState(t *testing.T) {
	e, h, variant := materialLibrary(t)
	fakeInlineWorker(e, func(_ context.Context, s inlineStep) error {
		if s.Op == "test.material_export" && fmt.Sprint(s.Settings["max_px"]) == "2048" {
			return errors.New("out of memory")
		}
		return nil
	})
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	folder := h.ok("GET", prefix+"revit-2048", nil)["id"].(string)
	waitNames(t, h, folder, []string{"base_color.jpg", "glossiness.png", "revit-material.json"})
	id := h.ok("GET", prefix+"revit-2048/base_color.jpg", nil)["id"].(string)
	if code, _, _ := h.raw("GET", "/api/v1/nodes/"+id+"/download", nil, nil); code == 200 {
		t.Fatal("the failing export served")
	}
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if st := generatedStates(h, variant); st["revit-2048"] == "failed" && st["revit-512"] == "not_built" {
			break
		} else if time.Now().After(limit) {
			t.Fatalf("folders: %v", st)
		}
	}
	for name, st := range generatedStates(h, folder) {
		if st != "failed" {
			t.Fatalf("%s: %s", name, st)
		}
	}
	for _, b := range list(h.ok("GET", "/api/v1/transforms/items/"+variant, nil)["items"]) {
		if b["folder_name"] == "revit-2048" && (b["state"] != "failed" || len(list(b["outputs"])) == 0) {
			t.Fatalf("item binding: %v", b)
		}
	}
}
