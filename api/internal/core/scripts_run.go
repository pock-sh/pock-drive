package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// Running scripts on a click. A bound, approved script's actions show on
// the folders its binding covers to the people its "see" rule admits; a
// person its "run" rule admits starts a run, which is recorded (who,
// version, inputs, outcome, duration, resources) whatever happens.

// ScriptAction is an action someone may see on a folder.
type ScriptAction struct {
	BindingID uuid.UUID          `json:"binding_id"`
	ScriptID  uuid.UUID          `json:"script_id"`
	AnchorID  uuid.UUID          `json:"anchor_id"`
	Title     string             `json:"title"`
	Action    string             `json:"action"`
	Label     string             `json:"label"`
	Icon      string             `json:"icon,omitempty"`
	Placement []string           `json:"placement"`
	Confirm   string             `json:"confirm,omitempty"`
	Form      []scriptdecl.Field `json:"form"`
	CanRun    bool               `json:"can_run"`
	Rights    []ScriptRight      `json:"rights"`
	// Steps, Preview, Script: spec §6.1 (scripts_wizard.go, F3).
	Steps   []scriptdecl.Step `json:"steps,omitempty"`
	Preview string            `json:"preview"`
	Script  ScriptRef         `json:"script"`
}

// ScriptActions answers GET /nodes/{id}/actions (overview R20).
type ScriptActions struct {
	Actions []ScriptAction `json:"actions"`
	Stopped bool           `json:"stopped,omitempty"`
}

type boundScript struct {
	binding, script, anchor, version, principal uuid.UUID
	depth                                       int
	decl                                        *scriptdecl.Declaration
	source, path, sha                           string
	owner                                       *uuid.UUID
	groups                                      map[string]*uuid.UUID // pinned at approval (nil: by name, legacy)
}

// boundScripts are the approved scripts bound to the node or a folder
// above it, nearest first.
func (s *Service) boundScripts(ctx context.Context, q querier, nodeID uuid.UUID, bindingID *uuid.UUID) ([]boundScript, error) {
	rows, err := q.Query(ctx, `SELECT sb.id, sb.script_id, sb.anchor_id, np.depth, v.id, v.declaration, v.source, sc.path, v.sha256, sc.principal_id, sc.owner_id, v.group_refs
		FROM node_paths np
		JOIN script_bindings sb ON sb.anchor_id = np.ancestor_id
		JOIN scripts sc ON sc.id = sb.script_id
		JOIN script_versions v ON v.id = sc.approved_version_id
		WHERE np.descendant_id = $1 AND sb.state = 'on' AND sc.revoked_at IS NULL AND v.state = 'approved'
		  AND (sb.version_id IS NULL OR sb.version_id = v.id) AND ($2::uuid IS NULL OR sb.id = $2)
		ORDER BY np.depth, sb.created_at LIMIT 50`, nodeID, bindingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []boundScript
	for rows.Next() {
		var b boundScript
		var decl, groups []byte
		if err := rows.Scan(&b.binding, &b.script, &b.anchor, &b.depth, &b.version, &decl, &b.source, &b.path, &b.sha, &b.principal, &b.owner, &groups); err != nil {
			return nil, err
		}
		b.groups = parseGroupRefs(groups)
		if b.decl, err = scriptdecl.Parse(declJSON(decl)); err != nil {
			s.Log.Error("stored script declaration no longer parses", "version", b.version, "err", err)
			continue
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// whereAt reports whether an action's where admits folder node of binding
// b. A where of "binding:<glob>" (coordinator E2) matches the names of the
// folders from the binding down to node, and only when the person (or, with
// no person, the binding's identity) can open each of them: whether an
// action shows must not depend on names hidden from whoever is shown it.
func (s *Service) whereAt(ctx context.Context, person *Actor, b *boundScript, where string, node uuid.UUID) (bool, error) {
	glob, ok := strings.CutPrefix(where, "binding:")
	if !ok {
		return whereAdmits(where, b.depth), nil
	}
	reader := Actor{}
	if person != nil {
		reader = *person
	} else {
		principal, err := s.UserByID(ctx, b.principal)
		if err != nil {
			return false, err
		}
		reader = Actor{User: principal, Channel: "script"}
	}
	ids, rel, err := s.pathBelow(ctx, b.anchor, node)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	seen, err := s.readableIDs(ctx, s.DB, reader, ids)
	if err != nil || len(seen) != len(ids) {
		return false, err
	}
	return scriptdecl.MatchGlob(glob, rel), nil
}

// pathBelow: the folders from below anchor down to node, top first, with
// their names (none when node is the anchor or not under it).
func (s *Service) pathBelow(ctx context.Context, anchor, node uuid.UUID) ([]uuid.UUID, []string, error) {
	rows, err := s.DB.Query(ctx, `SELECT np.ancestor_id, n.name FROM node_paths np JOIN nodes n ON n.id = np.ancestor_id
		JOIN node_paths a ON a.descendant_id = np.ancestor_id AND a.ancestor_id = $2 AND a.depth > 0
		WHERE np.descendant_id = $1 ORDER BY np.depth DESC`, node, anchor)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	var names []string
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, nil, err
		}
		ids, names = append(ids, id), append(names, name)
	}
	return ids, names, rows.Err()
}

func whereAdmits(where string, depth int) bool {
	switch where {
	case "anchor":
		return depth == 0
	case "children":
		return depth == 1
	case "subtree":
		return depth >= 0
	}
	return false
}

// gate is a person as an action's rule sees them, twice: on the folder
// where they clicked and on the folder the script is bound to. A folder
// alternative of the rule must admit them on both (a role on a subfolder
// is not a role on the bound folder), and the same alternative on both
// (Rule.AdmitsBoth, fourth review L).
type gate struct {
	here, bound scriptdecl.Person
	pinned      map[string]*uuid.UUID // the version's groups, pinned at approval (nil: by name)
}

// admits: a rule's group names are the groups pinned at approval (item 5),
// compared by id; a name pinned to no group admits nobody.
func (g gate) admits(r scriptdecl.Rule) bool {
	if g.pinned != nil && len(r.Groups) > 0 {
		ids := make([]string, 0, len(r.Groups))
		for _, name := range r.Groups {
			if id := g.pinned[name]; id != nil {
				ids = append(ids, id.String())
			}
		}
		r.Groups = ids
	}
	return r.AdmitsBoth(g.here, g.bound)
}

func (s *Service) gateFor(ctx context.Context, a Actor, n *Node, b boundScript) (gate, error) {
	anchor := b.anchor
	// A rule names a group by name only (G1; review 2, low: never by id,
	// which an author could copy from anywhere and an approver can't
	// read). Approval pins each name to a group (item 5): the person's
	// groups' ids; before that, their names as the rule keeps them
	// (lower-case), read now.
	col := `lower(g.name)`
	if b.groups != nil {
		col = `g.id::text`
	}
	rows, err := s.DB.Query(ctx, `SELECT `+col+` FROM group_members m JOIN groups g ON g.id = m.group_id WHERE m.user_id = $1`, a.User.ID)
	if err != nil {
		return gate{}, err
	}
	groups, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return gate{}, err
	}
	person := func(n *Node) scriptdecl.Person {
		p := scriptdecl.Person{ID: a.User.ID.String(), Admin: scriptAdminPower(a), Groups: groups, Can: map[string]bool{}}
		if n != nil {
			p.Rank = n.rank
			p.Can = map[string]bool{"read": n.Can.Read, "upload": n.Can.Upload, "write": n.Can.Write, "manage": n.Can.Manage}
		}
		return p
	}
	g := gate{here: person(n), pinned: b.groups}
	if anchor == n.ID {
		g.bound = g.here
		return g, nil
	}
	an, err := s.loadNode(ctx, s.DB, a, anchor, false)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return gate{}, err
	}
	g.bound = person(an) // nil: no role at all on the bound folder
	return g, nil
}

// tokenCovers: a token limited to a folder may start an action only when
// the script's bound folder is inside that folder (the action may touch
// anything under the bound folder).
func (s *Service) tokenCovers(ctx context.Context, a Actor, anchor uuid.UUID) (bool, error) {
	root := scopeRoot(a)
	if root == nil {
		return true, nil
	}
	var ok bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`, *root, anchor).Scan(&ok)
	return ok, err
}

// scriptCaller: only a signed-in person (or a person's token that can
// write) starts or sees scripts; never a share link or a script.
func (s *Service) scriptCaller(ctx context.Context, a Actor) error {
	if a.User == nil || a.LinkID != nil {
		return ErrNotFound
	}
	if a.Scope != nil && a.Scope.ReadOnly {
		return errf(ErrForbidden, "a read-only token can't run scripts")
	}
	if a.User.IsService() {
		if ok, err := s.isScriptPrincipal(ctx, s.DB, a.User.ID); err != nil || ok {
			return errors.Join(err, errf(ErrForbidden, "a script can't start a script"))
		}
	}
	return nil
}

// NodeActions lists the script actions the caller may see on a folder.
func (s *Service) NodeActions(ctx context.Context, a Actor, nodeID uuid.UUID) (*ScriptActions, error) {
	if err := s.scriptsOn(); err != nil {
		return nil, err
	}
	out := &ScriptActions{Actions: []ScriptAction{}}
	if err := s.scriptCaller(ctx, a); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return out, nil
	}
	n, err := s.loadNode(ctx, s.DB, a, nodeID, false)
	if err != nil {
		return nil, err
	}
	st, err := s.scriptsState(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	if st.Stopped {
		out.Stopped = true
		return out, nil
	}
	bound, err := s.boundScripts(ctx, s.DB, nodeID, nil)
	if err != nil || len(bound) == 0 {
		return out, err
	}
	for _, b := range bound {
		p, err := s.gateFor(ctx, a, n, b)
		if err != nil {
			return nil, err
		}
		covers, err := s.tokenCovers(ctx, a, b.anchor)
		if err != nil {
			return nil, err
		}
		grants, err := s.scriptGrants(ctx, s.DB, b.version)
		if err != nil {
			return nil, err
		}
		rights := []ScriptRight{}
		for _, r := range grants {
			rights = append(rights, scriptRight(r))
		}
		ref, err := s.scriptRefOf(ctx, &b)
		if err != nil {
			return nil, err
		}
		for _, name := range sortedNames(b.decl.Actions) {
			act := b.decl.Actions[name]
			if !p.admits(act.Who.See) {
				continue
			}
			if ok, err := s.whereAt(ctx, &a, &b, act.Where, nodeID); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
			form := act.Form
			if form == nil {
				form = []scriptdecl.Field{}
			}
			out.Actions = append(out.Actions, ScriptAction{BindingID: b.binding, ScriptID: b.script, AnchorID: b.anchor, Title: b.decl.Title,
				Action: name, Label: act.Label, Icon: act.Icon, Placement: act.Placement, Confirm: act.Confirm, Form: form,
				CanRun: covers && p.admits(act.Who.Run), Rights: rights, Steps: act.Steps, Preview: previewOf(grants), Script: ref})
		}
	}
	return out, nil
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// ScriptRun is one run's record (overview §4.8).
type ScriptRun struct {
	ID         uuid.UUID               `json:"id"`
	ScriptID   uuid.UUID               `json:"script_id"`
	VersionID  uuid.UUID               `json:"version_id"`
	BindingID  *uuid.UUID              `json:"binding_id"`
	Trigger    string                  `json:"trigger"`
	DryRun     bool                    `json:"dry_run"`
	Entry      string                  `json:"entry"`
	FolderID   *uuid.UUID              `json:"folder_id"`
	Key        string                  `json:"key"`
	Caller     *UserRef                `json:"caller"`
	RequestID  *string                 `json:"request_id,omitempty"`
	State      string                  `json:"state"`
	Input      json.RawMessage         `json:"input"`
	Result     json.RawMessage         `json:"result"`
	Error      *scriptexec.ScriptError `json:"error"`
	Log        []scriptexec.LogLine    `json:"log"`
	LogDropped int                     `json:"log_dropped"`
	Calls      []scriptexec.Call       `json:"calls"`
	Writes     []ScriptWrite           `json:"writes"`
	Counts     map[string]int          `json:"counts"`
	PeakRSSKiB *int                    `json:"peak_rss_kib"`
	DurationMS *int                    `json:"duration_ms"`
	QueuedAt   time.Time               `json:"queued_at"`
	StartedAt  *time.Time              `json:"started_at"`
	FinishedAt *time.Time              `json:"finished_at"`
	// Redacted: this is the view of someone who is not an admin: no log,
	// calls or script error text (see forCaller).
	Redacted bool `json:"redacted,omitempty"`
	// Lineage: the run's place in its chain's tree, root first, itself
	// last (scripts_lineage.go): for admins only, never the caller.
	Lineage Lineage `json:"lineage,omitempty"`
	// ResultWithheld: the script read beyond what the person who clicked
	// may see (drive.read_beyond_caller), so its result is for admins only.
	ResultWithheld bool `json:"result_withheld,omitempty"`
	// Revealed: folders the run made and showed the person who started it
	// (drive.reveal); for them and admins only, withheld run or not.
	Revealed []RevealedItem `json:"revealed"`
	// Plan: a preview's planned changes (spec S-19); PlanWithheld: the
	// script reads beyond the person, so only admins see it.
	Plan         json.RawMessage `json:"plan"`
	PlanWithheld bool            `json:"plan_withheld,omitempty"`
	// ChainID, ParentRunID: the chain of runs it counts against, and the
	// run that called it (admins).
	ChainID     *uuid.UUID `json:"chain_id,omitempty"`
	ParentRunID *uuid.UUID `json:"parent_run_id,omitempty"`
	private     bool
}

// ScriptWrite is one writing host call, recorded on the run as it
// happens (scriptHost.recordWrite).
type ScriptWrite struct {
	Seq    int    `json:"seq"`
	Method string `json:"method"`
	Target string `json:"target,omitempty"`
	// Targets: every item a call names when it names several (tags.add's
	// list), at most maxWriteTargets; Dest: where a move puts it (review
	// A, Low: the record kept only the first argument).
	Targets []string   `json:"targets,omitempty"`
	Dest    string     `json:"dest,omitempty"`
	Outcome string     `json:"outcome"`
	Node    *uuid.UUID `json:"node,omitempty"`
	// Created: the folders the call made, even if it then failed part way.
	Created []uuid.UUID `json:"created,omitempty"`
	At      time.Time   `json:"at"`
}

// RevealedItem is a folder a run made and asked to show the person who
// clicked (drive.reveal), which they could open when the run ended.
type RevealedItem struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	URI  string    `json:"uri"`
	// Kind: folder, file, database or link (spec S-24); a link carries
	// its URL.
	Kind string `json:"kind,omitempty"`
	URL  string `json:"url,omitempty"`
}

const scriptRunSelect = `SELECT r.id, r.script_id, r.version_id, r.binding_id, r.trigger, r.dry_run, r.entry, r.folder_id, r.key, r.caller_id, coalesce(u.name, ''),
	r.request_id, r.state, r.input, r.result, r.error, r.log, r.log_dropped, r.calls, r.writes, r.counts, r.peak_rss_kib, r.duration_ms, r.queued_at, r.started_at, r.finished_at,
	r.lease_until, r.result_private, r.revealed, r.plan, r.chain_id, r.parent_run_id
	FROM script_runs r LEFT JOIN users u ON u.id = r.caller_id `

func scanScriptRun(row pgx.Row) (*ScriptRun, error) {
	var r ScriptRun
	var callerID *uuid.UUID
	var callerName string
	var errJSON, logJSON, callsJSON, writesJSON, countsJSON, revealedJSON []byte
	var lease *time.Time
	if err := row.Scan(&r.ID, &r.ScriptID, &r.VersionID, &r.BindingID, &r.Trigger, &r.DryRun, &r.Entry, &r.FolderID, &r.Key, &callerID, &callerName,
		&r.RequestID, &r.State, &r.Input, &r.Result, &errJSON, &logJSON, &r.LogDropped, &callsJSON, &writesJSON, &countsJSON, &r.PeakRSSKiB, &r.DurationMS,
		&r.QueuedAt, &r.StartedAt, &r.FinishedAt, &lease, &r.private, &revealedJSON, &r.Plan, &r.ChainID, &r.ParentRunID); err != nil {
		return nil, err
	}
	if callerID != nil {
		r.Caller = &UserRef{ID: *callerID, Name: callerName}
	}
	if len(errJSON) > 0 {
		r.Error = &scriptexec.ScriptError{}
		_ = json.Unmarshal(errJSON, r.Error)
	}
	_ = json.Unmarshal(logJSON, &r.Log)
	_ = json.Unmarshal(callsJSON, &r.Calls)
	r.Writes = []ScriptWrite{}
	_ = json.Unmarshal(writesJSON, &r.Writes)
	_ = json.Unmarshal(countsJSON, &r.Counts)
	r.Revealed = []RevealedItem{}
	_ = json.Unmarshal(revealedJSON, &r.Revealed)
	if r.State == "running" && lease != nil && time.Now().After(*lease) {
		// Its replica stopped before recording the outcome.
		r.State, r.Error = "failed", &scriptexec.ScriptError{Code: "lost", Message: "the run's server stopped before it finished"}
	}
	return &r, nil
}

// runFailure is what someone who is not an admin reads of a failed run:
// a code from this short list and a fixed sentence, never the script's
// own message or trace (they may name what the script's identity reads).
var runFailure = map[string]string{
	scriptexec.CodeTimeout: "the action ran out of time",
	scriptexec.CodeMemory:  "the action needed more memory than it is allowed",
	scriptexec.CodeQuota:   "the action did more than one run is allowed to",
	scriptexec.CodeStopped: "the action was stopped",
	"lost":                 "the action's server stopped before it finished",
	"failed":               "the action failed; an admin can see why",
	"chain_limit":          "the action set off more work than one action may",
}

// refusalDelivered marks, in a run's error, a declared refusal the person
// who ran it is told even when the run is withheld (coordinator S1). Only
// the drive sets it: declaredRefusal drops it from whatever a worker sent.
const refusalDelivered = "delivered"

// declaredRefusal turns a run.refuse ending (std.fail's error with the
// field "refusal") into the action's declared refusal: its name, its
// declared message and field, nothing the script chose but which one. It
// is marked delivered unless the run reads beyond the person (or is
// tainted): then which refusal it chose could carry what it read, and the
// person gets the generic failure. A name the action doesn't declare is a
// plain failure.
func declaredRefusal(e *scriptexec.ScriptError, d *scriptdecl.Declaration, entry string, readBeyond bool) *scriptexec.ScriptError {
	if e == nil || e.Code != scriptexec.CodeFail {
		return e
	}
	delete(e.Fields, refusalDelivered)
	name, ok := e.Fields["refusal"].(string)
	if !ok {
		return e
	}
	var ref scriptdecl.Refusal
	found := false
	if d != nil {
		if act, ok := d.Actions[entry]; ok {
			ref, found = act.Refusals[name]
		}
	}
	if !found {
		return &scriptexec.ScriptError{Code: scriptexec.CodeFail, Message: "run.refuse: no refusal named “" + name + "” is declared for this action",
			Fields: map[string]any{"code": "refused"}}
	}
	out := &scriptexec.ScriptError{Code: scriptexec.CodeFail, Message: ref.Message, Fields: map[string]any{"code": "refused", "refusal": name}}
	if ref.Field != "" {
		out.Fields["field:"+ref.Field] = ref.Message
	}
	if !readBeyond {
		out.Fields[refusalDelivered] = "yes"
	}
	return out
}

// forCaller is the run as the reader may see it (second review H-a). Only
// two people read a run (GetScriptRun, R2):
//
//   - An admin: all of it.
//   - The person who started it: its state and times, a generic failure
//     code, and, unless the run is withheld (the script holds a
//     beyond-caller right), its result, its input and std.fail's message
//     (the script's words for them). These were made for this person: the
//     script's reads followed what they may see.
//
// Anyone else gets the starter's view less the result, input and reveals
// (never reached through GetScriptRun; kept as a floor).
//
// A withheld run reads to non-admins as only "succeeded" or "failed"
// (code "failed") (review 2 M-c): how it ended could carry what it read.
// Its duration and times are left out too, but that protects nothing: the
// request is synchronous, so the person who clicked can time it (third
// review L).
func forCaller(a Actor, r *ScriptRun) *ScriptRun {
	if scriptAdminPower(a) {
		r.ResultWithheld = r.private
		return r
	}
	starter := a.User != nil && r.Caller != nil && r.Caller.ID == a.User.ID
	c := *r
	c.Redacted = true
	c.Log, c.LogDropped, c.Calls, c.Counts, c.PeakRSSKiB = []scriptexec.LogLine{}, 0, []scriptexec.Call{}, map[string]int{}, nil
	c.Writes = []ScriptWrite{}
	c.ChainID, c.ParentRunID = nil, nil
	if len(r.Plan) > 0 {
		var p struct {
			Withheld bool `json:"withheld"`
		}
		if json.Unmarshal(r.Plan, &p) != nil || p.Withheld || !starter {
			c.Plan, c.PlanWithheld = nil, true
		}
	}
	if r.private || !starter {
		c.Result, c.Input, c.ResultWithheld = nil, nil, true
	}
	if !starter {
		c.Revealed = []RevealedItem{}
	}
	if r.private {
		// No duration, nor the start and end it is computed from (not a
		// protection: the caller can time the request; see above).
		c.DurationMS, c.StartedAt, c.FinishedAt = nil, nil, nil
		if c.State != "succeeded" && c.State != "queued" && c.State != "running" {
			c.State = "failed"
		}
	}
	if e := r.Error; e != nil {
		code := e.Code
		// A declared refusal marked delivered reaches its starter even
		// from a withheld run (S1): its words were fixed at approval.
		delivered := code == scriptexec.CodeFail && e.Fields[refusalDelivered] == "yes"
		if _, ok := runFailure[code]; (r.private && !delivered) || (!ok && (code != scriptexec.CodeFail || !starter)) {
			code = "failed"
		}
		ce := &scriptexec.ScriptError{Code: code, Message: runFailure[code]}
		if code == scriptexec.CodeFail {
			ce.Message, ce.Fields = e.Message, map[string]any{}
			for k, v := range e.Fields {
				if k != refusalDelivered {
					ce.Fields[k] = v
				}
			}
		}
		c.Error = ce
	}
	return &c
}

// GetScriptRun is a run, for the person who started it or an admin, each
// with forCaller's view of it. To anyone else, a manager of the folder or
// the script's owner included, a run's id is like a missing one
// (docs/scripts.md, R2: fifth review H2): every field of a run (state,
// code, times, counts) can depend on what the person who ran it can see.
func (s *Service) GetScriptRun(ctx context.Context, a Actor, id uuid.UUID) (*ScriptRun, error) {
	if err := s.scriptsOn(); err != nil {
		return nil, err
	}
	if a.User == nil || a.LinkID != nil {
		return nil, ErrNotFound
	}
	r, err := scanScriptRun(s.DB.QueryRow(ctx, scriptRunSelect+`WHERE r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	admin, starter := scriptAdminPower(a), r.Caller != nil && r.Caller.ID == a.User.ID
	// A token rooted at a folder reads only runs in it (as any item).
	if starter && !admin && scopeRoot(a) != nil {
		var inside bool
		if r.FolderID == nil || s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_paths WHERE ancestor_id = $1 AND descendant_id = $2)`,
			*scopeRoot(a), *r.FolderID).Scan(&inside) != nil || !inside {
			return nil, ErrNotFound
		}
	}
	if admin || starter {
		out := forCaller(a, r)
		if admin {
			var b []byte
			if s.DB.QueryRow(ctx, `SELECT lineage FROM script_runs WHERE id = $1`, id).Scan(&b) == nil {
				out.Lineage = parseLineage(b)
			}
		}
		if r.Caller != nil && r.Caller.ID == a.User.ID {
			s.revealedLinkURLs(ctx, a, out)
		}
		return out, nil
	}
	return nil, ErrNotFound
}

// revealableLink: a link a run made, as its person may be shown it: only
// if they could make that same link themselves now (CreateLink's checks,
// rehearsed as them: the share right, the link mode, a sealed folder…). A
// run that made it beyond them (write-beyond) reveals nothing of it.
func (s *Service) revealableLink(ctx context.Context, person Actor, id uuid.UUID) (RevealedItem, bool) {
	ls, err := s.queryLinks(ctx, `l.id = $1 AND l.revoked_at IS NULL`, id)
	if err != nil || len(ls) != 1 {
		return RevealedItem{}, false
	}
	l := ls[0]
	if s.rehearseCreateLink(ctx, person, l.NodeID, LinkIn{Mode: l.Mode, ExpiresAt: l.ExpiresAt, MaxUses: l.MaxUses}) != nil {
		return RevealedItem{}, false
	}
	return RevealedItem{ID: l.ID, Name: l.NodeName, URI: s.nodeURI(l.NodeID), Kind: "link"}, true
}

// revealedLinkURLs adds each revealed link's address, for the person who
// ran the action only (GetScriptRun), resolved as they read the run: only
// while they could make that same link themselves now (the check
// revealableLink made when the run ended, made again: external review
// 2026-11, finding A; a starter who has since lost the share right is
// shown the link, not its address). The address is never stored on the
// run, in its result, log, error, events or writes (scripts_redact.go).
func (s *Service) revealedLinkURLs(ctx context.Context, viewer Actor, r *ScriptRun) {
	for i, it := range r.Revealed {
		if it.Kind != "link" {
			continue
		}
		ls, err := s.queryLinks(ctx, `l.id = $1 AND l.revoked_at IS NULL`, it.ID)
		if err != nil || len(ls) != 1 {
			continue
		}
		l := ls[0]
		if s.rehearseCreateLink(ctx, viewer, l.NodeID, LinkIn{Mode: l.Mode, ExpiresAt: l.ExpiresAt, MaxUses: l.MaxUses}) != nil {
			continue
		}
		r.Revealed[i].URL = l.URL
	}
}

// ScriptRuns lists a script's latest runs (admins).
func (s *Service) ScriptRuns(ctx context.Context, a Actor, scriptID uuid.UUID) ([]*ScriptRun, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, scriptRunSelect+`WHERE r.script_id = $1 ORDER BY r.queued_at DESC LIMIT 50`, scriptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScriptRun{}
	for rows.Next() {
		r, err := scanScriptRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, forCaller(a, r))
	}
	return out, rows.Err()
}

// ScriptRunIn starts a run: the action's form values, and an optional
// request_id that makes a retried click the same run.
type ScriptRunIn struct {
	Input     json.RawMessage `json:"input"`
	RequestID string          `json:"request_id"`
	// Preview: plan the writes, make none (spec S-19).
	Preview bool `json:"preview"`
}

// RunScriptAction runs one action of a bound script on a folder, now, as
// the script's identity, for the caller. The run is recorded whatever its
// outcome; a refusal before it starts (gate, inputs, stop switch) is an
// error and no run.
func (s *Service) RunScriptAction(ctx context.Context, a Actor, nodeID, bindingID uuid.UUID, action string, in ScriptRunIn) (*ScriptRun, error) {
	if err := s.scriptsOn(); err != nil {
		return nil, err
	}
	if err := s.scriptCaller(ctx, a); err != nil {
		return nil, err
	}
	// The per-person limiter, whichever way the request came (review B:
	// MCP skipped the HTTP one), before anything is read or started.
	if a.User != nil && !s.Scripts.allowRun(a.User.ID) {
		return nil, errf(ErrRateLimited, "too many action runs in a minute; wait a moment and try again")
	}
	in.RequestID = strings.TrimSpace(in.RequestID)
	if len(in.RequestID) > 100 {
		return nil, errf(ErrInvalid, "request_id is at most 100 characters")
	}
	n, err := s.loadNode(ctx, s.DB, a, nodeID, false)
	if err != nil {
		return nil, err
	}
	if in.Preview {
		in.RequestID = "" // a preview never replays or blocks the real run
	}
	if in.RequestID != "" {
		var prior uuid.UUID
		err := s.DB.QueryRow(ctx, `SELECT id FROM script_runs WHERE caller_id = $1 AND request_id = $2`, a.User.ID, in.RequestID).Scan(&prior)
		if err == nil {
			return s.GetScriptRun(ctx, a, prior)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	st, err := s.scriptsState(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	if st.Stopped {
		return nil, errf(ErrForbidden, "an admin has stopped all scripts")
	}
	bound, err := s.boundScripts(ctx, s.DB, nodeID, &bindingID)
	if err != nil {
		return nil, err
	}
	if len(bound) == 0 {
		return nil, ErrNotFound
	}
	b := bound[0]
	act, ok := b.decl.Actions[action]
	if !ok {
		return nil, ErrNotFound
	}
	if ok, err := s.whereAt(ctx, &a, &b, act.Where, n.ID); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrNotFound
	}
	// The gate, on the folder clicked (which the caller can read: it
	// loaded) and on the bound folder.
	p, err := s.gateFor(ctx, a, n, b)
	if err != nil {
		return nil, err
	}
	if !p.admits(act.Who.See) && !p.admits(act.Who.Run) {
		return nil, ErrNotFound
	}
	if !p.admits(act.Who.Run) {
		return nil, errf(ErrForbidden, "you may not run this action")
	}
	if ok, err := s.tokenCovers(ctx, a, b.anchor); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(ErrForbidden, "this token is limited to a folder, and this action reaches beyond it")
	}
	// The whole input, every step, again (scripts_inputs.go, F3): whatever
	// the per-step check said, the run trusts nothing the browser checked.
	input, probs, err := s.actionInput(ctx, &a, &b, act, in.Input, -1)
	if err != nil {
		return nil, err
	}
	if len(probs) > 0 {
		return nil, errInput(probs)
	}
	return s.runScript(ctx, RunSpec{Trigger: "click", Person: &a, Bound: &b, Entry: action, EntryKind: scriptexec.EntryAction,
		Input: input, Folder: n, Preview: in.Preview, RequestID: in.RequestID, Slot: SlotWait})
}

// runStarted is the one event a click run leaves (fourth review M): on
// the folder clicked (so readers of the bound folder who can't open that
// folder never see it), when the run starts, the same for every run
// whatever it finds or how it ends, routine (not in the default activity,
// never to webhooks or the live stream). It says that an action ran there
// and who ran it (the actor), never how it ended or how long it took: the
// run's id and the event's time are both its start. How it ended is on
// the run record, for the person who ran it and admins.
func runStarted(run, node, script, version, binding uuid.UUID, action, trigger string) EventIn {
	return EventIn{Type: "script.run_started", Routine: true, NodeID: &node,
		Data: map[string]any{"run": run, "script_id": script, "version": version, "action": action, "binding_id": binding, "trigger": trigger}}
}

func nonNilSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
