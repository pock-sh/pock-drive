package httpapi

import (
	"net/http"
	"strconv"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/google/uuid"
)

func (h *Server) clusterMap(w http.ResponseWriter, r *http.Request) {
	var in core.ClusterMapIn
	if rawF := r.URL.Query().Get("folder_id"); rawF != "" {
		if id, err := uuid.Parse(rawF); err == nil {
			in.Folder = &id
		}
	}
	in.Tag = r.URL.Query().Get("tag")
	in.Space = r.URL.Query().Get("space")
	if rawK := r.URL.Query().Get("k"); rawK != "" {
		if kv, err := strconv.Atoi(rawK); err == nil && kv > 0 && kv <= 20 {
			in.K = kv
		}
	}
	out, err := h.S.ClusterMap(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
