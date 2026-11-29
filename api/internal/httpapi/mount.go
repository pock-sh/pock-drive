package httpapi

import (
	"cmp"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// ---- Device linking (pock-drive/1) ----

// linkStart is unauthenticated: the app asks for a code to show its user.
func (h *Server) linkStart(w http.ResponseWriter, r *http.Request) {
	if !h.limiter.allow("link:" + clientIP(r)) {
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	var in core.DeviceLinkIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	l, err := h.S.StartLink(r.Context(), in, clientIP(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, l)
}

// linkToken is the app polling with its device code; 428 until approved.
func (h *Server) linkToken(w http.ResponseWriter, r *http.Request) {
	if !h.limiter.allow("link:" + clientIP(r)) {
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.S.ClaimLink(r.Context(), in.DeviceCode)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, res)
}

func (h *Server) linkInfo(w http.ResponseWriter, r *http.Request) {
	l, err := h.S.Link(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "code"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, l)
}

func (h *Server) linkDecide(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ReadOnly bool `json:"read_only"`
		}
		if r.ContentLength > 0 {
			if err := decode(r, &in); err != nil {
				h.fail(w, r, err)
				return
			}
		}
		l, err := h.S.DecideLink(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "code"), approve, in.ReadOnly)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, 200, l)
	}
}

// ---- Devices ----

func (h *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	ds, err := h.S.ListDevices(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ds))
}

func (h *Server) adminDevices(w http.ResponseWriter, r *http.Request) {
	ds, err := h.S.AdminDevices(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ds))
}

func (h *Server) revokeDevice(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RevokeDevice(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

// ---- Mount surface (mount tokens only) ----

func requireMountToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := ActorFrom(r.Context()); a.Scope == nil || a.Scope.Kind != "mount" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "link the drive app to use this endpoint"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Server) mountBootstrap(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	base := h.Cfg.PublicURL + "/api/mount/v1"
	writeJSON(w, 200, map[string]any{
		"contract":     core.MountContract,
		"user":         a.User,
		"read_only":    a.Scope.ReadOnly,
		"web_url":      h.Cfg.PublicURL,
		"capabilities": map[string]bool{"write": !a.Scope.ReadOnly, "range_reads": true, "conditional_saves": true, "generated": true},
		"limits":       map[string]int64{"max_range_bytes": 64 << 20, "max_file_bytes": 5 << 40},
		"refresh":      map[string]int{"manifest_seconds": 30, "heartbeat_seconds": 30, "access_recheck_seconds": 15},
		"endpoints": map[string]string{
			"manifest":  base + "/manifest",
			"content":   base + "/nodes/{id}/content",
			"generated": base + "/generated/{id}",
			"heartbeat": base + "/heartbeat",
			"uploads":   h.Cfg.PublicURL + "/api/v1/uploads",
			"stream":    h.Cfg.PublicURL + "/api/v1/stream",
		},
	})
}

func (h *Server) mountManifest(w http.ResponseWriter, r *http.Request) {
	m, err := h.S.BuildManifest(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("ETag", m.ETag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == m.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, 200, m)
}

// mountContent serves file bytes through the API (not a presigned redirect)
// so access is checked on every read. One byte range per request.
func (h *Server) mountContent(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		version, err := queryID(r, "version")
		if err != nil {
			return err
		}
		if r.Method == http.MethodHead && id.Version() == 5 {
			n, ok, err := h.S.MountGenerated(r.Context(), a, id)
			if err != nil {
				return err
			}
			if ok {
				return mountHeadGenerated(w, r, n, version != nil)
			}
		}
		c, err := h.S.MountContent(r.Context(), a, id, version)
		if err != nil {
			return err
		}
		return h.serveContent(w, r, c, "")
	})(w, r)
}

// mountHeadGenerated answers HEAD for a generated file from its listing and
// never builds it: a built file has its exact length and result ETag, one
// not built yet has neither, and a failed one is 502 until its back-off ends.
func mountHeadGenerated(w http.ResponseWriter, r *http.Request, n *core.Node, versioned bool) error {
	if n.Kind != "file" {
		return core.ErrNotFound
	}
	if versioned {
		return core.GeneratedNoVersions()
	}
	g := n.Generated
	if g.State == "failed" {
		return &core.ErrBuildFailed{Step: g.ErrorStep, Message: g.Error}
	}
	hd := w.Header()
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("Content-Type", cmp.Or(n.Mime, "application/octet-stream"))
	hd.Set("X-Content-Type-Options", "nosniff")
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

// mountGenerated lists one generated folder's direct entries. It never
// builds; files not built yet are "offline".
func (h *Server) mountGenerated(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		l, err := h.S.MountGeneratedList(r.Context(), a, id)
		if err != nil {
			return err
		}
		w.Header().Set("ETag", l.ETag)
		w.Header().Set("Cache-Control", "private, no-cache")
		if r.Header.Get("If-None-Match") == l.ETag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		writeJSON(w, 200, l)
		return nil
	})(w, r)
}

// mountPublication lists a publication directory: a folder shortcut inside
// a frozen folder, shown as that publication's own folder (docs/mount.md).
func (h *Server) mountPublication(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		l, err := h.S.MountPublicationList(r.Context(), a, id)
		if err != nil {
			return err
		}
		w.Header().Set("ETag", l.ETag)
		w.Header().Set("Cache-Control", "private, no-cache")
		if r.Header.Get("If-None-Match") == l.ETag {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		writeJSON(w, 200, l)
		return nil
	})(w, r)
}

// refuseMountWrites keeps the drive app to reads under a route group: a
// mount token reads generated files (and so builds them, under the same
// per-person limits) but can't build a whole item or change transforms.
func refuseMountWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := ActorFrom(r.Context())
		if a.Scope != nil && a.Scope.Kind == "mount" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "the drive app can't do this; use the drive website"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Server) mountHeartbeat(w http.ResponseWriter, r *http.Request) {
	var in core.HeartbeatIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.Heartbeat(r.Context(), ActorFrom(r.Context()), in); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
