package httpapi

import "github.com/google/uuid"

// publishNotification tells one person's open streams that their
// notifications changed: an empty "notification" frame, after which the web
// app refetches through the access-checked routes. Folder-limited tokens
// can't read notifications, so their streams are skipped. At most one frame
// waits per stream; a burst collapses into it.
func (hb *Hub) publishNotification(payload string) {
	id, err := uuid.Parse(payload)
	if err != nil {
		return
	}
	hb.mu.Lock()
	defer hb.mu.Unlock()
	for s := range hb.subs {
		if s.actor.User == nil || s.actor.User.ID != id || (s.actor.Scope != nil && s.actor.Scope.Root != nil) {
			continue
		}
		select {
		case s.notes <- struct{}{}:
		default:
		}
	}
}
