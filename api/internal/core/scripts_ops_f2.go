package core

// Workstream F2's host operations: drive.events.emit, hooks, schedules and deliveries (docs/scripts-v2-spec.md §8, F2).
// Register each handler here with registerOp(name, do, plan) (a Write op
// needs its plan function, the preview); every row of the table owned by
// F2 that has no handler yet answers unavailable "not built yet".

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.events.emit", opEventsEmit, planEventsEmit)
	registerStubs("F2")
}

// Bounds of a custom event's payload (spec S-14).
const (
	maxPayloadKeys   = 20
	maxPayloadText   = 200
	maxPayloadList   = 50
	maxPayloadBytes  = 4 << 10
	payloadKeyLength = 40
)

var payloadKeyRE = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// What a payload may carry (review of #140): numbers, true or false, an
// item id on its own in its canonical form (a receiver that can't read the
// item gets null), and text with nothing id-shaped in it; lists of those.
// idShapeRE finds an id in any form uuid.Parse reads, inside text too
// (with or without hyphens, any case). Text that carries one is refused
// when emitted and blanked when delivered, so an id reaches a receiver only
// where the drive checks it.
var idShapeRE = regexp.MustCompile(`(?i)[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}`)

// payloadText sorts a payload string: an item id (canonical), plain text,
// or text carrying an id (neither).
func payloadText(s string) (id, plain bool) {
	if !idShapeRE.MatchString(s) {
		return false, true
	}
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s, false
}

// emitArgs checks drive.events.emit(name, node, data): a declared event,
// an item id, and a payload of plain values.
func (h *scriptHost) emitArgs(a []json.RawMessage) (string, scriptdecl.Emit, uuid.UUID, map[string]any, *scriptexec.HostError) {
	name, herr := argString(a, 0, "the event name", 40)
	if herr != nil {
		return "", scriptdecl.Emit{}, uuid.Nil, nil, herr
	}
	var em scriptdecl.Emit
	ok := false
	if h.decl != nil && h.decl.Events != nil {
		em, ok = h.decl.Events.Emits[name]
	}
	if !ok {
		return "", em, uuid.Nil, nil, hostErr(scriptexec.CodeInvalid, "the event "+name+" is not declared under events.emits")
	}
	id, herr := argID(a, 1, "node")
	if herr != nil {
		return "", em, uuid.Nil, nil, herr
	}
	payload, herr := emitPayload(a)
	return name, em, id, payload, herr
}

func emitPayload(a []json.RawMessage) (map[string]any, *scriptexec.HostError) {
	bad := func(format string, v ...any) *scriptexec.HostError {
		return hostErr(scriptexec.CodeInvalid, "data: "+fmt.Sprintf(format, v...))
	}
	out := map[string]any{}
	if len(a) < 3 || string(a[2]) == "null" || string(a[2]) == "[]" || string(a[2]) == "{}" {
		return out, nil
	}
	if len(a[2]) > maxPayloadBytes {
		return nil, bad("is over %d bytes", maxPayloadBytes)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(a[2], &m) != nil {
		return nil, bad("must be a table of names to values")
	}
	if len(m) > maxPayloadKeys {
		return nil, bad("has more than %d fields", maxPayloadKeys)
	}
	plain := func(raw json.RawMessage) (any, bool) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			return nil, false
		}
		switch x := v.(type) {
		case string:
			id, plain := payloadText(x)
			return x, len(x) <= maxPayloadText && (id || plain)
		case json.Number, bool:
			return x, true
		}
		return nil, false
	}
	for k, raw := range m {
		if !payloadKeyRE.MatchString(k) {
			return nil, bad("the field %q must be 1 to %d of a-z, 0-9 and _", k, payloadKeyLength)
		}
		if v, ok := plain(raw); ok {
			out[k] = v
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return nil, bad("%s must be text of at most %d characters, a number, true or false, or a list of those (an item's id goes on its own, as its id, never inside text)", k, maxPayloadText)
		}
		if len(list) > maxPayloadList {
			return nil, bad("%s lists more than %d values", k, maxPayloadList)
		}
		vs := make([]any, 0, len(list))
		for _, r := range list {
			v, ok := plain(r)
			if !ok {
				return nil, bad("%s must list text of at most %d characters, numbers, true or false (an item's id goes on its own, as its id, never inside text)", k, maxPayloadText)
			}
			vs = append(vs, v)
		}
		out[k] = vs
	}
	return out, nil
}

// emitTarget is the item the event is announced on, with the checks of a
// write (spec S-14): in the right's scope, readable and writable by the
// script's identity; in a run with a person, visible to them, whatever the
// script may read beyond them (a write: review of #140, item 2), and
// (unless the script may write beyond them there) writable by them too.
func (h *scriptHost) emitTarget(ctx context.Context, id uuid.UUID) (*Node, []string, *scriptexec.HostError) {
	n, rel, herr := h.target(ctx, id, "events.emit")
	if herr != nil {
		return nil, nil, herr
	}
	if ok, err := h.usable(ctx, id); err != nil {
		return nil, nil, h.fail(err)
	} else if !ok {
		return nil, nil, errOutside
	}
	if h.person() && !h.inScope(scriptdecl.WriteBeyondCaller, rel) {
		pn, err := h.s.loadNode(ctx, h.s.DB, h.caller, id, false)
		if err != nil {
			return nil, nil, errOutside
		}
		if !pn.Can.Write {
			return nil, nil, hostErr(scriptexec.CodeForbidden, "the person running this action can't change that item")
		}
	}
	if !n.Can.Write {
		return nil, nil, hostErr(scriptexec.CodeForbidden, "this script can't change that item")
	}
	return n, rel, nil
}

func opEventsEmit(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	name, em, id, payload, herr := h.emitArgs(e.Args)
	if herr != nil {
		return nil, herr
	}
	n, _, herr := h.emitTarget(ctx, id)
	if herr != nil {
		return nil, herr
	}
	typ := "script." + h.decl.Events.Namespace + "." + name
	var evID uuid.UUID
	err := pgx.BeginFunc(ctx, h.s.DB, func(tx pgx.Tx) error {
		if err := h.s.emit(ctx, tx, h.as, EventIn{Type: typ, NodeID: &n.ID, Data: map[string]any{
			"script_id": h.script, "binding_id": h.as.Cause.BindingID, "name": name, "payload": payload, "webhook": em.Webhook}}); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id FROM events WHERE type = $1 AND node_id = $2 AND client->'cause'->>'run_id' = $3
			ORDER BY seq DESC LIMIT 1`, typ, n.ID, h.run.String()).Scan(&evID)
	})
	if err != nil {
		return nil, h.fail(err)
	}
	return []any{map[string]any{"id": evID}}, nil
}

// planEventsEmit: the same checks; the plan says which event, on what.
func planEventsEmit(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	// On an item this preview plans to make (integration: F0's
	// placeholders flow through F2's emit as through F1's writes): in the
	// right's scope, and the person could write its nearest real folder.
	if it, ok, herr := h.placeholderArg(e.Args, 1); ok {
		if herr != nil {
			return nil, herr
		}
		args := append([]json.RawMessage{e.Args[0], mustJSON(uuid.Nil.String())}, e.Args[2:]...)
		name, em, _, _, herr := h.emitArgs(args)
		if herr != nil {
			return nil, herr
		}
		if !h.inScope("events.emit", it.path) {
			return nil, errOutside
		}
		if ok, err := h.callerCould(ctx, it.realBase, func(c Can) bool { return c.Write }, it.path); err != nil {
			return nil, h.fail(err)
		} else if !ok {
			return nil, hostErr(scriptexec.CodeForbidden, "the person running this action can't change that item")
		}
		e.Plan(PlanItem{Summary: announceWords(name, em) + " on “" + it.name + "”",
			Target: PlanTarget{ID: *it.Result, Name: it.name, Path: joinRel(it.path)}}, "")
		return []any{map[string]any{"id": nil, "planned": true}}, nil
	}
	name, em, id, _, herr := h.emitArgs(e.Args)
	if herr != nil {
		return nil, herr
	}
	n, rel, herr := h.emitTarget(ctx, id)
	if herr != nil {
		return nil, herr
	}
	e.Plan(PlanItem{Summary: announceWords(name, em) + " on “" + n.Name + "”",
		Target: PlanTarget{ID: n.ID.String(), Name: n.Name, Path: joinRel(rel)}}, "")
	return []any{map[string]any{"id": nil, "planned": true}}, nil
}

// announceWords is a planned announcement in words, by what its
// declaration says the event is about (coordinator S4).
func announceWords(name string, em scriptdecl.Emit) string {
	if em.About != "" {
		return "Announce “" + em.About + "”"
	}
	return "Announce the event “" + name + "”"
}

func joinRel(rel []string) string {
	out := ""
	for i, r := range rel {
		if i > 0 {
			out += "/"
		}
		out += r
	}
	return out
}
