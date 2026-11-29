package httpapi

import (
	"bytes"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // derivatives are WebP

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Link previews (docs/api.md "Link previews"): a share link pasted into
// Slack, iMessage, Teams, Discord, WhatsApp or LinkedIn unfurls into a card
// with the item's name, type and size, a still (a video's poster frame, a
// drawing's preview, a photo's thumbnail) and, for video, an inline player.
// oEmbed consumers (Notion and the like) get an iframe of /embed/{token}.
// A card never shows more than the link's page does before it's opened, and
// share pages are kept out of search engines.

const (
	// cardWidth is the widest still a card needs (Facebook's and LinkedIn's
	// large image is 1200 wide).
	cardWidth = 1200
)

// linkToken reads the token from /s/{token}[/...] and /embed/{token}.
func linkToken(p string) (string, bool) {
	for _, prefix := range []string{"/s/", "/embed/"} {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			tok, _, _ := strings.Cut(rest, "/")
			return tok, tok != "" && len(tok) <= 128
		}
	}
	return "", false
}

// sharePage serves the web app for a share or embed path with the link's
// card in its head. Everything else in the app may only be framed by itself.
func (h *Server) sharePage(w http.ResponseWriter, r *http.Request, index string) {
	hd := w.Header()
	hd.Set("Cache-Control", "no-cache")
	tok, isLink := linkToken(r.URL.Path)
	if !strings.HasPrefix(r.URL.Path, "/embed/") {
		hd.Set("Content-Security-Policy", "frame-ancestors 'self'")
	}
	page, err := os.ReadFile(index)
	if err != nil {
		http.Error(w, "the web app isn't built", http.StatusInternalServerError)
		return
	}
	if isLink {
		hd.Set("X-Robots-Tag", "noindex, nofollow")
		page = injectHead(page, h.cardTags(r, tok))
	}
	hd.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

// injectHead replaces the page's <title> with tags (or adds them to <head>).
func injectHead(page []byte, tags string) []byte {
	if i, j := bytes.Index(page, []byte("<title>")), bytes.Index(page, []byte("</title>")); i >= 0 && j > i {
		return append(append(append([]byte{}, page[:i]...), tags...), page[j+len("</title>"):]...)
	}
	if i := bytes.Index(page, []byte("</head>")); i >= 0 {
		return append(append(append([]byte{}, page[:i]...), tags...), page[i:]...)
	}
	return page
}

type card struct {
	title, desc string
	tags        [][2]string // property/name, content
	oembed      string
}

func (c *card) meta(k, v string) { c.tags = append(c.tags, [2]string{k, v}) }

func (c *card) render() string {
	var b strings.Builder
	b.WriteString("<title>" + html.EscapeString(c.title) + "</title>\n")
	b.WriteString(`<meta name="robots" content="noindex, nofollow" />` + "\n")
	b.WriteString(`<meta name="description" content="` + html.EscapeString(c.desc) + `" />` + "\n")
	for _, t := range c.tags {
		attr := "property"
		if strings.HasPrefix(t[0], "twitter:") {
			attr = "name"
		}
		b.WriteString(`<meta ` + attr + `="` + t[0] + `" content="` + html.EscapeString(t[1]) + `" />` + "\n")
	}
	if c.oembed != "" {
		b.WriteString(`<link rel="alternate" type="application/json+oembed" href="` + html.EscapeString(c.oembed) +
			`" title="` + html.EscapeString(c.title) + `" />` + "\n")
	}
	return b.String()
}

// cardTags are the head tags for a link: Open Graph, Twitter and oEmbed.
func (h *Server) cardTags(r *http.Request, tok string) string {
	base := strings.TrimRight(h.Cfg.PublicURL, "/")
	pageURL := base + "/s/" + url.PathEscape(tok)
	c := &card{title: "Link unavailable · " + h.brandName(), desc: "This " + h.brandName() + " link has expired or been turned off."}
	c.meta("og:site_name", h.brandName())
	c.meta("og:url", pageURL)
	l, err := h.S.ResolveLink(r.Context(), tok)
	var lc *core.LinkCard
	if err == nil {
		lc, err = h.S.LinkCard(r.Context(), l)
	}
	if err != nil {
		c.meta("og:title", c.title)
		c.meta("og:description", c.desc)
		c.meta("twitter:card", "summary")
		return c.render()
	}
	n := lc.Node
	c.title = n.Name
	c.desc = describe(lc, h.brandName())
	c.oembed = base + "/api/oembed?format=json&url=" + url.QueryEscape(pageURL)
	c.meta("og:title", n.Name)
	c.meta("og:description", c.desc)
	pub := base + "/api/public/links/" + url.PathEscape(tok)
	content := pub + "/content?disposition=inline"
	twitter := "summary"
	switch {
	case lc.Password || lc.Mode == "upload" || n.Kind == "folder":
		c.meta("og:type", "website")
	case strings.HasPrefix(n.Mime, "video/"):
		c.meta("og:type", "video.other")
		c.meta("og:video", content)
		c.meta("og:video:secure_url", content)
		c.meta("og:video:type", n.Mime)
		w, hh := playerSize(lc, 1280)
		if lc.Width > 0 {
			c.meta("og:video:width", strconv.Itoa(lc.Width))
			c.meta("og:video:height", strconv.Itoa(lc.Height))
		}
		twitter = "player"
		c.meta("twitter:player", base+"/embed/"+url.PathEscape(tok))
		c.meta("twitter:player:width", strconv.Itoa(w))
		c.meta("twitter:player:height", strconv.Itoa(hh))
		c.meta("twitter:player:stream", content)
		c.meta("twitter:player:stream:content_type", n.Mime)
	case strings.HasPrefix(n.Mime, "audio/"):
		c.meta("og:type", "music.song")
		c.meta("og:audio", content)
		c.meta("og:audio:type", n.Mime)
	default:
		c.meta("og:type", "website")
	}
	if lc.ImageKey != "" {
		img := pub + "/card.jpg"
		c.meta("og:image", img)
		c.meta("og:image:secure_url", img)
		c.meta("og:image:type", "image/jpeg")
		c.meta("og:image:alt", n.Name)
		if lc.Width > 0 && lc.Height > 0 {
			w, hh := fit(lc.Width, lc.Height, cardWidth)
			c.meta("og:image:width", strconv.Itoa(w))
			c.meta("og:image:height", strconv.Itoa(hh))
		}
		c.meta("twitter:image", img)
		if twitter == "summary" {
			twitter = "summary_large_image"
		}
	}
	c.meta("twitter:card", twitter)
	c.meta("twitter:title", n.Name)
	c.meta("twitter:description", c.desc)
	return c.render()
}

// describe is the card's one line: "Video · 12.7 MB · 0:42".
func describe(lc *core.LinkCard, siteName string) string {
	n := lc.Node
	switch {
	case lc.Password:
		return "Password protected · " + siteName
	case lc.Mode == "upload":
		return "Upload files to this folder · " + siteName
	case n.Kind == "folder":
		if lc.Items == 1 {
			return "Folder · 1 item · " + siteName
		}
		return "Folder · " + strconv.Itoa(lc.Items) + " items · " + siteName
	}
	parts := []string{kindLabel(n.Name, n.Mime), sizeLabel(n.Size)}
	if lc.Duration > 0 {
		parts = append(parts, durationLabel(lc.Duration))
	}
	if lc.Width > 0 && lc.Height > 0 && strings.HasPrefix(n.Mime, "video/") {
		parts = append(parts, fmt.Sprintf("%d×%d", lc.Width, lc.Height))
	}
	return strings.Join(parts, " · ") + " · " + siteName
}

func kindLabel(name, mimeType string) string {
	ext := strings.ToUpper(strings.TrimPrefix(path.Ext(name), "."))
	switch {
	case strings.HasPrefix(mimeType, "video/"):
		return "Video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "Audio"
	case strings.HasPrefix(mimeType, "image/"):
		return "Image"
	case mimeType == "application/pdf":
		return "PDF"
	case ext != "" && len(ext) <= 5:
		return ext + " file"
	}
	return "File"
}

// sizeLabel matches the web app: 1024-based, "12.7 MB".
func sizeLabel(n int64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatInt(n, 10) + " bytes"
	}
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if v >= 100 {
		s = strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strings.TrimSuffix(s, ".0") + " " + units[i]
}

func durationLabel(sec float64) string {
	t := int(math.Round(sec))
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

// fit scales w×h to at most maxW wide, keeping the aspect.
func fit(w, h, maxW int) (int, int) {
	if w <= maxW {
		return w, h
	}
	return maxW, int(math.Round(float64(h) * float64(maxW) / float64(w)))
}

// playerSize is a video's frame for an embed, at most maxW wide (16:9 when
// the size isn't known).
func playerSize(lc *core.LinkCard, maxW int) (int, int) {
	if lc.Width <= 0 || lc.Height <= 0 {
		return maxW, maxW * 9 / 16
	}
	return fit(lc.Width, lc.Height, maxW)
}

// publicCard is the card's still as a JPEG (WebP isn't read everywhere a
// link is pasted), at most 1200 wide, transparency on white. Password and
// upload links have none.
func (h *Server) publicCard(w http.ResponseWriter, r *http.Request) {
	l, err := h.S.ResolveLink(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	lc, err := h.S.LinkCard(r.Context(), l)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if lc.ImageKey == "" || lc.Password || lc.Mode == "upload" {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	body, err := h.S.Blob.Open(r.Context(), lc.ImageKey)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer body.Close()
	src, _, err := image.Decode(io.LimitReader(body, 32<<20))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	b := src.Bounds()
	cw, ch := fit(b.Dx(), b.Dy(), cardWidth)
	dst := image.NewRGBA(image.Rect(0, 0, cw, ch))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		h.fail(w, r, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "image/jpeg")
	hd.Set("Content-Length", strconv.Itoa(out.Len()))
	// Short: a revoked link's card shouldn't linger in caches for long.
	hd.Set("Cache-Control", "public, max-age=600")
	hd.Set("X-Robots-Tag", "noindex")
	_, _ = w.Write(out.Bytes())
}

// oembed answers https://oembed.com for a share link: a file as an iframe of
// /embed/{token} ("video" for videos, "rich" otherwise), and a folder,
// password or upload link as a plain link.
func (h *Server) oembed(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if f := q.Get("format"); f != "" && f != "json" {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "not_implemented", "message": "only JSON"})
		return
	}
	u, err := url.Parse(q.Get("url"))
	base, _ := url.Parse(h.Cfg.PublicURL)
	tok, ok := "", false
	if err == nil && base != nil && strings.EqualFold(u.Host, base.Host) {
		tok, ok = linkToken(u.Path)
	}
	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	l, err := h.S.ResolveLink(r.Context(), tok)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	lc, err := h.S.LinkCard(r.Context(), l)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	maxW, maxH := 960, 0
	if v, err := strconv.Atoi(q.Get("maxwidth")); err == nil && v > 0 && v < maxW {
		maxW = v
	}
	if v, err := strconv.Atoi(q.Get("maxheight")); err == nil && v > 0 {
		maxH = v
	}
	root := strings.TrimRight(h.Cfg.PublicURL, "/")
	pub := root + "/api/public/links/" + url.PathEscape(tok)
	n := lc.Node
	out := map[string]any{"version": "1.0", "type": "link", "title": n.Name, "provider_name": h.brandName(), "provider_url": root,
		"cache_age": 600}
	if lc.ImageKey != "" && !lc.Password && lc.Mode != "upload" {
		tw, th := 0, 0
		if lc.Width > 0 && lc.Height > 0 {
			tw, th = fit(lc.Width, lc.Height, cardWidth)
		}
		out["thumbnail_url"] = pub + "/card.jpg"
		if tw > 0 {
			out["thumbnail_width"], out["thumbnail_height"] = tw, th
		}
	}
	embeddable := !lc.Password && lc.Mode != "upload" && n.Kind == "file"
	if embeddable {
		w, hh := 640, 480
		kind := "rich"
		if strings.HasPrefix(n.Mime, "video/") {
			w, hh = playerSize(lc, maxW)
			kind = "video"
		} else if strings.HasPrefix(n.Mime, "audio/") {
			w, hh = maxW, 120
		} else if w > maxW {
			w, hh = maxW, maxW*3/4
		}
		if maxH > 0 && hh > maxH {
			w, hh = int(float64(w)*float64(maxH)/float64(hh)), maxH
		}
		src := root + "/embed/" + url.PathEscape(tok)
		out["type"], out["width"], out["height"] = kind, w, hh
		out["html"] = fmt.Sprintf(`<iframe src="%s" width="%d" height="%d" style="border:0" allow="autoplay; fullscreen; picture-in-picture" allowfullscreen title="%s"></iframe>`,
			html.EscapeString(src), w, hh, html.EscapeString(n.Name))
	}
	w.Header().Set("Cache-Control", "public, max-age=600")
	writeJSON(w, http.StatusOK, out)
}

// spaIndex is the app's index.html under dir.
func spaIndex(dir string) string { return filepath.Join(dir, "index.html") }
