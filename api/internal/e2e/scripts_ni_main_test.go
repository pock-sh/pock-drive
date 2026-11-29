package e2e

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// What the two-worlds harness reads of the surfaces main added beside
// scripts (notifications, the changes feed), and how it puts their state
// back between worlds. Notifications are on for the whole test, so the
// bell is a channel like any other: a run that told anyone anything in one
// world only would show here.

// niNotifyTables are the notification feature's tables, in an order that
// can be emptied (children first) and refilled (parents first, reversed).
var niNotifyTables = []string{"notification_items", "notifications", "notification_queue", "notification_subscriptions",
	"notification_prefs", "link_upload_session_files", "link_upload_sessions"}

// notifyMark drains the notification queue and keeps a copy of every
// notification table: the state each world starts from (settle).
func (h *ni) notifyMark() {
	h.notifyDrain()
	for _, t := range niNotifyTables {
		h.e.exec(`DROP TABLE IF EXISTS ni_mark_` + t)
		h.e.exec(`CREATE TABLE ni_mark_` + t + ` AS SELECT * FROM ` + t)
	}
}

// notifyRestore puts every notification table back to the mark (reset).
func (h *ni) notifyRestore() {
	for _, t := range niNotifyTables {
		h.e.exec(`DELETE FROM ` + t)
	}
	for i := len(niNotifyTables) - 1; i >= 0; i-- {
		t := niNotifyTables[i]
		h.e.exec(`INSERT INTO ` + t + ` SELECT * FROM ni_mark_` + t)
	}
}

// notifyDrain turns everything queued into notifications, as the job
// runner's turn does (the harness runs no job runner of its own).
func (h *ni) notifyDrain() {
	if _, err := h.e.svc.ProcessNotifications(h.e.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// mainReads adds the reads that don't fit niRoutes' paths: each upload
// link's subscribers (by the link's id), and the changes feed since the
// mark for each signed-in person. The feed is read through core.Changes,
// which GET /api/v1/changes only wraps: the handler's per-minute limit is
// per process, and the harness reads far more often than a client may.
// Its cursor (next) is the event log's horizon, so a run that wrote an
// event in one world only shows here too.
func (h *ni) mainReads(out map[string]string) {
	h.notifyDrain()
	var links []string
	rows, err := h.e.pool.Query(h.e.ctx, `SELECT id::text FROM share_links WHERE mode = 'upload' ORDER BY created_at, id`)
	if err != nil {
		h.t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		links = append(links, id)
	}
	rows.Close()
	for _, o := range []struct {
		name string
		c    *client
	}{{"guest", h.guest}, {"viewer", h.viewer}, {"manager", h.manager}, {"token", h.token}} {
		for i, l := range links {
			for _, p := range []string{"/subscribers", "/subscribers/candidates?q=d"} {
				out[o.name+" | GET upload link "+string(rune('A'+i))+p] = h.read(o.c, "GET", "/api/v1/links/"+l+p)
			}
		}
		if o.c == h.token {
			continue // a token's feed is the same call with its scope: the people's are read
		}
		id, _ := o.c.user["id"].(string)
		u, err := h.e.svc.UserByID(h.e.ctx, uuid.MustParse(id))
		if err != nil {
			h.t.Fatal(err)
		}
		since := h.mark
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			page, err := h.e.svc.Changes(h.e.ctx, core.Actor{User: u, Channel: "web"}, core.ChangesIn{Since: &since})
			if err != nil {
				out[o.name+" | changes since the mark"] = "error: " + err.Error()
				break
			}
			if !page.Held { // an open transaction holds the horizon: a client is told to come back
				b, _ := json.Marshal(page)
				out[o.name+" | changes since the mark"] = string(b)
				break
			}
			if time.Now().After(deadline) {
				h.t.Fatal("the changes feed stayed held")
			}
		}
	}
}
