package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
)

// Hub fans committed events out to live-update streams. One LISTEN
// connection per API process; each subscriber gets only events about items
// it can read, checked at delivery time.
type Hub struct {
	S   *core.Service
	Log *slog.Logger

	queueMu   sync.Mutex
	pending   map[uuid.UUID]map[uuid.UUID]bool
	overflow  bool
	completed bool
	waiter    *core.RunWaiter
	mu        sync.Mutex
	subs      map[*subscriber]struct{}
}

type subscriber struct {
	actor      core.Actor
	transforms chan *core.TransformRunEvent // nil asks the client to refetch
	ch         chan change
	notes      chan struct{} // the person's notifications changed (stream_notify.go)
}

type change struct {
	Type     string     `json:"type"`
	NodeID   *uuid.UUID `json:"node_id"`
	ParentID *uuid.UUID `json:"parent_id"`
	Seq      int64      `json:"seq"`
	// For is the person an archive.restored event is about (who asked).
	For *uuid.UUID `json:"for,omitempty"`
	// Origin: the id of the API token whose write this was, set only in
	// the copy sent to that same token's stream (its own echo).
	Origin *uuid.UUID `json:"origin,omitempty"`
}

func NewHub(s *core.Service, log *slog.Logger) *Hub {
	waiter := core.NewRunWaiter(s.DB)
	s.Waiter = waiter
	return &Hub{waiter: waiter, pending: map[uuid.UUID]map[uuid.UUID]bool{}, S: s, Log: log, subs: map[*subscriber]struct{}{}}
}

func (hb *Hub) Run(ctx context.Context) {
	done := make(chan struct{})
	go func() { defer close(done); hb.runPublisher(ctx) }()
	defer func() { <-done }()
	for ctx.Err() == nil {
		if err := hb.listen(ctx); err != nil && ctx.Err() == nil {
			hb.Log.Warn("event listener reconnecting", "err", err)
			t := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
			case <-t.C:
			}
		}
	}
}

func (hb *Hub) listen(ctx context.Context) error {
	notifs, cancel, err := hb.S.DB.Listen(ctx, "drive_events", "drive_transform", "drive_transform_progress", "drive_transform_done", "drive_transform_join", core.NotifyChannel)
	if err != nil {
		return err
	}
	defer cancel()
	// Alias registrations live for the lifetime of the shared run.
	joined := map[uuid.UUID]map[uuid.UUID]bool{}
	for {
		var n db.Notification
		select {
		case <-ctx.Done():
			return ctx.Err()
		case got, ok := <-notifs:
			if !ok {
				return context.Canceled
			}
			n = got
		}
		if n.Channel == core.NotifyChannel {
			hb.publishNotification(n.Payload) // stream_notify.go
			continue
		}
		if n.Channel == "drive_transform_join" {
			run, item, ok := strings.Cut(n.Payload, "/")
			rid, rerr := uuid.Parse(run)
			iid, ierr := uuid.Parse(item)
			if ok && rerr == nil && ierr == nil {
				// Snapshot aliases only on a new join. Progress never copies
				// a large alias set on the listener. An unusually wide run
				// uses the same anonymous refetch as a notification burst.
				aliases := joined[rid]
				if len(aliases) <= maxPendingRuns && !aliases[iid] {
					aliases = maps.Clone(aliases)
					if aliases == nil {
						aliases = map[uuid.UUID]bool{}
					}
					aliases[iid] = true
					joined[rid] = aliases
				}
				hb.queueRun(rid, false, joined[rid])
			}
			continue
		}
		if n.Channel != "drive_events" {
			id, err := uuid.Parse(n.Payload)
			if err != nil {
				continue
			}
			done := n.Channel == "drive_transform_done"
			if done {
				hb.waiter.Notify(id)
			}
			hb.queueRun(id, done, joined[id])
			if done {
				delete(joined, id)
			}
			continue
		}
		seq, err := strconv.ParseInt(n.Payload, 10, 64)
		if err != nil {
			continue
		}
		hb.publish(ctx, seq)
	}
}

func (hb *Hub) publish(ctx context.Context, seq int64) {
	hb.mu.Lock()
	n := len(hb.subs)
	hb.mu.Unlock()
	if n == 0 {
		return
	}
	e, parent, err := hb.S.EventBySeq(ctx, seq)
	if err != nil || e.Routine || e.NodeID == nil || core.PrivateEventType(e.Type) {
		return
	}
	c := change{Type: e.Type, NodeID: e.NodeID, ParentID: parent, Seq: e.Seq}
	if e.Type == "archive.restored" {
		if by, _ := e.Data["requested_by"].(string); by != "" {
			if id, err := uuid.Parse(by); err == nil {
				c.For = &id
			}
		}
	}
	hb.mu.Lock()
	subs := make([]*subscriber, 0, len(hb.subs))
	for s := range hb.subs {
		subs = append(subs, s)
	}
	hb.mu.Unlock()
	for _, s := range subs {
		// Trash and purge leave the node unreadable, so check the parent too:
		// whoever could see the folder should see the item disappear.
		visible := hb.S.CanRead(ctx, s.actor.User, *e.NodeID) || (parent != nil && hb.S.CanRead(ctx, s.actor.User, *parent))
		if !visible {
			continue
		}
		// Each subscriber gets its own copy: the writing token's alone says so.
		sc := c
		if o := e.Origin(); o != nil && s.actor.Scope != nil && s.actor.Scope.TokenID == *o {
			sc.Origin = o
		}
		select {
		case s.ch <- sc:
		default: // slow client: it refetches on reconnect anyway
		}
	}
}

func (hb *Hub) add(s *subscriber) {
	hb.mu.Lock()
	hb.subs[s] = struct{}{}
	hb.mu.Unlock()
}

func (hb *Hub) remove(s *subscriber) {
	hb.mu.Lock()
	delete(hb.subs, s)
	hb.mu.Unlock()
}

func (h *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		h.fail(w, r, fmt.Errorf("streaming unsupported"))
		return
	}
	a := ActorFrom(r.Context())
	s := &subscriber{actor: a, transforms: make(chan *core.TransformRunEvent, 64), ch: make(chan change, 64), notes: make(chan struct{}, 1)}
	h.Hub.add(s)
	h.Metrics.SSEClients.Inc()
	defer func() {
		h.Hub.remove(s)
		h.Metrics.SSEClients.Dec()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	// Re-check access periodically so a revoked person's stream ends.
	recheck := time.NewTicker(time.Minute)
	defer recheck.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.Stopping:
			return
		case ev := <-s.transforms:
			if ev == nil {
				fmt.Fprint(w, "event: change\ndata: {\"type\":\"folder.changed\"}\n\n")
				fl.Flush()
				continue
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: transform.run\ndata: %s\n\n", data)
			fl.Flush()
		case c := <-s.ch:
			b, _ := json.Marshal(c)
			fmt.Fprintf(w, "event: change\nid: %d\ndata: %s\n\n", c.Seq, b)
			fl.Flush()
		case <-s.notes:
			fmt.Fprint(w, "event: notification\ndata: {}\n\n")
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case <-recheck.C:
			if dec, err := h.decide(r.Context(), a.User); err != nil || !dec.Allowed {
				return
			}
		}
	}
}

const maxPendingRuns = 128

// The LISTEN goroutine only updates this bounded mailbox. The publisher
// samples the latest database state once per run per quarter second.
func (hb *Hub) queueRun(id uuid.UUID, done bool, joined map[uuid.UUID]bool) {
	hb.queueMu.Lock()
	defer hb.queueMu.Unlock()
	hb.completed = hb.completed || done
	if hb.overflow {
		return
	}
	_, ok := hb.pending[id]
	if len(joined) > maxPendingRuns || !ok && len(hb.pending) >= maxPendingRuns {
		clear(hb.pending)
		hb.overflow = true
		return
	}
	hb.pending[id] = joined
}
func (hb *Hub) runPublisher(ctx context.Context) {
	checkMetrics := true
	for {
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		hb.queueMu.Lock()
		batch, overflow := hb.pending, hb.overflow
		checkMetrics = checkMetrics || hb.completed
		hb.completed = false
		hb.pending = map[uuid.UUID]map[uuid.UUID]bool{}
		hb.overflow = false
		hb.queueMu.Unlock()
		if checkMetrics {
			more, err := hb.S.ObserveTransformRuns(ctx)
			checkMetrics = more || err != nil
			if err != nil && ctx.Err() == nil {
				hb.Log.Warn("observe transform runs", "err", err)
			}
		}
		if overflow {
			hb.mu.Lock()
			for s := range hb.subs {
				s.requestRefetch()
			}
			hb.mu.Unlock()
			continue
		}
		for id, joined := range batch {
			if ctx.Err() != nil {
				return
			}
			hb.queueMu.Lock()
			overflow := hb.overflow
			hb.queueMu.Unlock()
			if overflow {
				break
			}
			hb.publishRun(ctx, id, joined)
		}
	}
}
func (s *subscriber) requestRefetch() {
	// Only the publisher writes this mailbox. Replace older progress with
	// a single refetch so it cannot overwrite the client's fresh listing.
	for {
		select {
		case <-s.transforms:
			continue
		default:
			s.transforms <- nil
			return
		}
	}
}

func (hb *Hub) publishRun(ctx context.Context, id uuid.UUID, joined map[uuid.UUID]bool) {
	hb.mu.Lock()
	subs := make([]*subscriber, 0, len(hb.subs))
	for s := range hb.subs {
		subs = append(subs, s)
	}
	hb.mu.Unlock()
	if len(subs) == 0 {
		return
	}
	notice, err := hb.S.TransformNotice(ctx, id)
	if err != nil {
		return
	}
	items := maps.Clone(joined)
	if items == nil {
		items = map[uuid.UUID]bool{}
	}
	if notice.ItemID != nil {
		items[*notice.ItemID] = true
	}
	for item := range items {
		notice.ItemID = &item
		snapshot, err := hb.S.RunEventSnapshot(ctx, notice)
		if err != nil {
			continue
		}
		// A person's tabs on the same credential have identical permissions.
		type viewer struct{ user, token uuid.UUID }
		visible := map[viewer][]core.TransformRunEvent{}
		for _, s := range subs {
			v := viewer{user: s.actor.User.ID}
			if s.actor.Scope != nil {
				v.token = s.actor.Scope.TokenID
			}
			events, ok := visible[v]
			if !ok {
				events, _ = hb.S.VisibleRunEvents(ctx, s.actor, snapshot)
				visible[v] = events
			}
			if len(events) > cap(s.transforms)-len(s.transforms) {
				s.requestRefetch()
				continue
			}
			for _, ev := range events {
				if ev.Refetch {
					s.requestRefetch()
					break
				}
				s.transforms <- &ev
			}
		}
	}
}
