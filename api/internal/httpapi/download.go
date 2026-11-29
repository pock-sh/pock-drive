package httpapi

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/smithy-go"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

var singleRange = regexp.MustCompile(`^bytes=(\d+-\d*|-\d+)$`)

// effectiveRange is the Range to honour: none when If-Range names another
// version (or is a date), so a resume never splices two different files.
// first is false for a resumed download (a range not starting at 0), which
// isn't audited or counted again.
func effectiveRange(r *http.Request, etag string) (rng string, first bool) {
	rng = r.Header.Get("Range")
	if ir := r.Header.Get("If-Range"); ir != "" && ir != etag {
		rng = ""
	}
	return rng, r.Method != http.MethodHead && (rng == "" || strings.HasPrefix(rng, "bytes=0-"))
}

// serveContent streams a version through the API: one byte range per
// request, If-Range so a resume never splices two different versions, and
// a strong ETag. disposition "attachment" makes it a download.
func (h *Server) serveContent(w http.ResponseWriter, r *http.Request, c *core.Content, disposition string) error {
	etag := c.ETag()
	hd := w.Header()
	hd.Set("ETag", etag)
	hd.Set("Accept-Ranges", "bytes")
	hd.Set("Cache-Control", "private, max-age=31536000, immutable") // a version never changes
	if c.ResultKey != "" || c.Tag != "" {
		hd.Set("Cache-Control", "private, no-cache")
	}
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if c.SHA256 != nil {
		if raw, err := hex.DecodeString(*c.SHA256); err == nil {
			hd.Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(raw)+":")
		}
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	rng, first := effectiveRange(r, etag)
	if rng != "" && !singleRange.MatchString(rng) {
		hd.Set("Content-Range", "bytes */"+strconv.FormatInt(c.Size, 10))
		writeJSON(w, http.StatusRequestedRangeNotSatisfiable, map[string]string{"error": "invalid_range", "message": "one byte range per request"})
		return nil
	}
	mime := c.Mime
	if disposition == "attachment" {
		// Same origin as the app: never let user bytes be rendered here. A
		// download says what it is only for passive types (images, media,
		// PDF, plain text, JSON); anything a browser could run stays
		// octet-stream, and nosniff, the sandbox and the attachment hold.
		if !attachmentTyped(mime) {
			mime = "application/octet-stream"
		}
		hd.Set("Content-Disposition", blob.ContentDisposition("attachment", c.Name))
	}
	if c.Size == 0 {
		if first {
			if err := c.Record(r.Context()); err != nil {
				return err
			}
		}
		hd.Set("Content-Type", mime)
		hd.Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return nil
	}
	obj, err := h.S.Blob.OpenRange(r.Context(), c.Key, rng)
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "InvalidRange" {
		hd.Set("Content-Range", "bytes */"+strconv.FormatInt(c.Size, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}
	if err != nil {
		return err
	}
	defer obj.Body.Close()
	if first {
		if err := c.Record(r.Context()); err != nil {
			return err
		}
	}
	hd.Set("Content-Type", mime)
	hd.Set("Content-Length", strconv.FormatInt(obj.Length, 10))
	status := http.StatusOK
	if obj.ContentRange != "" {
		hd.Set("Content-Range", obj.ContentRange)
		status = http.StatusPartialContent
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return nil
	}
	if _, err := io.Copy(w, obj.Body); err != nil {
		panic(http.ErrAbortHandler) // headers are sent: cut the connection so the client sees a short read
	}
	return nil
}

// attachmentTyped: a download's own type is sent for passive types only.
func attachmentTyped(m string) bool {
	base, params, _ := strings.Cut(strings.ToLower(strings.TrimSpace(m)), ";")
	base = strings.TrimSpace(base)
	if strings.ContainsAny(base, " \t\r\n,") || strings.ContainsAny(params, "\r\n") {
		return false
	}
	return inlineSafe(base) || base == "application/json"
}

// download is the stable download URL for a file: access is checked on
// every request and an interrupted download resumes with a Range request,
// however long it takes.
func (h *Server) download(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ctx, err := h.inPublication(r, a, id)
		if err != nil {
			return err
		}
		if r.Method == http.MethodHead && id.Version() == 5 {
			n, _, err := h.S.Get(ctx, a, id)
			if err != nil {
				return err
			}
			if n.Generated != nil {
				if r.URL.Query().Get("version") != "" {
					return core.GeneratedNoVersions()
				}
				if n.Kind != "file" {
					return core.ErrInvalid
				}
				hd := w.Header()
				hd.Set("Cache-Control", "private, no-cache")
				hd.Set("Content-Type", "application/octet-stream") // as GET says it
				if attachmentTyped(n.Mime) {
					hd.Set("Content-Type", n.Mime)
				}
				if tag := n.GeneratedETag(); tag != "" {
					hd.Set("ETag", tag)
					hd.Set("Accept-Ranges", "bytes")
					if r.Header.Get("If-None-Match") == tag {
						w.WriteHeader(http.StatusNotModified)
						return nil
					}
					hd.Set("Content-Length", strconv.FormatInt(n.Size, 10))
				}
				w.WriteHeader(http.StatusOK)
				return nil
			}
		}
		c, err := h.S.Download(ctx, a, id, r.URL.Query().Get("version"))
		if err != nil {
			return err
		}
		return h.serveContent(w, r, c, "attachment")
	})(w, r)
}

func (h *Server) publicDownload(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	node, err := queryID(r, "node_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	c, err := h.S.LinkDownload(r.Context(), l, node, clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.serveContent(w, r, c, "attachment"); err != nil {
		h.fail(w, r, err)
	}
}

func inlineSafe(m string) bool {
	switch {
	case m == "image/svg+xml":
		return false
	case strings.HasPrefix(m, "image/"), strings.HasPrefix(m, "video/"), strings.HasPrefix(m, "audio/"),
		m == "application/pdf", m == "text/plain":
		return true
	}
	return false
}
