package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// scriptStoreRoutes registers the binding store admin routes: GET/DELETE /admin/script-bindings/{id}/store (spec §6.2). Workstream F1 owns this file; F0 leaves an
// empty seam so the route table needs no further edits. r already carries
// the scripts-on (and, for admin routes, admin) middleware.
func (h *Server) scriptStoreRoutes(r chi.Router) {
	r.Get("/script-bindings/{id}/store", h.adminScriptStore)
	r.Delete("/script-bindings/{id}/store/{key}", h.adminClearScriptStoreKey)
}

func (h *Server) adminScriptStore(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		out, err := h.S.ScriptStore(r.Context(), a, id)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) adminClearScriptStoreKey(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.ClearScriptStoreKey(r.Context(), a, id, chi.URLParam(r, "key")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}
