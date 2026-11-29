package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/jpeg"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A 64×36 WebP, as the worker writes derivatives.
var tinyWebP, _ = base64.StdEncoding.DecodeString("UklGRlIAAABXRUJQVlA4IEYAAACwAwCdASpAACQAPm02mEkkIyKhIqgAgA2JZwDUBoAAFRpjHD4MwAD+7ylH/dF9qKwA//2Dv/0Hf/oO/2UG+WrfxIAAAAAA")

func linkToken(t *testing.T, l map[string]any) string {
	t.Helper()
	u := l["url"].(string)
	return u[strings.LastIndex(u, "/s/")+3:]
}

// Share links unfurl into cards (Open Graph, Twitter, oEmbed) that show no
// more than the link's page does, and share pages stay out of search.
func TestLinkPreviews(t *testing.T) {
	e := setup(t, "")
	web := t.TempDir()
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html><html><head><meta charset=\"UTF-8\" /><title>Pock Drive</title></head><body><div id=\"root\"></div></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.srv.Cfg.WebDir = web
	e.ts.Config.Handler = e.srv.Router()

	ch, anon := e.as(member), e.anon()
	root := ch.root()
	n := ch.upload(ch.mkdir(root, "Walks"), "Site walk.mp4", "video/mp4", []byte("not really a video"))
	vid := n["current_version"].(map[string]any)["id"].(string)
	put := func(kind, key, mime string, body []byte) {
		if err := e.svc.Blob.PutSmall(e.ctx, key, mime, body); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO derivatives (version_id, kind, object_key, mime, size) VALUES ($1, $2, $3, $4, $5)`,
			vid, kind, key, mime, len(body)); err != nil {
			t.Fatal(err)
		}
	}
	base := "derived/" + vid + "/"
	put("poster", base+"poster.webp", "image/webp", tinyWebP)
	put("thumbnail", base+"thumbnail.webp", "image/webp", tinyWebP)
	put("metadata", base+"metadata.json", "application/json", []byte(`{"format":"video","width":1920,"height":1080,"duration_s":42.4,"preview":"ready"}`))
	tok := linkToken(t, ch.expect(201, "POST", "/api/v1/nodes/"+n["id"].(string)+"/links", map[string]any{"mode": "download"}))

	page := func(p string) (string, map[string][]string) {
		t.Helper()
		code, b, hd := anon.do("GET", p, nil)
		if code != 200 {
			t.Fatalf("GET %s: %d %s", p, code, b)
		}
		return string(b), hd
	}
	has := func(body string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Fatalf("missing %q in:\n%s", w, body)
			}
		}
	}
	lacks := func(body string, bad ...string) {
		t.Helper()
		for _, b := range bad {
			if strings.Contains(body, b) {
				t.Fatalf("unexpected %q in:\n%s", b, body)
			}
		}
	}

	// A video: poster, inline player, size and length.
	body, hd := page("/s/" + tok)
	pub := e.ts.URL + "/api/public/links/" + tok
	has(body,
		`<title>Site walk.mp4</title>`,
		`<meta name="robots" content="noindex, nofollow" />`,
		`property="og:title" content="Site walk.mp4"`,
		`property="og:description" content="Video · 18 bytes · 0:42 · 1920×1080 · Pock Drive"`,
		`property="og:type" content="video.other"`,
		`property="og:video" content="`+pub+`/content?disposition=inline"`,
		`property="og:video:width" content="1920"`,
		`property="og:image" content="`+pub+`/card.jpg"`,
		`property="og:image:width" content="1200"`, `property="og:image:height" content="675"`,
		`name="twitter:card" content="player"`,
		`name="twitter:player" content="`+e.ts.URL+`/embed/`+tok+`"`,
		`type="application/json+oembed"`,
		`<div id="root">`,
	)
	lacks(body, "<title>Pock Drive</title>")
	if hd["X-Robots-Tag"] == nil || !strings.Contains(hd["X-Robots-Tag"][0], "noindex") {
		t.Fatalf("robots header: %v", hd)
	}
	if csp := strings.Join(hd["Content-Security-Policy"], ""); csp != "frame-ancestors 'self'" {
		t.Fatalf("share page framing: %q", csp)
	}
	// The embed player may be framed anywhere; the rest of the app only by itself.
	if _, hd := page("/embed/" + tok); hd["Content-Security-Policy"] != nil {
		t.Fatalf("embed page framing: %v", hd["Content-Security-Policy"])
	}
	if body, hd := page("/drive/Projects"); hd["X-Robots-Tag"] != nil || strings.Contains(body, "og:") || strings.Join(hd["Content-Security-Policy"], "") != "frame-ancestors 'self'" {
		t.Fatalf("app page: %v\n%s", hd, body)
	}

	// The card's still is a JPEG of the poster.
	code, b, hd := anon.do("GET", "/api/public/links/"+tok+"/card.jpg", nil)
	if code != 200 || hd["Content-Type"][0] != "image/jpeg" {
		t.Fatalf("card: %d %v", code, hd)
	}
	if im, format, err := image.Decode(bytes.NewReader(b)); err != nil || format != "jpeg" || im.Bounds().Dx() != 64 || im.Bounds().Dy() != 36 {
		t.Fatalf("card image: %v %s", err, format)
	}

	// oEmbed: a video iframe of the embed page, sized to fit.
	oembed := func(u string, extra string) map[string]any {
		t.Helper()
		code, b, _ := anon.do("GET", "/api/oembed?url="+url.QueryEscape(u)+extra, nil)
		if code != 200 {
			t.Fatalf("oembed %s: %d %s", u, code, b)
		}
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	o := oembed(e.ts.URL+"/s/"+tok, "")
	if o["type"] != "video" || o["width"] != 960.0 || o["height"] != 540.0 || o["provider_name"] != "Pock Drive" ||
		!strings.Contains(o["html"].(string), `src="`+e.ts.URL+`/embed/`+tok+`"`) || o["thumbnail_url"] != pub+"/card.jpg" {
		t.Fatalf("oembed: %v", o)
	}
	if o := oembed(e.ts.URL+"/s/"+tok, "&maxwidth=480"); o["width"] != 480.0 || o["height"] != 270.0 {
		t.Fatalf("oembed maxwidth: %v", o)
	}
	if code, _, _ := anon.do("GET", "/api/oembed?url="+url.QueryEscape("https://elsewhere.example/s/"+tok), nil); code != 404 {
		t.Fatalf("oembed for another site: %d", code)
	}

	// A password link: its name only, no still, no player, no embed.
	pw := linkToken(t, ch.expect(201, "POST", "/api/v1/nodes/"+n["id"].(string)+"/links", map[string]any{"mode": "download", "password": "hunter22"}))
	body, _ = page("/s/" + pw)
	has(body, `<title>Site walk.mp4</title>`, `content="Password protected · Pock Drive"`, `name="twitter:card" content="summary"`)
	lacks(body, "og:image", "og:video", "1920", "0:42")
	if code, _, _ := anon.do("GET", "/api/public/links/"+pw+"/card.jpg", nil); code != 404 {
		t.Fatalf("password card: %d", code)
	}
	if o := oembed(e.ts.URL+"/s/"+pw, ""); o["type"] != "link" || o["html"] != nil || o["thumbnail_url"] != nil {
		t.Fatalf("password oembed: %v", o)
	}

	// A folder (names escaped) and an upload link.
	f := ch.mkdir(root, `Q&A "<b>" set`)
	ch.upload(f, "a.pdf", "application/pdf", []byte("%PDF"))
	folder := linkToken(t, ch.expect(201, "POST", "/api/v1/nodes/"+f+"/links", map[string]any{"mode": "view"}))
	body, _ = page("/s/" + folder + "/sub/path")
	has(body, `<title>Q&amp;A &#34;&lt;b&gt;&#34; set</title>`, `content="Folder · 1 item · Pock Drive"`)
	lacks(body, `"<b>"`)
	up := linkToken(t, ch.expect(201, "POST", "/api/v1/nodes/"+f+"/links", map[string]any{"mode": "upload"}))
	body, _ = page("/s/" + up)
	has(body, `content="Upload files to this folder · Pock Drive"`)
	lacks(body, "1 item")

	// A dead link says so, and nothing more.
	body, _ = page("/s/not-a-real-token")
	has(body, `<title>Link unavailable · Pock Drive</title>`)
	lacks(body, "Site walk")
}
