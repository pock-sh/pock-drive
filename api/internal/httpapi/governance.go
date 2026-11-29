package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Admin governance: legal holds, folder policies, settings, the
// mass-delete guard's incidents, bulk restore, access reviews and storage.
// Mounted under /api/v1/admin.
func (h *Server) governanceRoutes(r chi.Router) {
	r.Get("/holds", h.adminHolds)
	r.Post("/holds", h.adminPlaceHold)
	r.Post("/holds/{id}/release", h.adminReleaseHold)
	r.Get("/policies", h.adminPolicies)
	r.Get("/folders/{id}/policy", h.adminFolderPolicy)
	r.Put("/folders/{id}/retention", h.adminSetRetention)
	r.Put("/folders/{id}/quota", h.adminSetQuota)
	r.Put("/folders/{id}/indexing", h.adminSetIndexing)
	r.Get("/settings", h.adminSettings)
	r.Patch("/settings", h.adminUpdateSettings)
	r.Get("/incidents", h.adminIncidents)
	r.Get("/incidents/{id}", h.adminIncident)
	r.Post("/incidents/{id}/resolve", h.adminResolveIncident)
	r.Post("/users/{id}/pause", h.adminPause(true))
	r.Post("/users/{id}/resume", h.adminPause(false))
	r.Post("/bulk-restore", h.adminBulkRestore)
	r.Get("/access-review/people", h.adminAccessPeople)
	r.Get("/access-review/people/{id}", h.adminPersonAccess)
	r.Get("/access-review/stale", h.adminStaleGrants)
	r.Get("/access-review/expiring", h.adminExpiring)
	r.Post("/access-review", h.adminReview)
	r.Get("/storage", h.adminStorage)
}

// reply writes v as JSON, or fails with err.
func (h *Server) reply(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, status, v)
}

// send is reply for withID handlers, which fail on the returned error.
func send(w http.ResponseWriter, status int, v any, err error) error {
	if err != nil {
		return err
	}
	writeJSON(w, status, v)
	return nil
}

type reasonIn struct {
	Reason string `json:"reason"`
}

func (h *Server) adminHolds(w http.ResponseWriter, r *http.Request) {
	hs, err := h.S.ListHolds(r.Context(), ActorFrom(r.Context()), queryBool(r, "active"))
	h.reply(w, r, 200, items(hs), err)
}

func (h *Server) adminPlaceHold(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeID uuid.UUID `json:"node_id"`
		Reason string    `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	hold, err := h.S.PlaceHold(r.Context(), ActorFrom(r.Context()), in.NodeID, in.Reason)
	h.reply(w, r, http.StatusCreated, hold, err)
}

func (h *Server) adminReleaseHold(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in reasonIn
		if err := decode(r, &in); err != nil {
			return err
		}
		hold, err := h.S.ReleaseHold(r.Context(), a, id, in.Reason)
		return send(w, 200, hold, err)
	})(w, r)
}

func (h *Server) adminPolicies(w http.ResponseWriter, r *http.Request) {
	ps, err := h.S.ListPolicies(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, items(ps), err)
}

func (h *Server) adminFolderPolicy(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.FolderPolicyOf(r.Context(), a, id)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) adminSetRetention(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Days *int `json:"days"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		p, err := h.S.SetRetention(r.Context(), a, id, in.Days)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) adminSetQuota(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Bytes *int64 `json:"bytes"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		p, err := h.S.SetQuota(r.Context(), a, id, in.Bytes)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) adminSetIndexing(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Mode *string `json:"mode"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		p, err := h.S.SetIndexing(r.Context(), a, id, in.Mode)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) adminSettings(w http.ResponseWriter, r *http.Request) {
	st, err := h.S.GetSettings(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, st, err)
}

func (h *Server) adminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var in core.SettingsPatch
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	st, err := h.S.UpdateSettings(r.Context(), ActorFrom(r.Context()), in)
	h.reply(w, r, 200, st, err)
}

func (h *Server) adminIncidents(w http.ResponseWriter, r *http.Request) {
	is, err := h.S.ListIncidents(r.Context(), ActorFrom(r.Context()), r.URL.Query().Get("status"))
	h.reply(w, r, 200, items(is), err)
}

func (h *Server) adminIncident(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		in, err := h.S.GetIncident(r.Context(), a, id)
		return send(w, 200, in, err)
	})(w, r)
}

func (h *Server) adminResolveIncident(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Note         string `json:"note"`
			ResumeWrites bool   `json:"resume_writes"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		inc, err := h.S.ResolveIncident(r.Context(), a, id, in.Note, in.ResumeWrites)
		return send(w, 200, inc, err)
	})(w, r)
}

func (h *Server) adminPause(pause bool) http.HandlerFunc {
	return h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in reasonIn
		if err := decode(r, &in); err != nil {
			return err
		}
		do := h.S.ResumeWrites
		if pause {
			do = h.S.PauseWrites
		}
		u, err := do(r.Context(), a, id, in.Reason)
		return send(w, 200, u, err)
	})
}

func (h *Server) adminBulkRestore(w http.ResponseWriter, r *http.Request) {
	var in core.BulkRestoreIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.BulkRestore(r.Context(), ActorFrom(r.Context()), in)
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminAccessPeople(w http.ResponseWriter, r *http.Request) {
	ps, err := h.S.AccessPeople(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, items(ps), err)
}

func (h *Server) adminPersonAccess(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.PersonAccessOf(r.Context(), a, id)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) adminStaleGrants(w http.ResponseWriter, r *http.Request) {
	gs, err := h.S.StaleGuestGrants(r.Context(), ActorFrom(r.Context()), queryInt(r, "days"))
	h.reply(w, r, 200, items(gs), err)
}

func (h *Server) adminExpiring(w http.ResponseWriter, r *http.Request) {
	e, err := h.S.ExpiringAccess(r.Context(), ActorFrom(r.Context()), queryInt(r, "days"))
	h.reply(w, r, 200, e, err)
}

func (h *Server) adminReview(w http.ResponseWriter, r *http.Request) {
	var in core.ReviewIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.Review(r.Context(), ActorFrom(r.Context()), in)
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminStorage(w http.ResponseWriter, r *http.Request) {
	st, err := h.S.Storage(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, st, err)
}
