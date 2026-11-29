package httpapi

import (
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

// Desktop client releases (core/clientreleases.go). The public routes are
// rate limited per IP like every unauthenticated route; publishing is
// limited per account on top of being admin- or capability-only.

const releaseWritesPerHour = 30

var (
	releaseLimitOnce sync.Once
	releaseLimit     *limiter
)

func releaseWriteAllowed(a core.Actor) bool {
	releaseLimitOnce.Do(func() { releaseLimit = newLimiter(releaseWritesPerHour, time.Hour) })
	return a.User != nil && releaseLimit.allow(a.User.ID.String())
}

// clientReleaseRoutes are public: GET /api/client/v1/…
func (h *Server) clientReleaseRoutes(r chi.Router) {
	r.Use(h.rateLimit)
	r.Get("/releases/{file}", h.releaseManifest)
	r.Get("/artifacts/{version}/{file}", h.releaseArtifact)
	r.Get("/download/{platform}", h.releaseDownload)
}

func (h *Server) releaseManifest(w http.ResponseWriter, r *http.Request) {
	channel, ok := strings.CutSuffix(chi.URLParam(r, "file"), ".json")
	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	rel, err := h.S.CurrentRelease(r.Context(), channel)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	etag := `"` + rel.ID.String() + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=60")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := map[string]any{
		"channel":  rel.Channel,
		"manifest": base64.StdEncoding.EncodeToString(rel.Manifest),
		"signature": map[string]string{"alg": "ed25519", "key_id": rel.KeyID,
			"sig": base64.StdEncoding.EncodeToString(rel.Signature)},
	}
	writeJSONCached(w, body)
}

// writeJSONCached writes a public, cacheable answer (writeJSON always says
// no-store).
func writeJSONCached(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Server) releaseArtifact(w http.ResponseWriter, r *http.Request) {
	u, err := h.S.ReleaseArtifactLink(r.Context(), chi.URLParam(r, "version"), chi.URLParam(r, "file"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u, http.StatusFound)
}

func (h *Server) releaseDownload(w http.ResponseWriter, r *http.Request) {
	u, err := h.S.StableInstaller(r.Context(), chi.URLParam(r, "platform"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, u, http.StatusFound)
}

// Publishing: /api/v1/client-releases…

func (h *Server) listClientReleases(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.ClientReleases(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "channels": core.ReleaseChannels, "platforms": core.ReleasePlatforms})
}

func (h *Server) startReleaseArtifact(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in core.ReleaseArtifactIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if !releaseWriteAllowed(a) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	up, err := h.S.StartReleaseArtifact(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, up)
}

func (h *Server) publishClientRelease(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in core.ReleasePublishIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if !releaseWriteAllowed(a) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	rel, err := h.S.PublishClientRelease(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, rel)
}

func (h *Server) setReleaseChannel(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in struct {
		ReleaseID uuid.UUID `json:"release_id"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if !releaseWriteAllowed(a) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	if err := h.S.SetReleaseChannel(r.Context(), a, chi.URLParam(r, "channel"), in.ReleaseID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
