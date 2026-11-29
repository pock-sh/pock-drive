package core

// Workstream F3's host operations: drive.actions.call and wizards (docs/scripts-v2-spec.md §8, F3).
// Register each handler here with registerOp(name, do, plan) (a Write op
// needs its plan function, the preview); every row of the table owned by
// F3 that has no handler yet answers unavailable "not built yet".

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.actions.call", actionsCall, nil)
	binderActionNeed = binderAction
	registerStubs("F3")
}

// The refusals of drive.actions.call. Every reason a target can't be found
// (no such script, not bound here, no such action, where refuses the
// folder, a folder the person can't see) reads the same: errOutside.
var (
	errNotFromHere = hostErr(scriptexec.CodeForbidden, "this action may not be run from here")
	errNested      = hostErr(scriptexec.CodeForbidden, "an action called by another action can't call one itself")
	errCallsPerRun = hostErr(scriptexec.CodeQuota, fmt.Sprintf("a run may call at most %d actions", scriptapi.MaxCallsPerRun))
)

// splitTarget reads "[source:]path#action"; the source defaults to own.
func splitTarget(target, own string) (source, path, action string, ok bool) {
	ref, action, ok := strings.Cut(target, "#")
	if !ok || ref == "" || action == "" {
		return "", "", "", false
	}
	source, path = own, ref
	if s, p, has := strings.Cut(ref, ":"); has {
		source, path = s, p
	}
	return source, path, action, source != "" && path != ""
}

// targetBinding is the nearest binding of source:path at or above folder
// whose action `action` exists and admits the folder (where).
func (s *Service) targetBinding(ctx context.Context, person *Actor, folder uuid.UUID, source, path, action string) (*boundScript, scriptdecl.Action, bool, error) {
	var script uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT id FROM scripts WHERE source = $1 AND path = $2`, source, path).Scan(&script)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, scriptdecl.Action{}, false, nil
	}
	if err != nil {
		return nil, scriptdecl.Action{}, false, err
	}
	bound, err := s.boundScripts(ctx, s.DB, folder, nil)
	if err != nil {
		return nil, scriptdecl.Action{}, false, err
	}
	for _, b := range bound {
		if b.script != script {
			continue
		}
		act, ok := b.decl.Actions[action]
		if !ok {
			return nil, scriptdecl.Action{}, false, nil
		}
		if ok, err := s.whereAt(ctx, person, &b, act.Where, folder); err != nil || !ok {
			return nil, scriptdecl.Action{}, false, err
		}
		return &b, act, true, nil
	}
	return nil, scriptdecl.Action{}, false, nil
}

// callerRun is what the calling run's record says of it.
type callerRun struct {
	trigger, entry, source, path string
	folder                       uuid.UUID
}

func (h *scriptHost) callerRun(ctx context.Context) (callerRun, error) {
	var c callerRun
	err := h.s.DB.QueryRow(ctx, `SELECT r.trigger, r.entry, sc.source, sc.path, r.folder_id FROM script_runs r JOIN scripts sc ON sc.id = r.script_id
		WHERE r.id = $1`, h.run).Scan(&c.trigger, &c.entry, &c.source, &c.path, &c.folder)
	return c, err
}

// actionsCall: drive.actions.call(script, action, input, {folder}) →
// {result, run, withheld} (spec S-16). The target runs as its own script
// (its rights, its binding's scope) for the same person, in the caller's
// chain one level down and on the caller's slot; the caller gets what the
// person would read of that run.
func actionsCall(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h, s := e.H, e.H.s
	if !s.parts().Calls {
		return nil, errCallsOff // the release switches (scripts_parts.go)
	}
	// Every call counts, however it ends (review 2, Medium 4): its own cap,
	// never the chain's run count.
	h.mu.Lock()
	h.calls++
	over := h.calls > scriptapi.MaxCallsPerRun
	h.mu.Unlock()
	if over {
		return nil, errCallsPerRun
	}
	script, herr := argString(e.Args, 0, "script", 520)
	if herr != nil {
		return nil, herr
	}
	action, herr := argString(e.Args, 1, "action", 40)
	if herr != nil {
		return nil, herr
	}
	me, err := h.callerRun(ctx)
	if err != nil {
		return nil, h.fail(err)
	}
	if me.trigger == "call" {
		return nil, errNested
	}
	source, path, _, ok := splitTarget(script+"#"+action, me.source)
	if !ok {
		return nil, hostErr(scriptexec.CodeInvalid, "script must be [source:]path, like scripts/request_files.lua")
	}
	raw := json.RawMessage(`{}`)
	if len(e.Args) > 2 {
		if t := strings.TrimSpace(string(e.Args[2])); t != "null" && t != "[]" {
			raw = e.Args[2]
		}
	}
	var opts struct {
		Folder *string `json:"folder"`
	}
	if len(e.Args) > 3 && strings.TrimSpace(string(e.Args[3])) != "[]" && json.Unmarshal(e.Args[3], &opts) != nil {
		return nil, hostErr(scriptexec.CodeInvalid, "opts must be a table, like { folder = id }")
	}
	folderID := me.folder
	if me.trigger != "click" {
		folderID = h.anchor // hooks and schedules: the bound folder
	}
	if opts.Folder != nil {
		id, err := uuid.Parse(*opts.Folder)
		if err != nil {
			return nil, hostErr(scriptexec.CodeInvalid, "opts.folder must be a folder id (a planned folder can't be called on)")
		}
		folderID = id
	}
	// The folder: in the right's scope, readable by the identity, and by the
	// person (the caller rule), whatever the script's beyond rights: the
	// target runs for them there.
	folder, _, herr := h.target(ctx, folderID, "actions.call")
	if herr != nil {
		return nil, herr
	}
	if ok, err := h.callerReads(ctx, folderID); err != nil {
		return nil, h.fail(err)
	} else if !ok || folder.Kind != "folder" {
		return nil, errOutside
	}
	var whoReads *Actor
	if h.person() {
		whoReads = &h.caller
	}
	b, act, found, err := s.targetBinding(ctx, whoReads, folderID, source, path, action)
	if err != nil {
		return nil, h.fail(err)
	}
	if !found {
		return nil, errOutside
	}

	// The gate: the person, as if they clicked there; no person, the target
	// must accept automations.
	var person *Actor
	if h.person() {
		p := h.caller
		person = &p
		pn, err := s.loadNode(ctx, s.DB, p, folderID, false)
		if errors.Is(err, ErrNotFound) {
			return nil, errOutside
		}
		if err != nil {
			return nil, h.fail(err)
		}
		g, err := s.gateFor(ctx, p, pn, *b)
		if err != nil {
			return nil, h.fail(err)
		}
		covers, err := s.tokenCovers(ctx, p, b.anchor)
		if err != nil {
			return nil, h.fail(err)
		}
		if !g.admits(act.Who.Run) || !covers {
			return nil, errNotFromHere
		}
		folder = pn
	} else {
		if !act.Who.Run.Automations {
			return nil, errNotFromHere
		}
		principal, err := s.UserByID(ctx, b.principal)
		if err != nil {
			return nil, h.fail(err)
		}
		if folder, err = s.loadNode(ctx, s.DB, Actor{User: principal, Channel: "script"}, folderID, false); err != nil {
			return nil, h.fail(err)
		}
	}

	// The input, exactly as a click's (S-20), as the person.
	input, probs, err := s.actionInput(ctx, person, b, act, raw, -1)
	if err != nil {
		return nil, h.fail(err)
	}
	if len(probs) > 0 {
		return nil, &scriptexec.HostError{Code: scriptexec.CodeInvalid, Message: "the input is not valid: " + probs[0].Field + " " + probs[0].Message}
	}

	// The target's worker takes a run slot of its own, so the replica never
	// has more live script workers than slots, nested calls included (the
	// memory arithmetic in docs/scripts.md counts one worker per slot).
	release, herr := s.takeCallSlot(ctx, h.person())
	if herr != nil {
		return nil, herr
	}
	defer release()

	// Run it: the caller's remaining time at most (the call's deadline).
	timeout := time.Duration(0)
	if dl, ok := ctx.Deadline(); ok {
		if timeout = time.Until(dl) - 250*time.Millisecond; timeout <= 0 {
			return nil, hostErr(scriptexec.CodeTimeout, "no time is left to run another action")
		}
	}
	// A call whose answer is withheld from this caller (review 2, High 1:
	// the target's run is withheld and the caller was not tainted from its
	// start) is answered at a fixed time: half the caller's remaining time,
	// which is also the target's deadline, however and whenever the target
	// ended. How long a target took can follow what it read beyond the
	// person (it can loop until its deadline only when something exists),
	// and a caller that got its answer early would have more time left to
	// write in: an opaque answer must not come with a clock.
	tgrants, err := s.scriptGrants(ctx, s.DB, b.version)
	if err != nil {
		return nil, h.fail(err)
	}
	opaque := !h.bornTainted && (h.isTainted() || runPrivate(tgrants, false))
	if opaque && timeout > 0 {
		timeout /= 2
	}
	via := source + ":" + path + "#" + action
	start := time.Now()
	run, err := s.runScript(ctx, RunSpec{Trigger: "call", Person: person, Bound: b, Entry: action, EntryKind: scriptexec.EntryAction,
		Input: input, Folder: folder, Chain: h.chain, Depth: h.depth + 1, Parent: &h.run, Preview: h.preview, Slot: SlotNone, Timeout: timeout,
		Tainted:  h.isTainted(), // what a tainted run passes on taints the run it calls (scripts_taint.go)
		Lineage:  h.lineage,
		CalledBy: map[string]any{"run": h.run, "script": me.source + ":" + me.path, "action": me.entry}})
	if opaque && timeout > 0 {
		// The answer waits for the target's deadline (its slot held too, so
		// how long the slot was busy says nothing either).
		t := time.NewTimer(time.Until(start.Add(timeout)))
		select {
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
	}
	waited := time.Since(start)
	if err != nil {
		if opaque {
			if terr := h.taintNow(ctx); terr != nil {
				return nil, h.fail(terr)
			}
		}
		return nil, h.fail(err)
	}
	// The chain counts the time once: the caller's own time, less this wait,
	// is added when it ends (spec S-15).
	if h.chain != nil {
		if _, err := s.DB.Exec(context.WithoutCancel(ctx), `UPDATE script_chains SET run_ms = greatest(0, run_ms - $2) WHERE id = $1`,
			*h.chain, int(waited/time.Millisecond)); err != nil {
			return nil, h.fail(err)
		}
	}
	whole, err := scanScriptRun(s.DB.QueryRow(context.WithoutCancel(ctx), scriptRunSelect+`WHERE r.id = $1`, run.ID))
	if err != nil {
		// Whether the target ran can't be told: taint before answering.
		if terr := h.taintNow(ctx); terr != nil {
			return nil, h.fail(terr)
		}
		return nil, h.fail(err)
	}
	// A withheld target (review 2, High 1): an untainted caller learns
	// nothing from it. It is tainted before control returns to its code
	// (its record withheld, its stores and events marked), and it gets the
	// same answer however the target ended: succeeded, failed, refused,
	// out of time or quota; no result, no error, no code, no revealed ids.
	// The target has ended by now (the call is synchronous). Only a caller
	// tainted from its start reads what a tainted run may (below); one
	// tainted by an earlier answer keeps getting this one.
	if whole.private && !h.bornTainted {
		if err := h.taintNow(ctx); err != nil {
			return nil, h.fail(err)
		}
		if h.preview {
			h.mergePlan(e, whole, via) // it skips a withheld target's plan
		}
		return []any{withheldCallAnswer()}, nil
	}
	if whole.private {
		if _, err := s.DB.Exec(context.WithoutCancel(ctx), `UPDATE script_runs SET result_private = true WHERE id = $1`, h.run); err != nil {
			return nil, h.fail(err)
		}
	}
	view := starterView(whole)
	if h.preview {
		h.mergePlan(e, whole, via)
	}
	if view.State != "succeeded" {
		ce := view.Error
		if ce == nil {
			ce = &scriptexec.ScriptError{Code: "failed", Message: runFailure["failed"]}
		}
		return nil, &scriptexec.HostError{Code: ce.Code, Message: ce.Message}
	}
	var result any
	// A tainted caller reads a withheld result: it is withheld itself, so
	// the result reaches no one its own record doesn't (scripts_taint.go).
	got := view.Result
	if h.tainted {
		got = whole.Result
	}
	if len(got) > 0 && (!view.ResultWithheld || h.tainted) {
		result = got
		if h.preview {
			result = renamePlaceholders(got, e.Seq)
		}
	}
	return []any{map[string]any{"result": result, "run": whole.ID, "withheld": view.ResultWithheld}}, nil
}

// withheldCallAnswer is what drive.actions.call returns to an untainted
// caller when the target's run is withheld: always exactly this.
func withheldCallAnswer() map[string]any { return map[string]any{"withheld": true} }

// renamePlaceholders gives the caller a previewed target's placeholders
// under the names mergePlan gave them in the caller's plan (integration,
// F3 x F0): the target's "plan:1" is its own first item, not the caller's,
// and read as the caller's it would point the rest of the preview at the
// wrong item. The renamed ones are not the caller's to act on: an
// operation given one is refused as not found (a preview may show less
// than the run, never something else).
func renamePlaceholders(raw json.RawMessage, seq int) any {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			if isPlaceholder(x) {
				return fmt.Sprintf("%s%d~%s", scriptapi.PlaceholderPrefix, seq, strings.TrimPrefix(x, scriptapi.PlaceholderPrefix))
			}
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = walk(x[k])
			}
		}
		return v
	}
	return walk(v)
}

// errCallBusy: no slot for the called action's worker (the same words as a
// click that finds none, whatever is running: R4).
var errCallBusy = hostErr(scriptexec.CodeUnavailable, "the drive is running as many actions as it can; try again in a moment")

// takeCallSlot takes the slot a called action's worker runs in, from its
// caller's pool. In a person's chain, a run slot: it waits as a click does
// (QueueWait, and never past the call's deadline). In a run with no
// person, one of automation's slots (never a run slot), only if free now,
// as a delivery does. The caller holds its own slot meanwhile: a replica
// has at most run slots + automation slots live workers (docs/scripts.md,
// "Memory").
func (s *Service) takeCallSlot(ctx context.Context, person bool) (func(), *scriptexec.HostError) {
	if !person {
		release, ok := s.takeAutomationSlot()
		if !ok {
			return nil, errCallBusy
		}
		return release, nil
	}
	if err := s.Scripts.takeSlot(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, hostErr(scriptexec.CodeTimeout, "no time is left to run another action")
		}
		return nil, errCallBusy
	}
	return func() { <-s.Scripts.slots }, nil
}

// starterView is the run as the person who started it reads it, never as
// an admin (an admin who clicked gets, through a call, no more than a
// member would): forCaller of a starter who is not an admin. A run with
// no person reads as its own starter's would.
func starterView(r *ScriptRun) *ScriptRun {
	id := uuid.Nil
	if r.Caller != nil {
		id = r.Caller.ID
	} else {
		c := *r
		c.Caller = &UserRef{ID: id}
		r = &c
	}
	return forCaller(Actor{User: &User{ID: id, BaseRole: "member"}}, r)
}

// mergePlan adds a previewed target's planned items to the caller's plan,
// marked via the target, unless the target's plan is withheld (it reads
// beyond the person). Their placeholders are renamed into this call's
// ("plan:<seq>~<theirs>") so the two plans' never clash.
func (h *scriptHost) mergePlan(e *OpEnv, whole *ScriptRun, via string) {
	var p struct {
		Plan
		Withheld bool `json:"withheld"`
	}
	if len(whole.Plan) == 0 || json.Unmarshal(whole.Plan, &p) != nil || p.Withheld {
		return
	}
	if h.plan == nil {
		h.plan = &planState{byID: map[string]*PlanItem{}}
	}
	for _, it := range p.Items {
		it := it
		it.Seq, it.Via = e.Seq, via
		if it.Result != nil {
			id := fmt.Sprintf("%s%d~%s", scriptapi.PlaceholderPrefix, e.Seq, strings.TrimPrefix(*it.Result, scriptapi.PlaceholderPrefix))
			it.Result = &id
		}
		h.plan.items = append(h.plan.items, &it)
	}
}

// binderAction is the actions.call part of the binder check (spec S-05):
// the target script is bound at or above the folder, and, for every
// binding of it there, its action's run rule admits the binder. Without a
// source, every script with that path counts.
func binderAction(ctx context.Context, s *Service, q querier, a Actor, n *Node, target string) (string, bool) {
	source, path, action, ok := splitTarget(target, "")
	if !ok && strings.Contains(target, "#") {
		ref, act, _ := strings.Cut(target, "#")
		source, path, action, ok = "", ref, act, ref != "" && act != ""
	}
	if !ok {
		return "not an action: " + target, false
	}
	bound, err := s.boundScripts(ctx, q, n.ID, nil)
	if err != nil {
		return "the drive could not check " + target, false
	}
	found := false
	for _, b := range bound {
		var src, p string
		if err := q.QueryRow(ctx, `SELECT source, path FROM scripts WHERE id = $1`, b.script).Scan(&src, &p); err != nil {
			return "the drive could not check " + target, false
		}
		if p != path || source != "" && src != source {
			continue
		}
		found = true
		act, ok := b.decl.Actions[action]
		if !ok {
			return target + " has no such action", true
		}
		g, err := s.gateFor(ctx, a, n, b)
		if err != nil {
			return "the drive could not check " + target, false
		}
		if !g.admits(act.Who.Run) {
			return "you may not run " + target + " here yourself", false
		}
	}
	if !found {
		return target + " is not bound here or above", true
	}
	return "", false
}
