package core

// One run of any entry, whatever started it (docs/scripts-v2-spec.md
// S-15, S-19, §4.2): a click (and its preview), a hook, a schedule, or
// another script's action calling it. Callers check who may start it (the
// gate, the input) and how to wait for a slot; runScript records it, counts
// it against its chain, runs it as the script's identity and finishes its
// record.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

// How a run waits for one of the replica's script slots.
const (
	SlotWait = iota // wait up to QueueWait, then errScriptsBusy (clicks)
	SlotTry         // take one only if free now, else errScriptsBusy (deliveries, ticks: retried later)
	SlotNone        // hold none here (deliveries take theirs before they claim; a nested actions.call takes its own in takeCallSlot)
)

// RunSpec is what starts a run.
type RunSpec struct {
	// Trigger: click | event | schedule | call.
	Trigger string
	// Person: who the run is for (a click; a call from a click chain);
	// nil: no person (spec §4.2: admin-only records, no caller rule).
	Person *Actor
	// Binding, or Bound when the caller already loaded it.
	Binding uuid.UUID
	Bound   *boundScript
	// Entry and EntryKind: which entry (an action's name, an event type,
	// a schedule's name) of which table.
	Entry     string
	EntryKind string
	// Input: the validated input (actions).
	Input *scriptdecl.Input
	// Folder: where it runs (nil: the bound folder).
	Folder *Node
	// Event, Tick, CalledBy: ctx.event, ctx.tick, ctx.called_by.
	Event, Tick, CalledBy map[string]any
	// Chain: the chain to join (nil: start one, depth 0); Depth in it;
	// Parent: the calling run (actions.call); CauseEvent, DeliveryID: a
	// hook's event and delivery.
	Chain      *uuid.UUID
	Depth      int
	Parent     *uuid.UUID
	CauseEvent *int64
	DeliveryID *uuid.UUID
	// Rerun: the delivery ran before (an automatic or an admin's retry):
	// only its first run was counted when it was queued (review of #140).
	Rerun bool
	// Preview: plan the writes, make none; no event, no chain row.
	Preview   bool
	RequestID string
	Slot      int
	// Again: a delivery's later attempt (F2): recorded like any run, but it
	// announces nothing new (its first attempt's run_started did), so how
	// often a hook is retried is never something a member can count.
	Again bool
	// Timeout: at most this long (0: the limit); a nested call's is what
	// its caller has left (scripts_ops_f3.go).
	Timeout time.Duration
	// Tainted: the run's input came from a tainted run (an action called
	// by one, a hook set off by one's event): it is tainted and withheld as
	// that run is (scripts_taint.go).
	Tainted bool
	// OverRuns: a delivery the fan-out found past the chain's runs (they
	// are counted when deliveries are queued, review B): refused at start
	// and recorded skipped, chain_limit.
	OverRuns bool
	// Lineage: the runs that led to this one (a delivery's ancestry, a
	// caller's lineage; nil for a click, a tick, an event no script
	// caused); EventType: the event that started a hook's run. The run's
	// own lineage is this with its own hop (scripts_lineage.go).
	Lineage   Lineage
	EventType string
	full      Lineage
}

// loadBound is a binding's script, for runs that start from a binding id.
func (s *Service) loadBound(ctx context.Context, binding uuid.UUID) (*boundScript, error) {
	var anchor uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT anchor_id FROM script_bindings WHERE id = $1`, binding).Scan(&anchor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	bs, err := s.boundScripts(ctx, s.DB, anchor, &binding)
	if err != nil {
		return nil, err
	}
	if len(bs) == 0 {
		return nil, ErrNotFound
	}
	return &bs[0], nil
}

// runScript runs one entry as its script's identity and returns its record:
// as the person sees it, or whole for a run with no person.
func (s *Service) runScript(ctx context.Context, spec RunSpec) (*ScriptRun, error) {
	b := spec.Bound
	if b == nil {
		var err error
		if b, err = s.loadBound(ctx, spec.Binding); err != nil {
			return nil, err
		}
	}
	if spec.EntryKind == "" {
		spec.EntryKind = scriptexec.EntryAction
	}
	// The pilot switch: only a person's click (and its preview) runs.
	if err := s.partsRun(spec); err != nil {
		return nil, err // a part switched off (scripts_parts.go)
	}
	if spec.Preview && (spec.Person == nil || spec.Trigger != "click" && (spec.Trigger != "call" || spec.Parent == nil)) { // F3: a call in a preview
		return nil, errf(ErrInvalid, "only a person's click can be previewed")
	}
	principal, err := s.UserByID(ctx, b.principal)
	if err != nil {
		return nil, err
	}
	if principal.DisabledAt != nil {
		return nil, errf(ErrForbidden, "this script's identity is turned off")
	}
	grants, err := s.scriptGrants(ctx, s.DB, b.version)
	if err != nil {
		return nil, err
	}
	if err := s.binderStillHolds(ctx, b, grants); err != nil {
		return nil, err
	}
	folder := spec.Folder
	if folder == nil {
		if folder, err = s.loadNode(ctx, s.DB, Actor{User: principal}, b.anchor, false); err != nil {
			return nil, err
		}
	}
	switch spec.Slot {
	case SlotWait:
		if err := s.Scripts.takeSlot(ctx); err != nil {
			return nil, err
		}
		defer func() { <-s.Scripts.slots }()
	case SlotTry:
		select {
		case s.Scripts.slots <- struct{}{}:
			defer func() { <-s.Scripts.slots }()
		default:
			return nil, errScriptsBusy
		}
	}

	lim := s.Scripts.Limits
	if lim.Timeout <= 0 {
		lim.Timeout = scriptexec.DefaultLimits().Timeout
	}
	if spec.Timeout > 0 && spec.Timeout < lim.Timeout { // F3
		lim.Timeout = spec.Timeout
	}
	runID := newID()
	spec.full = spec.Lineage.with(LineageHop{Kind: spec.Trigger, BindingID: b.binding, Entry: spec.Entry, EventType: spec.EventType, RunID: runID})
	var person *uuid.UUID
	if spec.Person != nil {
		person = &spec.Person.User.ID
	}
	stored, sum := []byte("{}"), [32]byte{}
	values := map[string]any{}
	if spec.Input != nil {
		stored, _ = json.Marshal(spec.Input.Stored)
		sum = sha256.Sum256(stored) // never of secret fields: a hash of a short secret can be guessed
		values = spec.Input.Values
	}
	var reqID *string
	if spec.RequestID != "" && !spec.Preview {
		reqID = &spec.RequestID
	}
	// Tainted (scripts_taint.go): its record is withheld, as is a run that
	// writes beyond the person. A run with no person reads as the script's
	// identity, whatever its rights (review of #140, item 1): it is tainted,
	// so what it stores is read back only by runs that may know as much.
	readBeyond := runTainted(grants, spec.Tainted) || personless(spec)
	private := runPrivate(grants, spec.Tainted) || personless(spec)

	// The chain (spec S-15): a click, an event not caused by a script, a
	// schedule start one; a call or a caused hook joins its cause's. A
	// preview counts in memory only. What a run may spend (review B) is
	// fixed by its depth alone, never by what other runs of the chain
	// spent: its time here, its writes in chainWrite. A hook's delivery
	// in a chain was counted against the chain's runs when it was queued
	// (fanout.event), in the order of the events; anything else counts
	// here, as it starts.
	var chain *uuid.UUID
	limited := ""
	if !spec.Preview {
		switch {
		case spec.Depth > scriptapi.ChainMaxDepth:
			limited = scriptapi.LimitDepth
		case spec.OverRuns:
			limited = scriptapi.LimitRuns
		}
		chain = spec.Chain
		if chain == nil {
			id := newID()
			root := spec.Trigger
			if root == "call" {
				root = "click"
			}
			if _, err := s.DB.Exec(ctx, `INSERT INTO script_chains (id, root_kind, root_run_id, person_id, event_id) VALUES ($1,$2,$3,$4,$5)`,
				id, root, runID, person, spec.CauseEvent); err != nil {
				return nil, err
			}
			// A delivery that starts a chain (an event no script caused, a
			// tick) keeps it: its retries are runs of this chain, counted
			// like any, not each the start of a new one (review of #140).
			if spec.DeliveryID != nil {
				if _, err := s.DB.Exec(ctx, `UPDATE script_deliveries SET chain_id = $2 WHERE id = $1 AND chain_id IS NULL`, *spec.DeliveryID, id); err != nil {
					return nil, err
				}
			}
			chain = &id
		}
		if limited == "" {
			// A delivery's first run was counted when it was queued; a call is
			// held by its caller's per-run cap (scriptapi.MaxCallsPerRun)
			// and is never the chain's run (review 2, Medium 4: how many
			// calls a run made must not decide whether a later delivery
			// of its chain runs).
			// A delivery's later runs (retries) count like any run.
			counted := spec.Chain != nil && (spec.DeliveryID != nil && !spec.Rerun || spec.Trigger == "call")
			tag, err := s.DB.Exec(ctx, `UPDATE script_chains SET runs = runs + CASE WHEN $4 THEN 0 ELSE 1 END, max_depth = greatest(max_depth, $2)
				WHERE id = $1 AND ($4 OR runs < $3)`, *chain, spec.Depth, scriptapi.ChainMaxRuns, counted)
			switch {
			case err != nil:
				return nil, err
			case tag.RowsAffected() == 0:
				limited = scriptapi.LimitRuns
			}
			if hop := scriptapi.HopTime(s.Scripts.chainTime(), spec.Depth); hop < lim.Timeout {
				lim.Timeout = hop
			}
		}
	}

	lease := lim.Timeout + 30*time.Second
	key := runID.String()
	entryName := spec.Entry
	actor := Actor{User: principal, Channel: "script"}
	if spec.Person != nil {
		actor = *spec.Person
	}
	if limited != "" {
		// Refused at start: recorded as skipped, chain_limit.
		errJSON, _ := json.Marshal(scriptexec.ScriptError{Code: "chain_limit", Message: runFailure["chain_limit"]})
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO script_runs (id, script_id, version_id, binding_id, trigger, entry, folder_id, key, caller_id, state,
				attempts, input, input_sha256, error, finished_at, chain_id, parent_run_id, cause_event_id, delivery_id, result_private, lineage)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'skipped',0,$10,$11,$12,now(),$13,$14,$15,$16,$17,$18)`,
				runID, b.script, b.version, b.binding, spec.Trigger, entryName, folder.ID, key, person, stored, hex.EncodeToString(sum[:]), errJSON,
				chain, spec.Parent, spec.CauseEvent, spec.DeliveryID, private, spec.full.json()); err != nil {
				return err
			}
			return s.markChainLimited(ctx, tx, actor, *chain, limited)
		})
		if err != nil {
			return nil, err
		}
		return s.finishedRun(ctx, spec, runID)
	}

	// One click run in flight per person across replicas (second review
	// L-d): under a transaction lock keyed by the person, the run is
	// inserted only if they have no click run still running within its
	// lease. Runs with no person, and nested calls, are not limited so.
	var inserted bool
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		lockPerson := spec.Person != nil && spec.Trigger == "click"
		if lockPerson {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('script-run-caller:' || $1::text, 0))`, *person); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO script_runs (id, script_id, version_id, binding_id, trigger, dry_run, entry, folder_id, key, caller_id, request_id, state,
			attempts, input, input_sha256, lease_owner, lease_until, started_at, result_private, chain_id, parent_run_id, cause_event_id, delivery_id, lineage)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'running',1,$12,$13,$14, now() + $15::interval, now(), $16, $17, $18, $19, $20, $22
			WHERE NOT $21::boolean OR NOT EXISTS (SELECT 1 FROM script_runs WHERE caller_id = $10 AND trigger = 'click' AND state = 'running' AND lease_until > now())`,
			runID, b.script, b.version, b.binding, spec.Trigger, spec.Preview, entryName, folder.ID, key, person, reqID, stored, hex.EncodeToString(sum[:]),
			"api", fmt.Sprintf("%d seconds", int(lease.Seconds())), private, chain, spec.Parent, spec.CauseEvent, spec.DeliveryID, lockPerson, spec.full.json())
		inserted = err == nil && tag.RowsAffected() == 1
		if err != nil || !inserted {
			return err
		}
		if spec.Preview || spec.Again {
			return nil // a preview changes nothing and leaves no event (R1); a retry, nothing new (F2)
		}
		return s.emit(ctx, tx, actor, runStarted(runID, folder.ID, b.script, b.version, b.binding, entryName, spec.Trigger))
	})
	if err != nil || !inserted {
		if reqID != nil && spec.Person != nil && (err == nil || isUnique(err)) {
			var prior uuid.UUID
			if s.DB.QueryRow(ctx, `SELECT id FROM script_runs WHERE caller_id = $1 AND request_id = $2`, *person, *reqID).Scan(&prior) == nil {
				return s.GetScriptRun(ctx, *spec.Person, prior)
			}
		}
		if err == nil {
			return nil, errf(ErrRateLimited, "you already have an action running; wait for it to finish")
		}
		return nil, err
	}

	// The run continues if the request goes away: its record must be
	// finished either way. Revoke and the stop switch cancel it.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	s.Scripts.mu.Lock()
	s.Scripts.live[runID] = liveRun{script: b.script, cancel: cancel}
	s.Scripts.mu.Unlock()
	defer func() {
		s.Scripts.mu.Lock()
		delete(s.Scripts.live, runID)
		s.Scripts.mu.Unlock()
	}()

	scriptID := b.script
	host := &scriptHost{s: s, run: runID, script: b.script, version: b.version, anchor: b.anchor, binding: b.binding, grants: grants, decl: b.decl,
		as: Actor{User: principal, Channel: "script", Cause: &Cause{Kind: "script", RunID: runID, BindingID: &b.binding,
			VersionID: &b.version, OnBehalfOf: person, Depth: spec.Depth, ScriptID: &scriptID, ChainID: chain, Tainted: readBeyond, Lineage: spec.full}},
		lineage: spec.full,
		stop:    cancel, created: map[uuid.UUID]string{}, preview: spec.Preview, chain: chain, depth: spec.Depth, tainted: readBeyond, bornTainted: readBeyond}
	if spec.Person != nil {
		host.caller = *spec.Person
	}
	// If a click's request goes away (they closed the page, the client
	// timed out), the run stops: at once, or, if a writing call is under
	// way, as soon as it returns, so a write is never cut in half (review
	// M1). Its record is finished either way.
	ranOut := make(chan struct{})
	defer close(ranOut)
	if spec.Trigger == "click" || spec.Trigger == "call" { // F3: a nested call stops with its caller's call
		go func() {
			select {
			case <-ctx.Done():
				host.requestGone()
			case <-ranOut:
			}
		}()
	}
	started := time.Now().UTC().Truncate(time.Second)
	rctx, _ := json.Marshal(s.runCtx(ctx, spec, b, folder, runID, started, values))
	seed := int64(binary.BigEndian.Uint64(runID[8:]))
	res, runErr := s.Scripts.Runner.Run(runCtx, scriptexec.RunJob{Source: b.source, Chunk: "@" + b.path + "@" + b.sha[:12], Entry: spec.Entry,
		EntryKind: spec.EntryKind, Ctx: rctx, Seed: seed, Limits: lim, Shape: b.decl.Shape}, host)
	if res == nil {
		res = &scriptexec.Result{}
	}
	if runErr != nil {
		s.Log.Error("script run", "run", runID, "err", runErr)
		res.Err = &scriptexec.ScriptError{Code: scriptexec.CodeCrashed, Message: "the script's worker could not run it"}
	}
	host.mu.Lock()
	limit := host.limited
	host.mu.Unlock()
	if limit != "" {
		res.Err = &scriptexec.ScriptError{Code: "chain_limit", Message: runFailure["chain_limit"]}
	}
	res.Err = declaredRefusal(res.Err, b.decl, spec.Entry, readBeyond || host.isTainted())
	state := "succeeded"
	if res.Err != nil {
		state = "failed"
	}
	// No share address is stored on the run (scripts_redact.go).
	secrets := s.linkSecrets(context.WithoutCancel(ctx), host.created)
	var errJSON []byte
	if res.Err != nil {
		errJSON, _ = json.Marshal(res.Err)
		errJSON = redactAddresses(errJSON, secrets)
	}
	res.Value = redactAddresses(res.Value, secrets)
	logJSON, _ := json.Marshal(nonNilSlice(res.Log))
	logJSON = redactAddresses(logJSON, secrets)
	callsJSON, _ := json.Marshal(nonNilSlice(res.Calls))
	counts, _ := json.Marshal(map[string]int{"calls": len(res.Calls), "writes": res.Writes, "log": len(res.Log), "cost": host.cost})
	// What the run revealed, if it succeeded (fourth review L: a failed run
	// reveals nothing; an admin sees what it made in writes) and the person
	// can open it now (third review, rule 5): only what it made (reveal
	// checks), loaded as the person.
	shown := []RevealedItem{}
	for _, id := range host.revealed {
		if res.Err != nil || spec.Person == nil {
			break
		}
		if host.created[id] == "link" {
			// A link this run made: kept by id only (its address is a
			// capability, added to the starter's own view alone, never
			// stored here), and only if the person could have made that
			// link themselves now (the drive's own check, rehearsed).
			if it, ok := s.revealableLink(context.WithoutCancel(ctx), *spec.Person, id); ok {
				shown = append(shown, it)
			}
			continue
		}
		if rn, err := s.loadNode(context.WithoutCancel(ctx), s.DB, *spec.Person, id, false); err == nil {
			shown = append(shown, RevealedItem{ID: rn.ID, Name: rn.Name, URI: s.nodeURI(rn.ID), Kind: host.created[id]})
		}
	}
	revealedJSON, _ := json.Marshal(shown)
	var planJSON []byte
	if spec.Preview {
		p := host.shownPlan(context.WithoutCancel(ctx), host.thePlan())
		planJSON, _ = json.Marshal(struct {
			Plan
			Withheld bool `json:"withheld,omitempty"`
		}{p, readBeyond || host.isTainted()})
	}
	fin, cancelFin := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelFin()
	err = pgx.BeginFunc(fin, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(fin, `UPDATE script_runs SET state = $2, result = $3, error = $4, log = $5, log_dropped = $6, calls = $7, counts = $8,
			peak_rss_kib = $9, duration_ms = $10, finished_at = now(), lease_until = NULL, revealed = $11, plan = $12 WHERE id = $1`,
			runID, state, nullJSON(res.Value), nullJSON(errJSON), logJSON, res.LogDropped, callsJSON, counts,
			int(res.PeakRSS>>10), int(res.Duration/time.Millisecond), revealedJSON, nullJSON(planJSON)); err != nil {
			return err
		}
		if chain == nil {
			return nil
		}
		if _, err := tx.Exec(fin, `UPDATE script_chains SET run_ms = run_ms + $2 WHERE id = $1`, *chain, int(res.Duration/time.Millisecond)); err != nil {
			return err
		}
		if limit != "" {
			return s.markChainLimited(fin, tx, actor, *chain, limit)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.finishedRun(fin, spec, runID)
}

// finishedRun is the record as the run's person sees it, or whole.
func (s *Service) finishedRun(ctx context.Context, spec RunSpec, id uuid.UUID) (*ScriptRun, error) {
	if spec.Person != nil {
		return s.GetScriptRun(ctx, *spec.Person, id)
	}
	return scanScriptRun(s.DB.QueryRow(ctx, scriptRunSelect+`WHERE r.id = $1`, id))
}

// markChainLimited records the first limit a chain met, and says so once
// (script.chain_limited, an admin event with no node).
func (s *Service) markChainLimited(ctx context.Context, tx pgx.Tx, a Actor, chain uuid.UUID, limit string) error {
	tag, err := tx.Exec(ctx, `UPDATE script_chains SET limited = $2 WHERE id = $1 AND limited IS NULL`, chain, limit)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "script.chain_limited", Data: map[string]any{"chain_id": chain, "limit": limit}})
}

// runCtx is what the entry receives as ctx (spec §7: run, action, input,
// folder, binding, caller, event, tick, called_by).
func (s *Service) runCtx(ctx context.Context, spec RunSpec, b *boundScript, folder *Node, runID uuid.UUID, started time.Time, values map[string]any) map[string]any {
	path := ""
	if rows, err := s.DB.Query(ctx, `SELECT n.name FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 ORDER BY np.depth DESC`, folder.ID, b.anchor); err == nil {
		names, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		path = strings.Join(names, "/")
	}
	c := map[string]any{
		"run": map[string]any{"id": runID, "key": runID.String(), "trigger": spec.Trigger, "preview": spec.Preview, "depth": spec.Depth,
			"started_at": started.Format(time.RFC3339)},
		"input":   values,
		"folder":  map[string]any{"id": folder.ID, "name": folder.Name, "path": path},
		"binding": map[string]any{"id": b.binding, "folder_id": b.anchor},
		// Where it is in its chain, never what came before (scripts_lineage.go).
		"chain": chainView(spec.full, spec.Depth),
	}
	if spec.EntryKind == scriptexec.EntryAction {
		c["action"] = spec.Entry
	}
	if spec.Person != nil {
		c["caller"] = map[string]any{"id": spec.Person.User.ID, "name": spec.Person.User.Name}
	}
	for k, v := range map[string]map[string]any{"event": spec.Event, "tick": spec.Tick, "called_by": spec.CalledBy} {
		if v != nil {
			c[k] = v
		}
	}
	return c
}
