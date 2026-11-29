package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Write-backs (docs/api.md, "Write-backs"): the feed of writes sent into
// generated folders, for admins, transform managers and the service a rule
// names.
func (h *Server) writeBackRoutes(r chi.Router) {
	r.Get("/", h.listWriteBacks)
	r.Get("/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		e, err := h.S.GetWriteBack(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, e)
		}
		return err
	}))
	r.Get("/{id}/content", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		c, err := h.S.WriteBackContent(r.Context(), a, id)
		if err != nil {
			return err
		}
		return h.serveContent(w, r, c, "attachment")
	}))
	r.Post("/{id}/claim", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Seconds int `json:"seconds"`
		}
		if r.ContentLength != 0 {
			if err := decode(r, &in); err != nil {
				return err
			}
		}
		e, err := h.S.ClaimWriteBack(r.Context(), a, id, time.Duration(in.Seconds)*time.Second)
		if err == nil {
			writeJSON(w, 200, e)
		}
		return err
	}))
	r.Post("/{id}/resolve", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.WriteBackResolution
		if err := decode(r, &in); err != nil {
			return err
		}
		e, err := h.S.ResolveWriteBack(r.Context(), a, id, in)
		if err == nil {
			writeJSON(w, 200, e)
		}
		return err
	}))
}

func (h *Server) listWriteBacks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := core.WriteBackFilter{State: q.Get("state"), Limit: queryInt(r, "limit"), Desc: q.Get("order") == "desc"}
	var err error
	if f.BindingID, err = queryID(r, "binding_id"); err == nil {
		f.ItemID, err = queryID(r, "item_id")
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if v := q.Get("after"); v != "" {
		if f.After, err = strconv.ParseInt(v, 10, 64); err != nil || f.After < 0 {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "after is a seq from an earlier page"})
			return
		}
	}
	if v := q.Get("wait"); v != "" {
		s, err := strconv.ParseFloat(v, 64)
		if err != nil || s < 0 {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "wait is seconds, at most 25"})
			return
		}
		f.Wait = time.Duration(s * float64(time.Second))
	}
	page, err := h.S.WriteBacks(r.Context(), ActorFrom(r.Context()), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if page.Items == nil {
		page.Items = []core.WriteBackEvent{}
	}
	writeJSON(w, 200, page)
}
