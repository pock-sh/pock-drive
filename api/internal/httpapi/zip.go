package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) restoreVersion(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		vid, err := pathID(r, "version_id")
		if err != nil {
			return err
		}
		n, err := h.S.RestoreVersion(r.Context(), a, id, vid)
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})(w, r)
}

func (h *Server) zipNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.PlanZip(r.Context(), a, []uuid.UUID{id}, r.URL.Query().Get("name"))
		if err != nil {
			return err
		}
		h.streamZip(w, r, p)
		return nil
	})(w, r)
}

func (h *Server) zipMany(w http.ResponseWriter, r *http.Request) {
	var ids []uuid.UUID
	for _, s := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		id, err := uuid.Parse(s)
		if err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "ids must be item ids"})
			return
		}
		ids = append(ids, id)
	}
	p, err := h.S.PlanZip(r.Context(), ActorFrom(r.Context()), ids, r.URL.Query().Get("name"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.streamZip(w, r, p)
}

func (h *Server) publicZip(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	folder, err := queryID(r, "folder_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.S.PlanLinkZip(r.Context(), l, folder, clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.streamZip(w, r, p)
}

// streamZip sends the archive. When every CRC is known the archive is laid
// out in advance: exact Content-Length, one byte range per request and
// If-Range, so the browser can resume it. Otherwise it streams with no
// length. Either way, once bytes are flowing an error can only cut the
// connection short; the browser then reports a failed download.
func (h *Server) streamZip(w http.ResponseWriter, r *http.Request, p *core.ZipPlan) {
	hd := w.Header()
	hd.Set("Content-Type", "application/zip")
	hd.Set("Content-Disposition", blob.ContentDisposition("attachment", p.Name))
	if !p.Exact() {
		hd.Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK) // length unknown until it's streamed
			return
		}
		if err := h.S.RecordZip(r.Context(), p); err != nil {
			h.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		if err := h.S.WriteZip(r.Context(), w, p); err != nil && r.Context().Err() == nil {
			h.Log.Error("zip stream failed", "files", len(p.Entries), "err", err)
			panic(http.ErrAbortHandler)
		}
		return
	}
	l := p.Layout()
	etag := p.ETag()
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("Accept-Ranges", "bytes")
	hd.Set("ETag", etag)
	start, end := int64(0), l.Size-1
	status := http.StatusOK
	rng, first := effectiveRange(r, etag) // a changed folder is sent whole
	if rng != "" {
		a, b, ok := parseRange(rng, l.Size)
		if !ok {
			hd.Set("Content-Range", "bytes */"+strconv.FormatInt(l.Size, 10))
			writeJSON(w, http.StatusRequestedRangeNotSatisfiable, map[string]string{"error": "invalid_range", "message": "one byte range per request"})
			return
		}
		start, end, status = a, b, http.StatusPartialContent
		hd.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, l.Size))
	}
	if first {
		if err := h.S.RecordZip(r.Context(), p); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	hd.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if err := h.S.WriteZipRange(r.Context(), w, l, start, end); err != nil && r.Context().Err() == nil {
		h.Log.Error("zip range failed", "files", len(p.Entries), "start", start, "end", end, "err", err)
		panic(http.ErrAbortHandler)
	}
}

// parseRange reads one "bytes=a-b", "bytes=a-" or "bytes=-n" range.
func parseRange(h string, size int64) (int64, int64, bool) {
	if !singleRange.MatchString(h) || size == 0 {
		return 0, 0, false
	}
	a, b, _ := strings.Cut(strings.TrimPrefix(h, "bytes="), "-")
	if a == "" {
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n == 0 {
			return 0, 0, false
		}
		return max(size-n, 0), size - 1, true
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if b != "" {
		if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
			return 0, 0, false
		}
		end = min(end, size-1)
	}
	return start, end, true
}
