package httpapi

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Saved searches, duplicates and passages: finding things beyond one search.

func (h *Server) listSavedSearches(w http.ResponseWriter, r *http.Request) {
	ss, err := h.S.SavedSearches(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ss))
}

func (h *Server) createSavedSearch(w http.ResponseWriter, r *http.Request) {
	var in core.SavedSearchIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	ss, err := h.S.CreateSavedSearch(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ss)
}

func (h *Server) getSavedSearch(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ss, err := h.S.SavedSearch(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, ss)
		return nil
	})(w, r)
}

func (h *Server) updateSavedSearch(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.SavedSearchIn
		if err := decode(r, &in); err != nil {
			return err
		}
		ss, err := h.S.UpdateSavedSearch(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, ss)
		return nil
	})(w, r)
}

func (h *Server) deleteSavedSearch(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteSavedSearch(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) runSavedSearch(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		run, err := searchRun(r)
		if err != nil {
			return err
		}
		res, err := h.S.RunSavedSearch(r.Context(), a, id, run)
		if err != nil {
			return err
		}
		writeJSON(w, 200, res)
		return nil
	})(w, r)
}

func (h *Server) pinSavedSearch(pin bool) http.HandlerFunc {
	return h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var err error
		if pin {
			err = h.S.PinSavedSearch(r.Context(), a, id)
		} else {
			err = h.S.UnpinSavedSearch(r.Context(), a, id)
		}
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
}

func (h *Server) reorderSavedPins(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.ReorderSavedPins(r.Context(), ActorFrom(r.Context()), in.IDs); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// similarity reads ?min_similarity= (0 when absent: the default).
func similarity(r *http.Request) (float64, error) {
	v := r.URL.Query().Get("min_similarity")
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, &core.Error{Code: core.ErrInvalid, Msg: "min_similarity must be a number"}
	}
	return f, nil
}

// duplicates: GET /duplicates?kind=exact|near&folder_id=&min_similarity=&cursor=&limit=
func (h *Server) duplicates(w http.ResponseWriter, r *http.Request) {
	folder, err := queryID(r, "folder_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	sim, err := similarity(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	res, err := h.S.Duplicates(r.Context(), ActorFrom(r.Context()), core.DuplicatesIn{Folder: folder, Kind: q.Get("kind"),
		MinSimilarity: sim, Cursor: q.Get("cursor"), Limit: queryInt(r, "limit")})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, res)
}

func (h *Server) duplicatesOf(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		sim, err := similarity(r)
		if err != nil {
			return err
		}
		res, err := h.S.DuplicatesOf(r.Context(), a, id, sim)
		if err != nil {
			return err
		}
		writeJSON(w, 200, res)
		return nil
	})(w, r)
}

// similar: GET /nodes/{id}/similar?k=
func (h *Server) similar(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		res, err := h.S.Similar(r.Context(), a, id, queryInt(r, "k"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, res)
		return nil
	})(w, r)
}

// passages: GET /nodes/{id}/passages?q=&k=
func (h *Server) passages(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		res, err := h.S.Passages(r.Context(), a, id, r.URL.Query().Get("q"), queryInt(r, "k"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, res)
		return nil
	})(w, r)
}
