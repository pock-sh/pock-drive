package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// scriptWizardRoutes registers POST /nodes/{id}/actions/{binding}/{action}/validate
// (spec §6.1, S-20; workstream F3). r already carries the scripts-on
// middleware.
func (h *Server) scriptWizardRoutes(r chi.Router) {
	r.Post("/nodes/{id}/actions/{binding}/{action}/validate", h.validateScriptAction)
}

// validateScriptAction: a wizard's per-step check. It runs no script code,
// records nothing and sends no event; it is limited per person like a run.
func (h *Server) validateScriptAction(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		binding, err := pathID(r, "binding")
		if err != nil {
			return err
		}
		if a.User != nil && !h.limiter.allow("script-validate:"+a.User.ID.String()) {
			return core.ErrRateLimited
		}
		var in core.ScriptValidateIn
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, scriptdecl.MaxInputBytes+4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			return &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON body: " + err.Error()}
		}
		out, err := h.S.ValidateScriptAction(r.Context(), a, id, binding, chi.URLParam(r, "action"), in)
		return send(w, 200, out, err)
	})(w, r)
}
