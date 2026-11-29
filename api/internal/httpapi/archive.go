package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// archivePolicy and setArchivePolicy are mounted under /nodes/{id}: managers
// of a folder set when its files move to cheaper storage.
func (h *Server) archivePolicy(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.ArchivePolicyOf(r.Context(), a, id)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) setArchivePolicy(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.ArchivePolicyIn
		if err := decode(r, &in); err != nil {
			return err
		}
		p, err := h.S.SetArchivePolicy(r.Context(), a, id, in)
		return send(w, 200, p, err)
	})(w, r)
}

func (h *Server) archiveSummary(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		s, err := h.S.ArchiveSummaryOf(r.Context(), a, id)
		return send(w, 200, s, err)
	})(w, r)
}

func (h *Server) archiveNow(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Tier string `json:"tier"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		c, err := h.S.ArchiveNow(r.Context(), a, id, in.Tier)
		return send(w, 200, c, err)
	})(w, r)
}

func (h *Server) archiveRestore(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.RestoreIn
		if err := decode(r, &in); err != nil {
			return err
		}
		c, err := h.S.RestoreArchived(r.Context(), a, id, in)
		return send(w, 200, c, err)
	})(w, r)
}

func (h *Server) archiveMoveBack(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		n, err := h.S.MoveToStandard(r.Context(), a, id, r.URL.Query().Get("version"))
		return send(w, 200, n, err)
	})(w, r)
}
