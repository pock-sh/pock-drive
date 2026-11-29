package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// searchRoutes registers the search box's own routes: the click log
// (docs/api.md, Search). "Recently opened" is /me/visits (visits.go).
func (h *Server) searchRoutes(r chi.Router) {
	r.Post("/search/opened", h.searchOpened)
}

// searchExtras reads the search parameters of the search box and results
// page: lite=1 (a few ranked hits, no reranker, no audit event) and
// group=folders (the Folders group).
func searchExtras(r *http.Request, in *core.SearchIn) error {
	in.Lite = queryBool(r, "lite")
	switch g := r.URL.Query().Get("group"); g {
	case "":
	case "folders":
		in.GroupFolders = true
	default:
		return &core.Error{Code: core.ErrInvalid, Msg: "group must be folders"}
	}
	return nil
}

// searchOpened records which result a person opened from a search: 204,
// also for an item they can't read (nothing is recorded then).
func (h *Server) searchOpened(w http.ResponseWriter, r *http.Request) {
	var in core.SearchOpenedIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.SearchOpened(r.Context(), ActorFrom(r.Context()), in); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
