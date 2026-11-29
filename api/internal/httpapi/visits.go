package httpapi

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// "Recently opened by me" (core/visits.go): web sessions only.

func (h *Server) listVisits(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "limit is a number"})
			return
		}
		limit = n
	}
	l, err := h.S.Visits(r.Context(), ActorFrom(r.Context()), q.Get("kind"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, l)
}

// recordVisit always answers 204 to a web session, whatever the id: it
// tells nobody whether the item exists or was recorded.
func (h *Server) recordVisit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeID uuid.UUID `json:"node_id"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.RecordVisit(r.Context(), ActorFrom(r.Context()), in.NodeID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// forgetVisits is DELETE /me/visits (all) or ?node_id= (one).
func (h *Server) forgetVisits(w http.ResponseWriter, r *http.Request) {
	var id *uuid.UUID
	if v := r.URL.Query().Get("node_id"); v != "" {
		u, err := uuid.Parse(v)
		if err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "node_id is an id"})
			return
		}
		id = &u
	}
	if err := h.S.ForgetVisits(r.Context(), ActorFrom(r.Context()), id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) pauseVisits(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h.S.PauseVisits(r.Context(), ActorFrom(r.Context()), paused); err != nil {
			h.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
