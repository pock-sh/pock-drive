package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Service accounts (docs/api.md "Service accounts"): admin-only.

func (h *Server) adminServices(w http.ResponseWriter, r *http.Request) {
	ss, err := h.S.ListServices(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, items(ss), err)
}

// adminManagedFolders lists every managed folder and the service that
// manages it (docs/api.md "Managed folders").
func (h *Server) adminManagedFolders(w http.ResponseWriter, r *http.Request) {
	fs, err := h.S.ManagedFolders(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, items(fs), err)
}

func (h *Server) adminCreateService(w http.ResponseWriter, r *http.Request) {
	var in core.ServiceIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	sa, err := h.S.CreateService(r.Context(), ActorFrom(r.Context()), in)
	h.reply(w, r, http.StatusCreated, sa, err)
}

func (h *Server) adminService(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		sa, err := h.S.GetService(r.Context(), a, id)
		return send(w, 200, sa, err)
	})(w, r)
}

func (h *Server) adminUpdateService(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.ServiceIn
		if err := decode(r, &in); err != nil {
			return err
		}
		sa, err := h.S.UpdateService(r.Context(), a, id, in)
		return send(w, 200, sa, err)
	})(w, r)
}

func (h *Server) adminServiceTokens(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ts, err := h.S.ServiceTokens(r.Context(), a, id)
		return send(w, 200, items(ts), err)
	})(w, r)
}

func (h *Server) adminCreateServiceToken(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.TokenIn
		if err := decode(r, &in); err != nil {
			return err
		}
		t, err := h.S.CreateServiceToken(r.Context(), a, id, in)
		return send(w, http.StatusCreated, t, err)
	})(w, r)
}

func (h *Server) adminRevokeServiceToken(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		tid, err := pathID(r, "token_id")
		if err != nil {
			return err
		}
		if err := h.S.RevokeServiceToken(r.Context(), a, id, tid); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}
