package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// scriptAutomationRoutes registers the automation admin routes (spec §6.2,
// workstream F2): GET /admin/scripts/automation, deliveries and their
// retry and skip, chains, and the "can trigger" graph. r already carries
// the scripts-on and admin middleware; the service checks admin again.
// Pausing and resuming a binding's automation is the binding's own
// pause/resume (POST /admin/script-bindings/{id}/pause, /resume).
func (h *Server) scriptAutomationRoutes(r chi.Router) {
	r.Get("/scripts/automation", h.adminScriptAutomation)
	r.Get("/scripts/deliveries", h.adminScriptDeliveries)
	r.Get("/scripts/graph", h.adminScriptGraph)
	r.Post("/script-deliveries/{id}/retry", h.adminRetryScriptDelivery)
	r.Post("/script-deliveries/{id}/skip", h.adminSkipScriptDelivery)
	r.Get("/script-chains", h.adminScriptChains)
	r.Get("/script-chains/{id}", h.adminScriptChain)
}

func (h *Server) adminScriptAutomation(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.AutomationStatusFor(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminScriptDeliveries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.S.ScriptDeliveries(r.Context(), ActorFrom(r.Context()), q.Get("state"), q.Get("binding"), q.Get("cursor"), queryInt(r, "limit"))
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminScriptGraph(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ScriptGraphFor(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminRetryScriptDelivery(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		d, err := h.S.RetryScriptDelivery(r.Context(), a, id)
		return send(w, 200, map[string]any{"delivery": d}, err)
	})(w, r)
}

func (h *Server) adminSkipScriptDelivery(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in reasonIn
		if err := decode(r, &in); err != nil {
			return err
		}
		d, err := h.S.SkipScriptDelivery(r.Context(), a, id, in.Reason)
		return send(w, 200, map[string]any{"delivery": d}, err)
	})(w, r)
}

func (h *Server) adminScriptChains(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ScriptChains(r.Context(), ActorFrom(r.Context()), queryBool(r, "limited"), r.URL.Query().Get("cursor"))
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminScriptChain(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		out, err := h.S.ScriptChainDetail(r.Context(), a, id)
		return send(w, 200, out, err)
	})(w, r)
}
