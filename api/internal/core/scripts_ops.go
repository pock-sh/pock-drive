package core

// Host calls go through the operation table (internal/scriptapi): one
// pipeline checks, for every call, what the table says (the call exists and
// is the host's, its cost against the run's budget, its right, a person
// where it needs one, its only-list), then runs the call's handler, or, in
// a preview, its plan function in place of a write. Each workstream
// registers its handlers in its own file (scripts_ops_base.go is F0's;
// scripts_ops_f1.go … f3.go the others'); a row without a handler answers
// unavailable "not built yet" (registerStubs), and
// TestEveryOperationHasHandler fails on a row with neither.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// OpEnv is one host call as a handler sees it.
type OpEnv struct {
	H    *scriptHost
	Op   scriptapi.Op
	Args []json.RawMessage
	// Seq is the call's sequence number in the run (a planned item's
	// placeholder is "plan:<Seq>").
	Seq int
}

// OpFunc answers a call: the values the script receives (several for a
// call that returns several, like drive.folders.ensure's node, created).
type OpFunc func(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError)

// PlanFunc is a write's preview: every check its OpFunc would make, then
// e.Plan(…) for each item it would change, and the answer the script
// receives (placeholders for what it would make). It never writes.
type PlanFunc func(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError)

type opHandler struct {
	do   OpFunc
	plan PlanFunc
	stub bool
}

var opHandlers = map[string]opHandler{}

// registerOp sets a row's handler (plan: its preview, for a Write op).
// It panics on a name not in the table, a Local op, a second handler, or a
// Write op without a plan. A stub (registerStubs) is replaced.
func registerOp(name string, do OpFunc, plan PlanFunc) {
	op, ok := scriptapi.Find(name)
	switch {
	case !ok || !op.Host():
		panic("registerOp: " + name + " is not a host operation of the table")
	case do == nil:
		panic("registerOp: " + name + " without a handler")
	case op.Class == scriptapi.Write && op.Preview == scriptapi.Planned && plan == nil:
		panic("registerOp: the write " + name + " needs a plan function")
	}
	if h, ok := opHandlers[name]; ok && !h.stub {
		panic("registerOp: " + name + " registered twice")
	}
	opHandlers[name] = opHandler{do: do, plan: plan}
}

// registerStubs gives every row of team that has no handler yet one that
// answers unavailable "not built yet". Call it from the team's file's init;
// registerOp later (or earlier) replaces a stub.
func registerStubs(team string) {
	for _, op := range scriptapi.HostOps() {
		if op.Team != team {
			continue
		}
		if _, ok := opHandlers[op.Name]; ok {
			continue
		}
		msg := op.Name + " is not built yet"
		opHandlers[op.Name] = opHandler{stub: true, do: func(context.Context, *OpEnv) ([]any, *scriptexec.HostError) {
			return nil, hostErr(scriptexec.CodeUnavailable, msg)
		}}
	}
}

// ScriptOpBuilt reports whether a host operation has a real handler (not
// a stub): what the non-interference harness must cover.
func ScriptOpBuilt(name string) bool {
	h, ok := opHandlers[name]
	return ok && !h.stub
}

// ---- the plan of a preview (spec S-19) ----

// PlanItem is one change a preview would make.
type PlanItem struct {
	Seq     int        `json:"seq"`
	Op      string     `json:"op"`
	Summary string     `json:"summary"`
	Target  PlanTarget `json:"target"`
	// Result: the placeholder of what it would make ("plan:3"), or nil.
	Result *string `json:"result"`
	Via    string  `json:"via,omitempty"`
	// What the item is, for reads after it (not shown).
	kind     string
	name     string
	parent   string // the parent's id or placeholder
	path     []string
	realBase uuid.UUID // the nearest real folder above it
	// db: a planned database's registry (drive.db.create's third
	// argument), which a later drive.db.run in the preview is checked
	// against (G2).
	db *scriptDBCreate
}

// PlanTarget is the item a planned change acts on, or in.
type PlanTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Plan is a preview's answer (script_runs.plan).
type Plan struct {
	Items    []PlanItem     `json:"items"`
	Counts   map[string]int `json:"counts"`
	Sentence string         `json:"sentence"`
}

type planState struct {
	items []*PlanItem
	byID  map[string]*PlanItem
}

func isPlaceholder(s string) bool { return strings.HasPrefix(s, scriptapi.PlaceholderPrefix) }

// Plan records a change this preview would make. result: the item it
// would make gets a placeholder (n of the call's items, from 0); kind ""
// makes none.
func (e *OpEnv) Plan(it PlanItem, kind string) *PlanItem {
	h := e.H
	if h.plan == nil {
		h.plan = &planState{byID: map[string]*PlanItem{}}
	}
	it.Seq, it.Op = e.Seq, e.Op.Name
	if kind != "" {
		id := fmt.Sprintf("%s%d", scriptapi.PlaceholderPrefix, e.Seq)
		if n := countBySeq(h.plan.items, e.Seq, true); n > 0 {
			id = fmt.Sprintf("%s%d.%d", scriptapi.PlaceholderPrefix, e.Seq, n)
		}
		it.Result, it.kind = &id, kind
		h.plan.byID[id] = &it
	}
	h.plan.items = append(h.plan.items, &it)
	return &it
}

func countBySeq(items []*PlanItem, seq int, made bool) int {
	n := 0
	for _, it := range items {
		if it.Seq == seq && (!made || it.Result != nil) {
			n++
		}
	}
	return n
}

// planned is a placeholder's item (nil: not one of this preview's).
func (h *scriptHost) planned(id string) *PlanItem {
	if h.plan == nil {
		return nil
	}
	return h.plan.byID[id]
}

// plannedChild is the planned item named name in parent (nil: none).
func (h *scriptHost) plannedChild(parent, name string) *PlanItem {
	if h.plan == nil {
		return nil
	}
	for _, it := range h.plan.items {
		if it.Result != nil && it.parent == parent && strings.EqualFold(it.name, name) {
			return it
		}
	}
	return nil
}

// plannedChildren are the planned items in parent.
func (h *scriptHost) plannedChildren(parent string) []*PlanItem {
	var out []*PlanItem
	if h.plan == nil {
		return out
	}
	for _, it := range h.plan.items {
		if it.Result != nil && it.parent == parent {
			out = append(out, it)
		}
	}
	return out
}

func plannedNode(it *PlanItem) map[string]any {
	return map[string]any{"id": *it.Result, "name": it.name, "kind": it.kind, "parent_id": it.parent,
		"path": strings.Join(it.path, "/"), "planned": true}
}

// thePlan is the preview's answer.
func (h *scriptHost) thePlan() Plan {
	p := Plan{Items: []PlanItem{}, Counts: map[string]int{}}
	if h.plan != nil {
		for _, it := range h.plan.items {
			p.Items = append(p.Items, *it)
			p.Counts[it.Op]++
		}
	}
	p.Sentence = scriptapi.PlanSentence(p.Counts)
	return p
}

// shownPlan is the plan as its person reads it (review A, preview paths):
// every target's path rendered by planPath, one rule for every operation's
// plan, whatever its operation's own checks let through.
func (h *scriptHost) shownPlan(ctx context.Context, p Plan) Plan {
	for i := range p.Items {
		t := &p.Items[i].Target
		real, err := uuid.Parse(t.ID)
		if err != nil {
			it := h.planned(t.ID)
			if it == nil {
				continue // a called action's item: its own run rendered it
			}
			real = it.realBase
		}
		var hiddenTarget bool
		t.Path, hiddenTarget = h.planPath(ctx, real, strings.Split(t.Path, "/"))
		if hiddenTarget && real.String() == t.ID {
			t.Name = "…"
		}
	}
	return p
}

// planPath renders a path under the bound folder for the person: rel is
// the path, of which the first names are real's path (real: the nearest
// real item; any names after it are planned, and so visible) and each
// folder there the person can't open reads "…", as breadcrumbs show it
// (the same rule as everything else shown to a person). hidden: real
// itself is one of those.
func (h *scriptHost) planPath(ctx context.Context, real uuid.UUID, rel []string) (string, bool) {
	if len(rel) == 1 && rel[0] == "" {
		return "", false
	}
	out := slices.Clone(rel)
	hideAll := func() (string, bool) {
		for i := range out {
			out[i] = "…"
		}
		return strings.Join(out, "/"), true
	}
	if !h.person() {
		return strings.Join(out, "/"), false
	}
	rows, err := h.s.DB.Query(ctx, `SELECT np.ancestor_id FROM node_paths np
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 ORDER BY np.depth DESC`, real, h.anchor)
	if err != nil {
		return hideAll()
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) > len(out) {
		return hideAll()
	}
	seen, err := h.s.readableIDs(ctx, h.s.DB, h.caller, ids)
	if err != nil {
		return hideAll()
	}
	hidden := false
	for i, id := range ids {
		if !seen[id] {
			out[i] = "…"
			hidden = hidden || id == real
		}
	}
	return strings.Join(out, "/"), hidden
}

// ---- the pipeline ----

// maxHostAnswer bounds what one call returns to the worker.
const maxHostAnswer = 512 << 10

func hostErr(code, msg string) *scriptexec.HostError {
	return &scriptexec.HostError{Code: code, Message: msg}
}

// granted: the version holds right (any scope).
func (h *scriptHost) granted(right string) bool {
	return slices.ContainsFunc(h.grants, func(r scriptdecl.Right) bool { return r.Name == right })
}

// person: a person started the run (a click, or a chain started by one).
func (h *scriptHost) person() bool { return h.caller.User != nil }

// ScriptCallFault, when set, is asked before each host call of a real run
// (never a preview) and may fail it, as a worker that died at that point
// would. For tests only (the external review's retry-at-each-boundary
// checks of the example scripts); nil in the drive.
var ScriptCallFault func(method string) *scriptexec.HostError

func (h *scriptHost) Call(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, *scriptexec.HostError) {
	h.seq++
	if err := h.live(ctx); err != nil {
		return nil, err
	}
	if f := ScriptCallFault; f != nil && !h.preview {
		if herr := f(method); herr != nil {
			return nil, herr
		}
	}
	op, ok := scriptapi.Find(method)
	if !ok || !op.Host() {
		return nil, hostErr(scriptexec.CodeInvalid, "unknown host call "+method)
	}
	hd, ok := opHandlers[method]
	if !ok {
		return nil, hostErr(scriptexec.CodeUnavailable, method+" is not built yet")
	}
	if h.cost += op.Cost; h.cost > scriptapi.RunBudget {
		return nil, hostErr(scriptexec.CodeQuota, fmt.Sprintf("this run has used its budget of %d units of host calls", scriptapi.RunBudget))
	}
	if op.Right != "" && !h.granted(op.Right) {
		return nil, hostErr(scriptexec.CodeForbidden, method+" needs the right "+op.Right+", which this script was not granted")
	}
	if op.Caller == scriptapi.PersonOnly && !h.person() {
		return nil, hostErr(scriptexec.CodeInvalid, method+" needs a person running the action; there is no one in this run")
	}
	var a []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	if err := dec.Decode(&a); err != nil {
		return nil, hostErr(scriptexec.CodeInvalid, "arguments must be a list")
	}
	// The only-list: the values this call needs allowed (spec S-03). The
	// scope checks below then consider only grants that allow them all.
	h.qualRight, h.qual = "", nil
	if op.Qualifier != nil {
		vals, err := op.Qualifier(a)
		if err != nil {
			return nil, hostErr(scriptexec.CodeInvalid, method+": "+err.Error())
		}
		h.qualRight, h.qual = op.Right, vals
		if !slices.ContainsFunc(h.grants, h.allows) {
			return nil, hostErr(scriptexec.CodeForbidden, method+": this script may not use "+strings.Join(vals, ", "))
		}
	}
	if hd.stub {
		_, herr := hd.do(ctx, &OpEnv{H: h, Op: op, Args: a, Seq: h.seq})
		return nil, herr
	}
	if !h.preview {
		// A real call's arguments never name a planned item.
		for _, v := range a {
			var s string
			if json.Unmarshal(v, &s) == nil && isPlaceholder(s) {
				return nil, hostErr(scriptexec.CodeInvalid, method+": a planned item exists only in a preview")
			}
		}
	}
	env := &OpEnv{H: h, Op: op, Args: a, Seq: h.seq}
	var out []any
	var herr *scriptexec.HostError
	switch {
	case op.Class == scriptapi.Write && h.preview:
		if hd.plan == nil {
			return nil, hostErr(scriptexec.CodeUnavailable, method+" can't be previewed")
		}
		// Counted as the real run would be (spec S-15), in memory.
		if h.writes++; h.writes > scriptapi.ChainMaxWrites {
			return nil, h.chainStop(scriptapi.LimitWrites)
		}
		out, herr = hd.plan(ctx, env)
	case op.Class == scriptapi.Write:
		out, herr = h.write(ctx, env, hd.do)
	default:
		out, herr = hd.do(ctx, env)
	}
	if herr != nil {
		return nil, herr
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, hostErr(scriptexec.CodeUnavailable, "the answer could not be encoded")
	}
	if len(b) > maxHostAnswer {
		return nil, hostErr(scriptexec.CodeQuota, fmt.Sprintf("the answer is over %d bytes; ask for less", maxHostAnswer))
	}
	return b, nil
}

// allows: g grants the call's right and its only-list allows every value
// the call needs.
func (h *scriptHost) allows(g scriptdecl.Right) bool {
	if g.Name != h.qualRight {
		return false
	}
	rt, _ := scriptapi.RightByName(g.Name)
	for _, v := range h.qual {
		if !rt.Allows(g.Only, v) {
			return false
		}
	}
	return true
}

// write runs a real write: recorded before (intent) and after (outcome),
// counted against the chain, finished even if the run is being stopped.
func (h *scriptHost) write(ctx context.Context, e *OpEnv, do OpFunc) ([]any, *scriptexec.HostError) {
	if !h.beginWrite() {
		return nil, hostErr(scriptexec.CodeStopped, "the person who started this action left")
	}
	defer h.endWrite()
	// The write finishes even if the run is being stopped: its context is
	// the run's, minus the cancel (the call's own timeout still applies).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scriptexec.DefaultLimits().CallTimeout)
	defer cancel()
	h.callCreated = nil
	// Intent first (second review L-b): a write that can't be recorded is
	// not made, and the run stops (its context is cancelled, so a pcall
	// can't carry on past it).
	if err := h.recordWrite(ctx, e.Op.Name, e.Args, nil, nil, true); err != nil {
		return nil, err
	}
	if herr := h.chainWrite(ctx); herr != nil {
		_ = h.recordWrite(ctx, e.Op.Name, e.Args, nil, herr, false)
		return nil, herr
	}
	out, herr := do(ctx, e)
	if err := h.recordWrite(ctx, e.Op.Name, e.Args, out, herr, false); err != nil {
		return nil, err
	}
	return out, herr
}

// chainWrite counts a write against the run's allowance at its depth
// (scriptapi.HopWrites; review B: never what other runs of the chain
// wrote): past it the run stops. The chain's count is kept for its record.
func (h *scriptHost) chainWrite(ctx context.Context) *scriptexec.HostError {
	if h.chain == nil {
		return nil
	}
	h.mu.Lock()
	h.hopWrites++
	over := h.hopWrites > scriptapi.HopWrites(h.depth)
	h.mu.Unlock()
	if over {
		return h.chainStop(scriptapi.LimitWrites)
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := h.s.DB.Exec(rctx, `UPDATE script_chains SET writes = writes + 1 WHERE id = $1`, *h.chain); err != nil {
		h.s.Log.Error("script chain write", "run", h.run, "err", err)
		return h.halt()
	}
	return nil
}

// chainStop ends the run on a chain limit: the run fails chain_limit.
func (h *scriptHost) chainStop(limit string) *scriptexec.HostError {
	h.mu.Lock()
	h.limited = limit
	h.mu.Unlock()
	if h.stop != nil {
		h.stop()
	}
	return hostErr(scriptexec.CodeStopped, "the action set off more work than one action may")
}
