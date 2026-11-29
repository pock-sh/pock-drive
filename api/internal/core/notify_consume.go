package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	notifyBatch        = 200                 // queue rows per consumer transaction
	notifyItemCap      = 1000                // item rows one notification keeps
	notifyLinkHourly   = 20                  // new rows per person and link per hour; then one overflow row
	notifyRetention    = 90 * 24 * time.Hour // read or not, done or not
	notifyPerPerson    = 2000
	notifySessionIdle  = 15 * time.Minute // a link upload session with no activity this long has finished
	notifySessionMax   = 24 * time.Hour
	notifyDefaultMerge = 15 * time.Minute
)

// ProcessNotifications turns queued rows into notifications, up to a batch
// per transaction, until the queue is empty or ctx ends. Rows are claimed
// with SKIP LOCKED (replicas share the work) and deleted in the transaction
// that processes them, so each is processed once. It returns how many rows
// it took.
func (s *Service) ProcessNotifications(ctx context.Context) (int, error) {
	total := 0
	for batches := 1; ctx.Err() == nil; batches++ {
		n, err := s.processNotifyBatch(ctx)
		total += n
		if err != nil || n < notifyBatch {
			s.observeNotifyQueue(ctx)
			return total, err
		}
		if batches%notifyDepthEvery == 0 {
			s.observeNotifyQueue(ctx) // a long drain: keep the cap's view current
		}
	}
	return total, ctx.Err()
}

func (s *Service) observeNotifyQueue(ctx context.Context) {
	var depth int64
	if err := s.DB.QueryRow(ctx, notifyDepthSQL, notifyQueueCap+1).Scan(&depth); err == nil {
		storeNotifyDepth(depth)
	}
}

func (s *Service) processNotifyBatch(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, kind, event_id, recipients, actor_id, link_id, node_id, session_id, payload, created_at
			FROM notification_queue ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED`, notifyBatch)
		if err != nil {
			return err
		}
		var batch []QueueRow
		for rows.Next() {
			var r QueueRow
			var payload []byte
			if err := rows.Scan(&r.ID, &r.Kind, &r.EventID, &r.Recipients, &r.ActorID, &r.LinkID, &r.NodeID, &r.SessionID, &payload, &r.CreatedAt); err != nil {
				rows.Close()
				return err
			}
			_ = json.Unmarshal(payload, &r.Payload)
			if r.Payload == nil {
				r.Payload = map[string]any{}
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		n = len(batch)
		if n == 0 {
			return nil
		}
		// Who each row may reach, then a lock per person in one order: every
		// per-person limit (20 new rows per link an hour, 2,000 kept) is
		// counted and applied by one consumer at a time, and two consumers
		// never take the same people's locks in opposite orders.
		recips := make([][]Recipient, n)
		var people []uuid.UUID
		seen := map[uuid.UUID]bool{}
		for i, r := range batch {
			if recips[i], err = s.notifyRecipients(ctx, tx, r); err != nil {
				return err
			}
			for _, rc := range recips[i] {
				if !seen[rc.UserID] {
					seen[rc.UserID] = true
					people = append(people, rc.UserID)
				}
			}
		}
		slices.SortFunc(people, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		for _, u := range people {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('notify-user:' || $1::text, 0))`, u); err != nil {
				return err
			}
		}
		var changes []NotifyChange
		ids := make([]int64, 0, n)
		for i, r := range batch {
			ids = append(ids, r.ID)
			cs, err := s.processNotifyRow(ctx, tx, r, recips[i])
			if err != nil {
				return err
			}
			changes = append(changes, cs...)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM notification_queue WHERE id = ANY($1)`, ids); err != nil {
			return err
		}
		if err := trimNotifications(ctx, tx, changes); err != nil {
			return err
		}
		return s.deliverNotifyChanges(ctx, tx, changes)
	})
	return n, err
}

// notifyRecipients lists who a queue row may reach, in a savepoint: a row
// whose lookup fails is logged and reaches nobody.
func (s *Service) notifyRecipients(ctx context.Context, tx pgx.Tx, r QueueRow) ([]Recipient, error) {
	k := notifyKinds[r.Kind]
	if k == nil || k.Recipients == nil {
		return nil, nil
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	out, err := k.Recipients(ctx, sp, r)
	if err != nil {
		_ = sp.Rollback(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.Log.Error("notification recipients", "kind", r.Kind, "queue_id", r.ID, "err", err)
		return nil, nil
	}
	return out, sp.Commit(ctx)
}

// trimNotifications keeps each person who got a new row at notifyPerPerson
// (oldest read first, as the retention chore orders them). The batch holds
// their locks, so the count is exact.
func trimNotifications(ctx context.Context, tx pgx.Tx, changes []NotifyChange) error {
	done := map[uuid.UUID]bool{}
	for _, c := range changes {
		if c.What != "created" || done[c.UserID] {
			continue
		}
		done[c.UserID] = true
		if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE id IN (SELECT id FROM notifications WHERE user_id = $1
			ORDER BY (read_at IS NOT NULL), last_at DESC OFFSET $2)`, c.UserID, notifyPerPerson); err != nil {
			return err
		}
	}
	return nil
}

// processNotifyRow handles one queue row in a savepoint: a row that fails is
// logged and dropped rather than holding up the queue behind it.
func (s *Service) processNotifyRow(ctx context.Context, tx pgx.Tx, r QueueRow, recips []Recipient) ([]NotifyChange, error) {
	k := notifyKinds[r.Kind]
	if k == nil {
		return nil, nil
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.notifyRow(ctx, sp, k, r, recips)
	if err != nil {
		_ = sp.Rollback(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.Log.Error("process notification", "kind", r.Kind, "queue_id", r.ID, "err", err)
		return nil, nil
	}
	return out, sp.Commit(ctx)
}

func (s *Service) notifyRow(ctx context.Context, tx pgx.Tx, k *NotifyKind, r QueueRow, recips []Recipient) ([]NotifyChange, error) {
	if len(recips) == 0 {
		return nil, nil
	}
	allowed, err := s.notifyEligible(ctx, tx, k, r, recips)
	if err != nil {
		return nil, err
	}
	var out []NotifyChange
	for _, rc := range recips {
		if !allowed[rc.UserID] {
			continue
		}
		if r.EventID != nil {
			var dup bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_items WHERE user_id = $1 AND event_id = $2)`,
				rc.UserID, *r.EventID).Scan(&dup); err != nil {
				return nil, err
			}
			if dup {
				continue // processed before
			}
		}
		var c *NotifyChange
		if k.Apply != nil {
			c, err = k.Apply(ctx, tx, r, rc)
		} else {
			c, err = applyGrouped(ctx, tx, k, r, rc)
		}
		if err != nil {
			return nil, err
		}
		if c != nil {
			out = append(out, *c)
		}
	}
	return out, nil
}

// notifyEligible keeps the recipients who may be told now: enabled people
// (never services), not the actor (unless the kind allows it), who reach the
// subject at the kind's rank with their own access. Own access: grants, and
// an admin's implicit manager rank outside restricted areas; inside one, an
// admin counts only through their own grants (as the live view and event
// naming do). Guests never rank above editor, and paused people read only.
func (s *Service) notifyEligible(ctx context.Context, q querier, k *NotifyKind, r QueueRow, recips []Recipient) (map[uuid.UUID]bool, error) {
	ids := make([]uuid.UUID, 0, len(recips))
	for _, rc := range recips {
		if !k.AllowSelf && r.ActorID != nil && rc.UserID == *r.ActorID {
			continue
		}
		ids = append(ids, rc.UserID)
	}
	out := map[uuid.UUID]bool{}
	if len(ids) == 0 || r.NodeID == nil {
		return out, nil
	}
	ranks, err := ownRanks(ctx, q, ids, *r.NodeID)
	if err != nil {
		return nil, err
	}
	min := max(k.MinRank, RankViewer)
	for id, rank := range ranks {
		if rank >= min {
			out[id] = true
		}
	}
	return out, nil
}

// ownRankOn is a person (u) rank on node alias (see notifyEligible); 0 for
// a disabled person, a service, or a missing or trashed node.
func ownRankOn(n string) string {
	return `CASE WHEN u.disabled_at IS NOT NULL OR u.kind <> 'person' OR ` + n + `.id IS NULL OR ` + n + `.trashed_at IS NOT NULL THEN 0
	ELSE LEAST(drive_access_rank(u.id, u.is_staff, u.base_role = 'admin', ` + n + `.id),
		CASE WHEN u.base_role = 'guest' THEN 3 ELSE 4 END,
		CASE WHEN u.writes_paused_at IS NOT NULL THEN 1 ELSE 4 END) END`
}

func ownRanks(ctx context.Context, q querier, users []uuid.UUID, node uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := q.Query(ctx, `SELECT u.id, `+ownRankOn("n")+` FROM users u LEFT JOIN nodes n ON n.id = $2 WHERE u.id = ANY($1)`, users, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]int{}
	for rows.Next() {
		var id uuid.UUID
		var rank int
		if err := rows.Scan(&id, &rank); err != nil {
			return nil, err
		}
		out[id] = rank
	}
	return out, rows.Err()
}

func ownRank(ctx context.Context, q querier, user, node uuid.UUID) (int, error) {
	r, err := ownRanks(ctx, q, []uuid.UUID{user}, node)
	return r[user], err
}

// applyGrouped is the default merge: grow the person's unread row with the
// same group key from the last Window, or start a new one.
func applyGrouped(ctx context.Context, tx pgx.Tx, k *NotifyKind, r QueueRow, rc Recipient) (*NotifyChange, error) {
	key := ""
	if k.GroupKey != nil {
		key = k.GroupKey(r)
	}
	if key == "" {
		key = "q:" + uuid.NewString()
	}
	window := k.Window
	if window <= 0 {
		window = notifyDefaultMerge
	}
	payload, _ := json.Marshal(r.Payload)
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM notifications WHERE user_id = $1 AND kind = $2 AND group_key = $3
		AND read_at IS NULL AND archived_at IS NULL AND last_at > now() - $4::float8 * interval '1 second' ORDER BY last_at DESC LIMIT 1 FOR UPDATE`,
		rc.UserID, k.ID, key, window.Seconds()).Scan(&id)
	change := &NotifyChange{UserID: rc.UserID, Kind: k.ID, Stage: "open", Alert: true}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		id = newID()
		if _, err := tx.Exec(ctx, `INSERT INTO notifications (id, user_id, kind, group_key, node_id, link_id, session_id, actor_kind, actor_id,
				payload, item_count, reason, subscription_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,$11,$12)`,
			id, rc.UserID, k.ID, key, r.NodeID, r.LinkID, r.SessionID, actorKindOf(r), r.ActorID, payload, rc.Reason, rc.SubscriptionID); err != nil {
			return nil, err
		}
		change.What = "created"
	case err != nil:
		return nil, err
	default:
		if _, err := tx.Exec(ctx, `UPDATE notifications SET item_count = item_count + 1, payload = $2, actor_id = $3, last_at = now(), seen_at = NULL
			WHERE id = $1`, id, payload, r.ActorID); err != nil {
			return nil, err
		}
		change.What = "grew"
	}
	change.NotificationID = id
	// A kind that lists its items (a grouped share) keeps which node each was.
	var node *uuid.UUID
	if notifyHasItems(k.ID) {
		node = r.NodeID
	}
	if err := addNotifyItem(ctx, tx, id, rc.UserID, r, node); err != nil {
		return nil, err
	}
	return change, nil
}

func actorKindOf(r QueueRow) string {
	switch {
	case r.LinkID != nil && r.Kind == "link.upload":
		return "link"
	case r.ActorID != nil:
		return "user"
	}
	return "system"
}

// addNotifyItem records the event against the notification (the dedupe key)
// while it holds fewer than notifyItemCap items.
func addNotifyItem(ctx context.Context, tx pgx.Tx, id, user uuid.UUID, r QueueRow, node *uuid.UUID) error {
	if r.EventID == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO notification_items (notification_id, user_id, event_id, node_id)
		SELECT $1, $2, $3, $4 WHERE (SELECT count(*) FROM notification_items WHERE notification_id = $1) < $5
		ON CONFLICT DO NOTHING`, id, user, *r.EventID, node, notifyItemCap)
	return err
}

// deliverNotifyChanges hands the batch's changes to each provider, keeping
// only the people whose preferences have that provider on for the kind.
func (s *Service) deliverNotifyChanges(ctx context.Context, tx pgx.Tx, changes []NotifyChange) error {
	if len(changes) == 0 {
		return nil
	}
	users := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, c := range changes {
		if !users[c.UserID] {
			users[c.UserID] = true
			ids = append(ids, c.UserID)
		}
	}
	matrix := map[uuid.UUID]map[string]map[string]bool{}
	rows, err := tx.Query(ctx, `SELECT user_id, matrix FROM notification_prefs WHERE user_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id uuid.UUID
		var b []byte
		if err := rows.Scan(&id, &b); err != nil {
			rows.Close()
			return err
		}
		m := map[string]map[string]bool{}
		_ = json.Unmarshal(b, &m)
		matrix[id] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range notifyProviders {
		var mine []NotifyChange
		for _, c := range changes {
			if notifyWants(matrix[c.UserID], c.Kind, p) {
				mine = append(mine, c)
			}
		}
		if len(mine) == 0 {
			continue
		}
		if err := p.Deliver(ctx, tx, mine); err != nil {
			return err
		}
	}
	return nil
}

// notifyWants: the person's own choice for this kind and channel, else the
// channel's default.
func notifyWants(m map[string]map[string]bool, kind string, p NotifyProvider) bool {
	if v, ok := m[kind][p.ID()]; ok {
		return v
	}
	return p.DefaultOn(kind)
}

// ReapNotifications is the retention chore: rows older than 90 days go (done
// or not), each person keeps at most 2,000 (oldest read first), and
// subscriptions on links revoked or expired more than 30 days ago go.
func (s *Service) ReapNotifications(ctx context.Context) (int64, error) {
	if !s.Notifications {
		return 0, nil
	}
	var n int64
	tag, err := s.DB.Exec(ctx, `DELETE FROM notifications WHERE last_at < now() - $1::float8 * interval '1 second'`, notifyRetention.Seconds())
	if err != nil {
		return 0, err
	}
	n += tag.RowsAffected()
	tag, err = s.DB.Exec(ctx, `DELETE FROM notifications WHERE id IN (
		SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY user_id ORDER BY (read_at IS NOT NULL), last_at DESC) AS rn
			FROM notifications WHERE user_id IN (SELECT user_id FROM notifications GROUP BY user_id HAVING count(*) > $1)) x
		WHERE rn > $1)`, notifyPerPerson)
	if err != nil {
		return n, err
	}
	n += tag.RowsAffected()
	_, err = s.DB.Exec(ctx, `DELETE FROM notification_subscriptions s USING share_links l WHERE l.id = s.link_id
		AND (l.revoked_at < now() - interval '30 days' OR l.expires_at < now() - interval '30 days')`)
	return n, err
}

// processNotifications is the job runner's turn at the queue (drain).
func (r *JobRunner) processNotifications(ctx context.Context) {
	if !r.S.Notifications {
		return
	}
	if _, err := r.S.ProcessNotifications(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("process notifications", "err", err)
	}
}

// notifyChores finishes idle link upload sessions and applies retention.
func (r *JobRunner) notifyChores(ctx context.Context) {
	if !r.S.Notifications {
		return
	}
	if n, err := r.S.SettleLinkSessions(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("settle link upload sessions", "err", err)
	} else if n > 0 {
		r.S.Log.Info("finished idle link upload sessions", "count", n)
	}
	if n, err := r.S.ReapNotifications(ctx); err != nil && ctx.Err() == nil {
		r.S.Log.Error("reap notifications", "err", err)
	} else if n > 0 {
		r.S.Log.Info("deleted old notifications", "count", n)
	}
}
