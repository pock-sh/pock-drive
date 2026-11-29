package core

// The event call tree (external review 2026-11; the owner: "keep a tally
// of the event call tree … a bundle of what triggers that action can and
// should also be in the event, to detect potential recursion or loops and
// limit them").
//
// Every run carries its lineage: the ordered hops that led to it, rooted
// at a person's click, a schedule's tick or an event no script caused, the
// run itself last. An event a run causes carries that run's lineage
// (script_event_lineage, written in the event's own transaction by emit);
// a delivery of that event carries it as its ancestry (fixed when the
// delivery is queued, so a retry carries the same one and is never a
// repeat of itself); the delivery's run appends its own hop.
//
// Loops are detected exactly: a delivery whose (binding, hook) is already
// in its ancestry is skipped, loop_detected, unless the hook says
// reentrant = true, and then only up to its max_repeats (1 by default, 3
// at most). The key is (binding, hook) and not (binding, hook, event
// type): a hook is named by the one event type it takes, so adding the
// type would change nothing for hooks, and it is the same code with the
// same identity coming back that makes a loop, whatever path brought it
// back (A → B → A with different event names is caught at A). Ping-pong
// between different hooks is cut by the chain's depth, runs, writes and
// time, and the fan-out cap (ChainMaxPerHop deliveries at one depth).
//
// Privacy: the lineage names bindings, entries and runs. It is stored
// beside the event and the delivery, read by the executor and by admins
// (Admin › Scripts › Chains, an admin's view of a run), never put in an
// event's data or client record, so folder members, webhooks, the
// activity feed, the live stream and /changes never see it. A script sees
// only ctx.chain = { depth, root, hop }: never its ancestors' identities.

import (
	"context"
	"encoding/json"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LineageHop is one run on the path to another.
type LineageHop struct {
	Hop       int       `json:"hop"`                  // 1 for the root
	Kind      string    `json:"kind"`                 // click | event | schedule | call
	BindingID uuid.UUID `json:"binding_id"`           // whose run
	Entry     string    `json:"entry"`                // the action, hook (its event type) or schedule
	EventType string    `json:"event_type,omitempty"` // the event that started it (hooks)
	RunID     uuid.UUID `json:"run_id"`
}

// Lineage is a run's ancestry, the root first, the run itself last.
type Lineage []LineageHop

// entryClass groups a hop's kind by what names its entry: an action (a
// click or a call), a hook, a schedule.
func entryClass(kind string) string {
	switch kind {
	case "event":
		return "hook"
	case "schedule":
		return "schedule"
	}
	return "action"
}

// repeats: how often (binding, hook) is in the lineage already.
func (l Lineage) repeats(binding uuid.UUID, hook string) int {
	n := 0
	for _, h := range l {
		if h.BindingID == binding && entryClass(h.Kind) == "hook" && h.Entry == hook {
			n++
		}
	}
	return n
}

// with is the lineage with one more hop (a copy), bounded to its last
// LineageMaxHops hops (never reached: the chain's depth stops it first).
func (l Lineage) with(h LineageHop) Lineage {
	out := make(Lineage, 0, len(l)+1)
	out = append(out, l...)
	h.Hop = len(out) + 1
	out = append(out, h)
	if len(out) > scriptapi.LineageMaxHops {
		out = out[len(out)-scriptapi.LineageMaxHops:]
	}
	return out
}

// root is how the chain began: click, event or schedule.
func (l Lineage) root() string {
	if len(l) == 0 {
		return ""
	}
	if l[0].Kind == "call" {
		return "click"
	}
	return l[0].Kind
}

func (l Lineage) json() any {
	if len(l) == 0 {
		return nil
	}
	b, _ := json.Marshal(l)
	return b
}

func parseLineage(b []byte) Lineage {
	var l Lineage
	if len(b) > 0 && json.Unmarshal(b, &l) != nil {
		return nil
	}
	return l
}

// loopRefused: may a delivery of hook on binding, with this ancestry, run?
// No (true) when (binding, hook) is in it and the hook is not reentrant,
// or has come back max_repeats times already.
func loopRefused(anc Lineage, binding uuid.UUID, hook string, reentrant bool, maxRepeats int) bool {
	n := anc.repeats(binding, hook)
	if n == 0 {
		return false
	}
	return !reentrant || n > clampRepeats(maxRepeats)
}

func clampRepeats(n int) int {
	if n <= 0 {
		return scriptapi.DefaultMaxRepeats
	}
	return min(n, scriptapi.MaxRepeatsCap)
}

// recordEventLineage keeps an event's lineage beside it (emit, in the
// event's transaction).
func recordEventLineage(ctx context.Context, tx pgx.Tx, seq int64, c *Cause) error {
	if c == nil || c.Kind != "script" || len(c.Lineage) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO script_event_lineage (event_seq, run_id, lineage) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		seq, c.RunID, c.Lineage.json())
	return err
}

// eventLineage is the lineage an event carries (nil: no script caused it).
func eventLineage(ctx context.Context, q querier, seq int64) (Lineage, error) {
	var b []byte
	err := q.QueryRow(ctx, `SELECT lineage FROM script_event_lineage WHERE event_seq = $1`, seq).Scan(&b)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseLineage(b), nil
}

// chainView is ctx.chain: how deep the run is, how the chain began, and
// its place along its own path. Never who or what came before it.
func chainView(l Lineage, depth int) map[string]any {
	return map[string]any{"depth": depth, "root": l.root(), "hop": len(l)}
}
