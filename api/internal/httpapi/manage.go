package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// ---- Access and links ----

func (h *Server) access(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		info, err := h.S.Access(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, info)
		return nil
	})(w, r)
}

func (h *Server) setGrant(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.GrantIn
		if err := decode(r, &in); err != nil {
			return err
		}
		g, err := h.S.SetGrant(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, g)
		return nil
	})(w, r)
}

func (h *Server) revokeGrant(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RevokeGrant(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) principals(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.SearchPrincipals(r.Context(), ActorFrom(r.Context()), r.URL.Query().Get("q"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) createLink(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.LinkIn
		if err := decode(r, &in); err != nil {
			return err
		}
		l, err := h.S.CreateLink(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, l)
		return nil
	})(w, r)
}

func (h *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ls, err := h.S.ListLinks(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(ls))
		return nil
	})(w, r)
}

func (h *Server) updateLink(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.LinkPatch
		if err := decode(r, &in); err != nil {
			return err
		}
		l, err := h.S.UpdateLink(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, l)
		return nil
	})(w, r)
}

func activityQuery(r *http.Request) (core.ShareActivityQuery, error) {
	q := core.ShareActivityQuery{Days: queryInt(r, "days")}
	id, err := queryID(r, "link_id")
	if err != nil {
		return q, err
	}
	q.LinkID = id
	return q, nil
}

// shareActivity: what happened through the links of a folder (or file) and
// everything inside it.
func (h *Server) shareActivity(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		q, err := activityQuery(r)
		if err != nil {
			return err
		}
		act, err := h.S.NodeShareActivity(r.Context(), a, id, q)
		if err != nil {
			return err
		}
		writeJSON(w, 200, act)
		return nil
	})(w, r)
}

func (h *Server) adminShareActivity(w http.ResponseWriter, r *http.Request) {
	q, err := activityQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	act, err := h.S.AdminShareActivity(r.Context(), ActorFrom(r.Context()), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, act)
}

func (h *Server) revokeLink(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RevokeLink(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

// ---- Tokens and webhooks ----

func (h *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := h.S.ListTokens(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ts))
}

func (h *Server) createToken(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.Scope != nil {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "tokens can't create tokens; sign in to the web app"})
		return
	}
	var in core.TokenIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	t, err := h.S.CreateToken(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RevokeToken(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) listWebhooks(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ws, err := h.S.ListWebhooks(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(ws))
		return nil
	})(w, r)
}

func (h *Server) createWebhook(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.WebhookIn
		if err := decode(r, &in); err != nil {
			return err
		}
		wh, err := h.S.CreateWebhook(r.Context(), a, h.Webhooks, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, wh)
		return nil
	})(w, r)
}

func (h *Server) deleteWebhook(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteWebhook(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) deliveries(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		ds, err := h.S.Deliveries(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(ds))
		return nil
	})(w, r)
}

// ---- Admin ----

func (h *Server) admin(w http.ResponseWriter, r *http.Request) (core.Actor, bool) {
	a := ActorFrom(r.Context())
	if !a.User.IsAdmin() {
		h.fail(w, r, core.ErrForbidden)
		return a, false
	}
	return a, true
}

func (h *Server) adminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.admin(w, r); !ok {
		return
	}
	us, err := h.S.ListUsers(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, core.Page[core.User]{Items: us})
}

func (h *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.UserPatch
		if err := decode(r, &in); err != nil {
			return err
		}
		u, err := h.S.UpdateUser(r.Context(), a, h.roleGranter(), id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, u)
		return nil
	})(w, r)
}

func (h *Server) adminInvite(w http.ResponseWriter, r *http.Request) {
	var in core.InviteIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	var passHash string
	if in.Password != "" {
		var err error
		passHash, err = auth.HashPassword(in.Password)
		if err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: err.Error()})
			return
		}
	}
	u, err := h.S.Invite(r.Context(), ActorFrom(r.Context()), h.Granter, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if passHash != "" {
		if err := h.S.SetPasswordHash(r.Context(), u.ID, passHash); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, u)
}

func (h *Server) adminSetPassword(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if !a.User.IsAdmin() {
			return core.ErrForbidden
		}
		var in struct {
			Password string `json:"password"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		hash, err := auth.HashPassword(in.Password)
		if err != nil {
			return &core.Error{Code: core.ErrInvalid, Msg: err.Error()}
		}
		if err := h.S.SetPasswordHash(r.Context(), id, hash); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminRevoke(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		u, err := h.S.RevokeAccess(r.Context(), a, h.Granter, id, in.Reason)
		if err != nil {
			return err
		}
		writeJSON(w, 200, u)
		return nil
	})(w, r)
}

// adminAccess lists the central drive grants (who has access, as what, until
// when), including people invited who haven't signed in yet.
func (h *Server) adminAccess(w http.ResponseWriter, r *http.Request) {
	a, ok := h.admin(w, r)
	if !ok {
		return
	}
	out := map[string]any{"central": false, "items": []core.CentralAccess{}}
	if l, ok := h.Granter.(core.AccessLister); ok && h.roleGranter() != nil {
		gs, err := l.Grants(r.Context(), a.User)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		out["central"], out["items"] = true, gs
	}
	writeJSON(w, 200, out)
}

func (h *Server) adminGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := h.S.ListGroups(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(gs))
}

type nameIn struct {
	Name string `json:"name"`
}

func (h *Server) adminCreateGroup(w http.ResponseWriter, r *http.Request) {
	var in nameIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	g, err := h.S.CreateGroup(r.Context(), ActorFrom(r.Context()), in.Name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (h *Server) adminRenameGroup(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in nameIn
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := h.S.RenameGroup(r.Context(), a, id, in.Name); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminDeleteGroup(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteGroup(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminGroupMembers(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		us, err := h.S.GroupMembers(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(us))
		return nil
	})(w, r)
}

func (h *Server) adminAddMember(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			UserID uuid.UUID `json:"user_id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := h.S.SetGroupMember(r.Context(), a, id, in.UserID, true); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminRemoveMember(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		uid, err := pathID(r, "user_id")
		if err != nil {
			return err
		}
		if err := h.S.SetGroupMember(r.Context(), a, id, uid, false); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminEvents(w http.ResponseWriter, r *http.Request) {
	actor, err := queryID(r, "actor_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	node, err := queryID(r, "node_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.S.AdminEvents(r.Context(), ActorFrom(r.Context()), core.EventQuery{Type: r.URL.Query().Get("type"), ActorID: actor,
		NodeID: node, IncludeRoutine: queryBool(r, "include_routine"), Cursor: r.URL.Query().Get("cursor"), Limit: queryInt(r, "limit")})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) adminStats(w http.ResponseWriter, r *http.Request) {
	st, err := h.S.Stats(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, st)
}

func (h *Server) adminOverview(w http.ResponseWriter, r *http.Request) {
	o, err := h.S.Overview(r.Context(), ActorFrom(r.Context()), queryInt(r, "days"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, o)
}
