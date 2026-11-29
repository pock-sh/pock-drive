package core

// Notifications: a per-person inbox behind the bell
// (docs/guide-notifications.md).
//
// How a notification is made. emit (service.go) looks the event's type up in
// the kinds registered here (a map, no query) and, when a kind matches,
// writes a notification_queue row in the writer's own transaction: the row
// exists exactly when the change does and is never visible before it
// commits. That is why nothing here follows the event log by seq, and why no
// event horizon is involved. Features without an event call Raise inside the
// transaction that records their outcome. ProcessNotifications
// (notify_consume.go) then works out recipients, checks each one's own
// access, merges bursts into one row, and hands the batch's changes to every
// delivery provider. The only provider today is in-app (the bell); later
// ones (email, Slack/Teams, callbacks) implement NotifyProvider.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// NotifyKind is one sort of notification. Each feature registers its kinds
// from init() in its own notify_kinds_<feature>.go; unknown kinds are
// dropped by the consumer and refused by Raise.
type NotifyKind struct {
	ID    string // "link.upload"
	Label string // plain words for settings ("Uploads through upload links")
	// Sources are the event types that feed the kind; nil for Raise-only kinds.
	Sources []string
	// Match runs inside emit: cheap, no queries.
	Match func(a Actor, e EventIn) bool
	// Queue says what the queue row carries for a matched event.
	Queue func(a Actor, e EventIn) QueueIn
	// Recipients lists who might be told; each is still checked (own access
	// at MinRank on the subject, a person, enabled, not the actor).
	Recipients func(ctx context.Context, q querier, row QueueRow) ([]Recipient, error)
	// MinRank is the rank the recipient needs on the subject node with their
	// own access (an admin's override inside restricted areas never counts).
	MinRank int
	// GroupKey and Window drive the default merge: an unread row with the
	// same key whose last item is younger than Window grows instead of a new
	// row. Apply, when set, replaces the default (link uploads merge by
	// session).
	GroupKey func(row QueueRow) string
	Window   time.Duration
	Apply    func(ctx context.Context, tx pgx.Tx, row QueueRow, r Recipient) (*NotifyChange, error)
	// Render fills the text of a notification at read time, from current
	// names the reader may see (rc). Text only: the web app escapes it.
	Render func(n *Notification, rc *renderCtx)
	// Direct kinds are raised with explicit recipients (Raise).
	Direct bool
	// AllowSelf: the actor may be told about their own action (R65).
	AllowSelf bool
}

// QueueIn is what a matched event puts on the queue.
type QueueIn struct {
	ActorID    *uuid.UUID
	LinkID     *uuid.UUID
	NodeID     *uuid.UUID // the subject
	SessionID  *uuid.UUID
	Recipients []uuid.UUID
	Payload    map[string]any
}

// QueueRow is one row of notification_queue, as the consumer reads it.
type QueueRow struct {
	ID         int64
	Kind       string
	EventID    *uuid.UUID
	Recipients []uuid.UUID
	ActorID    *uuid.UUID
	LinkID     *uuid.UUID
	NodeID     *uuid.UUID
	SessionID  *uuid.UUID
	Payload    map[string]any
	CreatedAt  time.Time
}

// Recipient is one person a queue row may reach, and why.
type Recipient struct {
	UserID         uuid.UUID
	Reason         string // link_creator | link_added_by | link_subscriber | direct_grant | …
	SubscriptionID *uuid.UUID
}

var (
	notifyKinds    = map[string]*NotifyKind{}
	notifyBySource = map[string][]*NotifyKind{}
)

// RegisterNotifyKind adds a kind; call it from init().
func RegisterNotifyKind(k NotifyKind) {
	if k.ID == "" || notifyKinds[k.ID] != nil {
		panic("notify kind registered twice or without an id: " + k.ID)
	}
	kk := k
	notifyKinds[k.ID] = &kk
	for _, src := range k.Sources {
		notifyBySource[src] = append(notifyBySource[src], &kk)
	}
}

// NotifyKinds lists the registered kinds (id → label), for settings.
func NotifyKinds() map[string]string {
	out := map[string]string{}
	for id, k := range notifyKinds {
		out[id] = k.Label
	}
	return out
}

// ---- Delivery providers ----

// NotifyChange is one thing that happened to one person's notification in
// a consumer batch.
type NotifyChange struct {
	NotificationID uuid.UUID
	UserID         uuid.UUID
	Kind           string
	Stage          string // the row's stage after the change (open | finished | stopped)
	What           string // created | grew | stage | resurfaced
	// Alert marks a moment worth interrupting for: a new row, a stage change
	// (an upload finished) or a row coming back after it was read. A growing
	// row (one more file) is not. Later channels send on these only.
	Alert bool
}

// NotifyProvider delivers notifications over one channel. Deliver runs inside
// the consumer's transaction, once per batch, with the changes for the people
// whose preferences have this channel on for that kind. It must not do
// network I/O there: a provider that sends (email, Slack/Teams, a callback)
// records a delivery row and enqueues a job, and that job re-reads the
// notification through NotificationFor (which re-checks the person's access
// and renders from current names) before every attempt.
type NotifyProvider interface {
	ID() string                 // "inapp", later "email", "slack", "teams", "callback"
	DefaultOn(kind string) bool // used when the person's preferences say nothing
	Deliver(ctx context.Context, tx pgx.Tx, changes []NotifyChange) error
}

var notifyProviders []NotifyProvider

// RegisterNotifyProvider adds a delivery channel; call it from init().
func RegisterNotifyProvider(p NotifyProvider) {
	for _, q := range notifyProviders {
		if q.ID() == p.ID() {
			panic("notify provider registered twice: " + p.ID())
		}
	}
	notifyProviders = append(notifyProviders, p)
}

func notifyProvider(id string) NotifyProvider {
	for _, p := range notifyProviders {
		if p.ID() == id {
			return p
		}
	}
	return nil
}

// NotifyChannel is the notification channel the bell listens on: the
// payload is the person's id, nothing else (the stream then refetches).
const NotifyChannel = "drive_notifications"

// inApp is the bell. Its record is the notifications row itself, so
// delivering is telling that person's open tabs to refetch: one NOTIFY per
// person per batch, however many rows changed.
type inApp struct{}

func (inApp) ID() string            { return "inapp" }
func (inApp) DefaultOn(string) bool { return true }
func (inApp) Deliver(ctx context.Context, tx pgx.Tx, changes []NotifyChange) error {
	seen := map[uuid.UUID]bool{}
	for _, c := range changes {
		if seen[c.UserID] {
			continue
		}
		seen[c.UserID] = true
		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, NotifyChannel, c.UserID.String()); err != nil {
			return err
		}
	}
	return nil
}

func init() { RegisterNotifyProvider(inApp{}) }

// ---- Queueing ----

const (
	notifyQueueCap   = 50_000 // past this, emit stops queueing (best effort)
	notifyRaiseMax   = 50     // recipients per Raise
	notifyPayloadMax = 4096
	notifyGroupMax   = 200
)

// notifyDepthMaxAge is how old the depth producers compare against may get
// before one of them measures it again (one at a time per process). The
// consumer also measures it every notifyDepthEvery batches while draining.
const (
	notifyDepthMaxAge = 2 * time.Second
	notifyDepthEvery  = 10
)

var (
	notifyQueueDepth atomic.Int64 // last depth measured (capped at notifyQueueCap+1)
	notifyDepthAt    atomic.Int64 // unix nanoseconds of that measurement
	notifyDepthBusy  atomic.Bool  // a producer is measuring it now
	notifyDropped    atomic.Int64 // queue rows refused by the cap
	notifyDropLogged atomic.Int64 // unix seconds of the last warning
)

// notifyDepthSQL counts the queue up to $1 rows.
const notifyDepthSQL = `SELECT count(*) FROM (SELECT 1 FROM notification_queue LIMIT $1) q`

// NotifyDropped is how many queue rows the cap refused since start (metrics).
func NotifyDropped() int64 { return notifyDropped.Load() }

func storeNotifyDepth(depth int64) {
	notifyQueueDepth.Store(depth)
	notifyDepthAt.Store(time.Now().UnixNano())
}

// refreshNotifyDepth measures the queue again in the writer's savepoint when
// the last measurement is stale: a bounded count (it stops at the cap + 1,
// an index-only walk of at most 50,001 rows), by one producer at a time and
// at most every notifyDepthMaxAge per process. A failed count changes
// nothing (the savepoint is rolled back by the caller).
func refreshNotifyDepth(ctx context.Context, q querier) error {
	if time.Since(time.Unix(0, notifyDepthAt.Load())) < notifyDepthMaxAge || !notifyDepthBusy.CompareAndSwap(false, true) {
		return nil
	}
	defer notifyDepthBusy.Store(false)
	var depth int64
	if err := q.QueryRow(ctx, notifyDepthSQL, notifyQueueCap+1).Scan(&depth); err != nil {
		return err
	}
	storeNotifyDepth(depth)
	return nil
}

// queueNotifications is emit's hook: for each kind whose source and Match fit
// the event, one queue row in the writer's transaction. In a savepoint, so a
// failure here never fails the write it is about.
func (s *Service) queueNotifications(ctx context.Context, tx pgx.Tx, a Actor, e EventIn, eventID uuid.UUID) error {
	if !s.Notifications {
		return nil
	}
	for _, k := range notifyBySource[e.Type] {
		if k.Match != nil && !k.Match(a, e) {
			continue
		}
		in := QueueIn{}
		if k.Queue != nil {
			in = k.Queue(a, e)
		}
		s.queueRow(ctx, tx, k.ID, &eventID, in)
	}
	return nil
}

// queueRow never fails the write it rides on. Past the queue cap (50,000
// rows waiting) the row is dropped: the person's upload, grant or other
// action goes through, the notification about it is lost, counted
// (NotifyDropped) and logged (at most once a minute). The depth compared
// against is refreshed during a backlog (refreshNotifyDepth), so the cap
// holds while a drain is still running.
func (s *Service) queueRow(ctx context.Context, tx pgx.Tx, kind string, eventID *uuid.UUID, in QueueIn) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		s.Log.Error("queue notification", "kind", kind, "err", err)
		return
	}
	if err := refreshNotifyDepth(ctx, sp); err != nil {
		_ = sp.Rollback(ctx)
		s.Log.Error("queue notification: measure the queue", "kind", kind, "err", err)
		return
	}
	if notifyQueueDepth.Load() >= notifyQueueCap {
		_ = sp.Rollback(ctx)
		notifyDropped.Add(1)
		if now := time.Now().Unix(); now-notifyDropLogged.Load() >= 60 {
			notifyDropLogged.Store(now)
			s.Log.Warn("notification queue full; not queueing", "kind", kind, "dropped_total", notifyDropped.Load())
		}
		return
	}
	payload, _ := json.Marshal(nonNil(in.Payload))
	var recips []uuid.UUID
	if in.Recipients != nil {
		recips = in.Recipients
	}
	if _, err := sp.Exec(ctx, `INSERT INTO notification_queue (kind, event_id, recipients, actor_id, link_id, node_id, session_id, payload)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, kind, eventID, recips, in.ActorID, in.LinkID, in.NodeID, in.SessionID, payload); err != nil {
		_ = sp.Rollback(ctx)
		s.Log.Error("queue notification", "kind", kind, "err", err)
		return
	}
	if err := sp.Commit(ctx); err != nil {
		s.Log.Error("queue notification", "kind", kind, "err", err)
	}
}

// RaiseIn is a notification raised directly by a feature (no event, or not
// one a kind follows).
type RaiseIn struct {
	Kind       string
	Recipients []uuid.UUID // ≤ 50, people only; each access-checked on NodeID
	ActorID    *uuid.UUID
	NodeID     *uuid.UUID
	LinkID     *uuid.UUID
	EventID    *uuid.UUID     // the event that caused it, if any (dedupe key)
	GroupKey   string         // ≤ 200; merges repeats
	Payload    map[string]any // ≤ 4 KB; ids and codes, never names of other items
	Reason     string
}

// Raise queues a notification inside the transaction that records the
// outcome it is about, so it happens exactly once with that outcome. The
// kind must be registered with Direct. Off (DRIVE_NOTIFICATIONS unset), it
// does nothing.
func (s *Service) Raise(ctx context.Context, tx pgx.Tx, in RaiseIn) error {
	if !s.Notifications {
		return nil
	}
	k := notifyKinds[in.Kind]
	if k == nil || !k.Direct {
		return fmt.Errorf("notify: %q is not a registered direct kind", in.Kind)
	}
	if len(in.Recipients) == 0 || len(in.Recipients) > notifyRaiseMax {
		return fmt.Errorf("notify: 1 to %d recipients, not %d", notifyRaiseMax, len(in.Recipients))
	}
	if len(in.GroupKey) > notifyGroupMax {
		return fmt.Errorf("notify: group key over %d characters", notifyGroupMax)
	}
	p := nonNil(in.Payload)
	p["group_key"], p["reason"] = in.GroupKey, in.Reason
	if b, _ := json.Marshal(p); len(b) > notifyPayloadMax {
		return fmt.Errorf("notify: payload over %d bytes", notifyPayloadMax)
	}
	s.queueRow(ctx, tx, in.Kind, in.EventID, QueueIn{ActorID: in.ActorID, LinkID: in.LinkID, NodeID: in.NodeID, Recipients: in.Recipients, Payload: p})
	return nil
}

// anyUUID reads an id from event data or a payload (a uuid, a pointer to
// one, or its text form).
func anyUUID(v any) *uuid.UUID {
	switch x := v.(type) {
	case uuid.UUID:
		return &x
	case *uuid.UUID:
		return x
	case string:
		if id, err := uuid.Parse(x); err == nil {
			return &id
		}
	}
	return nil
}
