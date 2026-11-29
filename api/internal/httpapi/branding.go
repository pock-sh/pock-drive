package httpapi

import (
	"net/http"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) adminUpdateBranding(w http.ResponseWriter, r *http.Request) {
	var in core.WorkspaceBranding
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.UpdateWorkspaceBranding(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
