package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Files by path, for readers that compose relative references onto URLs
// (rosetta's URL resolver: a stage's `../props/chair.usd`): the file's path
// is the last part of its URL, so `/api/v1/files/{folder}/Projects/A/stage.usd`
// and `../B/x.usd` compose to `/api/v1/files/{folder}/Projects/B/x.usd`.
// Nothing composes above the folder: that would leave the route.

// urlSegments is the request path below prefix, one decoded name per
// segment. A segment that decodes to something with a slash, or to "." or
// "..", isn't a name.
func urlSegments(r *http.Request, prefix string) ([]string, bool) {
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix+"/")
	if !ok || rest == "" {
		return nil, false
	}
	var segs []string
	for _, raw := range strings.Split(rest, "/") {
		seg, err := url.PathUnescape(raw)
		if err != nil || seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\\x00") {
			return nil, false
		}
		segs = append(segs, seg)
	}
	return segs, true
}

// fileByPath answers GET /api/v1/files/{folder}/{path…}: a redirect to the
// file's bytes (presigned, like /nodes/{id}/content, Range included), with
// the person's own access and the same audit. Missing, unreadable, a folder
// or trashed are all 404, so a path tells nothing about what can't be read.
func (h *Server) fileByPath(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	notFound := func() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "no readable file at that path"})
	}
	folder, err := uuid.Parse(chi.URLParam(r, "folder"))
	if err != nil {
		notFound()
		return
	}
	prefix := "/api/v1/files/"
	if strings.HasPrefix(r.URL.EscapedPath(), prefix+"n/") {
		prefix += "n/"
	}
	segs, ok := urlSegments(r, prefix+chi.URLParam(r, "folder"))
	if !ok {
		notFound()
		return
	}
	n, rest, err := h.S.ResolveUnder(core.ForContent(r.Context()), a, folder, segs)
	switch {
	case errors.Is(err, core.ErrNotFound), errors.Is(err, core.ErrForbidden):
		notFound()
		return
	case err != nil:
		h.fail(w, r, err)
		return
	}
	if len(rest) > 0 {
		notFound()
		return
	}
	if n.Kind != "file" {
		notFound()
		return
	}
	u, err := h.S.ContentURL(r.Context(), a, n.ID, "", "inline")
	if errors.Is(err, core.ErrNotFound) || errors.Is(err, core.ErrForbidden) {
		notFound()
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, u)
}
