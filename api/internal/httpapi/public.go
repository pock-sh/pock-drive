package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Public share-link routes: no account, the link token is the credential.

func linkCookie(l *core.PublicLink) string { return "drive_link_" + l.ID.String() }

// visitorCookie tells one share-link visitor's opens from another's (the
// sharing activity view counts visitors). Random, nothing else in it.
const visitorCookie = "drive_visitor"

// resolveLink resolves the token or slug and reads the visitor cookie.
func (h *Server) resolveLink(w http.ResponseWriter, r *http.Request) (*core.PublicLink, bool) {
	l, err := h.S.ResolveLink(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		h.fail(w, r, err)
		return nil, false
	}
	if c, err := r.Cookie(visitorCookie); err == nil && len(c.Value) <= 64 {
		l.Visitor = c.Value
	}
	return l, true
}

// unlocked: no password, the unlock cookie, or a signed-in member who can
// open the item anyway.
func (h *Server) unlocked(r *http.Request, l *core.PublicLink) bool {
	if c, _ := r.Cookie(linkCookie(l)); !l.HasPassword || (c != nil && h.S.Unlocked(l, c.Value)) {
		return true
	}
	h.member(r, l)
	return l.Member != nil
}

// member notes a signed-in person (session cookie, still allowed in by
// central access control) who can open the link's item without it.
func (h *Server) member(r *http.Request, l *core.PublicLink) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return
	}
	u, err := h.S.SessionUser(r.Context(), c.Value)
	if err != nil {
		return
	}
	if dec, err := h.decide(r.Context(), u); err != nil || !dec.Allowed {
		return
	}
	if ok, manage := h.S.LinkMember(r.Context(), l, u); ok {
		l.Member, l.CanManage = u, manage
	}
}

// link resolves the token and, for password links, requires the unlock
// cookie (or a signed-in member).
func (h *Server) link(w http.ResponseWriter, r *http.Request) (*core.PublicLink, bool) {
	l, ok := h.resolveLink(w, r)
	if !ok {
		return nil, false
	}
	if !h.unlocked(r, l) {
		h.fail(w, r, &core.Error{Code: core.ErrLinkPassword, Msg: "this link needs a password"})
		return nil, false
	}
	return l, true
}

func (h *Server) setUnlock(w http.ResponseWriter, r *http.Request, l *core.PublicLink, v string) {
	http.SetCookie(w, &http.Cookie{Name: linkCookie(l), Value: v, Path: "/api/public/links/" + chi.URLParam(r, "token"),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, MaxAge: 12 * 3600})
}

// publicLink is the share page opening: what the link is and, once it's
// unlocked, its item. Opening is recorded (the link's activity), and a
// signed-in member who can manage the item's links is told so.
func (h *Server) publicLink(w http.ResponseWriter, r *http.Request) {
	l, ok := h.resolveLink(w, r)
	if !ok {
		return
	}
	n, err := h.S.LinkNode(r.Context(), l)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if l.Visitor == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		l.Visitor = "v" + base64.RawURLEncoding.EncodeToString(b)
		http.SetCookie(w, &http.Cookie{Name: visitorCookie, Value: l.Visitor, Path: "/api/public/", HttpOnly: true, Secure: true,
			SameSite: http.SameSiteLaxMode, MaxAge: 400 * 24 * 3600})
	}
	h.member(r, l)
	if c, _ := r.Cookie(linkCookie(l)); l.HasPassword && l.Member == nil && (c == nil || !h.S.Unlocked(l, c.Value)) {
		pwOut := map[string]any{"mode": l.Mode, "requires_password": true, "name": n.Name}
		if l.Label != nil && *l.Label != "" {
			pwOut["label"] = *l.Label
		}
		if l.ThemeJSON != nil && json.Valid([]byte(*l.ThemeJSON)) {
			pwOut["theme"] = json.RawMessage(*l.ThemeJSON)
		}
		writeJSON(w, 200, pwOut)
		return
	}
	if l.HasPassword && l.Member != nil {
		// The member's next requests (listing, previews) go through as unlocked.
		h.setUnlock(w, r, l, h.S.MemberUnlock(l))
	}
	h.S.RecordLinkOpen(r.Context(), l, clientIP(r), r.UserAgent())
	// uses_limited: downloads through the link are counted against a limit, so
	// the page offers no way to save parts of a file outside that count (the
	// archive viewer's single-entry downloads).
	out := map[string]any{"mode": l.Mode, "requires_password": false, "node": n, "expires_at": l.ExpiresAt, "uses_limited": l.MaxUses != nil}
	if l.Slug != nil && *l.Slug != "" {
		out["slug"] = *l.Slug
	}
	if l.Label != nil && *l.Label != "" {
		out["label"] = *l.Label
	}
	if l.CustomHost != nil && *l.CustomHost != "" {
		out["custom_host"] = *l.CustomHost
	}
	if l.ThemeJSON != nil && json.Valid([]byte(*l.ThemeJSON)) {
		out["theme"] = json.RawMessage(*l.ThemeJSON)
	}
	if l.Message != nil {
		// Only once unlocked: the message can say what the password protects.
		out["message"] = *l.Message
	}
	if l.Member != nil {
		m := map[string]any{"name": l.Member.Name, "node_id": l.NodeID, "can_manage": l.CanManage, "skipped_password": l.HasPassword}
		if l.CanManage {
			m["link_id"] = l.ID
		}
		out["member"] = m
	}
	writeJSON(w, 200, out)
}

func (h *Server) publicUnlock(w http.ResponseWriter, r *http.Request) {
	l, ok := h.resolveLink(w, r)
	if !ok {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	v, err := h.S.CheckLinkPassword(r.Context(), l, in.Password, clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.setUnlock(w, r, l, v)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) publicChildren(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	folder, err := queryID(r, "folder_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ns, err := h.S.LinkChildren(r.Context(), l, folder)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ns))
}

func (h *Server) publicSearch(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	q := r.URL.Query().Get("q")
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode != "exact" && mode != "semantic" && mode != "hybrid" {
		mode = ""
	}
	ns, err := h.S.LinkSearch(r.Context(), l, q, mode)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ns))
}

func (h *Server) publicContent(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	node, err := queryID(r, "node_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, err := h.S.LinkContentURL(r.Context(), l, node, r.URL.Query().Get("disposition"), clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, u)
}

func (h *Server) publicThumbnail(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	node, err := queryID(r, "node_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if c, err := h.S.LinkDownload(r.Context(), l, node, clientIP(r), r.UserAgent()); err == nil {
		targetID := l.NodeID
		if node != nil {
			targetID = *node
		}
		if h.serveExtensionThumbnail(w, r, targetID, c) {
			return
		}
	}
	u, err := h.S.LinkThumbnailURL(r.Context(), l, node)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, u)
}

func (h *Server) publicUploadStart(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	var in struct {
		core.UploadIn
		core.LinkSessionIn // session_id, uploader_name (notifications.go)
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	t, err := h.S.StartLinkUpload(r.Context(), l, in.UploadIn, in.LinkSessionIn, clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *Server) publicUploadComplete(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	var in completeIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	n, err := h.S.CompleteLinkUpload(r.Context(), l, id, in.Parts, clientIP(r), r.UserAgent())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"name": n.Name, "size": n.Size})
}

// publicUpload runs fn for an upload id on an upload link.
func (h *Server) publicUpload(fn func(w http.ResponseWriter, r *http.Request, l *core.PublicLink, id uuid.UUID) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l, ok := h.link(w, r)
		if !ok {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			h.fail(w, r, core.ErrNotFound)
			return
		}
		if err := fn(w, r, l, id); err != nil {
			h.fail(w, r, err)
		}
	}
}

func (h *Server) publicUploadState(w http.ResponseWriter, r *http.Request) {
	h.publicUpload(func(w http.ResponseWriter, r *http.Request, l *core.PublicLink, id uuid.UUID) error {
		st, err := h.S.LinkUploadState(r.Context(), l, id, clientIP(r), r.UserAgent())
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, st)
		return nil
	})(w, r)
}

func (h *Server) publicUploadParts(w http.ResponseWriter, r *http.Request) {
	h.publicUpload(func(w http.ResponseWriter, r *http.Request, l *core.PublicLink, id uuid.UUID) error {
		var in partsIn
		if err := decode(r, &in); err != nil {
			return err
		}
		ps, err := h.S.LinkUploadPartURLs(r.Context(), l, id, in.Numbers, clientIP(r), r.UserAgent())
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"parts": ps})
		return nil
	})(w, r)
}

func (h *Server) publicUploadAbort(w http.ResponseWriter, r *http.Request) {
	h.publicUpload(func(w http.ResponseWriter, r *http.Request, l *core.PublicLink, id uuid.UUID) error {
		if err := h.S.AbortLinkUpload(r.Context(), l, id, clientIP(r), r.UserAgent()); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

// ---- Rate limiting for public routes (per client IP, fixed window) ----

type limiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	start  time.Time
	counts map[string]int
}

func newLimiter(limit int, window time.Duration) *limiter {
	if limit <= 0 {
		limit = 120
	}
	return &limiter{limit: limit, window: window, start: time.Now(), counts: map[string]int{}}
}

func (l *limiter) allow(key string) bool {
	return l.allowUpTo(key, l.limit)
}

// allowUpTo is allow with this key's own limit per window.
func (l *limiter) allowUpTo(key string, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.start) > l.window {
		l.start, l.counts = time.Now(), map[string]int{}
	}
	l.counts[key]++
	return l.counts[key] <= limit
}

func (h *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.limiter.allow(clientIP(r)) {
			w.Header().Set("Retry-After", "60")
			h.fail(w, r, core.ErrRateLimited)
			return
		}
		next.ServeHTTP(w, r)
	})
}
