package core

// The first notification kinds: uploads through an upload link (one row per
// upload session), "shared with you" (direct grants to a person only), and
// "added you to a link's notifications".

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func init() {
	RegisterNotifyKind(NotifyKind{
		ID: "link.upload", Label: "Uploads through upload links",
		Sources: []string{"file.created", "link.upload_session.finished"},
		Match: func(a Actor, e EventIn) bool {
			return e.Type == "link.upload_session.finished" || (a.LinkID != nil && e.NodeID != nil)
		},
		Queue:      queueLinkUpload,
		Recipients: linkSubscribers,
		MinRank:    RankViewer,
		Apply:      applyLinkUpload,
		Render:     renderLinkUpload,
	})
	RegisterNotifyKind(NotifyKind{
		ID: "share.received", Label: "Shared with you",
		Sources: []string{"access.granted", "access.changed"},
		Match: func(a Actor, e EventIn) bool {
			t, _ := e.Data["principal_type"].(string)
			return t == "user" && anyUUID(e.Data["principal_id"]) != nil && e.NodeID != nil
		},
		Queue: func(a Actor, e EventIn) QueueIn {
			p := map[string]any{"role": e.Data["role"]}
			if prev, ok := e.Data["previous_role"]; ok {
				p["previous_role"] = prev
			}
			return QueueIn{ActorID: a.userID(), NodeID: e.NodeID, Recipients: []uuid.UUID{*anyUUID(e.Data["principal_id"])}, Payload: p}
		},
		Recipients: directRecipients("direct_grant"),
		MinRank:    RankViewer,
		// One person sharing many things at once is one row ("Carl shared
		// 105 items with you"), as an upload batch is; one item shared twice
		// (viewer, then editor) is still one item.
		GroupKey: func(r QueueRow) string {
			if r.ActorID != nil {
				return "actor:" + r.ActorID.String()
			}
			return "node:" + r.NodeID.String()
		},
		Window: 15 * time.Minute,
		Render: renderShare,
	})
	RegisterNotifyKind(NotifyKind{
		ID: "link.added", Label: "Added to an upload link's notifications",
		Direct:     true,
		Recipients: directRecipients("link_added_by"),
		MinRank:    RankViewer,
		GroupKey:   func(r QueueRow) string { s, _ := r.Payload["group_key"].(string); return s },
		Render:     renderLinkAdded,
	})
}

func directRecipients(reason string) func(context.Context, querier, QueueRow) ([]Recipient, error) {
	return func(_ context.Context, _ querier, r QueueRow) ([]Recipient, error) {
		out := make([]Recipient, 0, len(r.Recipients))
		sub := anyUUID(r.Payload["subscription_id"])
		for _, id := range r.Recipients {
			out = append(out, Recipient{UserID: id, Reason: reason, SubscriptionID: sub})
		}
		return out, nil
	}
}

// ---- link.upload ----

func queueLinkUpload(a Actor, e EventIn) QueueIn {
	if e.Type == "link.upload_session.finished" {
		return QueueIn{NodeID: e.NodeID, LinkID: anyUUID(e.Data["link_id"]), SessionID: anyUUID(e.Data["session_id"]),
			Payload: map[string]any{"finished": true, "stage": e.Data["stage"]}}
	}
	in := QueueIn{LinkID: a.LinkID, NodeID: anyUUID(e.Data["parent_id"]), SessionID: anyUUID(e.Data["session_id"]),
		Payload: map[string]any{"file_id": e.NodeID, "size": e.Data["size"]}}
	if a.Member != nil {
		in.ActorID = &a.Member.ID // a signed-in member uploading through the link
	}
	return in
}

func linkSubscribers(ctx context.Context, q querier, r QueueRow) ([]Recipient, error) {
	if r.LinkID == nil {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT user_id, reason, id FROM notification_subscriptions
		WHERE kind = 'link.upload' AND link_id = $1 AND (muted_until IS NULL OR muted_until <= now())`, *r.LinkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Recipient
	for rows.Next() {
		var rc Recipient
		var sub uuid.UUID
		if err := rows.Scan(&rc.UserID, &rc.Reason, &sub); err != nil {
			return nil, err
		}
		rc.SubscriptionID = &sub
		out = append(out, rc)
	}
	return out, rows.Err()
}

func payloadInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

// applyLinkUpload keeps one row per person and upload session. A file grows
// it silently; a row the person had read (or marked done) comes back unread
// with "+N new", once; the session finishing moves it to finished (or
// stopped) and lights the badge once. Past 20 new rows per person and link
// in an hour, the rest go to one "many uploads" row: rotating visitor
// cookies can't flood anyone.
func applyLinkUpload(ctx context.Context, tx pgx.Tx, r QueueRow, rc Recipient) (*NotifyChange, error) {
	if r.Payload["finished"] == true {
		return applySessionFinished(ctx, tx, r, rc)
	}
	if r.SessionID == nil {
		return applyLinkOverflow(ctx, tx, r, rc, "link:"+r.LinkID.String(), notifyDefaultMerge)
	}
	size := payloadInt(r.Payload["size"])
	file := anyUUID(r.Payload["file_id"])
	change := &NotifyChange{UserID: rc.UserID, Kind: r.Kind, Stage: "open"}
	var (
		id             uuid.UUID
		read, archived *time.Time
	)
	err := tx.QueryRow(ctx, `SELECT id, read_at, archived_at FROM notifications WHERE user_id = $1 AND session_id = $2 FOR UPDATE`,
		rc.UserID, *r.SessionID).Scan(&id, &read, &archived)
	switch {
	case err == nil:
		back := read != nil || archived != nil
		if _, err := tx.Exec(ctx, `UPDATE notifications SET item_count = item_count + 1, total_bytes = total_bytes + $2, last_at = now(),
			read_at = NULL, archived_at = NULL, seen_at = CASE WHEN $3 THEN NULL ELSE seen_at END WHERE id = $1`, id, size, back); err != nil {
			return nil, err
		}
		change.What, change.Alert = "grew", back
		if back {
			change.What = "resurfaced"
		}
	case errors.Is(err, pgx.ErrNoRows):
		var recent int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND link_id = $2 AND session_id IS NOT NULL
			AND created_at > now() - interval '1 hour'`, rc.UserID, r.LinkID).Scan(&recent); err != nil {
			return nil, err
		}
		if recent >= notifyLinkHourly {
			return applyLinkOverflow(ctx, tx, r, rc, "overflow:"+r.LinkID.String(), time.Hour)
		}
		var inserted bool
		if err := tx.QueryRow(ctx, `INSERT INTO notifications (id, user_id, kind, group_key, node_id, link_id, session_id, actor_kind, actor_id,
				item_count, total_bytes, reason, subscription_id)
			VALUES ($1,$2,'link.upload',$3,$4,$5,$6,'link',$7,1,$8,$9,$10)
			ON CONFLICT (user_id, session_id) WHERE session_id IS NOT NULL
			DO UPDATE SET item_count = notifications.item_count + 1, total_bytes = notifications.total_bytes + EXCLUDED.total_bytes, last_at = now()
			RETURNING id, xmax = 0`,
			newID(), rc.UserID, "session:"+r.SessionID.String(), r.NodeID, r.LinkID, r.SessionID, r.ActorID, size, rc.Reason, rc.SubscriptionID).
			Scan(&id, &inserted); err != nil {
			return nil, err
		}
		change.What, change.Alert = "grew", false
		if inserted {
			change.What, change.Alert = "created", true
		}
	default:
		return nil, err
	}
	change.NotificationID = id
	if err := addNotifyItem(ctx, tx, id, rc.UserID, r, file); err != nil {
		return nil, err
	}
	// Replicas drain the queue in parallel: the session's "finished" row may
	// have been processed before this file row, found no notification and
	// done nothing. Apply that stage now.
	var (
		finished               bool
		started, done, aborted int
		claimed                *int
		stage                  string
	)
	if err := tx.QueryRow(ctx, `SELECT s.finished_at IS NOT NULL, s.files_started, s.files_done, s.files_aborted, s.client_claimed_files, n.stage
		FROM link_upload_sessions s, notifications n WHERE s.id = $1 AND n.id = $2`, *r.SessionID, id).
		Scan(&finished, &started, &done, &aborted, &claimed, &stage); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if finished && stage == "open" {
		fin := r
		fin.EventID = nil // the file's event is already this row's item
		fin.Payload = map[string]any{"finished": true, "stage": linkSessionStage(started, done, aborted, claimed)}
		return applySessionFinished(ctx, tx, fin, rc)
	}
	return change, nil
}

// applyLinkOverflow merges into one row per key and window (the "many
// uploads" row, or uploads that came without a session).
func applyLinkOverflow(ctx context.Context, tx pgx.Tx, r QueueRow, rc Recipient, key string, window time.Duration) (*NotifyChange, error) {
	size := payloadInt(r.Payload["size"])
	file := anyUUID(r.Payload["file_id"])
	change := &NotifyChange{UserID: rc.UserID, Kind: r.Kind, Stage: "open", What: "grew"}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM notifications WHERE user_id = $1 AND kind = 'link.upload' AND group_key = $2
		AND first_at > now() - $3::float8 * interval '1 second' ORDER BY first_at DESC LIMIT 1 FOR UPDATE`, rc.UserID, key, window.Seconds()).Scan(&id)
	switch {
	case err == nil:
		if _, err := tx.Exec(ctx, `UPDATE notifications SET item_count = item_count + 1, total_bytes = total_bytes + $2, last_at = now() WHERE id = $1`,
			id, size); err != nil {
			return nil, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		id = newID()
		if _, err := tx.Exec(ctx, `INSERT INTO notifications (id, user_id, kind, group_key, node_id, link_id, actor_kind, item_count, total_bytes,
				reason, subscription_id, payload)
			VALUES ($1,$2,'link.upload',$3,$4,$5,'link',1,$6,$7,$8,'{"overflow":true}')`,
			id, rc.UserID, key, r.NodeID, r.LinkID, size, rc.Reason, rc.SubscriptionID); err != nil {
			return nil, err
		}
		change.What, change.Alert = "created", true
	default:
		return nil, err
	}
	change.NotificationID = id
	return change, addNotifyItem(ctx, tx, id, rc.UserID, r, file)
}

func applySessionFinished(ctx context.Context, tx pgx.Tx, r QueueRow, rc Recipient) (*NotifyChange, error) {
	if r.SessionID == nil {
		return nil, nil
	}
	stage, _ := r.Payload["stage"].(string)
	if stage != "stopped" {
		stage = "finished"
	}
	var (
		id          uuid.UUID
		items       int
		countAtRead *int
		read        *time.Time
	)
	err := tx.QueryRow(ctx, `SELECT id, item_count, count_at_read, read_at FROM notifications WHERE user_id = $1 AND session_id = $2 FOR UPDATE`,
		rc.UserID, *r.SessionID).Scan(&id, &items, &countAtRead, &read)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // nothing arrived for this person
	}
	if err != nil {
		return nil, err
	}
	// Already read with every file in it: it moves to finished quietly.
	caughtUp := read != nil && countAtRead != nil && *countAtRead >= items
	if _, err := tx.Exec(ctx, `UPDATE notifications SET stage = $2, settled_at = now(), last_at = now(),
		seen_at = CASE WHEN $3 THEN seen_at ELSE NULL END, read_at = CASE WHEN $3 THEN read_at ELSE NULL END,
		archived_at = CASE WHEN $3 THEN archived_at ELSE NULL END WHERE id = $1`, id, stage, caughtUp); err != nil {
		return nil, err
	}
	if err := addNotifyItem(ctx, tx, id, rc.UserID, r, nil); err != nil {
		return nil, err
	}
	return &NotifyChange{NotificationID: id, UserID: rc.UserID, Kind: r.Kind, Stage: stage, What: "stage", Alert: !caughtUp}, nil
}

func renderLinkUpload(n *Notification, rc *renderCtx) {
	var label *string
	if n.linkID != nil {
		_ = rc.s.DB.QueryRow(rc.ctx, `SELECT label FROM share_links WHERE id = $1`, *n.linkID).Scan(&label)
		n.Link = &NotifyLink{ID: *n.linkID, Label: label}
	}
	linkName := "an upload link"
	if label != nil && *label != "" {
		linkName = "‘" + cleanUntrusted(*label, 120) + "’"
	}
	folder := NotifySegment{T: "subject", V: n.Subject.Name}
	files := plural(n.ItemCount, "file")
	n.Href = "/f/" + n.Subject.ID.String()
	if len(n.Items) > 0 {
		n.SecondaryHref = "/f/" + n.Subject.ID.String() + "?sel=" + n.Items[0].ID.String()
	}
	if n.payload["overflow"] == true || n.SessionID == nil {
		n.Actor = NotifyActor{Kind: "link"}
		n.Segments = []NotifySegment{{T: "text", V: "Many uploads through "}, {T: "actor", V: linkName}, {T: "text", V: " to "}, folder}
		n.Body = files + " in the last hour"
		return
	}
	n.Href = "/uploads/" + n.SessionID.String()
	var r sessionRow
	err := rc.s.DB.QueryRow(rc.ctx, `SELECT visitor_no, member_id, given_name, place, agent, files_started, files_done, files_aborted,
		client_claimed_files, finished_at FROM link_upload_sessions WHERE id = $1`, *n.SessionID).
		Scan(&r.visitorNo, &r.member, &r.given, &r.place, &r.agent, &r.started, &r.done, &r.aborted, &r.claimed, &r.finished)
	if err != nil {
		r = sessionRow{}
	}
	n.Actor = rc.s.sessionWho(rc.ctx, r, rc.manages)
	who, extra := "Someone", ""
	switch {
	case n.Actor.Name != "":
		who = n.Actor.Name
	case n.Actor.Given != "":
		who, extra = n.Actor.Given, " (via "+linkName+")"
	case label != nil && *label != "":
		who = cleanUntrusted(*label, 120)
	case r.visitorNo > 0:
		who = "Visitor " + strconv.Itoa(r.visitorNo)
	}
	n.Segments = []NotifySegment{{T: "actor", V: who}}
	if extra != "" {
		n.Segments = append(n.Segments, NotifySegment{T: "text", V: extra})
	}
	switch n.Stage {
	case "open":
		n.Segments = append(n.Segments, NotifySegment{T: "text", V: " is uploading to "}, folder)
		n.Body = files + " so far"
	default:
		n.Segments = append(n.Segments, NotifySegment{T: "text", V: " sent " + files + " to "}, folder)
		n.Body = sizeText(n.TotalBytes)
		if n.Stage == "stopped" {
			if missing := max(r.started-r.aborted-r.done, 0); missing > 0 {
				n.Body += " · " + plural(missing, "file") + " didn't arrive"
			} else {
				n.Body += " · stopped before finishing"
			}
		}
	}
	if n.NewSinceRead > 0 {
		n.Body += " · +" + strconv.Itoa(n.NewSinceRead) + " new since you looked"
	}
	if n.Actor.Given != "" && n.Actor.Name == "" {
		n.Body += " · name given by the uploader"
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// sizeText is a size as the web app writes it (web/src/lib/format.ts
// formatBytes): powers of 1024 named B, KB, MB…, one decimal under 100.
func sizeText(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(max(n, 0), 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	v, i := float64(n)/1024, 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if v >= 100 {
		s = strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strings.TrimSuffix(s, ".0") + " " + units[i]
}

// ---- share.received ----

var roleLabels = map[string]string{"viewer": "Viewer", "contributor": "Contributor", "editor": "Editor", "manager": "Manager"}

func renderShare(n *Notification, rc *renderCtx) {
	who := rc.userName(n.actorID)
	if who == "" {
		who = "Someone"
	}
	n.Actor = NotifyActor{Kind: "user", Name: who}
	if n.ItemCount > 1 {
		// Several items from one person: named in the row's file list. All
		// in one folder the reader can open: that folder; otherwise Shared
		// with me (items whose folder they can't open).
		n.Segments = []NotifySegment{{T: "actor", V: who}, {T: "text", V: " shared " + plural(n.ItemCount, "item") + " with you"}}
		n.Body = ""
		n.Href = "/shared"
		if p := n.commonParent; p != nil && rc.readable(*p) {
			n.Href = "/f/" + p.String()
		}
		return
	}
	n.Items = []NotifiedItem{} // one item: the sentence names it
	subject := NotifySegment{T: "subject", V: n.Subject.Name}
	role, _ := n.payload["role"].(string)
	if prev, _ := n.payload["previous_role"].(string); prev != "" {
		n.Segments = []NotifySegment{{T: "actor", V: who}, {T: "text", V: " changed your access to "}, subject}
		n.Body = roleLabels[prev] + " → " + roleLabels[role]
	} else {
		n.Segments = []NotifySegment{{T: "actor", V: who}, {T: "text", V: " shared "}, subject, {T: "text", V: " with you"}}
		n.Body = roleLabels[role]
	}
	n.Href = "/n/" + n.Subject.ID.String()
	if n.Subject.Kind == "folder" {
		n.Href = "/f/" + n.Subject.ID.String()
	}
}

// ---- link.added ----

func renderLinkAdded(n *Notification, rc *renderCtx) {
	who := rc.userName(n.actorID)
	if who == "" {
		who = "Someone"
	}
	n.Actor = NotifyActor{Kind: "user", Name: who}
	var label *string
	if n.linkID != nil {
		_ = rc.s.DB.QueryRow(rc.ctx, `SELECT label FROM share_links WHERE id = $1`, *n.linkID).Scan(&label)
		n.Link = &NotifyLink{ID: *n.linkID, Label: label}
	}
	n.Segments = []NotifySegment{{T: "actor", V: who}, {T: "text", V: " added you to uploads to "}, {T: "subject", V: n.Subject.Name}}
	n.Body = "You’ll hear when files arrive. Stop any time."
	if n.SubscriptionID == nil {
		n.Body = "You stopped these notifications."
	}
	if label != nil && *label != "" {
		n.Body = "Upload link ‘" + cleanUntrusted(*label, 120) + "’ · " + n.Body
	}
	n.Href = "/f/" + n.Subject.ID.String()
}
