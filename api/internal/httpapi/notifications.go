package httpapi

// Notifications (docs/guide-notifications.md, docs/api.md "Notifications"):
// the bell's inbox, subscriptions on upload links, preferences, and link
// upload sessions. Every route answers 404 while DRIVE_NOTIFICATIONS is off.

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) notificationRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(h.notificationsOn)
		r.Get("/notifications", h.listNotifications)
		r.Get("/notifications/count", h.notificationCount)
		r.Post("/notifications/seen", h.notificationsSeen)
		r.Post("/notifications/read", h.notificationsRead)
		r.Patch("/notifications/{id}", h.updateNotification)
		r.Get("/notification-subscriptions", h.mySubscriptions)
		r.Delete("/notification-subscriptions/{id}", h.deleteMySubscription)
		r.Post("/notification-subscriptions/{id}/restore", h.restoreMySubscription)
		r.Get("/notification-prefs", h.notifyPrefs)
		r.Put("/notification-prefs", h.setNotifyPrefs)
		r.Put("/links/{id}/subscription", h.subscribeMe)
		r.Delete("/links/{id}/subscription", h.unsubscribeMe)
		r.Get("/links/{id}/subscribers", h.linkSubscribers)
		r.Post("/links/{id}/subscribers", h.addLinkSubscriber)
		r.Get("/links/{id}/subscribers/candidates", h.linkSubscriberCandidates)
		r.Delete("/links/{id}/subscribers/{user_id}", h.removeLinkSubscriber)
		r.Get("/nodes/{id}/notify-candidates", h.folderNotifyCandidates)
		r.Get("/link-sessions/{id}", h.linkSession)
		r.Get("/link-sessions/{id}/zip", h.linkSessionZip)
		r.Head("/link-sessions/{id}/zip", h.linkSessionZip)
	})
}

func (h *Server) notificationsOn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.S.Notifications {
			h.fail(w, r, core.ErrNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	view := q.Get("view")
	if q.Get("unread") == "1" {
		view = "unread"
	}
	p, err := h.S.ListNotifications(r.Context(), ActorFrom(r.Context()), core.NotifyQuery{View: view, Kind: q.Get("kind"), Cursor: q.Get("cursor"), Limit: limit})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) notificationCount(w http.ResponseWriter, r *http.Request) {
	unseen, unread, err := h.S.NotificationCounts(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"unseen": unseen, "unread": unread})
}

func (h *Server) notificationsSeen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Through *time.Time `json:"through"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	unseen, err := h.S.MarkNotificationsSeen(r.Context(), ActorFrom(r.Context()), in.Through)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"unseen": unseen})
}

func (h *Server) notificationsRead(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
		All bool        `json:"all"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	unread, err := h.S.MarkNotificationsRead(r.Context(), ActorFrom(r.Context()), in.IDs, in.All)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]int{"unread": unread})
}

func (h *Server) updateNotification(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.NotifyPatch
		if err := decode(r, &in); err != nil {
			return err
		}
		n, err := h.S.UpdateNotification(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, n)
		return nil
	})(w, r)
}

func (h *Server) mySubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := h.S.MySubscriptions(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(subs))
}

func (h *Server) deleteMySubscription(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteMySubscription(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) restoreMySubscription(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RestoreMySubscription(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) notifyPrefs(w http.ResponseWriter, r *http.Request) {
	p, err := h.S.GetNotifyPrefs(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) setNotifyPrefs(w http.ResponseWriter, r *http.Request) {
	var in core.NotifyPrefsIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.S.SetNotifyPrefs(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) subscribeMe(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		s, err := h.S.SubscribeMe(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, s)
		return nil
	})(w, r)
}

func (h *Server) unsubscribeMe(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if a.User == nil {
			return core.ErrForbidden
		}
		if err := h.S.RemoveLinkSubscriber(r.Context(), a, id, a.User.ID); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) linkSubscribers(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		subs, err := h.S.ListLinkSubscribers(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(subs))
		return nil
	})(w, r)
}

func (h *Server) addLinkSubscriber(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			UserID uuid.UUID `json:"user_id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		s, err := h.S.AddLinkSubscriber(r.Context(), a, id, in.UserID)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusCreated, s)
		return nil
	})(w, r)
}

func (h *Server) removeLinkSubscriber(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		user, err := pathID(r, "user_id")
		if err != nil {
			return err
		}
		if err := h.S.RemoveLinkSubscriber(r.Context(), a, id, user); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) linkSubscriberCandidates(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		cs, err := h.S.LinkSubscriberCandidates(r.Context(), a, id, r.URL.Query().Get("q"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(cs))
		return nil
	})(w, r)
}

func (h *Server) folderNotifyCandidates(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		cs, err := h.S.NotifyCandidatesForFolder(r.Context(), a, id, r.URL.Query().Get("q"))
		if err != nil {
			return err
		}
		writeJSON(w, 200, items(cs))
		return nil
	})(w, r)
}

func (h *Server) linkSession(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		s, err := h.S.GetLinkSession(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, s)
		return nil
	})(w, r)
}

func (h *Server) linkSessionZip(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		p, err := h.S.LinkSessionZip(r.Context(), a, id)
		if err != nil {
			return err
		}
		h.streamZip(w, r, p)
		return nil
	})(w, r)
}

// publicUploadSessionFinish is the upload page saying the visitor's batch
// is done (best effort; a quiet session finishes by itself).
func (h *Server) publicUploadSessionFinish(w http.ResponseWriter, r *http.Request) {
	l, ok := h.link(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var in struct {
		Files *int `json:"files"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.FinishLinkUploadSession(r.Context(), l, id, in.Files, clientIP(r), r.UserAgent()); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
