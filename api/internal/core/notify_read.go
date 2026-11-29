package core

// Reading notifications. Everything a person sees is filtered again when
// they look: a notification whose subject they can't read now (with their
// own access) is hidden, files they can't read are left out of it and of its
// count, and every name is the current one. Only the recipient reads or
// changes their notifications: every query is keyed on their id.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Notification is one row of a person's inbox, rendered for them.
type Notification struct {
	ID    uuid.UUID `json:"id"`
	Kind  string    `json:"kind"`
	Stage string    `json:"stage"`
	// Segments are the sentence in parts (actor, text, subject), for bold
	// names; Text is the same sentence plain. Body is the secondary line.
	Segments      []NotifySegment `json:"segments"`
	Text          string          `json:"text"`
	Body          string          `json:"body,omitempty"`
	Href          string          `json:"href"`
	SecondaryHref string          `json:"secondary_href,omitempty"`
	Subject       *NotifySubject  `json:"subject"`
	Actor         NotifyActor     `json:"actor"`
	Link          *NotifyLink     `json:"link,omitempty"`
	SessionID     *uuid.UUID      `json:"session_id,omitempty"`
	ItemCount     int             `json:"item_count"`
	NewSinceRead  int             `json:"new_since_read"`
	TotalBytes    int64           `json:"total_bytes"`
	Items         []NotifiedItem  `json:"items"`
	// Reason and Why say why the person got it; SubscriptionID is what
	// "Stop" removes (when it is theirs to remove).
	Reason         string     `json:"reason"`
	Why            string     `json:"why"`
	SubscriptionID *uuid.UUID `json:"subscription_id,omitempty"`
	FirstAt        time.Time  `json:"first_at"`
	LastAt         time.Time  `json:"last_at"`
	Seen           bool       `json:"seen"`
	Read           bool       `json:"read"`
	Done           bool       `json:"done"`

	// raw, for rendering
	nodeID, linkID, actorID *uuid.UUID
	payload                 map[string]any
	countAtRead             *int
	commonParent            *uuid.UUID // share.received: the one folder all its items are in
	readAt                  *time.Time
}

type NotifySegment struct {
	T string `json:"t"` // actor | text | subject
	V string `json:"v"`
}

type NotifySubject struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Kind string    `json:"kind"`
}

// NotifyActor is who did it. For a link upload: a signed-in member (Name), a
// name the uploader typed (Given), or "Visitor N"; Place and Browser only
// for readers who may manage the link's folder.
type NotifyActor struct {
	Kind      string `json:"kind"` // user | link | system
	Name      string `json:"name,omitempty"`
	Given     string `json:"given,omitempty"`
	VisitorNo int    `json:"visitor_no,omitempty"`
	Place     string `json:"place,omitempty"`
	Browser   string `json:"browser,omitempty"`
}

type NotifyLink struct {
	ID    uuid.UUID `json:"id"`
	Label *string   `json:"label"`
}

// NotifiedItem is one file a notification covers, readable by the reader.
type NotifiedItem struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Size      int64      `json:"size"`
	Mime      string     `json:"mime"`
	VersionID *uuid.UUID `json:"version_id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Thumbnail bool       `json:"thumbnail"`
}

// NotifyQuery pages a person's notifications.
type NotifyQuery struct {
	View   string // inbox (default) | unread | done
	Kind   string
	Cursor string
	Limit  int
}

type NotifyPage struct {
	Items      []Notification `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
	Unseen     int            `json:"unseen"`
	Unread     int            `json:"unread"`
}

// notifyPerson refuses everyone who can't have notifications: no person,
// a service account, or a token limited to one folder.
func notifyPerson(a Actor) error {
	if a.User == nil || a.User.IsService() {
		return ErrForbidden
	}
	if a.Scope != nil && a.Scope.Root != nil {
		return errf(ErrForbidden, "a token limited to one folder can't read notifications")
	}
	return nil
}

// notifyWriter is notifyPerson for changes: a read-only token may list but
// not mark.
func notifyWriter(a Actor) error {
	if err := notifyPerson(a); err != nil {
		return err
	}
	if a.Scope != nil && a.Scope.ReadOnly {
		return errf(ErrForbidden, "this token is read-only")
	}
	return nil
}

const notifyCols = `SELECT n.id, n.kind, n.node_id, n.link_id, n.session_id, n.actor_kind, n.actor_id, n.payload, n.item_count, n.total_bytes,
	n.stage, n.reason,
	-- The subscription as it is now: none once stopped, the new one once taken up again.
	CASE WHEN n.subscription_id IS NOT NULL THEN coalesce((SELECT s.id FROM notification_subscriptions s WHERE s.id = n.subscription_id),
		(SELECT s.id FROM notification_subscriptions s WHERE s.user_id = n.user_id AND s.kind = 'link.upload' AND s.link_id = n.link_id LIMIT 1)) END,
	n.count_at_read, n.first_at, n.last_at, n.seen_at, n.read_at, n.archived_at FROM notifications n `

func scanNotification(r scanner) (*Notification, error) {
	var (
		n        Notification
		payload  []byte
		seen     *time.Time
		archived *time.Time
	)
	if err := r.Scan(&n.ID, &n.Kind, &n.nodeID, &n.linkID, &n.SessionID, &n.Actor.Kind, &n.actorID, &payload, &n.ItemCount, &n.TotalBytes,
		&n.Stage, &n.Reason, &n.SubscriptionID, &n.countAtRead, &n.FirstAt, &n.LastAt, &seen, &n.readAt, &archived); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(payload, &n.payload)
	if n.payload == nil {
		n.payload = map[string]any{}
	}
	n.Seen, n.Read, n.Done = seen != nil, n.readAt != nil, archived != nil
	return &n, nil
}

// ListNotifications pages the person's notifications, newest activity first.
func (s *Service) ListNotifications(ctx context.Context, a Actor, q NotifyQuery) (*NotifyPage, error) {
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	where := []string{"n.user_id = $1", "(n.snooze_until IS NULL OR n.snooze_until <= now())"}
	args := []any{a.User.ID}
	switch q.View {
	case "", "inbox":
		where = append(where, "n.archived_at IS NULL")
	case "unread":
		where = append(where, "n.archived_at IS NULL", "n.read_at IS NULL")
	case "done":
		where = append(where, "n.archived_at IS NOT NULL")
	default:
		return nil, errf(ErrInvalid, "view is inbox, unread or done")
	}
	if q.Kind != "" {
		args = append(args, q.Kind)
		where = append(where, "n.kind = $"+strconv.Itoa(len(args)))
	}
	page := &NotifyPage{Items: []Notification{}}
	var curAt *time.Time
	var curID uuid.UUID
	if q.Cursor != "" {
		at, id, ok := parseNotifyCursor(q.Cursor)
		if !ok {
			return nil, errf(ErrInvalid, "bad cursor")
		}
		curAt, curID = &at, id
	}
	// Hidden rows (subject unreadable now) don't count towards the page:
	// read on until it is full, the rows run out, or five rounds went by.
	for round := 0; round < 5 && len(page.Items) < limit; round++ {
		w, args := append([]string{}, where...), append([]any{}, args...)
		if curAt != nil {
			args = append(args, *curAt, curID)
			w = append(w, "(n.last_at, n.id) < ($"+strconv.Itoa(len(args)-1)+", $"+strconv.Itoa(len(args))+")")
		}
		fetch := (limit - len(page.Items)) * 2
		rows, err := s.DB.Query(ctx, notifyCols+`WHERE `+strings.Join(w, " AND ")+
			` ORDER BY n.last_at DESC, n.id DESC LIMIT `+strconv.Itoa(fetch+1), args...)
		if err != nil {
			return nil, err
		}
		var got []*Notification
		for rows.Next() {
			n, err := scanNotification(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			got = append(got, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		more := len(got) > fetch
		if more {
			got = got[:fetch]
		}
		visible, err := s.renderNotifications(ctx, a, got)
		if err != nil {
			return nil, err
		}
		for i, n := range got {
			curAt, curID = &got[i].LastAt, n.ID
			if visible[n.ID] {
				page.Items = append(page.Items, *n)
			}
			if len(page.Items) == limit {
				more = more || i < len(got)-1
				break
			}
		}
		page.NextCursor = ""
		if !more {
			break
		}
		page.NextCursor = notifyCursor(*curAt, curID)
	}
	unseen, unread, err := s.NotificationCounts(ctx, a)
	if err != nil {
		return nil, err
	}
	page.Unseen, page.Unread = unseen, unread
	return page, nil
}

func notifyCursor(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func parseNotifyCursor(c string) (time.Time, uuid.UUID, bool) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	at, id, ok := strings.Cut(string(b), "|")
	t, err1 := time.Parse(time.RFC3339Nano, at)
	u, err2 := uuid.Parse(id)
	return t, u, ok && err1 == nil && err2 == nil
}

// notifyCountCap bounds the badge's work: past it the web app shows "99+".
const notifyCountCap = 100

// NotificationCounts is the badge: unseen and unread rows in the inbox whose
// subject the person can still read (each counted to at most 100).
func (s *Service) NotificationCounts(ctx context.Context, a Actor) (unseen, unread int, err error) {
	if err := notifyPerson(a); err != nil {
		return 0, 0, err
	}
	uid, staff := userArgs(a)
	count := func(cond string) (int, error) {
		var n int
		err := s.DB.QueryRow(ctx, `WITH c AS (SELECT node_id FROM notifications n WHERE n.user_id = $1 AND n.archived_at IS NULL
				AND (n.snooze_until IS NULL OR n.snooze_until <= now()) AND `+cond+` ORDER BY n.last_at DESC LIMIT $5),
			r AS (SELECT drive_readable($1::uuid, $2::boolean, $3, ARRAY(SELECT DISTINCT node_id FROM c WHERE node_id IS NOT NULL)) AS id)
			SELECT count(*) FROM c JOIN nodes x ON x.id = c.node_id AND x.trashed_at IS NULL WHERE c.node_id IN (SELECT id FROM r)`,
			uid, staff, a.User.IsAdmin(), nil, notifyCountCap).Scan(&n)
		return n, err
	}
	if unseen, err = count(`n.seen_at IS NULL AND n.muted = false AND $4::int IS NULL`); err != nil {
		return 0, 0, err
	}
	unread, err = count(`n.read_at IS NULL AND $4::int IS NULL`)
	return unseen, unread, err
}

// renderNotifications fills the rows the person may see and says which they
// are: subject readable now with their own access (hidden otherwise), items
// they can read with current names, counts from those items.
func (s *Service) renderNotifications(ctx context.Context, a Actor, ns []*Notification) (map[uuid.UUID]bool, error) {
	visible := map[uuid.UUID]bool{}
	if len(ns) == 0 {
		return visible, nil
	}
	uid, staff := userArgs(a)
	admin := a.User.IsAdmin()
	var subjects []uuid.UUID
	for _, n := range ns {
		if n.nodeID != nil {
			subjects = append(subjects, *n.nodeID)
		}
	}
	type subj struct {
		NotifySubject
		rank int
	}
	subs := map[uuid.UUID]subj{}
	rows, err := s.DB.Query(ctx, `SELECT x.id, x.name, x.kind, `+ownRankOn("x")+`
		FROM nodes x JOIN users u ON u.id = $1 WHERE x.id = ANY($2) AND x.trashed_at IS NULL
		AND x.id IN (SELECT drive_readable($1::uuid, $3::boolean, $4, $2::uuid[]))`, uid, subjects, staff, admin)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sj subj
		if err := rows.Scan(&sj.ID, &sj.Name, &sj.Kind, &sj.rank); err != nil {
			rows.Close()
			return nil, err
		}
		if sj.Kind == "folder" && sj.Name == "" {
			sj.Name = "Drive"
		}
		sj.Name = cleanUntrusted(sj.Name, 255) // as item names below
		subs[sj.ID] = sj
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Items: the readable ones, oldest first, and how many were stored.
	var ids []uuid.UUID
	for _, n := range ns {
		if n.nodeID != nil {
			if _, ok := subs[*n.nodeID]; ok && notifyHasItems(n.Kind) {
				ids = append(ids, n.ID)
			}
		}
	}
	items := map[uuid.UUID][]NotifiedItem{}
	stored := map[uuid.UUID]int{}
	if len(ids) > 0 {
		rows, err := s.DB.Query(ctx, `WITH it AS (SELECT notification_id, node_id, at FROM notification_items WHERE notification_id = ANY($1) AND node_id IS NOT NULL),
				r AS (SELECT drive_readable($2::uuid, $3::boolean, $4, ARRAY(SELECT DISTINCT node_id FROM it)) AS id)
			SELECT it.notification_id, x.id, x.name, x.kind, x.size, x.mime, x.current_version_id, x.parent_id,
				EXISTS (SELECT 1 FROM derivatives d WHERE d.version_id = x.current_version_id AND d.kind = 'thumbnail')
			FROM it JOIN nodes x ON x.id = it.node_id AND x.trashed_at IS NULL AND (x.kind = 'folder' OR x.current_version_id IS NOT NULL)
			WHERE x.id IN (SELECT id FROM r) ORDER BY it.notification_id, it.at, x.name, x.id`, ids, uid, staff, admin)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var nid uuid.UUID
			var it NotifiedItem
			if err := rows.Scan(&nid, &it.ID, &it.Name, &it.Kind, &it.Size, &it.Mime, &it.VersionID, &it.ParentID, &it.Thumbnail); err != nil {
				rows.Close()
				return nil, err
			}
			// Uploaders (visitors included) choose file names, and these
			// reach other people's bells: no control or direction-changing
			// characters here (the stored name is left as it is).
			it.Name = cleanUntrusted(it.Name, 255)
			items[nid] = append(items[nid], it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		rows, err = s.DB.Query(ctx, `SELECT notification_id, count(*) FROM notification_items WHERE notification_id = ANY($1) AND node_id IS NOT NULL GROUP BY 1`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var nid uuid.UUID
			var c int
			if err := rows.Scan(&nid, &c); err != nil {
				rows.Close()
				return nil, err
			}
			stored[nid] = c
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	rc := &renderCtx{s: s, ctx: ctx, a: a}
	for _, n := range ns {
		if n.nodeID == nil {
			continue
		}
		sj, ok := subs[*n.nodeID]
		if !ok {
			continue // subject unreadable now: hidden
		}
		visible[n.ID] = true
		sub := sj.NotifySubject
		n.Subject = &sub
		rc.manages = sj.rank >= RankManager
		n.Items = []NotifiedItem{}
		if notifyHasItems(n.Kind) {
			readable := items[n.ID]
			// Files past the item cap were never stored: they keep counting.
			unknown := max(n.ItemCount-stored[n.ID], 0)
			if n.Kind == "share.received" {
				// An item shared again (another role) is still one item.
				readable = distinctItems(readable)
				n.commonParent = sameParent(readable)
			}
			count := len(readable) + unknown
			if count < n.ItemCount {
				n.TotalBytes = 0
				for _, it := range readable {
					n.TotalBytes += it.Size
				}
			}
			n.ItemCount = count
			if len(readable) > 5 {
				readable = readable[:5]
			}
			if readable != nil {
				n.Items = readable
			}
		}
		if !n.Read && n.countAtRead != nil && n.ItemCount > *n.countAtRead {
			n.NewSinceRead = n.ItemCount - *n.countAtRead
		}
		if k := notifyKinds[n.Kind]; k != nil && k.Render != nil {
			k.Render(n, rc)
		}
		n.Text = segmentsText(n.Segments)
		n.Why = notifyWhy(n, rc)
	}
	return visible, nil
}

func sameParent(in []NotifiedItem) *uuid.UUID {
	if len(in) == 0 || in[0].ParentID == nil {
		return nil
	}
	for _, it := range in[1:] {
		if it.ParentID == nil || *it.ParentID != *in[0].ParentID {
			return nil
		}
	}
	return in[0].ParentID
}

func distinctItems(in []NotifiedItem) []NotifiedItem {
	seen := make(map[uuid.UUID]bool, len(in))
	out := in[:0:0]
	for _, it := range in {
		if !seen[it.ID] {
			seen[it.ID] = true
			out = append(out, it)
		}
	}
	return out
}

func notifyHasItems(kind string) bool { return kind == "link.upload" || kind == "share.received" }

func segmentsText(segs []NotifySegment) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.V)
	}
	return b.String()
}

// renderCtx is what a kind's Render may use: names it looks up go through
// the reader's own access.
type renderCtx struct {
	s       *Service
	ctx     context.Context
	a       Actor
	manages bool // the reader may share or manage the subject (own access)
	names   map[uuid.UUID]string
}

// readable says whether the reader can open the node with their own access.
func (rc *renderCtx) readable(id uuid.UUID) bool {
	uid, staff := userArgs(rc.a)
	var ok bool
	err := rc.s.DB.QueryRow(rc.ctx, `SELECT EXISTS (SELECT 1 FROM drive_readable($1::uuid, $2::boolean, $3, ARRAY[$4::uuid]) AS r(id) WHERE r.id = $4)`,
		uid, staff, rc.a.User.IsAdmin(), id).Scan(&ok)
	return err == nil && ok
}

func (rc *renderCtx) userName(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	if rc.names == nil {
		rc.names = map[uuid.UUID]string{}
	}
	if n, ok := rc.names[*id]; ok {
		return n
	}
	var name string
	_ = rc.s.DB.QueryRow(rc.ctx, `SELECT name FROM users WHERE id = $1`, *id).Scan(&name)
	rc.names[*id] = name
	return name
}

// notifyWhy is the one sentence that answers "Why am I getting this?".
func notifyWhy(n *Notification, rc *renderCtx) string {
	switch n.Reason {
	case "link_creator":
		return "You turned on notifications when you created this upload link."
	case "link_added_by":
		if by := rc.userName(anyUUID(n.payload["added_by"])); by != "" {
			return by + " added you to this link's notifications."
		}
		return "Someone who manages this link added you to its notifications."
	case "link_subscriber":
		return "You turned on notifications for this upload link."
	case "direct_grant":
		return "Someone gave you access directly."
	}
	return ""
}

// ---- Changing state (only the recipient's own rows) ----

// MarkNotificationsSeen clears the badge for rows up to through (all when
// nil): opening the bell.
func (s *Service) MarkNotificationsSeen(ctx context.Context, a Actor, through *time.Time) (int, error) {
	if err := notifyWriter(a); err != nil {
		return 0, err
	}
	if _, err := s.DB.Exec(ctx, `UPDATE notifications SET seen_at = now() WHERE user_id = $1 AND seen_at IS NULL
		AND ($2::timestamptz IS NULL OR last_at <= $2)`, a.User.ID, through); err != nil {
		return 0, err
	}
	unseen, _, err := s.NotificationCounts(ctx, a)
	return unseen, err
}

// MarkNotificationsRead marks the given rows (or every unread inbox row) read.
func (s *Service) MarkNotificationsRead(ctx context.Context, a Actor, ids []uuid.UUID, all bool) (int, error) {
	if err := notifyWriter(a); err != nil {
		return 0, err
	}
	if !all && (len(ids) == 0 || len(ids) > 100) {
		return 0, errf(ErrInvalid, "ids: 1 to 100 notifications, or all: true")
	}
	if _, err := s.DB.Exec(ctx, `UPDATE notifications SET read_at = now(), count_at_read = item_count, seen_at = coalesce(seen_at, now())
		WHERE user_id = $1 AND read_at IS NULL AND ($3 OR id = ANY($2)) AND ($3 = false OR archived_at IS NULL)`, a.User.ID, ids, all); err != nil {
		return 0, err
	}
	_, unread, err := s.NotificationCounts(ctx, a)
	return unread, err
}

// NotifyPatch changes one notification: read or unread, done or back in the
// inbox.
type NotifyPatch struct {
	Read *bool `json:"read"`
	Done *bool `json:"done"`
}

// UpdateNotification applies a patch to one of the person's notifications.
// Someone else's id, or one about something they can't read now, is not
// found.
func (s *Service) UpdateNotification(ctx context.Context, a Actor, id uuid.UUID, p NotifyPatch) (*Notification, error) {
	if err := notifyWriter(a); err != nil {
		return nil, err
	}
	if _, err := s.NotificationFor(ctx, a, id); err != nil {
		return nil, err
	}
	sets := []string{}
	if p.Read != nil {
		if *p.Read {
			sets = append(sets, "read_at = coalesce(read_at, now())", "count_at_read = item_count", "seen_at = coalesce(seen_at, now())")
		} else {
			sets = append(sets, "read_at = NULL", "count_at_read = NULL")
		}
	}
	if p.Done != nil {
		if *p.Done {
			sets = append(sets, "archived_at = coalesce(archived_at, now())", "seen_at = coalesce(seen_at, now())")
			if p.Read == nil {
				sets = append(sets, "read_at = coalesce(read_at, now())", "count_at_read = item_count")
			}
		} else {
			sets = append(sets, "archived_at = NULL")
		}
	}
	if len(sets) > 0 {
		if _, err := s.DB.Exec(ctx, `UPDATE notifications SET `+strings.Join(sets, ", ")+` WHERE id = $1 AND user_id = $2`, id, a.User.ID); err != nil {
			return nil, err
		}
	}
	return s.NotificationFor(ctx, a, id)
}

// NotificationFor reads one of the person's notifications, rendered and
// filtered as the list is. A later delivery channel calls it before every
// attempt, so what it sends follows the person's access at that moment.
func (s *Service) NotificationFor(ctx context.Context, a Actor, id uuid.UUID) (*Notification, error) {
	if err := notifyPerson(a); err != nil {
		return nil, err
	}
	n, err := scanNotification(s.DB.QueryRow(ctx, notifyCols+`WHERE n.id = $1 AND n.user_id = $2`, id, a.User.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	visible, err := s.renderNotifications(ctx, a, []*Notification{n})
	if err != nil {
		return nil, err
	}
	if !visible[n.ID] {
		return nil, ErrNotFound
	}
	return n, nil
}
