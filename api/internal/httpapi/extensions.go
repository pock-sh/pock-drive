package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) extensionsOverview(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ExtensionsOverview(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) updateExtensionConfig(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	extID := chi.URLParam(r, "id")
	var body struct {
		Stages map[string]bool `json:"stages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	if err := h.S.UpdateExtensionStageConfig(r.Context(), extID, body.Stages); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.ExtensionsOverview(r.Context(), a)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) startEnrichmentRun(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var in core.StartEnrichmentRunIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	run, err := h.S.StartEnrichmentRun(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (h *Server) listEnrichmentRuns(w http.ResponseWriter, r *http.Request) {
	runs := h.S.ListEnrichmentRuns(r.Context(), ActorFrom(r.Context()), 20)
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Server) getNodeEnrichment(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	out, err := h.S.GetNodeEnrichment(r.Context(), ActorFrom(r.Context()), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) enrichNodeNow(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	var body struct {
		Stages []string `json:"stages"`
		Force  bool     `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	out, err := h.S.EnrichSingleNode(r.Context(), ActorFrom(r.Context()), id, body.Stages, body.Force)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) similarNodes(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	// A file on a host mount is compared in the extension vector spaces; any
	// other file keeps the drive's own similar-files answer.
	if !h.S.IsHostNode(r.Context(), id) {
		h.similar(w, r)
		return
	}
	space := r.URL.Query().Get("space")
	lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	hits, err := h.S.SimilarNodes(r.Context(), ActorFrom(r.Context()), id, space, lim)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": hits})
}

func (h *Server) listEntities(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.S.ListEntities(r.Context(), ActorFrom(r.Context()), q, lim)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) renameEntity(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	if err := h.S.RenameEntity(r.Context(), id, body.Name); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Server) entityCrop(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid request"})
		return
	}
	p, err := h.S.EntityCropPath(r.Context(), ActorFrom(r.Context()), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, p)
}

func (h *Server) listMusicTracks(w http.ResponseWriter, r *http.Request) {
	lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.S.ListMusicTracks(r.Context(), ActorFrom(r.Context()), lim)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
