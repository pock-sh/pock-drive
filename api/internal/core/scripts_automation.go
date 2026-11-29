package core

// Automation: hooks (on) and schedules (every), workstream F2
// (docs/scripts-v2-spec.md S-09 to S-15, S-28, §4.2; docs/scripts-automation.md).
//
// Hooks: ONE follower of the event log (DispatchScripts) reads up to the
// event horizon and fans each event out into script_deliveries, one row
// per (subscription, event): delivery is idempotent. An executor in each
// replica claims deliveries with a lease and runs each as a run with no
// person (runScript with Person nil): one at a time per binding,
// at-least-once, retried with backoff, then dead. Schedules: a chore
// claims due schedules and queues a delivery per tick (missed ticks
// coalesce into the next one). Everything here is a no-op while
// DRIVE_SCRIPTS_AUTOMATION is off: no delivery row, no cursor.
//
// A run with no person acts purely as the script's identity. The person
// whose change set a hook off (who uploaded the file) is never its caller:
// nothing here reads the event's actor beyond its kind.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// AutomationConfig is DRIVE_SCRIPTS_AUTOMATION and its limits (config/scripts.go).
type AutomationConfig struct {
	On           bool          // DRIVE_SCRIPTS_AUTOMATION=1 and scripts on
	Off          string        // why it is off ("" when on); shown in /config
	Slots        int           // slots automation may use per replica (≤ slots − 1)
	HookAttempts int           // attempts before a delivery is dead
	HookMaxAge   time.Duration // events older than this are not delivered
	// HookCatchUp: hooks switched on again deliver what happened while
	// they were off (within HookMaxAge) instead of starting from now
	// (DRIVE_SCRIPTS_HOOK_CATCH_UP=1; hooksReenabled).
	HookCatchUp bool
	ChainBudget time.Duration // a chain's time budget (0: scriptapi.ChainTime)
	// Backlog and StartsPerMinute bound one binding (0: MaxQueuedPerBinding,
	// MaxStartsPerBindingMinute).
	Backlog         int
	StartsPerMinute int
}

// chainTime is a chain's time budget.
func (sc *Scripts) chainTime() time.Duration {
	if sc == nil || sc.Automation.ChainBudget <= 0 {
		return scriptapi.ChainTime
	}
	return sc.Automation.ChainBudget
}

// AutomationOn reports whether the automation runs at all (hooks or
// schedules switched on, a slot left for people); hooksOn and schedulesOn
// (scripts_parts.go) say which part.
func (s *Service) AutomationOn() bool {
	return s.Scripts != nil && s.Scripts.Automation.On && (s.Scripts.Parts.Hooks || s.Scripts.Parts.Schedules)
}

// Bounds that keep one busy folder from crowding out the rest (workstream
// F2): a binding holds at most MaxQueuedPerBinding queued deliveries (an
// event past that is kept as a skipped delivery, reason backlog, and its
// subscription shows it fell behind), and starts at most
// MaxStartsPerBindingMinute runs a minute; the executor serves the binding
// it served least recently first.
const (
	MaxQueuedPerBinding       = 500
	MaxStartsPerBindingMinute = 60
	dispatchBatch             = 200
	scheduleBatch             = 50
	scheduleEvery             = 15 * time.Second
	automationPoll            = 5 * time.Second
)

func (sc *Scripts) hookAttempts() int {
	if sc.Automation.HookAttempts <= 0 {
		return 8
	}
	return sc.Automation.HookAttempts
}

func (sc *Scripts) backlog() int {
	if sc.Automation.Backlog <= 0 {
		return MaxQueuedPerBinding
	}
	return sc.Automation.Backlog
}

func (sc *Scripts) startsPerMinute() int {
	if sc.Automation.StartsPerMinute <= 0 {
		return MaxStartsPerBindingMinute
	}
	return sc.Automation.StartsPerMinute
}

func (sc *Scripts) hookMaxAge() time.Duration {
	if sc.Automation.HookMaxAge <= 0 {
		return 24 * time.Hour
	}
	return sc.Automation.HookMaxAge
}

// automationSlots bounds the automation runs in flight on this replica
// (spec S-28: at most Automation.Slots, never the last slot).
var automationSlots sync.Map // *Scripts → chan struct{}

func (sc *Scripts) automationSem() chan struct{} {
	n := sc.Automation.Slots
	if n <= 0 {
		n = 1
	}
	if limit := cap(sc.slots) - 1; n > limit {
		n = limit
	}
	if n < 0 {
		n = 0
	}
	v, _ := automationSlots.LoadOrStore(sc, make(chan struct{}, n))
	return v.(chan struct{})
}

func init() {
	syncSubscriptions = syncScriptSubscriptions
	approveHooks = append(approveHooks, claimEventNamespace, func(ctx context.Context, s *Service, tx pgx.Tx, v *ScriptVersionDetail) error {
		return syncScriptSubscriptions(ctx, s, tx, v.ScriptID)
	})
}

// ---- subscriptions ----

// syncSubscriptions rewrites a binding's subscriptions from its approved
// version's on/every (F2), inside the approval or binding transaction.
var syncSubscriptions = func(ctx context.Context, s *Service, tx pgx.Tx, scriptID [16]byte) error { return nil }

// syncScriptSubscriptions keeps every binding's hooks and schedules in
// step with the script's approved version. Rows of entries the version
// still has are kept (their delivery history and next tick with them).
func syncScriptSubscriptions(ctx context.Context, s *Service, tx pgx.Tx, scriptID [16]byte) error {
	rows, err := tx.Query(ctx, `SELECT sb.id, v.id, v.declaration FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id
		JOIN script_versions v ON v.id = sc.approved_version_id WHERE sb.script_id = $1`, uuid.UUID(scriptID))
	if err != nil {
		return err
	}
	type bv struct {
		binding, version uuid.UUID
		decl             []byte
	}
	var all []bv
	for rows.Next() {
		var b bv
		if err := rows.Scan(&b.binding, &b.version, &b.decl); err != nil {
			rows.Close()
			return err
		}
		all = append(all, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, b := range all {
		d, err := scriptdecl.Parse(declJSON(b.decl))
		if err != nil {
			return fmt.Errorf("stored declaration %s: %w", b.version, err)
		}
		keep := []string{}
		for typ, h := range d.On {
			keep = append(keep, "on "+typ)
			filter, _ := json.Marshal(h.Where)
			if h.Where == nil {
				filter = []byte("{}")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO script_subscriptions (id, binding_id, version_id, kind, name, event_type, filter, reentrant, max_repeats)
				VALUES ($1,$2,$3,'on',$4,$4,$5,$6,$7)
				ON CONFLICT (binding_id, kind, name) DO UPDATE SET version_id = EXCLUDED.version_id, filter = EXCLUDED.filter, reentrant = EXCLUDED.reentrant,
					max_repeats = EXCLUDED.max_repeats`,
				newID(), b.binding, b.version, typ, filter, h.Reentrant, clampRepeats(h.MaxRepeats)); err != nil {
				return err
			}
		}
		for name, sch := range d.Every {
			keep = append(keep, "every "+name)
			next, err := nextTick(sch.Cron, sch.TZ, b.binding, name, time.Now())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO script_subscriptions (id, binding_id, version_id, kind, name, cron, tz, next_at)
				VALUES ($1,$2,$3,'every',$4,$5,$6,$7)
				ON CONFLICT (binding_id, kind, name) DO UPDATE SET version_id = EXCLUDED.version_id,
					next_at = CASE WHEN script_subscriptions.cron IS DISTINCT FROM EXCLUDED.cron OR script_subscriptions.tz IS DISTINCT FROM EXCLUDED.tz
						THEN EXCLUDED.next_at ELSE script_subscriptions.next_at END,
					cron = EXCLUDED.cron, tz = EXCLUDED.tz`,
				newID(), b.binding, b.version, name, sch.Cron, sch.TZ, next); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM script_subscriptions WHERE binding_id = $1 AND NOT (kind || ' ' || name = ANY($2))`, b.binding, keep); err != nil {
			return err
		}
	}
	return nil
}

// nextTick is a schedule's next fire after now, plus its jitter: a fixed
// offset per binding and schedule, sha256 of both modulo
// min(60 s, interval / 10), so replicas agree and schedules spread.
func nextTick(expr, tz string, binding uuid.UUID, name string, now time.Time) (time.Time, error) {
	c, err := scriptdecl.ParseCron(expr)
	if err != nil {
		return time.Time{}, err
	}
	loc, err := scriptdecl.LoadZone(tz)
	if err != nil {
		return time.Time{}, err
	}
	next := c.Next(now, loc)
	if next.IsZero() {
		return time.Time{}, fmt.Errorf("the schedule %s never fires", name)
	}
	return next.Add(scheduleJitter(c, loc, binding, name)), nil
}

func scheduleJitter(c *scriptdecl.Cron, loc *time.Location, binding uuid.UUID, name string) time.Duration {
	span := min(60*time.Second, scriptdecl.MinInterval(c, loc)/10)
	if span < time.Second {
		return 0
	}
	sum := sha256.Sum256(append(binding[:], name...))
	return time.Duration(binary.BigEndian.Uint64(sum[:8])%uint64(span/time.Second)) * time.Second
}

// claimEventNamespace: the first approved version that declares a
// namespace claims it for its repository (scripts.source); a version of
// another repository that declares it can't be approved (spec S-14), so a
// subscriber to script.<namespace>.* knows whose reviewed code emitted it.
func claimEventNamespace(ctx context.Context, s *Service, tx pgx.Tx, v *ScriptVersionDetail) error {
	if v.Declaration == nil || v.Declaration.Events == nil {
		return nil
	}
	ns := v.Declaration.Events.Namespace
	var source string
	var decider *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT sc.source, sv.decided_by FROM scripts sc JOIN script_versions sv ON sv.script_id = sc.id
		WHERE sc.id = $1 AND sv.id = $2`, v.ScriptID, v.ID).Scan(&source, &decider); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO script_event_namespaces (namespace, source, claimed_by) VALUES ($1,$2,$3) ON CONFLICT (namespace) DO NOTHING`,
		ns, source, decider)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		a := Actor{Channel: "web"}
		if decider != nil {
			if u, err := s.UserByID(ctx, *decider); err == nil {
				a.User = u
			}
		}
		return s.emit(ctx, tx, a, EventIn{Type: "script.namespace_claimed", Data: map[string]any{"namespace": ns, "source": source, "version_id": v.ID}})
	}
	var owner string
	if err := tx.QueryRow(ctx, `SELECT source FROM script_event_namespaces WHERE namespace = $1`, ns).Scan(&owner); err != nil {
		return err
	}
	if owner != source {
		return errf(ErrConflict, "the event namespace "+ns+" belongs to "+owner)
	}
	return nil
}

// ---- the follower ----

// hookSub is one hook subscription as the dispatcher sees it.
type hookSub struct {
	id, binding, anchor, script, principal uuid.UUID
	version                                uuid.UUID // the version it was synced from (finding G)
	typ                                    string
	where                                  *scriptdecl.Where
	filter                                 []byte // the filter as stored, recorded on each delivery
	reentrant, active                      bool
	maxRepeats                             int // a reentrant hook's comebacks in one ancestry (scripts_lineage.go)
}

// evRow is one event as the automation reads it.
type evRow struct {
	seq     int64
	id      uuid.UUID
	typ     string
	node    *uuid.UUID
	data    map[string]any
	cause   *Cause
	actor   string
	at      time.Time
	routine bool
}

func scanEvRow(row pgx.Row) (*evRow, error) {
	var e evRow
	var data, cause []byte
	if err := row.Scan(&e.seq, &e.id, &e.typ, &e.node, &data, &cause, &e.actor, &e.at, &e.routine); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(data, &e.data)
	if len(cause) > 0 && string(cause) != "null" {
		e.cause = &Cause{}
		if json.Unmarshal(cause, e.cause) != nil {
			e.cause = nil
		}
	}
	return &e, nil
}

const evSelect = `SELECT seq, id, type, node_id, data, client->'cause', actor_kind, at, routine FROM events `

// Hooks off and on again (review of #140). A replica with hooks off notes
// it (hooksOffKey); a replica dispatching hooks notes that (hooksOnKey),
// at most every hooksNoteEvery. Hooks are "on again" when a replica noted
// them off after the last dispatch and nothing has dispatched for
// hooksOffGap: everything was off, not a rolling deploy (where some
// replica keeps dispatching) and not an outage with hooks on (nobody noted
// them off; HookMaxAge still decides then). On again, the follower starts
// from now and what was queued before is cancelled (switched_off), unless
// the operator asks for catch-up (DRIVE_SCRIPTS_HOOK_CATCH_UP=1).
const (
	hooksOffKey    = "scripts_hooks_off"
	hooksOnKey     = "scripts_hooks_on"
	hooksNoteEvery = 30 * time.Second
	hooksOffGap    = 2 * time.Minute
)

// noteHooks marks key now (at most every hooksNoteEvery unless now).
func (s *Service) noteHooks(ctx context.Context, q querier, key string, now bool) error {
	_, err := q.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, '{}'::jsonb)
		ON CONFLICT (key) DO UPDATE SET updated_at = now() WHERE $3 OR settings.updated_at < now() - make_interval(secs => $2)`,
		key, hooksNoteEvery.Seconds(), now)
	return err
}

func (s *Service) hooksReenabled(ctx context.Context, q querier) (bool, error) {
	var again bool
	err := q.QueryRow(ctx, `SELECT off.at > coalesce(o.at, '-infinity') AND coalesce(o.at, '-infinity') < now() - make_interval(secs => $1)
		FROM (SELECT updated_at AS at FROM settings WHERE key = $2) off LEFT JOIN (SELECT updated_at AS at FROM settings WHERE key = $3) o ON true`,
		hooksOffGap.Seconds(), hooksOffKey, hooksOnKey).Scan(&again)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // never noted off
	}
	return again, err
}

// DispatchScripts is the one follower of the event log for hooks: it
// reads up to the event horizon (never past an event whose transaction
// may still commit) and queues a delivery for each subscription an event
// passes (spec S-11). It returns how many events it passed.
func (s *Service) DispatchScripts(ctx context.Context) (int, error) {
	if !s.hooksOn() {
		// Off: no cursor, no deliveries; only a note that a replica has
		// hooks off (hooksReenabled).
		return 0, s.noteHooks(ctx, s.DB, hooksOffKey, false)
	}
	horizon, settled, err := s.eventHorizon(ctx, "scripts", 0)
	if err != nil || !settled {
		return 0, err
	}
	processed, queued := 0, 0
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// First start = now: turned on weeks after deploying replays nothing.
		if _, err := tx.Exec(ctx, `INSERT INTO outbox_cursors (name, seq) VALUES ('scripts', $1) ON CONFLICT DO NOTHING`, horizon); err != nil {
			return err
		}
		var cursor int64
		if err := tx.QueryRow(ctx, `SELECT seq FROM outbox_cursors WHERE name = 'scripts' FOR UPDATE`).Scan(&cursor); err != nil {
			return err
		}
		// Hooks switched on again start from now (review of #140).
		again, err := s.hooksReenabled(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.noteHooks(ctx, tx, hooksOnKey, again); err != nil {
			return err
		}
		if again && !s.Scripts.Automation.HookCatchUp {
			if horizon > cursor {
				gap, _ := json.Marshal(map[string]any{"from_seq": cursor + 1, "to_seq": horizon, "at": time.Now().UTC(), "reason": "hooks_off"})
				if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('scripts_dispatch_gap', $1)
					ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, gap); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE outbox_cursors SET seq = $1 WHERE name = 'scripts'`, horizon); err != nil {
					return err
				}
				s.Log.Warn("script hooks on again: events while they were off are not delivered (DRIVE_SCRIPTS_HOOK_CATCH_UP=1 delivers them)",
					"from", cursor+1, "to", horizon)
				cursor = horizon
			}
			// What waited through the off period doesn't run either.
			if _, err := tx.Exec(ctx, `UPDATE script_deliveries d SET state = 'cancelled', reason = 'switched_off', finished_at = now()
				FROM script_subscriptions ss WHERE ss.id = d.subscription_id AND ss.kind = 'on' AND d.state = 'queued'`); err != nil {
				return err
			}
		}
		// After an outage, events past the age limit are not delivered: the
		// cursor jumps to the first event inside the window, and says so.
		var firstAt time.Time
		err = tx.QueryRow(ctx, `SELECT at FROM events WHERE seq > $1 AND seq <= $2 ORDER BY seq LIMIT 1`, cursor, horizon).Scan(&firstAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		maxAge := s.Scripts.hookMaxAge()
		if err == nil && time.Since(firstAt) > maxAge {
			var to int64
			if err := tx.QueryRow(ctx, `SELECT coalesce(min(seq) - 1, $2) FROM events WHERE seq > $1 AND seq <= $2 AND at >= now() - make_interval(secs => $3)`,
				cursor, horizon, maxAge.Seconds()).Scan(&to); err != nil {
				return err
			}
			if to > cursor {
				gap, _ := json.Marshal(map[string]any{"from_seq": cursor + 1, "to_seq": to, "at": time.Now().UTC()})
				if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('scripts_dispatch_gap', $1)
					ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, gap); err != nil {
					return err
				}
				s.Log.Warn("script hooks skipped events past the age limit", "from", cursor+1, "to", to)
				cursor = to
			}
		}
		rows, err := tx.Query(ctx, evSelect+`WHERE seq > $1 AND seq <= $2 ORDER BY seq LIMIT $3`, cursor, horizon, dispatchBatch)
		if err != nil {
			return err
		}
		var evs []*evRow
		for rows.Next() {
			e, err := scanEvRow(rows)
			if err != nil {
				rows.Close()
				return err
			}
			evs = append(evs, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(evs) == 0 {
			return nil
		}
		subs, err := s.hookSubs(ctx, tx)
		if err != nil {
			return err
		}
		f := &fanout{s: s, tx: tx, backlog: map[uuid.UUID]int{}, users: map[uuid.UUID]*User{}}
		for _, e := range evs {
			cursor = e.seq
			processed++
			n, err := f.event(ctx, e, subs)
			if err != nil {
				return err
			}
			queued += n
		}
		if _, err := tx.Exec(ctx, `UPDATE outbox_cursors SET seq = $1 WHERE name = 'scripts'`, cursor); err != nil {
			return err
		}
		if queued > 0 {
			_, err = tx.Exec(ctx, `SELECT pg_notify('drive_scripts', '')`)
		}
		return err
	})
	return processed, err
}

// hookSubs are every hook subscription, by event type, with whether its
// binding may run now (on, the script approved at this version and not
// revoked, its folder not in the trash).
func (s *Service) hookSubs(ctx context.Context, q querier) (map[string][]hookSub, error) {
	rows, err := q.Query(ctx, `SELECT ss.id, ss.binding_id, sb.anchor_id, sb.script_id, sc.principal_id, ss.version_id, ss.event_type, ss.filter, ss.reentrant, ss.max_repeats,
			sb.state = 'on' AND sc.revoked_at IS NULL AND sc.approved_version_id = ss.version_id
			  AND (sb.version_id IS NULL OR sb.version_id = sc.approved_version_id) AND an.trashed_at IS NULL
		FROM script_subscriptions ss JOIN script_bindings sb ON sb.id = ss.binding_id JOIN scripts sc ON sc.id = sb.script_id
		JOIN nodes an ON an.id = sb.anchor_id WHERE ss.kind = 'on'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]hookSub{}
	for rows.Next() {
		var h hookSub
		var filter []byte
		if err := rows.Scan(&h.id, &h.binding, &h.anchor, &h.script, &h.principal, &h.version, &h.typ, &filter, &h.reentrant, &h.maxRepeats, &h.active); err != nil {
			return nil, err
		}
		h.filter = filter
		if len(filter) > 2 {
			h.where = &scriptdecl.Where{}
			if err := json.Unmarshal(filter, h.where); err != nil {
				continue // fail closed: a filter that can't be read matches nothing
			}
		}
		out[h.typ] = append(out[h.typ], h)
	}
	return out, rows.Err()
}

type fanout struct {
	s       *Service
	tx      pgx.Tx
	backlog map[uuid.UUID]int // queued deliveries per binding
	users   map[uuid.UUID]*User
}

func (f *fanout) user(ctx context.Context, id uuid.UUID) *User {
	if u, ok := f.users[id]; ok {
		return u
	}
	u, err := f.s.UserByID(ctx, id)
	if err != nil || u.DisabledAt != nil {
		u = nil
	}
	f.users[id] = u
	return u
}

// event queues the deliveries of one event (spec S-11, in its order).
func (f *fanout) event(ctx context.Context, e *evRow, subs map[string][]hookSub) (int, error) {
	s, tx := f.s, f.tx
	cands := subs[e.typ]
	if e.node == nil || len(cands) == 0 {
		return 0, nil
	}
	// A script's own event: only from the repository that owns its
	// namespace (a forged one reaches nobody).
	if ns, _, ok := scriptdecl.CustomEventType(e.typ); ok {
		sid, _ := e.data["script_id"].(string)
		var owned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scripts sc JOIN script_event_namespaces n ON n.source = sc.source
			WHERE sc.id::text = $1 AND n.namespace = $2)`, sid, ns).Scan(&owned); err != nil {
			return 0, err
		}
		if !owned {
			return 0, nil
		}
	}
	// 1: the subscription's bound folder is the node or above it.
	rows, err := tx.Query(ctx, `SELECT ancestor_id FROM node_paths WHERE descendant_id = $1`, *e.node)
	if err != nil {
		return 0, err
	}
	above, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	// The event's lineage (scripts_lineage.go): the ancestry of every
	// delivery it makes, fixed now (a retry carries the same one).
	var anc Lineage
	if c := e.cause; c != nil && c.Kind == "script" {
		if anc, err = eventLineage(ctx, tx, e.seq); err != nil {
			return 0, err
		}
	}
	n := 0
	for _, sub := range cands {
		if !slices.Contains(above, sub.anchor) {
			continue
		}
		// 2: the binding may run.
		if !sub.active {
			if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET skipped_paused = skipped_paused + 1 WHERE id = $1`, sub.id); err != nil {
				return n, err
			}
			continue
		}
		// 3: not caused by this script, unless the hook says it may be.
		if c := e.cause; c != nil && c.Kind == "script" && c.ScriptID != nil && *c.ScriptID == sub.script && !sub.reentrant {
			if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET skipped_self = skipped_self + 1 WHERE id = $1`, sub.id); err != nil {
				return n, err
			}
			continue
		}
		// The binding's backlog is bounded, and checked before anything
		// costly (review B: a flood on one binding pays nothing per event
		// past it): the event is kept as a skipped delivery and the
		// subscription shows it fell behind.
		q, ok := f.backlog[sub.binding]
		if !ok {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM script_deliveries WHERE binding_id = $1 AND state = 'queued'`, sub.binding).Scan(&q); err != nil {
				return n, err
			}
			f.backlog[sub.binding] = q
		}
		state, reason := "queued", (*string)(nil)
		if q >= s.Scripts.backlog() {
			state, reason = "skipped", ptr("backlog")
		}
		// 6 (first part): the chain's depth. A run caused by a script joins
		// its chain one deeper.
		var chain *uuid.UUID
		depth := 0
		if c := e.cause; c != nil && c.Kind == "script" && c.ChainID != nil {
			chain, depth = c.ChainID, c.Depth+1
		}
		// A loop (scripts_lineage.go): this hook of this binding is in the
		// event's ancestry already. Kept as a skipped delivery, for admins.
		// Past the depth limit the depth says why (chain_limit, below).
		loop := state == "queued" && depth <= scriptapi.ChainMaxDepth && loopRefused(anc, sub.binding, sub.typ, sub.reentrant, sub.maxRepeats)
		if state == "queued" && !loop {
			// 4: the identity can read the node now, through this binding.
			u := f.user(ctx, sub.principal)
			if u == nil {
				continue
			}
			node, rel, ok, err := s.hookReach(ctx, u, sub.anchor, sub.binding, *e.node, e.typ == "node.trashed")
			if err != nil {
				return n, err
			}
			if !ok {
				continue
			}
			// 5: the where filter.
			match, err := s.whereMatches(ctx, u, sub.where, e, node, rel)
			if err != nil {
				return n, err
			}
			if !match {
				continue
			}
		}
		// 6: the chain (S-15). A delivery past the depth limit is queued all
		// the same: its run is refused at start and recorded (skipped,
		// chain_limit), so the cut shows on the run records, not only here.
		limit := ""
		switch {
		case loop:
			state, reason, limit = "skipped", ptr("loop_detected"), scriptapi.LimitLoop
		case state == "queued" && chain != nil:
			// The fan-out cap: at most ChainMaxPerHop deliveries of one
			// chain at one depth (whatever their state, so a cut is final).
			var at int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM script_deliveries WHERE chain_id = $1 AND depth = $2 AND reason IS DISTINCT FROM 'loop_detected'`,
				*chain, depth).Scan(&at); err != nil {
				return n, err
			}
			if at >= scriptapi.ChainMaxPerHop {
				state, reason, limit = "skipped", ptr("chain_limit"), scriptapi.LimitFanout
			}
		}
		id := newID()
		// The version and the filter that admitted it (finding G): checked
		// again against the hook as approved when it runs.
		tag, err := tx.Exec(ctx, `INSERT INTO script_deliveries (id, subscription_id, binding_id, event_id, event_seq, chain_id, depth, state, reason, finished_at, version_id, filter, lineage)
			VALUES ($1,$2,$3,$4,$4,(SELECT id FROM script_chains WHERE id = $5),$6,$7,$8, CASE WHEN $7 = 'queued' THEN NULL ELSE now() END, $9, $10, $11)
			ON CONFLICT DO NOTHING`, id, sub.id, sub.binding, e.seq, chain, depth, state, reason, sub.version, nullJSON(sub.filter), anc.json())
		if err != nil {
			return n, err
		}
		if tag.RowsAffected() == 0 {
			f.backlog[sub.binding] = q
			continue
		}
		if limit != "" {
			// The chain shows it was cut (no event: how a chain was cut
			// depends on what its hooks read; deliveryDead says why).
			if chain != nil {
				if _, err := tx.Exec(ctx, `UPDATE script_chains SET limited = coalesce(limited, $2) WHERE id = $1`, *chain, limit); err != nil {
					return n, err
				}
			}
			f.backlog[sub.binding] = q
			continue
		}
		// The chain's runs are counted here, in the order of its events
		// (review B): whether this delivery may run is settled now, not by
		// how fast the chain's other runs start.
		if state == "queued" && chain != nil && depth <= scriptapi.ChainMaxDepth {
			if _, err := tx.Exec(ctx, `WITH c AS (UPDATE script_chains SET runs = runs + 1 WHERE id = $2 AND runs < $3 RETURNING id)
				UPDATE script_deliveries SET over_runs = NOT EXISTS (SELECT 1 FROM c) WHERE id = $1 AND chain_id IS NOT NULL`, id, chain, scriptapi.ChainMaxRuns); err != nil {
				return n, err
			}
		}
		if state == "skipped" {
			if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET dropped = dropped + 1, fell_behind_at = now() WHERE id = $1`, sub.id); err != nil {
				return n, err
			}
			f.backlog[sub.binding] = q
			continue
		}
		f.backlog[sub.binding] = q + 1
		n++
	}
	return n, nil
}

// hookReach: the identity can read id (in the trash too, for
// node.trashed) through the binding at anchor: id is the anchor or below
// it, and every restricted folder between them is one the binding crosses
// (recordReach). Any other restricted folder stops the binding's grant, so
// whatever the identity reads past one comes from elsewhere (another
// binding of the same script) and is not this binding's to react to. It
// returns the node as the identity reads it and its path under the
// anchor.
func (s *Service) hookReach(ctx context.Context, u *User, anchor, binding, id uuid.UUID, trashed bool) (*Node, []string, bool, error) {
	n, err := s.loadNode(ctx, s.DB, Actor{User: u, Channel: "script"}, id, trashed)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	rows, err := s.DB.Query(ctx, `SELECT x.name, x.restricted AND NOT EXISTS (SELECT 1 FROM script_binding_reach r WHERE r.binding_id = $3 AND r.node_id = x.id)
		FROM node_paths np JOIN nodes x ON x.id = np.ancestor_id
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 ORDER BY np.depth DESC`, id, anchor, binding)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()
	rel := []string{}
	under := id == anchor
	for rows.Next() {
		var name string
		var restricted bool
		if err := rows.Scan(&name, &restricted); err != nil {
			return nil, nil, false, err
		}
		if restricted {
			return nil, nil, false, nil
		}
		rel = append(rel, name)
		under = true
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, err
	}
	if !under {
		return nil, nil, false, nil
	}
	return n, rel, true, nil
}

// whereMatches evaluates a hook's filter (spec S-12) in Go, reading as the
// identity.
func (s *Service) whereMatches(ctx context.Context, u *User, w *scriptdecl.Where, e *evRow, n *Node, rel []string) (bool, error) {
	if w == nil {
		return true, nil
	}
	if w.Under != "" {
		ok := false
		for i := 1; i < len(rel) && !ok; i++ { // strictly below a matching folder
			ok = scriptdecl.MatchGlob(w.Under, rel[:i])
		}
		if !ok {
			return false, nil
		}
	}
	if w.Kind != "" && hookKind(n) != w.Kind {
		return false, nil
	}
	if len(w.Extension) > 0 {
		name := strings.ToLower(n.Name)
		if !slices.ContainsFunc(w.Extension, func(x string) bool { return strings.HasSuffix(name, "."+x) }) {
			return false, nil
		}
	}
	if w.ViaLink != nil && (e.data["via_link"] != nil) != *w.ViaLink {
		return false, nil
	}
	if len(w.Operations) > 0 {
		ops, _ := e.data["operations"].([]any)
		if !slices.ContainsFunc(ops, func(o any) bool { s, _ := o.(string); return slices.Contains(w.Operations, s) }) {
			return false, nil
		}
	}
	if w.Tag != "" {
		f, err := ParseTagFilter(w.Tag)
		if err != nil {
			return false, nil
		}
		if err := s.effectiveTags(ctx, Actor{User: u, Channel: "script"}, []*Node{n}, 0); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(n.Tags, func(t Tag) bool { return tagMatches(f, t) }) {
			return false, nil
		}
	}
	return true, nil
}

func tagMatches(f TagFilter, t Tag) bool {
	switch f.Op {
	case "under":
		return t.Name == f.Name || strings.HasPrefix(t.Name, f.Name+".")
	case "any":
		return t.Name == f.Name
	case "eq":
		return t.Name == f.Name && strings.EqualFold(t.Value, f.Value)
	}
	return false
}

func hookKind(n *Node) string {
	if n.Kind == "file" && IsDatabaseName(n.Name) {
		return "database"
	}
	return n.Kind
}

// ---- the executor ----

// delivery is one claimed delivery.
type delivery struct {
	id, sub, binding uuid.UUID
	kind, name       string
	eventSeq         *int64
	tickAt           *time.Time
	missed           int
	chain            *uuid.UUID
	depth, attempts  int
	overRuns         bool
	rerun            bool // it ran before (a retry): this run counts against its chain
	lease            string
	lineage          Lineage // the ancestry, fixed when it was queued
}

// claimDelivery takes the next delivery to run, or nil: among bindings
// that are on and have none running, the one served least recently (and
// not past its starts this minute), and its oldest due delivery. The
// claim is one guarded update, so two replicas never run one delivery, and
// the partial unique index keeps one running per binding.
func (s *Service) claimDelivery(ctx context.Context, worker string) (*delivery, error) {
	st, err := s.scriptsState(ctx, s.DB)
	if err != nil || st.Stopped {
		return nil, err // the stop switch holds deliveries queued
	}
	// Only the kinds of delivery this replica runs (review of #140, item 3):
	// with a part switched off here (a rolling deploy), its deliveries wait
	// for a replica that runs them instead of being cancelled.
	p := s.parts()
	rows, err := s.DB.Query(ctx, `SELECT c.id FROM (
			SELECT DISTINCT ON (d.binding_id) d.id, d.binding_id, d.next_at
			FROM script_deliveries d JOIN script_bindings sb ON sb.id = d.binding_id
			JOIN script_subscriptions ss ON ss.id = d.subscription_id AND (ss.kind = 'on' AND $2 OR ss.kind = 'every' AND $3)
			WHERE d.state = 'queued' AND d.next_at <= now() AND sb.state = 'on'
			  AND NOT EXISTS (SELECT 1 FROM script_deliveries r WHERE r.binding_id = d.binding_id AND r.state = 'running')
			ORDER BY d.binding_id, d.next_at, d.event_seq NULLS LAST, d.id) c
		LEFT JOIN script_automation_bindings ab ON ab.binding_id = c.binding_id
		WHERE ab.binding_id IS NULL OR ab.window_start <= now() - interval '1 minute' OR ab.window_runs < $1
		ORDER BY ab.last_started_at NULLS FIRST, c.next_at LIMIT 10`, s.Scripts.startsPerMinute(), p.Hooks, p.Schedules)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	lease := s.Scripts.Limits.Timeout
	if lease <= 0 {
		lease = scriptexec.DefaultLimits().Timeout
	}
	lease += 30 * time.Second
	for _, id := range ids {
		d := &delivery{lease: worker + "/" + newID().String()}
		var lin []byte
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, `UPDATE script_deliveries d SET state = 'running', attempts = attempts + 1, lease_owner = $2,
					lease_until = now() + make_interval(secs => $3)
				FROM script_subscriptions ss WHERE d.id = $1 AND d.state = 'queued' AND ss.id = d.subscription_id
				RETURNING d.id, d.subscription_id, d.binding_id, ss.kind, ss.name, d.event_seq, d.tick_at, d.missed_ticks, d.chain_id, d.depth, d.attempts, d.over_runs, d.lineage,
					d.attempts > 1 OR d.last_run_id IS NOT NULL`,
				id, d.lease, lease.Seconds()).Scan(&d.id, &d.sub, &d.binding, &d.kind, &d.name, &d.eventSeq, &d.tickAt, &d.missed, &d.chain, &d.depth, &d.attempts, &d.overRuns, &lin, &d.rerun)
			if err != nil {
				return err
			}
			d.lineage = parseLineage(lin)
			_, err = tx.Exec(ctx, `INSERT INTO script_automation_bindings (binding_id, last_started_at, window_start, window_runs) VALUES ($1, now(), now(), 1)
				ON CONFLICT (binding_id) DO UPDATE SET last_started_at = now(),
					window_runs = CASE WHEN script_automation_bindings.window_start <= now() - interval '1 minute' THEN 1 ELSE script_automation_bindings.window_runs + 1 END,
					window_start = CASE WHEN script_automation_bindings.window_start <= now() - interval '1 minute' THEN now() ELSE script_automation_bindings.window_start END`,
				d.binding)
			return err
		})
		var pe *pgconn.PgError
		switch {
		case err == nil:
			return d, nil
		case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pe) && pe.Code == "23505":
			continue // taken meanwhile, or its binding has one running
		default:
			return nil, err
		}
	}
	return nil, nil
}

// RunDueDeliveries claims and runs due deliveries one after another until
// none is left or no automation slot is free, and returns how many ran.
// Each takes a free slot without waiting, never the last one (spec S-28).
func (s *Service) RunDueDeliveries(ctx context.Context) (int, error) {
	if !s.AutomationOn() {
		return 0, nil
	}
	worker := automationWorker()
	ran := 0
	for ctx.Err() == nil {
		release, ok := s.takeAutomationSlot()
		if !ok {
			return ran, nil
		}
		d, err := s.claimDelivery(ctx, worker)
		if err != nil || d == nil {
			release()
			return ran, err
		}
		s.runDelivery(ctx, d)
		release()
		ran++
	}
	return ran, ctx.Err()
}

// takeAutomationSlot takes one of automation's own slots, only if free
// now. Automation has a pool of its own (review B): a hook, however long
// what it read makes it run, never holds a slot a click waits for, so the
// clicks' slots (R4) are the clicks' alone. The pool is at most the run
// slots less one, as before, so the replica's workers stay within twice
// its run slots (docs/scripts.md, memory arithmetic).
func (s *Service) takeAutomationSlot() (func(), bool) {
	sem := s.Scripts.automationSem()
	select {
	case sem <- struct{}{}:
	default:
		return nil, false
	}
	return func() { <-sem }, true
}

func automationWorker() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("api-%s-%d", host, os.Getpid())
}

// Codes on which a delivery is tried again (spec S-10); every other
// failure is dead at once: the same event against the same state would
// fail the same way.
var retryableCodes = []string{scriptexec.CodeUnavailable, scriptexec.CodeTimeout, scriptexec.CodeMemory, scriptexec.CodeCrashed,
	"lost", scriptexec.CodeStopped, "protocol"}

// runDelivery runs one claimed delivery and records how it ended. It
// checks again what dispatch checked (spec S-11: the binding may still
// run, the identity still reads the node), since time has passed.
func (s *Service) runDelivery(ctx context.Context, d *delivery) {
	finish := func(state, reason string, run *uuid.UUID, code string, retry bool) {
		s.finishDelivery(context.WithoutCancel(ctx), d, state, reason, run, code, retry)
	}
	b, err := s.loadBound(ctx, d.binding)
	if errors.Is(err, ErrNotFound) {
		finish("cancelled", "binding_gone", nil, "", false)
		return
	}
	if err != nil {
		finish("queued", "", nil, scriptexec.CodeUnavailable, true)
		return
	}
	var trashed bool
	if err := s.DB.QueryRow(ctx, `SELECT trashed_at IS NOT NULL FROM nodes WHERE id = $1`, b.anchor).Scan(&trashed); err != nil || trashed {
		finish("cancelled", "folder_trashed", nil, "", false)
		return
	}
	// A part this replica doesn't run (claimDelivery claims only the
	// others; kept as a floor): back to the queue for a replica that runs
	// it, never cancelled (review of #140, item 3).
	if p := s.parts(); d.kind == "on" && !p.Hooks || d.kind == "every" && !p.Schedules {
		finish("queued", "", nil, "", false)
		return
	}
	spec := RunSpec{Person: nil, Bound: b, Entry: d.name, DeliveryID: &d.id, Slot: SlotNone, Chain: d.chain, Depth: d.depth,
		OverRuns: d.overRuns, Rerun: d.rerun, Lineage: d.lineage}
	switch d.kind {
	case "on":
		hook, ok := b.decl.On[d.name]
		if !ok || d.eventSeq == nil {
			finish("cancelled", "binding_gone", nil, "", false)
			return
		}
		e, err := scanEvRow(s.DB.QueryRow(ctx, evSelect+`WHERE seq = $1`, *d.eventSeq))
		if errors.Is(err, pgx.ErrNoRows) {
			finish("cancelled", "event_gone", nil, "", false)
			return
		}
		if err != nil {
			finish("queued", "", nil, scriptexec.CodeUnavailable, true)
			return
		}
		if time.Since(e.at) > s.Scripts.hookMaxAge() {
			finish("skipped", "too_old", nil, "", false)
			return
		}
		u, err := s.UserByID(ctx, b.principal)
		if err != nil || u.DisabledAt != nil || e.node == nil {
			finish("dead", "", nil, scriptexec.CodeForbidden, false)
			return
		}
		node, rel, ok, err := s.hookReach(ctx, u, b.anchor, b.binding, *e.node, e.typ == "node.trashed")
		if err != nil {
			finish("queued", "", nil, scriptexec.CodeUnavailable, true)
			return
		}
		if !ok {
			finish("skipped", "unreadable", nil, "", false)
			return
		}
		// The hook as approved now admits the event (external review
		// 2026-11, finding G): a delivery queued under another version, or
		// before the filter changed, runs only if the current filter and
		// reentrant rule admit it too; else it is skipped, visibly.
		if c := e.cause; c != nil && c.Kind == "script" && c.ScriptID != nil && *c.ScriptID == b.script && !hook.Reentrant {
			finish("skipped", "filter_changed", nil, "", false)
			return
		}
		if match, err := s.whereMatches(ctx, u, hook.Where, e, node, rel); err != nil {
			finish("queued", "", nil, scriptexec.CodeUnavailable, true)
			return
		} else if !match {
			finish("skipped", "filter_changed", nil, "", false)
			return
		}
		// The loop rule as approved now (a version that took reentrant or
		// max_repeats away since it was queued).
		if d.depth <= scriptapi.ChainMaxDepth && loopRefused(d.lineage, b.binding, d.name, hook.Reentrant, hook.MaxRepeats) {
			finish("skipped", "loop_detected", nil, "", false)
			return
		}
		ev, err := s.hookEvent(ctx, u, b.anchor, b.binding, e, node, rel)
		if err != nil {
			finish("queued", "", nil, scriptexec.CodeUnavailable, true)
			return
		}
		spec.Trigger, spec.EntryKind, spec.Event, spec.CauseEvent, spec.EventType = "event", scriptexec.EntryOn, ev, &e.seq, e.typ
		// An event a tainted run caused taints the hook it sets off
		// (scripts_taint.go): its data may carry what that run read.
		spec.Tainted = e.cause != nil && e.cause.Kind == "script" && e.cause.Tainted
		if c := e.cause; c != nil && c.Kind == "script" && d.chain != nil && c.ChainID != nil && *c.ChainID == *d.chain {
			spec.Parent = &c.RunID
		}
	case "every":
		if _, ok := b.decl.Every[d.name]; !ok || d.tickAt == nil {
			finish("cancelled", "binding_gone", nil, "", false)
			return
		}
		spec.Trigger, spec.EntryKind = "schedule", scriptexec.EntryEvery
		spec.Tick = map[string]any{"at": d.tickAt.UTC().Format(time.RFC3339), "missed": d.missed}
		spec.Chain, spec.Depth, spec.Lineage = nil, 0, nil
	}
	// A later attempt announces nothing new only if an earlier one started
	// a run (review B: one that failed before its run started leaves no
	// run_started, so the first run that does start announces itself):
	// exactly one run_started per delivery that runs.
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM script_runs WHERE delivery_id = $1 AND state <> 'skipped')`, d.id).Scan(&spec.Again); err != nil {
		finish("queued", "", nil, scriptexec.CodeUnavailable, true)
		return
	}
	run, err := s.runScript(ctx, spec)
	if err != nil {
		var e *Error
		switch {
		case errors.Is(err, ErrNotFound):
			finish("cancelled", "binding_gone", nil, "", false)
		case errors.Is(err, ErrForbidden), errors.As(err, &e) && e.Code == ErrForbidden:
			finish("dead", "", nil, scriptexec.CodeForbidden, false)
		default:
			s.Log.Error("script delivery", "delivery", d.id, "err", err)
			finish("queued", "", nil, scriptexec.CodeUnavailable, true)
		}
		return
	}
	code := ""
	if run.Error != nil {
		code = run.Error.Code
	}
	switch {
	case run.State == "succeeded":
		finish("succeeded", "", &run.ID, "", false)
	case code == "chain_limit":
		finish("skipped", "chain_limit", &run.ID, code, false)
	case slices.Contains(retryableCodes, code):
		finish("queued", "", &run.ID, code, true)
	default:
		finish("dead", "", &run.ID, code, false)
	}
}

// finishDelivery records how a delivery ended: a retryable failure goes
// back to the queue after the backoff (10 s doubling, at most 30 min)
// while attempts and the event's age allow, else it is dead. Only the
// holder of the delivery's lease may finish it (a reaped and reclaimed
// delivery is the new holder's).
func (s *Service) finishDelivery(ctx context.Context, d *delivery, state, reason string, run *uuid.UUID, code string, retry bool) {
	var errJSON []byte
	if code != "" {
		errJSON, _ = json.Marshal(map[string]any{"code": code, "message": runFailure[code]})
	}
	if retry {
		state = "queued"
		tooOld := false
		if d.eventSeq != nil {
			var at time.Time
			if s.DB.QueryRow(ctx, `SELECT at FROM events WHERE seq = $1`, *d.eventSeq).Scan(&at) == nil {
				tooOld = time.Since(at) > s.Scripts.hookMaxAge()
			}
		}
		if d.attempts >= s.Scripts.hookAttempts() || tooOld {
			state = "dead"
		}
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var next any
		if state == "queued" {
			next = time.Now().Add(backoff(d.attempts))
		}
		tag, err := tx.Exec(ctx, `UPDATE script_deliveries SET state = $2, reason = $3, last_run_id = coalesce($4, last_run_id),
				last_error = coalesce($5, last_error), lease_owner = NULL, lease_until = NULL,
				next_at = coalesce($6, next_at), finished_at = CASE WHEN $2 = 'queued' THEN NULL ELSE now() END
			WHERE id = $1 AND state = 'running' AND lease_owner = $7`, d.id, state, nullStr(reason), run, nullJSON(errJSON), next, d.lease)
		if err != nil || tag.RowsAffected() == 0 || state != "dead" {
			return err
		}
		return s.deliveryDead(ctx, tx, d.id, d.binding, code, d.attempts)
	})
	if err != nil {
		s.Log.Error("finish script delivery", "delivery", d.id, "err", err)
	}
}

// deliveryDead notes a dead delivery. Not as an event (spec §6.3 names
// script.delivery_dead): every event takes the next number of the one
// log, and members read those numbers on their items' activity, so an
// event written only when a hook fails would let them count how often
// hooks failed, which depends on what the hooks read
// (TestScriptsNonInterferenceAutomation found it). Admins see dead
// deliveries in Admin › Scripts › Automation and the deliveries list.
func (s *Service) deliveryDead(ctx context.Context, tx pgx.Tx, id, binding uuid.UUID, code string, attempts int) error {
	s.Log.Warn("script delivery dead", "delivery", id, "binding", binding, "code", code, "attempts", attempts)
	return nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ---- schedules ----

// FireSchedules queues a delivery for each schedule that is due, unless
// one of its deliveries is still queued or running: then the tick is
// missed, and counted on the next one (missed ticks coalesce). It then
// sets the next tick after now, which skips every tick missed meanwhile.
// Due rows are claimed FOR UPDATE SKIP LOCKED, and a tick's delivery is
// unique, so two replicas never fire one tick twice.
func (s *Service) FireSchedules(ctx context.Context) (int, error) {
	if !s.schedulesOn() {
		return 0, nil
	}
	fired := 0
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT ss.id, ss.binding_id, ss.name, ss.cron, ss.tz, ss.next_at, ss.missed_ticks,
				sb.state = 'on' AND sc.revoked_at IS NULL AND sc.approved_version_id = ss.version_id
				  AND (sb.version_id IS NULL OR sb.version_id = sc.approved_version_id) AND an.trashed_at IS NULL
			FROM script_subscriptions ss JOIN script_bindings sb ON sb.id = ss.binding_id JOIN scripts sc ON sc.id = sb.script_id
			JOIN nodes an ON an.id = sb.anchor_id
			WHERE ss.kind = 'every' AND ss.next_at <= now() ORDER BY ss.next_at LIMIT $1 FOR UPDATE OF ss SKIP LOCKED`, scheduleBatch)
		if err != nil {
			return err
		}
		type due struct {
			id, binding    uuid.UUID
			name, cron, tz string
			at             time.Time
			missed         int
			active         bool
		}
		var all []due
		for rows.Next() {
			var d due
			if err := rows.Scan(&d.id, &d.binding, &d.name, &d.cron, &d.tz, &d.at, &d.missed, &d.active); err != nil {
				rows.Close()
				return err
			}
			all = append(all, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		now := time.Now()
		for _, d := range all {
			c, cerr := scriptdecl.ParseCron(d.cron)
			loc, lerr := scriptdecl.LoadZone(d.tz)
			if cerr != nil || lerr != nil {
				// Fail closed: a stored schedule that no longer parses never fires.
				if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET next_at = NULL WHERE id = $1`, d.id); err != nil {
					return err
				}
				continue
			}
			// Ticks that passed while nothing fired (an outage) besides this one.
			passed := 0
			for t := c.Next(d.at, loc); !t.IsZero() && !t.After(now) && passed < 1000; t = c.Next(t, loc) {
				passed++
			}
			next := c.Next(now, loc).Add(scheduleJitter(c, loc, d.binding, d.name))
			if !d.active {
				if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET next_at = $2, skipped_paused = skipped_paused + 1 WHERE id = $1`, d.id, next); err != nil {
					return err
				}
				continue
			}
			var busy bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM script_deliveries WHERE subscription_id = $1 AND state IN ('queued', 'running'))`, d.id).Scan(&busy); err != nil {
				return err
			}
			if busy {
				if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET next_at = $2, missed_ticks = missed_ticks + 1 + $3 WHERE id = $1`, d.id, next, passed); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO script_deliveries (id, subscription_id, binding_id, tick_at, missed_ticks) VALUES ($1,$2,$3,$4,$5)
				ON CONFLICT DO NOTHING`, newID(), d.id, d.binding, d.at, d.missed+passed); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE script_subscriptions SET next_at = $2, missed_ticks = 0 WHERE id = $1`, d.id, next); err != nil {
				return err
			}
			fired++
		}
		if fired > 0 {
			_, err = tx.Exec(ctx, `SELECT pg_notify('drive_scripts', '')`)
		}
		return err
	})
	return fired, err
}

// ---- the reaper ----

// ReapDeliveries requeues running deliveries whose lease ran out (their
// replica stopped: attempts kept; dead past the limit), skips queued
// hooks whose event is past the age limit (too_old), and deletes finished
// deliveries past the runs' retention.
func (s *Service) ReapDeliveries(ctx context.Context) (int64, error) {
	if !s.AutomationOn() {
		return 0, nil
	}
	var n int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		lost, _ := json.Marshal(map[string]any{"code": "lost", "message": runFailure["lost"]})
		rows, err := tx.Query(ctx, `UPDATE script_deliveries SET state = CASE WHEN attempts >= $1 THEN 'dead' ELSE 'queued' END,
				lease_owner = NULL, lease_until = NULL, next_at = now(), last_error = $2,
				finished_at = CASE WHEN attempts >= $1 THEN now() ELSE NULL END
			WHERE state = 'running' AND lease_until < now() RETURNING id, binding_id, state, attempts`, s.Scripts.hookAttempts(), lost)
		if err != nil {
			return err
		}
		type dead struct {
			id, binding uuid.UUID
			attempts    int
		}
		var deads []dead
		for rows.Next() {
			var d dead
			var state string
			if err := rows.Scan(&d.id, &d.binding, &state, &d.attempts); err != nil {
				rows.Close()
				return err
			}
			n++
			if state == "dead" {
				deads = append(deads, d)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, d := range deads {
			if err := s.deliveryDead(ctx, tx, d.id, d.binding, "lost", d.attempts); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE script_deliveries d SET state = 'skipped', reason = 'too_old', finished_at = now()
			FROM events e WHERE d.state = 'queued' AND d.event_seq = e.seq AND e.at < now() - make_interval(secs => $1)`, s.Scripts.hookMaxAge().Seconds())
		if err != nil {
			return err
		}
		n += tag.RowsAffected()
		tag, err = tx.Exec(ctx, `DELETE FROM script_deliveries WHERE state IN ('succeeded', 'skipped', 'cancelled', 'dead')
			AND finished_at < now() - make_interval(secs => $1)`, s.Scripts.RunRetention.Seconds())
		n += tag.RowsAffected()
		return err
	})
	return n, err
}

// ---- running it ----

// startScriptAutomation starts the follower and the executor on this
// replica: woken by NOTIFY drive_scripts and drive_events, polling every
// 5 s, firing schedules and reaping every 15 s. Up to Automation.Slots
// deliveries run at once, each holding a run slot it took without
// waiting.
func (s *Service) startScriptAutomation(ctx context.Context) {
	go s.automationLoop(ctx)
}

func (s *Service) automationLoop(ctx context.Context) {
	wake := make(chan struct{}, 1)
	go (&JobRunner{S: s}).listen(ctx, map[string]chan<- struct{}{"drive_scripts": wake, "drive_events": wake})
	poke := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	poll := time.NewTicker(automationPoll)
	defer poll.Stop()
	chores := time.NewTicker(scheduleEvery)
	defer chores.Stop()
	worker := automationWorker()
	var running sync.WaitGroup
	defer running.Wait()
	for ctx.Err() == nil {
		for ctx.Err() == nil {
			n, err := s.DispatchScripts(ctx)
			if err != nil && ctx.Err() == nil {
				s.Log.Error("dispatch script hooks", "err", err)
			}
			if err != nil || n < dispatchBatch {
				break
			}
		}
		for ctx.Err() == nil {
			release, ok := s.takeAutomationSlot()
			if !ok {
				break
			}
			d, err := s.claimDelivery(ctx, worker)
			if err != nil || d == nil {
				release()
				if err != nil && ctx.Err() == nil {
					s.Log.Error("claim script delivery", "err", err)
				}
				break
			}
			running.Add(1)
			go func() {
				defer running.Done()
				defer poke()
				defer release()
				s.runDelivery(ctx, d)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-poll.C:
		case <-chores.C:
			if err := s.scriptAutomationChores(ctx); err != nil && ctx.Err() == nil {
				s.Log.Error("script automation chores", "err", err)
			}
		}
	}
}

// StartScriptAutomation is how the binary starts automation; it does nothing
// while automation is off.
func (s *Service) StartScriptAutomation(ctx context.Context) {
	if s.AutomationOn() {
		s.startScriptAutomation(ctx)
	}
}

// scriptAutomationChores fires due schedules and reaps deliveries (also
// run from the job runner's minute chores, as a backstop).
func (s *Service) scriptAutomationChores(ctx context.Context) error {
	if !s.AutomationOn() {
		return nil
	}
	_, err1 := s.FireSchedules(ctx)
	_, err2 := s.ReapDeliveries(ctx)
	return errors.Join(err1, err2)
}
