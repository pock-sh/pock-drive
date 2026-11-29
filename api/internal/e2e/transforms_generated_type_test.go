package e2e

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// generatedState is the listing's state of each generated child of a folder.
func generatedStates(c *client, folder string) map[string]string {
	out := map[string]string{}
	for _, n := range list(c.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)["items"]) {
		if g, ok := n["generated"].(map[string]any); ok {
			out[n["name"].(string)], _ = g["state"].(string)
		}
	}
	return out
}

func waitNames(t *testing.T, c *client, folder string, want []string) {
	t.Helper()
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := names(c.ok("GET", "/api/v1/nodes/"+folder+"/children", nil)); slices.Equal(got, want) {
			return
		} else if time.Now().After(limit) {
			t.Fatal("probe never expanded:", got)
		}
	}
}

// Generated files are served with their type: the API download (an
// attachment, as for every file), /files/n/ and WebDAV. Active types stay
// octet-stream on a download.
func TestGeneratedContentType(t *testing.T) {
	e, h, variant := materialLibrary(t)
	fakeInlineWorker(e, nil)
	prefix := "/api/v1/resolve?path=/Library/Chairs/Oak/Natural/"
	waitNames(t, h, h.ok("GET", prefix+"preview", nil)["id"].(string), []string{"preview-material.json", "preview.jpg", "swatch.jpg"})
	waitNames(t, h, h.ok("GET", prefix+"revit-512", nil)["id"].(string), []string{"base_color.jpg", "glossiness.png", "revit-material.json"})
	d := e.dav(h.tokenFor("Finder", nil))
	for _, c := range []struct{ path, mime string }{
		{"preview/preview.jpg", "image/jpeg"}, {"revit-512/glossiness.png", "image/png"}, {"revit-512/revit-material.json", "application/json"},
	} {
		n := h.ok("GET", prefix+c.path, nil)
		id := n["id"].(string)
		for _, method := range []string{"GET", "HEAD"} {
			code, _, hd := h.raw(method, "/api/v1/nodes/"+id+"/download", nil, nil)
			if code != 200 || hd.Get("Content-Type") != c.mime || hd.Get("X-Content-Type-Options") != "nosniff" ||
				(method == "GET" && !strings.HasPrefix(hd.Get("Content-Disposition"), "attachment")) {
				t.Fatalf("%s download %s: %d %v", method, c.path, code, hd)
			}
		}
		// By path: a signed redirect for a built file, its type named.
		code, _, hd := h.raw("GET", "/api/v1/files/n/"+variant+"/"+c.path, nil, nil)
		if loc, _ := url.Parse(hd.Get("Location")); code != 302 || loc == nil || loc.Query().Get("response-content-type") != c.mime {
			t.Fatalf("by path %s: %d %v", c.path, code, hd)
		}
		if _, hd := d.expect(200, "GET", "/dav/Library/Chairs/Oak/Natural/"+c.path, nil, nil); hd.Get("Content-Type") != c.mime {
			t.Fatalf("dav %s: %v", c.path, hd)
		}
		if n = h.ok("GET", "/api/v1/nodes/"+id, nil)["node"].(map[string]any); n["mime"] != c.mime {
			t.Fatalf("node mime %s: %v", c.path, n["mime"])
		}
	}
	// A real file's download says its type only when it is passive.
	folder := h.mkdir(h.root(), "Real")
	for _, c := range []struct{ name, mime, want string }{
		{"a.png", "image/png", "image/png"}, {"a.json", "application/json", "application/json"},
		{"a.html", "text/html", "application/octet-stream"}, {"a.svg", "image/svg+xml", "application/octet-stream"},
		{"a.rvt", "application/octet-stream", "application/octet-stream"},
	} {
		id := h.upload(folder, c.name, c.mime, []byte("<b>x</b>"))["id"].(string)
		if _, _, hd := h.raw("GET", "/api/v1/nodes/"+id+"/download", nil, nil); hd.Get("Content-Type") != c.want ||
			!strings.HasPrefix(hd.Get("Content-Disposition"), "attachment") || hd.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("real %s: %v", c.name, hd)
		}
	}
}
