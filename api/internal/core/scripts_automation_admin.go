package core

// Admin › Scripts › Automation (workstream F2; spec §6.2): the follower's
// place, each hook and schedule, the deliveries, the chains, and what can
// set off what. Admins only: to anyone else none of this exists (the
// routes answer as for any admin route, before any lookup).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// AutomationStatus is GET /admin/scripts/automation.
type AutomationStatus struct {
	On              bool                     `json:"on"`
	OffReason       string                   `json:"off_reason,omitempty"`
	Parts           map[string]bool          `json:"parts"` // which parts are switched on (scripts_parts.go)
	Slots           int                      `json:"slots"`
	AutomationSlots int                      `json:"automation_slots"`
	Cursor          AutomationCursor         `json:"cursor"`
	Gap             json.RawMessage          `json:"gap,omitempty"`
	Subscriptions   []AutomationSubscription `json:"subscriptions"`
}

type AutomationCursor struct {
	Seq        int64 `json:"seq"`
	Horizon    int64 `json:"horizon"`
	LagSeconds int   `json:"lag_seconds"`
}

type AutomationScript struct {
	ID     uuid.UUID `json:"id"`
	Title  string    `json:"title"` // the approved (a chain: the run's) version's title (S6)
	Source string    `json:"source"`
	Path   string    `json:"path"`
}

type AutomationSubscription struct {
	ID          uuid.UUID        `json:"id"`
	BindingID   uuid.UUID        `json:"binding_id"`
	Script      AutomationScript `json:"script"`
	Kind        string           `json:"kind"`
	Name        string           `json:"name"`
	NextAt      *time.Time       `json:"next_at,omitempty"`
	Last        *DeliveryLast    `json:"last,omitempty"`
	Queued      int              `json:"queued"`
	Dead        int              `json:"dead"`
	SkippedSelf int64            `json:"skipped_self"`
	MissedTicks int              `json:"missed_ticks"`
	// Dropped and FellBehindAt: events not queued because the binding's
	// backlog was full (workstream F2's addition to §6.2).
	Dropped      int64      `json:"dropped"`
	FellBehindAt *time.Time `json:"fell_behind_at,omitempty"`
}

type DeliveryLast struct {
	State string     `json:"state"`
	At    time.Time  `json:"at"`
	RunID *uuid.UUID `json:"run_id"`
}

// AutomationStatusFor answers GET /admin/scripts/automation.
func (s *Service) AutomationStatusFor(ctx context.Context, a Actor) (*AutomationStatus, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	out := &AutomationStatus{On: s.AutomationOn(), OffReason: s.Scripts.Automation.Off, Slots: cap(s.Scripts.slots), Parts: s.ScriptPartsOn(),
		Subscriptions: []AutomationSubscription{}}
	if out.On {
		out.AutomationSlots = cap(s.Scripts.automationSem())
	}
	if err := s.DB.QueryRow(ctx, `SELECT coalesce((SELECT seq FROM outbox_cursors WHERE name = 'scripts'), 0), coalesce((SELECT max(seq) FROM events), 0)`).
		Scan(&out.Cursor.Seq, &out.Cursor.Horizon); err != nil {
		return nil, err
	}
	var oldest *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT min(at) FROM events WHERE seq > $1`, out.Cursor.Seq).Scan(&oldest); err != nil {
		return nil, err
	}
	if oldest != nil && out.Cursor.Seq > 0 {
		out.Cursor.LagSeconds = int(time.Since(*oldest).Seconds())
	}
	var gap []byte
	if err := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key = 'scripts_dispatch_gap'`).Scan(&gap); err == nil {
		out.Gap = gap
	}
	rows, err := s.DB.Query(ctx, `SELECT ss.id, ss.binding_id, sc.id, coalesce((SELECT v.declaration->>'title' FROM script_versions v WHERE v.id = sc.approved_version_id), ''), sc.source, sc.path, ss.kind, ss.name, ss.next_at,
			ss.skipped_self, ss.missed_ticks, ss.dropped, ss.fell_behind_at,
			(SELECT count(*) FROM script_deliveries d WHERE d.subscription_id = ss.id AND d.state = 'queued'),
			(SELECT count(*) FROM script_deliveries d WHERE d.subscription_id = ss.id AND d.state = 'dead'),
			l.state, coalesce(l.finished_at, l.created_at), l.last_run_id
		FROM script_subscriptions ss JOIN script_bindings sb ON sb.id = ss.binding_id JOIN scripts sc ON sc.id = sb.script_id
		LEFT JOIN LATERAL (SELECT state, finished_at, created_at, last_run_id FROM script_deliveries d WHERE d.subscription_id = ss.id
			AND d.state NOT IN ('queued') ORDER BY coalesce(d.finished_at, d.created_at) DESC LIMIT 1) l ON true
		ORDER BY sc.source, sc.path, ss.kind, ss.name LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x AutomationSubscription
		var lstate *string
		var lat *time.Time
		var lrun *uuid.UUID
		if err := rows.Scan(&x.ID, &x.BindingID, &x.Script.ID, &x.Script.Title, &x.Script.Source, &x.Script.Path, &x.Kind, &x.Name, &x.NextAt,
			&x.SkippedSelf, &x.MissedTicks, &x.Dropped, &x.FellBehindAt, &x.Queued, &x.Dead, &lstate, &lat, &lrun); err != nil {
			return nil, err
		}
		if lstate != nil && lat != nil {
			x.Last = &DeliveryLast{State: *lstate, At: *lat, RunID: lrun}
		}
		out.Subscriptions = append(out.Subscriptions, x)
	}
	return out, rows.Err()
}

// ScriptDelivery is one delivery, as admins see it.
type ScriptDelivery struct {
	ID           uuid.UUID       `json:"id"`
	Subscription DeliverySub     `json:"subscription"`
	BindingID    uuid.UUID       `json:"binding_id"`
	Event        *DeliveryEvent  `json:"event,omitempty"`
	TickAt       *time.Time      `json:"tick_at,omitempty"`
	State        string          `json:"state"`
	Reason       *string         `json:"reason"`
	Attempts     int             `json:"attempts"`
	NextAt       time.Time       `json:"next_at"`
	LastRunID    *uuid.UUID      `json:"last_run_id"`
	LastError    json.RawMessage `json:"last_error"`
	CreatedAt    time.Time       `json:"created_at"`
}

type DeliverySub struct {
	ID   uuid.UUID `json:"id"`
	Kind string    `json:"kind"`
	Name string    `json:"name"`
}

type DeliveryEvent struct {
	ID     uuid.UUID  `json:"id"`
	Type   string     `json:"type"`
	NodeID *uuid.UUID `json:"node_id"`
}

// DeliveryPage is GET /admin/scripts/deliveries.
type DeliveryPage struct {
	Deliveries []ScriptDelivery `json:"deliveries"`
	NextCursor *string          `json:"next_cursor"`
}

const deliverySelect = `SELECT d.id, ss.id, ss.kind, ss.name, d.binding_id, e.id, e.type, e.node_id, d.tick_at, d.state, d.reason, d.attempts,
	d.next_at, d.last_run_id, d.last_error, d.created_at
	FROM script_deliveries d JOIN script_subscriptions ss ON ss.id = d.subscription_id LEFT JOIN events e ON e.seq = d.event_seq `

func scanDelivery(row pgx.Row) (*ScriptDelivery, error) {
	var d ScriptDelivery
	var eid *uuid.UUID
	var etyp *string
	var enode *uuid.UUID
	var lastErr []byte
	if err := row.Scan(&d.ID, &d.Subscription.ID, &d.Subscription.Kind, &d.Subscription.Name, &d.BindingID, &eid, &etyp, &enode, &d.TickAt,
		&d.State, &d.Reason, &d.Attempts, &d.NextAt, &d.LastRunID, &lastErr, &d.CreatedAt); err != nil {
		return nil, err
	}
	if eid != nil && etyp != nil {
		d.Event = &DeliveryEvent{ID: *eid, Type: *etyp, NodeID: enode}
	}
	if len(lastErr) > 0 {
		d.LastError = lastErr
	}
	return &d, nil
}

// keyset cursors: base64 of "<created_at unix nanos>/<id>".
func encodeKeyset(t time.Time, id uuid.UUID) *string {
	s := base64.RawURLEncoding.EncodeToString([]byte(t.UTC().Format(time.RFC3339Nano) + "/" + id.String()))
	return &s
}

func decodeKeyset(c string) (time.Time, uuid.UUID, error) {
	bad := errf(ErrInvalid, "cursor is not one this list gave")
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, bad
	}
	at, id, ok := strings.Cut(string(b), "/")
	if !ok {
		return time.Time{}, uuid.Nil, bad
	}
	t, err1 := time.Parse(time.RFC3339Nano, at)
	u, err2 := uuid.Parse(id)
	if err1 != nil || err2 != nil {
		return time.Time{}, uuid.Nil, bad
	}
	return t, u, nil
}

var deliveryStates = []string{"queued", "running", "succeeded", "dead", "skipped", "cancelled"}

// ScriptDeliveries answers GET /admin/scripts/deliveries, newest first.
func (s *Service) ScriptDeliveries(ctx context.Context, a Actor, state, binding, cursor string, limit int) (*DeliveryPage, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where, args := []string{"true"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+itoa(len(args))))
	}
	if state != "" {
		if !slices.Contains(deliveryStates, state) {
			return nil, errf(ErrInvalid, "state is one of "+strings.Join(deliveryStates, ", "))
		}
		add("d.state = ?", state)
	}
	if binding != "" {
		id, err := uuid.Parse(binding)
		if err != nil {
			return nil, errf(ErrInvalid, "binding must be a binding id")
		}
		add("d.binding_id = ?", id)
	}
	if cursor != "" {
		t, id, err := decodeKeyset(cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, t, id)
		where = append(where, "(d.created_at, d.id) < ($"+itoa(len(args)-1)+", $"+itoa(len(args))+")")
	}
	args = append(args, limit+1)
	rows, err := s.DB.Query(ctx, deliverySelect+`WHERE `+strings.Join(where, " AND ")+` ORDER BY d.created_at DESC, d.id DESC LIMIT $`+itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &DeliveryPage{Deliveries: []ScriptDelivery{}}
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out.Deliveries = append(out.Deliveries, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Deliveries) > limit {
		out.Deliveries = out.Deliveries[:limit]
		last := out.Deliveries[limit-1]
		out.NextCursor = encodeKeyset(last.CreatedAt, last.ID)
	}
	return out, nil
}

// RetryScriptDelivery queues a dead or skipped delivery again, from its
// first attempt (audited: script.delivery_retried).
func (s *Service) RetryScriptDelivery(ctx context.Context, a Actor, id uuid.UUID) (*ScriptDelivery, error) {
	return s.decideDelivery(ctx, a, id, []string{"dead", "skipped"}, "script.delivery_retried", "",
		`UPDATE script_deliveries SET state = 'queued', reason = NULL, attempts = 0, next_at = now(), finished_at = NULL,
			lease_owner = NULL, lease_until = NULL WHERE id = $1`)
}

// SkipScriptDelivery skips a queued or dead delivery (audited:
// script.delivery_skipped, with the admin's reason).
func (s *Service) SkipScriptDelivery(ctx context.Context, a Actor, id uuid.UUID, reason string) (*ScriptDelivery, error) {
	return s.decideDelivery(ctx, a, id, []string{"queued", "dead"}, "script.delivery_skipped", cutText(reason, 500),
		`UPDATE script_deliveries SET state = 'skipped', reason = 'admin', finished_at = now() WHERE id = $1`)
}

func (s *Service) decideDelivery(ctx context.Context, a Actor, id uuid.UUID, from []string, event, reason, update string) (*ScriptDelivery, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var state string
		var binding uuid.UUID
		err := tx.QueryRow(ctx, `SELECT state, binding_id FROM script_deliveries WHERE id = $1 FOR UPDATE`, id).Scan(&state, &binding)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !slices.Contains(from, state) {
			return errf(ErrConflict, "the delivery is "+state+"; only a "+strings.Join(from, " or ")+" one can be")
		}
		if _, err := tx.Exec(ctx, update, id); err != nil {
			return err
		}
		data := map[string]any{"delivery_id": id, "binding_id": binding}
		if reason != "" {
			data["reason"] = reason
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: event, Data: data}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT pg_notify('drive_scripts', '')`)
		return err
	})
	if err != nil {
		return nil, err
	}
	return scanDelivery(s.DB.QueryRow(ctx, deliverySelect+`WHERE d.id = $1`, id))
}

// ScriptChain is one chain of runs, as admins see it.
type ScriptChain struct {
	ID        uuid.UUID  `json:"id"`
	RootKind  string     `json:"root_kind"`
	RootRunID *uuid.UUID `json:"root_run_id"`
	Person    *UserRef   `json:"person,omitempty"`
	Runs      int        `json:"runs"`
	Writes    int        `json:"writes"`
	RunMS     int        `json:"run_ms"`
	MaxDepth  int        `json:"max_depth"`
	Limited   *string    `json:"limited"`
	CreatedAt time.Time  `json:"created_at"`
}

type ChainPage struct {
	Chains     []ScriptChain `json:"chains"`
	NextCursor *string       `json:"next_cursor"`
}

const chainSelect = `SELECT c.id, c.root_kind, c.root_run_id, u.id, u.name, c.runs, c.writes, c.run_ms, c.max_depth, c.limited, c.created_at
	FROM script_chains c LEFT JOIN users u ON u.id = c.person_id `

func scanChain(row pgx.Row) (*ScriptChain, error) {
	var c ScriptChain
	var uid *uuid.UUID
	var uname *string
	if err := row.Scan(&c.ID, &c.RootKind, &c.RootRunID, &uid, &uname, &c.Runs, &c.Writes, &c.RunMS, &c.MaxDepth, &c.Limited, &c.CreatedAt); err != nil {
		return nil, err
	}
	if uid != nil {
		c.Person = &UserRef{ID: *uid, Name: deref(uname)}
	}
	return &c, nil
}

// ScriptChains answers GET /admin/script-chains, newest first.
func (s *Service) ScriptChains(ctx context.Context, a Actor, limitedOnly bool, cursor string) (*ChainPage, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	const limit = 50
	where, args := "true", []any{}
	if limitedOnly {
		where += " AND c.limited IS NOT NULL"
	}
	if cursor != "" {
		t, id, err := decodeKeyset(cursor)
		if err != nil {
			return nil, err
		}
		args = append(args, t, id)
		where += " AND (c.created_at, c.id) < ($1, $2)"
	}
	rows, err := s.DB.Query(ctx, chainSelect+`WHERE `+where+` ORDER BY c.created_at DESC, c.id DESC LIMIT `+itoa(limit+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &ChainPage{Chains: []ScriptChain{}}
	for rows.Next() {
		c, err := scanChain(rows)
		if err != nil {
			return nil, err
		}
		out.Chains = append(out.Chains, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Chains) > limit {
		out.Chains = out.Chains[:limit]
		last := out.Chains[limit-1]
		out.NextCursor = encodeKeyset(last.CreatedAt, last.ID)
	}
	return out, nil
}

// ChainRun is one run of a chain.
type ChainRun struct {
	ID          uuid.UUID        `json:"id"`
	ParentRunID *uuid.UUID       `json:"parent_run_id"`
	Script      AutomationScript `json:"script"`
	Entry       string           `json:"entry"`
	Trigger     string           `json:"trigger"`
	Depth       int              `json:"depth"`
	State       string           `json:"state"`
	DurationMS  *int64           `json:"duration_ms"`
	Writes      int              `json:"writes"`
	Lineage     Lineage          `json:"lineage"` // its path from the root (scripts_lineage.go)
}

// ChainDelivery is one delivery a chain's events made: run, or not, and
// why (loop_detected, chain_limit, filter_changed …).
type ChainDelivery struct {
	ID        uuid.UUID        `json:"id"`
	BindingID uuid.UUID        `json:"binding_id"`
	Script    AutomationScript `json:"script"`
	Hook      string           `json:"hook"`
	Depth     int              `json:"depth"`
	State     string           `json:"state"`
	Reason    *string          `json:"reason"`
	RunID     *uuid.UUID       `json:"run_id"`
	Lineage   Lineage          `json:"lineage"` // the ancestry it was queued with
}

type ChainDetail struct {
	Chain      *ScriptChain    `json:"chain"`
	Runs       []ChainRun      `json:"runs"`
	Deliveries []ChainDelivery `json:"deliveries"`
}

// ScriptChainDetail answers GET /admin/script-chains/{id}: the chain and
// its runs in order, each with its depth (from its parent run).
func (s *Service) ScriptChainDetail(ctx context.Context, a Actor, id uuid.UUID) (*ChainDetail, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	c, err := scanChain(s.DB.QueryRow(ctx, chainSelect+`WHERE c.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE r AS (
			SELECT id, 0 AS depth FROM script_runs WHERE chain_id = $1 AND (parent_run_id IS NULL OR parent_run_id NOT IN (SELECT id FROM script_runs WHERE chain_id = $1))
			UNION ALL
			SELECT x.id, r.depth + 1 FROM script_runs x JOIN r ON x.parent_run_id = r.id WHERE x.chain_id = $1 AND r.depth < 10)
		SELECT x.id, x.parent_run_id, sc.id, coalesce((SELECT v.declaration->>'title' FROM script_versions v WHERE v.id = x.version_id), ''), sc.source, sc.path, x.entry, x.trigger,
			coalesce((SELECT d.depth FROM script_deliveries d WHERE d.id = x.delivery_id), (SELECT max(depth) FROM r WHERE r.id = x.id), 0),
			x.state, (extract(epoch FROM x.finished_at - x.started_at) * 1000)::bigint, jsonb_array_length(x.writes), x.lineage
		FROM script_runs x JOIN scripts sc ON sc.id = x.script_id WHERE x.chain_id = $1 ORDER BY x.queued_at, x.id LIMIT 500`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &ChainDetail{Chain: c, Runs: []ChainRun{}, Deliveries: []ChainDelivery{}}
	for rows.Next() {
		var r ChainRun
		var lin []byte
		if err := rows.Scan(&r.ID, &r.ParentRunID, &r.Script.ID, &r.Script.Title, &r.Script.Source, &r.Script.Path, &r.Entry, &r.Trigger, &r.Depth,
			&r.State, &r.DurationMS, &r.Writes, &lin); err != nil {
			return nil, err
		}
		r.Lineage = parseLineage(lin)
		out.Runs = append(out.Runs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	drows, err := s.DB.Query(ctx, `SELECT d.id, d.binding_id, sc.id, coalesce((SELECT v.declaration->>'title' FROM script_versions v WHERE v.id = sc.approved_version_id), ''),
			sc.source, sc.path, ss.name, d.depth, d.state, d.reason, d.last_run_id, d.lineage
		FROM script_deliveries d JOIN script_subscriptions ss ON ss.id = d.subscription_id JOIN script_bindings sb ON sb.id = d.binding_id
		JOIN scripts sc ON sc.id = sb.script_id WHERE d.chain_id = $1 ORDER BY d.created_at, d.id LIMIT 500`, id)
	if err != nil {
		return nil, err
	}
	defer drows.Close()
	for drows.Next() {
		var d ChainDelivery
		var lin []byte
		if err := drows.Scan(&d.ID, &d.BindingID, &d.Script.ID, &d.Script.Title, &d.Script.Source, &d.Script.Path, &d.Hook, &d.Depth, &d.State,
			&d.Reason, &d.RunID, &lin); err != nil {
			return nil, err
		}
		d.Lineage = parseLineage(lin)
		out.Deliveries = append(out.Deliveries, d)
	}
	return out, drows.Err()
}

// ScriptGraph is GET /admin/scripts/graph: what can set off what, drawn
// from approved declarations and rights only, never from runs.
type ScriptGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

type GraphNode struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // binding | event
	Label string `json:"label"`
	// Title: a binding's script's title (S6); "" for an event.
	Title string `json:"title"`
}

type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"` // emits | writes | subscribes | calls
}

// ScriptGraphFor answers GET /admin/scripts/graph. A binding subscribes
// to the events of its hooks (event → binding), writes the events its
// granted write rights can cause and emits its declared events (binding →
// event). Calls are drawn when the version grants actions.call (to the
// scripts its only-list names that are bound).
func (s *Service) ScriptGraphFor(ctx context.Context, a Actor) (*ScriptGraph, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT sb.id, sc.source, sc.path, n.name, v.declaration FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id
		JOIN script_versions v ON v.id = sc.approved_version_id JOIN nodes n ON n.id = sb.anchor_id
		WHERE sc.revoked_at IS NULL ORDER BY sc.source, sc.path, n.name LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	type bnd struct {
		id                 uuid.UUID
		source, path, name string
		decl               *scriptdecl.Declaration
	}
	var all []bnd
	for rows.Next() {
		var b bnd
		var raw []byte
		if err := rows.Scan(&b.id, &b.source, &b.path, &b.name, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		d, err := scriptdecl.Parse(declJSON(raw))
		if err != nil {
			continue
		}
		b.decl = d
		all = append(all, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	g := &ScriptGraph{Nodes: []GraphNode{}, Edges: []GraphEdge{}}
	events := map[string]bool{}
	edges := map[GraphEdge]bool{}
	edge := func(from, to, kind string) {
		if e := (GraphEdge{from, to, kind}); !edges[e] {
			edges[e] = true
			g.Edges = append(g.Edges, e)
		}
	}
	for _, b := range all {
		bid := "binding:" + b.id.String()
		g.Nodes = append(g.Nodes, GraphNode{ID: bid, Kind: "binding", Label: b.source + "/" + b.path + " on " + b.name, Title: b.decl.Title})
		for typ := range b.decl.On {
			events[typ] = true
			edge("event:"+typ, bid, "subscribes")
		}
		for typ, kind := range declCauses(b.decl) {
			events[typ] = true
			edge(bid, "event:"+typ, kind)
		}
	}
	// Calls (F3's drive.actions.call, integration): a binding whose script
	// may call <source>:<path>#<action> → every binding of that script.
	bySrc := map[string][]string{}
	for _, b := range all {
		bySrc[b.source+":"+b.path] = append(bySrc[b.source+":"+b.path], "binding:"+b.id.String())
	}
	for _, b := range all {
		for _, r := range b.decl.Rights {
			if r.Name != "actions.call" {
				continue
			}
			for _, target := range r.Only {
				if src, path, _, ok := splitTarget(target, b.source); ok {
					for _, to := range bySrc[src+":"+path] {
						edge("binding:"+b.id.String(), to, "calls")
					}
				}
			}
		}
	}
	names := make([]string, 0, len(events))
	for t := range events {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		g.Nodes = append(g.Nodes, GraphNode{ID: "event:" + t, Kind: "event", Label: t})
	}
	return g, nil
}
