package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) derivatives(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		d, err := h.S.Derivatives(r.Context(), a, id, r.URL.Query().Get("version"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, d)
		return nil
	})(w, r)
}

// derivative redirects to one derivative. A PDF page that isn't drawn yet is
// queued: 202 {"status": "pending"} with Retry-After, then ask again.
func (h *Server) derivative(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		u, err := h.S.DerivativeURL(r.Context(), a, id, r.URL.Query().Get("version"), chi.URLParam(r, "kind"))
		if errors.Is(err, core.ErrPending) {
			w.Header().Set("Retry-After", "3")
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "pending"})
			return nil
		}
		if err != nil {
			return err
		}
		redirect(w, r, u)
		return nil
	})(w, r)
}

// processNow has a file's deferred or unprocessed work done now (someone who
// can edit it; core/deferred.go). Answers the file's index state.
func (h *Server) processNow(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		st, err := h.S.ProcessNow(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, st)
		return nil
	})(w, r)
}
