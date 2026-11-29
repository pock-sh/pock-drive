package dav

import (
	"bufio"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// ---- Request bodies ----

// propNames collects the element names inside <prop>.
type propNames []xml.Name

func (p *propNames) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			*p = append(*p, t.Name)
			if err := d.Skip(); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

type propfindBody struct {
	XMLName  xml.Name  `xml:"DAV: propfind"`
	AllProp  *struct{} `xml:"DAV: allprop"`
	PropName *struct{} `xml:"DAV: propname"`
	Prop     propNames `xml:"DAV: prop"`
}

type proppatchBody struct {
	XMLName xml.Name `xml:"DAV: propertyupdate"`
	Set     []struct {
		Prop propNames `xml:"DAV: prop"`
	} `xml:"DAV: set"`
	Remove []struct {
		Prop propNames `xml:"DAV: prop"`
	} `xml:"DAV: remove"`
}

// readXML decodes a small XML body; an empty body leaves v alone.
func readXML(r *http.Request, v any) (bool, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(b)) == "" {
		return false, nil
	}
	if err := xml.Unmarshal(b, v); err != nil {
		return false, &core.Error{Code: core.ErrInvalid, Msg: "invalid XML body: " + err.Error()}
	}
	return true, nil
}

// ---- Properties ----

const davNS = "DAV:"

// live are the properties the drive keeps, in allprop order. Locks are
// only listed when asked for (lockdiscovery costs a query).
var live = []string{"creationdate", "displayname", "getcontentlength", "getcontenttype", "getetag", "getlastmodified",
	"resourcetype", "supportedlock"}

// entry is one resource in a multistatus response.
type entry struct {
	href     string
	name     string
	dir      bool
	size     int64
	mime     string
	etag     string
	created  time.Time
	modified time.Time
	id       *uuid.UUID // the node locks are held on
}

// entryFor describes c (a shortcut by its own name, with its target's
// properties). A generated file that isn't built yet is listed with its
// estimated length and no ETag; listing never builds it, and a GET returns
// the exact bytes with an exact Content-Length.
func entryFor(href, name string, c *res) entry {
	e := entry{href: href, name: name, dir: c.dir()}
	if n := c.node; n != nil {
		e.created, e.modified = n.CreatedAt, n.UpdatedAt
		if n.ModifiedAt != nil {
			e.modified = n.ModifiedAt.Time // the client's own date (core/modtime.go)
		}
		if n.Kind == "file" {
			e.size, e.mime, e.etag = n.Size, n.Mime, etagOf(n)
			if n.CurrentVersion != nil {
				e.size = n.CurrentVersion.Size
			}
		}
		if c.gen == nil { // nothing can lock a generated entry
			id := n.ID // locks are on the real item, even seen through a shortcut
			e.id = &id
		}
	} else if hd := c.held; hd != nil {
		e.created, e.modified = hd.Modified, hd.Modified
		if !e.dir {
			e.size, e.mime, e.etag = hd.Size, hd.Mime, hd.ETag()
		}
	} else {
		// A virtual folder dates from its newest item.
		for _, it := range c.shared {
			if it.Node.UpdatedAt.After(e.modified) {
				e.modified = it.Node.UpdatedAt
			}
			if e.created.IsZero() || it.Node.CreatedAt.Before(e.created) {
				e.created = it.Node.CreatedAt
			}
		}
	}
	if e.modified.IsZero() {
		e.created, e.modified = time.Unix(0, 0), time.Unix(0, 0)
	}
	if e.mime == "" && !e.dir {
		e.mime = "application/octet-stream"
	}
	return e
}

// value renders a live property, or false when the resource hasn't it.
func (e *entry) value(name string, locks []core.DAVLock, h *Handler) (string, bool) {
	switch name {
	case "creationdate":
		return e.created.UTC().Format(time.RFC3339), true
	case "displayname":
		return esc(e.name), true
	case "getcontentlength":
		return strconv.FormatInt(e.size, 10), !e.dir
	case "getcontenttype":
		return esc(e.mime), !e.dir
	case "getetag":
		return esc(e.etag), !e.dir && e.etag != ""
	case "getlastmodified":
		return e.modified.UTC().Format(http.TimeFormat), true
	case "resourcetype":
		if e.dir {
			return "<D:collection/>", true
		}
		return "", true
	case "supportedlock":
		return `<D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>` +
			`<D:lockentry><D:lockscope><D:shared/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>`, true
	case "lockdiscovery":
		var b strings.Builder
		for _, l := range locks {
			b.WriteString(h.activeLock(&l, e.href))
		}
		return b.String(), true
	}
	return "", false
}

func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// element writes <name>value</name> in its namespace.
func element(n xml.Name, value string) string {
	tag, attr := "D:"+n.Local, ""
	if n.Space != davNS {
		tag, attr = "x:"+n.Local, ` xmlns:x="`+esc(n.Space)+`"`
		if n.Space == "" {
			tag, attr = n.Local, ` xmlns=""`
		}
	}
	if value == "" {
		return "<" + tag + attr + "/>"
	}
	return "<" + tag + attr + ">" + value + "</" + tag + ">"
}

// multistatus streams a 207 response.
type multistatus struct {
	w       *bufio.Writer
	flusher http.Flusher
	n       int
}

func startMultistatus(w http.ResponseWriter) *multistatus {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusMultiStatus)
	m := &multistatus{w: bufio.NewWriterSize(w, 32<<10)}
	m.flusher, _ = w.(http.Flusher)
	m.w.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n" + `<D:multistatus xmlns:D="DAV:">`)
	return m
}

// response writes one resource: what it has with 200, what it hasn't 404.
func (m *multistatus) response(href string, ok, missing []string) {
	m.w.WriteString("<D:response><D:href>" + esc(href) + "</D:href>")
	if len(ok) > 0 {
		m.w.WriteString("<D:propstat><D:prop>" + strings.Join(ok, "") + "</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>")
	}
	if len(missing) > 0 {
		m.w.WriteString("<D:propstat><D:prop>" + strings.Join(missing, "") + "</D:prop><D:status>HTTP/1.1 404 Not Found</D:status></D:propstat>")
	}
	m.w.WriteString("</D:response>")
	if m.n++; m.n%200 == 0 {
		_ = m.w.Flush()
		if m.flusher != nil {
			m.flusher.Flush()
		}
	}
}

func (m *multistatus) close() error {
	m.w.WriteString("</D:multistatus>\n")
	return m.w.Flush()
}

// ---- PROPFIND ----

// propfind answers Depth 0 or 1; Depth infinity is refused (RFC 4918
// 9.1, propfind-finite-depth), so a client walks the tree a folder at a
// time. A folder's children come a page at a time from the same listing
// query as the web app, streamed into the response.
func (h *Handler) propfind(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	depth := r.Header.Get("Depth")
	if strings.EqualFold(depth, "infinity") {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, err := io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?><D:error xmlns:D="DAV:"><D:propfind-finite-depth/></D:error>`)
		return err
	}
	var body propfindBody
	has, err := readXML(r, &body)
	if err != nil {
		return err
	}
	if noise(segs) {
		return core.ErrNotFound
	}
	want, names := []xml.Name(nil), body.PropName != nil
	if has && body.AllProp == nil && !names {
		want = body.Prop
	}
	t, err := h.resolve(r.Context(), a, segs)
	if err != nil {
		return err
	}
	if !t.exists() {
		return core.ErrNotFound
	}
	var l *listing
	if t.dir() && depth != "0" {
		if l, err = h.list(r.Context(), a, t); err != nil {
			return err
		}
	}
	name := "Pock Drive"
	if len(segs) > 0 {
		name = segs[len(segs)-1]
	}
	self := entryFor(h.href(segs, t.dir()), name, t)
	// The request's own spelling, so the client matches it to what it asked.
	self.href = r.URL.EscapedPath()
	if t.dir() && !strings.HasSuffix(self.href, "/") {
		self.href += "/"
	}
	m := startMultistatus(w)
	batch := []entry{self}
	flush := func() error {
		if err := h.writeEntries(r.Context(), m, batch, want, names); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}
	if l != nil {
		err := l.each(r.Context(), func(cname string, c *res) error {
			batch = append(batch, entryFor(h.href(append(segs[:len(segs):len(segs)], cname), c.dir()), cname, c))
			if len(batch) >= listPage {
				return flush()
			}
			return nil
		})
		if err != nil {
			// The 207 is under way; cut the connection so the client sees a
			// failed listing rather than a short one.
			h.Log.Error("dav listing failed", "err", err)
			panic(http.ErrAbortHandler)
		}
	}
	if err := flush(); err != nil {
		panic(http.ErrAbortHandler)
	}
	return m.close()
}

// writeEntries renders a batch, looking up locks once for all of them
// when lockdiscovery was asked for.
func (h *Handler) writeEntries(ctx context.Context, m *multistatus, es []entry, want []xml.Name, names bool) error {
	var locks map[uuid.UUID][]core.DAVLock
	for _, n := range want {
		if n.Space == davNS && n.Local == "lockdiscovery" {
			var ids []uuid.UUID
			for _, e := range es {
				if e.id != nil {
					ids = append(ids, *e.id)
				}
			}
			var err error
			if locks, err = h.S.DAVLocksOn(ctx, ids); err != nil {
				return err
			}
			break
		}
	}
	for _, e := range es {
		var ls []core.DAVLock
		if e.id != nil {
			ls = locks[*e.id]
		}
		var ok, missing []string
		switch {
		case names:
			for _, p := range live {
				if _, has := e.value(p, nil, h); has {
					ok = append(ok, element(xml.Name{Space: davNS, Local: p}, ""))
				}
			}
		case want == nil:
			for _, p := range live {
				if v, has := e.value(p, nil, h); has {
					ok = append(ok, element(xml.Name{Space: davNS, Local: p}, v))
				}
			}
		default:
			for _, n := range want {
				if n.Space == davNS {
					if v, has := e.value(n.Local, ls, h); has {
						ok = append(ok, element(n, v))
						continue
					}
				}
				missing = append(missing, element(n, ""))
			}
		}
		m.response(e.href, ok, missing)
	}
	return nil
}

// ---- PROPPATCH ----

// proppatch accepts and ignores property changes: the drive keeps no dead
// properties, and Finder (setting times or Finder info) only needs to hear
// that it worked.
func (h *Handler) proppatch(w http.ResponseWriter, r *http.Request, a core.Actor, segs []string) error {
	if !noise(segs) {
		t, err := h.resolve(r.Context(), a, segs)
		if err != nil {
			return err
		}
		if !t.exists() {
			return core.ErrNotFound
		}
		if t.gen != nil || t.held != nil {
			// Finder setting times on what it just saved to a generated
			// folder that takes its write-backs: answered, nothing kept.
			wt, err := h.wbAt(r.Context(), a, t)
			if err != nil {
				return err
			}
			if wt == nil {
				return errGenerated
			}
			return h.proppatchReply(w, r)
		}
		if n := t.item(); n != nil {
			if err := h.S.CheckUnsealed(r.Context(), n.ID); err != nil {
				return err
			}
			// Windows' Win32LastModifiedTime (modtime.go): kept as the
			// client modified time when the caller may edit the item.
			if mt, ok := proppatchModTime(r); ok {
				h.keepModTime(r.Context(), a, n.ID, mt)
			}
		}
	}
	return h.proppatchReply(w, r)
}

// proppatchReply says every property in the request was set.
func (h *Handler) proppatchReply(w http.ResponseWriter, r *http.Request) error {
	var body proppatchBody
	if _, err := readXML(r, &body); err != nil {
		return err
	}
	var ok []string
	for _, s := range body.Set {
		for _, n := range s.Prop {
			ok = append(ok, element(n, ""))
		}
	}
	for _, s := range body.Remove {
		for _, n := range s.Prop {
			ok = append(ok, element(n, ""))
		}
	}
	m := startMultistatus(w)
	m.response(r.URL.EscapedPath(), ok, nil)
	return m.close()
}
