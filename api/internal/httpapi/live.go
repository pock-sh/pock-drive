package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) listPins(w http.ResponseWriter, r *http.Request) {
	l, err := h.S.PinList(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, l)
}

// dropHiddenPins is DELETE /pins?hidden=1: remove the pins that are
// unavailable now. Without hidden=1 it refuses rather than clear every pin.
func (h *Server) dropHiddenPins(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("hidden") != "1" {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "say hidden=1 to remove your unavailable pins"})
		return
	}
	n, err := h.S.DropHiddenPins(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"removed": n})
}

func (h *Server) pin(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.Pin(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) unpin(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.Unpin(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) reorderPins(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.ReorderPins(r.Context(), ActorFrom(r.Context()), in.IDs); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) liveActivity(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		scope = "mine"
	}
	if scope != "mine" && scope != "all" {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "scope is mine or all"})
		return
	}
	act, err := h.S.Live(r.Context(), ActorFrom(r.Context()), scope)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, act)
}
