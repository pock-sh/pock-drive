package core

// The binder check (docs/scripts-v2-spec.md S-05, S-06; the coordinator's
// reading of the owner's remark that whoever grants a script a power must
// hold it themselves): binding a script needs the binder to be able to do,
// on the bound folder, what each granted right lets the script do there. A
// right the binder holds only through an admin override counts only when
// asked for explicitly (use_override), and is recorded. Approving a new
// version pauses the bindings where the approver fails the check for the
// rights that grow (needs_rebind); an admin who passes it resumes them.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// canNeeds: for each Can the binder may need, its rank (for the override
// test) and the words of the refusal.
var canNeeds = map[string]struct {
	rank  int
	can   func(Can) bool
	words string
}{
	"read":   {RankViewer, func(c Can) bool { return c.Read }, "you can't see this folder"},
	"upload": {RankContributor, func(c Can) bool { return c.Upload }, "you can't add items to this folder"},
	"write":  {RankEditor, func(c Can) bool { return c.Write }, "you can't change items in this folder"},
	"delete": {RankEditor, func(c Can) bool { return c.Delete }, "you can't move items to the trash in this folder"},
	"share":  {RankManager, func(c Can) bool { return c.Share }, "you can't share items in this folder"},
}

const overrideOnly = "only through your admin override"

// binderActionNeed checks one actions.call target for the binder on the
// folder (spec S-05: the target script is bound at or above the folder,
// and its action's run rule admits the binder there). Workstream F3 sets
// it; until then calling other scripts' actions can't be granted.
var binderActionNeed = func(ctx context.Context, s *Service, q querier, a Actor, n *Node, target string) (reason string, missing bool) {
	return "calling other scripts' actions is not built yet", false
}

// binderProblems is what a (the binder) could not grant of rights on the
// folder n, loaded as a. override reports that some right passed only
// through an admin override, which counts only with useOverride.
func (s *Service) binderProblems(ctx context.Context, q querier, a Actor, n *Node, rights []scriptdecl.Right, useOverride bool) (problems []BinderProblem, override bool, err error) {
	var rules []TagRule
	problems = []BinderProblem{}
	for _, r := range rights {
		reason, missing := "", false
		for _, need := range scriptdecl.BinderNeeds(r.Name, r.Only) {
			if reason != "" {
				break
			}
			switch need.Kind {
			case "can":
				c, ok := canNeeds[need.Value]
				switch {
				case !ok:
					reason = "unknown need " + need.Value
				case !c.can(n.Can):
					reason = c.words
				case n.overrideFor(c.rank):
					if useOverride {
						override = true
					} else {
						reason = overrideOnly
					}
				}
			case "databases":
				if s.dbOn() != nil {
					reason = "databases are not enabled on this drive"
				}
			case "capability":
				caps := a.User.Capabilities
				if need.Value == "public_links" && !caps.PublicLinks || need.Value == "upload_links" && !caps.UploadLinks {
					reason = "you can't create " + strings.TrimSuffix(need.Value, "_links") + " links"
				}
			case "tag":
				if rules == nil {
					if rules, err = loadTagRules(ctx, q); err != nil {
						return nil, false, err
					}
				}
				if need.Value != "" {
					if !mayWriteTag(rules, a, need.Value) {
						reason = "you can't write tags starting with " + need.Value
					}
					continue
				}
				for _, rule := range rules {
					if !mayWriteTag(rules, a, rule.Prefix) {
						reason = "you can't write tags starting with " + rule.Prefix + "; narrow the right to the prefixes you may write"
						break
					}
				}
			case "action":
				reason, missing = binderActionNeed(ctx, s, q, a, n, need.Value)
			default:
				reason = "unknown right " + r.Name
			}
		}
		if reason == "" && r.Name == "db.run" {
			// Each operation it names, on each database it matches now
			// (external review 2026-11, finding B).
			var over bool
			if reason, over, err = s.binderDBProblems(ctx, q, a, n, r, useOverride); err != nil {
				return nil, false, err
			}
			override = override || over
		}
		if reason != "" {
			problems = append(problems, BinderProblem{Right: r.Name, Scope: r.Scope, Reason: reason, targetMissing: missing})
		}
	}
	return problems, override, nil
}

// rightsCovering: the rights whose scope reaches the item at rel below the
// bound folder, or anything in it ("binding", or a glob that matches rel or
// a path below it). node: scopes name fixed items and are left out.
func rightsCovering(grants []scriptdecl.Right, rel []string) []scriptdecl.Right {
	var out []scriptdecl.Right
	for _, g := range grants {
		switch {
		case g.Scope == "binding":
			out = append(out, g)
		case strings.HasPrefix(g.Scope, "binding:") && scriptdecl.CouldMatchUnder(strings.TrimPrefix(g.Scope, "binding:"), rel):
			out = append(out, g)
		}
	}
	return out
}

// recordReach (review 2, High 2 part 1) records the restricted folders
// below the binding's folder that its runs may cross: a restricted folder
// stops the bound folder's grant, so a run crosses one only if the binding
// recorded it here, when it was made or resumed by a (the binder): it is in
// the approved scope of one of the rights (rightsCovering), and a passes
// the binder check there for those rights (an admin override counts only
// with useOverride). It replaces what was recorded before, and reports
// whether a crossing needed the override. Restricted folders made,
// restricted or moved in later are not crossed until the binding is
// resumed.
func (s *Service) recordReach(ctx context.Context, tx pgx.Tx, a Actor, bindingID, anchor, version uuid.UUID, useOverride bool) (bool, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM script_binding_reach WHERE binding_id = $1`, bindingID); err != nil {
		return false, err
	}
	grants, err := s.scriptGrants(ctx, tx, version)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(ctx, `SELECT n.id, (SELECT array_agg(x.name ORDER BY p.depth DESC) FROM node_paths p JOIN nodes x ON x.id = p.ancestor_id
			JOIN node_paths u ON u.descendant_id = p.ancestor_id AND u.ancestor_id = $1 AND u.depth > 0
			WHERE p.descendant_id = n.id)
		FROM node_paths np JOIN nodes n ON n.id = np.descendant_id
		WHERE np.ancestor_id = $1 AND np.depth > 0 AND n.restricted AND n.trashed_at IS NULL`, anchor)
	if err != nil {
		return false, err
	}
	type cand struct {
		id  uuid.UUID
		rel []string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.rel); err != nil {
			rows.Close()
			return false, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	override := false
	for _, c := range cands {
		covering := rightsCovering(grants, c.rel)
		if len(covering) == 0 {
			continue
		}
		n, err := s.loadNode(ctx, tx, a, c.id, false)
		if errors.Is(err, ErrNotFound) {
			continue // the binder can't see it: never crossed
		}
		if err != nil {
			return false, err
		}
		problems, ov, err := s.binderProblems(ctx, tx, a, n, covering, useOverride)
		if err != nil {
			return false, err
		}
		if len(problems) > 0 {
			continue
		}
		override = override || ov
		if _, err := tx.Exec(ctx, `INSERT INTO script_binding_reach (binding_id, node_id) VALUES ($1, $2)`, bindingID, c.id); err != nil {
			return false, err
		}
	}
	return override, nil
}

// errBinder is the refusal of a bind or resume that fails the check: 403
// with problems [{right, scope, reason}].
func errBinder(problems []BinderProblem) error {
	var parts []string
	for _, p := range problems {
		parts = append(parts, p.Right+" ("+p.Scope+"): "+p.Reason)
	}
	return &Error{Code: ErrForbidden, Msg: "you can't grant this script's rights on this folder: " + strings.Join(parts, "; "),
		Extra: map[string]any{"problems": problems}}
}

// pauseForRebind pauses the script's bindings where a (the approver) fails
// the binder check for the rights that grow (spec S-06).
func (s *Service) pauseForRebind(ctx context.Context, tx pgx.Tx, a Actor, scriptID uuid.UUID, grows []scriptdecl.Right) ([]PausedBinding, error) {
	paused := []PausedBinding{}
	if len(grows) == 0 {
		return paused, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, anchor_id FROM script_bindings WHERE script_id = $1 AND state = 'on' ORDER BY created_at FOR UPDATE`, scriptID)
	if err != nil {
		return nil, err
	}
	type bnd struct{ id, anchor uuid.UUID }
	var bs []bnd
	for rows.Next() {
		var b bnd
		if err := rows.Scan(&b.id, &b.anchor); err != nil {
			rows.Close()
			return nil, err
		}
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, b := range bs {
		var problems []BinderProblem
		n, err := s.loadNode(ctx, tx, a, b.anchor, false)
		switch {
		case errors.Is(err, ErrNotFound):
			problems = []BinderProblem{{Right: grows[0].Name, Scope: grows[0].Scope, Reason: "you can't see this folder"}}
		case err != nil:
			return nil, err
		default:
			// An approval never uses the override: a binding it would
			// need is paused, and resumed by an explicit request.
			if problems, _, err = s.binderProblems(ctx, tx, a, n, grows, false); err != nil {
				return nil, err
			}
		}
		if len(problems) == 0 {
			continue
		}
		if err := s.setBindingState(ctx, tx, a, b.id, b.anchor, "paused", "needs_rebind", needsRebind(problems)); err != nil {
			return nil, err
		}
		paused = append(paused, PausedBinding{ID: b.id, AnchorID: b.anchor, Problems: problems})
	}
	return paused, nil
}

// binderStillHolds is the binder check again, at each run (review B): a
// binding acts with what its binder could grant it when they bound it, so
// once they can't (demoted, removed from the folder, turned off), the
// binding is paused (needs_rebind) and the run refused as a paused
// binding's would be, until the folder's manager binds it again.
func (s *Service) binderStillHolds(ctx context.Context, b *boundScript, grants []scriptdecl.Right) error {
	if b.binding == uuid.Nil || len(grants) == 0 {
		return nil
	}
	var by *uuid.UUID
	var override bool
	// The admin who last confirmed it (bound it, or resumed it since:
	// external review 2026-11, finding B).
	if err := s.DB.QueryRow(ctx, `SELECT coalesce(confirmed_by, created_by), bound_with_override FROM script_bindings WHERE id = $1`, b.binding).Scan(&by, &override); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if by == nil {
		return nil
	}
	gone := []BinderProblem{{Right: grants[0].Name, Scope: grants[0].Scope, Reason: "the person who bound it can no longer"}}
	var problems []BinderProblem
	u, err := s.UserByID(ctx, *by)
	switch {
	case errors.Is(err, ErrNotFound):
		problems = gone
	case err != nil:
		return err
	case u.DisabledAt != nil:
		problems = gone
	default:
		binder := Actor{User: u, Channel: "system"}
		n, err := s.loadNode(ctx, s.DB, binder, b.anchor, false)
		switch {
		case errors.Is(err, ErrNotFound):
			problems = gone
		case err != nil:
			return err
		default:
			if problems, _, err = s.binderProblems(ctx, s.DB, binder, n, grants, override); err != nil {
				return err
			}
			// And at each restricted folder the binding crosses (recordReach),
			// for the rights that reach it.
			if len(problems) == 0 {
				if problems, err = s.binderStillCrosses(ctx, binder, b, grants, override); err != nil {
					return err
				}
			}
		}
	}
	problems = slices.DeleteFunc(problems, func(p BinderProblem) bool { return p.targetMissing })
	if len(problems) == 0 {
		return nil
	}
	if err := pgx.BeginFunc(context.WithoutCancel(ctx), s.DB, func(tx pgx.Tx) error {
		var on bool
		if err := tx.QueryRow(ctx, `SELECT state = 'on' FROM script_bindings WHERE id = $1 FOR UPDATE`, b.binding).Scan(&on); err != nil || !on {
			return err
		}
		return s.setBindingState(ctx, tx, Actor{Channel: "system"}, b.binding, b.anchor, "paused", "needs_rebind", needsRebind(problems))
	}); err != nil {
		return err
	}
	return errf(ErrNotFound, "this action is paused until the folder's manager binds it again")
}

// binderStillCrosses is binderStillHolds at the restricted folders the
// binding crosses: the binder must still pass the binder check at each,
// for the rights whose scope reaches it.
func (s *Service) binderStillCrosses(ctx context.Context, binder Actor, b *boundScript, grants []scriptdecl.Right, override bool) ([]BinderProblem, error) {
	rows, err := s.DB.Query(ctx, `SELECT r.node_id, (SELECT array_agg(x.name ORDER BY p.depth DESC) FROM node_paths p JOIN nodes x ON x.id = p.ancestor_id
			JOIN node_paths u ON u.descendant_id = p.ancestor_id AND u.ancestor_id = $2 AND u.depth > 0
			WHERE p.descendant_id = r.node_id)
		FROM script_binding_reach r JOIN node_paths np ON np.descendant_id = r.node_id AND np.ancestor_id = $2 AND np.depth > 0
		WHERE r.binding_id = $1`, b.binding, b.anchor)
	if err != nil {
		return nil, err
	}
	type crossing struct {
		id  uuid.UUID
		rel []string
	}
	var cs []crossing
	for rows.Next() {
		var c crossing
		if err := rows.Scan(&c.id, &c.rel); err != nil {
			rows.Close()
			return nil, err
		}
		cs = append(cs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range cs {
		covering := rightsCovering(grants, c.rel)
		if len(covering) == 0 {
			continue // no right reaches it now: reach refuses it by scope
		}
		lost := []BinderProblem{{Right: covering[0].Name, Scope: covering[0].Scope,
			Reason: "the person who bound it can no longer reach " + strings.Join(c.rel, "/")}}
		n, err := s.loadNode(ctx, s.DB, binder, c.id, false)
		if errors.Is(err, ErrNotFound) {
			return lost, nil
		}
		if err != nil {
			return nil, err
		}
		problems, _, err := s.binderProblems(ctx, s.DB, binder, n, covering, override)
		if err != nil {
			return nil, err
		}
		if len(problems) > 0 {
			return lost, nil
		}
	}
	return nil, nil
}

// triggersAdded: why a binding waits after a version that adds hooks or
// schedules is approved.
var triggersAdded = BinderProblem{Right: "on/every", Scope: "binding",
	Reason: "this version runs on its own (hooks or schedules), without anyone clicking; bind it again to agree"}

// pauseAllForRebind pauses every binding of the script still on as
// needs_rebind, for problem.
func (s *Service) pauseAllForRebind(ctx context.Context, tx pgx.Tx, a Actor, scriptID uuid.UUID, problem BinderProblem) ([]PausedBinding, error) {
	rows, err := tx.Query(ctx, `SELECT id, anchor_id FROM script_bindings WHERE script_id = $1 AND state = 'on' ORDER BY created_at FOR UPDATE`, scriptID)
	if err != nil {
		return nil, err
	}
	var out []PausedBinding
	for rows.Next() {
		var b PausedBinding
		if err := rows.Scan(&b.ID, &b.AnchorID); err != nil {
			rows.Close()
			return nil, err
		}
		b.Problems = []BinderProblem{problem}
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, b := range out {
		if err := s.setBindingState(ctx, tx, a, b.ID, b.AnchorID, "paused", "needs_rebind", needsRebind(b.Problems)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func needsRebind(problems []BinderProblem) string {
	var names []string
	for _, p := range problems {
		names = append(names, p.Right+" "+p.Scope)
	}
	return "needs_rebind: " + strings.Join(names, ", ")
}

// setBindingState pauses or resumes a binding and says so on its folder.
func (s *Service) setBindingState(ctx context.Context, tx pgx.Tx, a Actor, id, anchor uuid.UUID, state, code, reason string) error {
	if _, err := tx.Exec(ctx, `UPDATE script_bindings SET state = $2, paused_reason_code = nullif($3, ''), state_reason = nullif($4, ''),
		state_by = $5, state_at = now() WHERE id = $1`, id, state, code, cutText(reason, 500), a.userID()); err != nil {
		return err
	}
	// The identity's grants follow: only bindings that are on hold one
	// (review 2, High 2), in this same transaction.
	var scriptID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT script_id FROM script_bindings WHERE id = $1`, id).Scan(&scriptID); err != nil {
		return err
	}
	if err := s.syncScriptGrants(ctx, tx, a, scriptID); err != nil {
		return err
	}
	typ := "script.binding_resumed"
	data := map[string]any{"binding_id": id}
	if state == "paused" {
		typ = "script.binding_paused"
		data["reason"] = code
	}
	return s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &anchor, Data: data})
}

// PauseScriptBinding pauses a binding (admins): its actions disappear, it
// gets no deliveries and fires no schedules.
func (s *Service) PauseScriptBinding(ctx context.Context, a Actor, id uuid.UUID, reason string) (*ScriptBinding, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var anchor uuid.UUID
		var state string
		err := tx.QueryRow(ctx, `SELECT anchor_id, state FROM script_bindings WHERE id = $1 FOR UPDATE`, id).Scan(&anchor, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || state == "paused" {
			return err
		}
		return s.setBindingState(ctx, tx, a, id, anchor, "paused", "admin", reason)
	})
	if err != nil {
		return nil, err
	}
	return s.oneBinding(ctx, id)
}

// ResumeScriptBinding resumes a paused binding: the admin resuming it must
// pass the binder check for every right the approved version holds there.
func (s *Service) ResumeScriptBinding(ctx context.Context, a Actor, id uuid.UUID, useOverride bool) (*ScriptBinding, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var anchor uuid.UUID
		var state string
		var approved *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT sb.anchor_id, sb.state, sc.approved_version_id FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id
			WHERE sb.id = $1 FOR UPDATE OF sb`, id).Scan(&anchor, &state, &approved)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if approved == nil {
			if state == "on" {
				return nil
			}
			return errf(ErrConflict, "this script has no approved version")
		}
		// Resuming a binding that is on confirms it again (external review
		// 2026-11, finding B): the binder check as this admin, now, and
		// they become the admin a run with no person is checked against.
		override, err := s.checkBinder(ctx, tx, a, anchor, *approved, useOverride)
		if err != nil {
			return err
		}
		// What it crosses is recorded again, as this admin can grant it now.
		crossOverride, err := s.recordReach(ctx, tx, a, id, anchor, *approved, useOverride)
		if err != nil {
			return err
		}
		override = override || crossOverride
		if state == "on" {
			// Confirmed by this admin, with the override only if they asked.
			_, err := tx.Exec(ctx, `UPDATE script_bindings SET confirmed_by = $2, bound_with_override = $3 WHERE id = $1`, id, a.userID(), override)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE script_bindings SET confirmed_by = $2 WHERE id = $1`, id, a.userID()); err != nil {
			return err
		}
		if override {
			if _, err := tx.Exec(ctx, `UPDATE script_bindings SET bound_with_override = true WHERE id = $1`, id); err != nil {
				return err
			}
		}
		return s.setBindingState(ctx, tx, a, id, anchor, "on", "", "")
	})
	if err != nil {
		return nil, err
	}
	return s.oneBinding(ctx, id)
}

// checkBinder runs the binder check for a version's grants on a folder.
func (s *Service) checkBinder(ctx context.Context, q querier, a Actor, anchor, version uuid.UUID, useOverride bool) (bool, error) {
	n, err := s.loadNode(ctx, q, a, anchor, false)
	if err != nil {
		return false, err
	}
	grants, err := s.scriptGrants(ctx, q, version)
	if err != nil {
		return false, err
	}
	problems, override, err := s.binderProblems(ctx, q, a, n, grants, useOverride)
	if err != nil {
		return false, err
	}
	if len(problems) > 0 {
		return false, errBinder(problems)
	}
	return override, nil
}

func (s *Service) oneBinding(ctx context.Context, id uuid.UUID) (*ScriptBinding, error) {
	bs, err := s.scriptBindings(ctx, `WHERE sb.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(bs) == 0 {
		return nil, ErrNotFound
	}
	return &bs[0], nil
}

// BindingListing is one row of GET /admin/script-bindings (spec §6.2).
type BindingListing struct {
	ID                uuid.UUID     `json:"id"`
	Script            BindingScript `json:"script"`
	Folder            BindingFolder `json:"folder"`
	State             string        `json:"state"`
	StateReason       *string       `json:"state_reason"`
	BoundWithOverride bool          `json:"bound_with_override"`
	CreatedBy         *uuid.UUID    `json:"created_by"`
	CreatedAt         time.Time     `json:"created_at"`
	Actions           []string      `json:"actions"`
	Hooks             []string      `json:"hooks"`
	Schedules         []string      `json:"schedules"`
	// Databases and DatabasesNote: what its db.run rights change now, and
	// the sentence for them (review 2, Medium 5).
	Databases     []MatchedDatabase `json:"databases,omitempty"`
	DatabasesNote string            `json:"databases_note,omitempty"`
}

type BindingScript struct {
	ID     uuid.UUID `json:"id"`
	Title  string    `json:"title"`
	Source string    `json:"source"`
	Path   string    `json:"path"`
}

type BindingFolder struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	URI  string    `json:"uri"`
}

// BindingFilter narrows the listing (?script=&folder=&state=).
type BindingFilter struct {
	Script, Folder *uuid.UUID
	State          string
}

// ListScriptBindings lists bindings (admins), paused ones first, with the
// entry points of the version each runs.
func (s *Service) ListScriptBindings(ctx context.Context, a Actor, f BindingFilter) ([]BindingListing, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	if f.State != "" && f.State != "on" && f.State != "paused" {
		return nil, errf(ErrInvalid, "state is on or paused")
	}
	keys := func(k string) string {
		return `coalesce((SELECT array_agg(x ORDER BY x) FROM jsonb_object_keys(coalesce(v.declaration->'` + k + `', '{}'::jsonb)) x), '{}')`
	}
	rows, err := s.DB.Query(ctx, `SELECT sb.id, sc.id, coalesce(v.declaration->>'title', ''), sc.source, sc.path, n.id, n.name,
		sb.state, sb.state_reason, sb.bound_with_override, sb.created_by, sb.created_at, `+keys("actions")+`, `+keys("on")+`, `+keys("every")+`, v.id
		FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id JOIN nodes n ON n.id = sb.anchor_id
		LEFT JOIN script_versions v ON v.id = coalesce(sb.version_id, sc.approved_version_id)
		WHERE ($1::uuid IS NULL OR sb.script_id = $1) AND ($2::uuid IS NULL OR sb.anchor_id = $2) AND ($3 = '' OR sb.state = $3)
		ORDER BY sb.state DESC, sb.created_at DESC LIMIT 500`, f.Script, f.Folder, f.State)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BindingListing{}
	var versions []*uuid.UUID
	for rows.Next() {
		var b BindingListing
		var v *uuid.UUID
		if err := rows.Scan(&b.ID, &b.Script.ID, &b.Script.Title, &b.Script.Source, &b.Script.Path, &b.Folder.ID, &b.Folder.Name,
			&b.State, &b.StateReason, &b.BoundWithOverride, &b.CreatedBy, &b.CreatedAt, &b.Actions, &b.Hooks, &b.Schedules, &v); err != nil {
			return nil, err
		}
		b.Folder.URI = s.nodeURI(b.Folder.ID)
		out = append(out, b)
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	grants := map[uuid.UUID][]scriptdecl.Right{}
	for i := range out {
		b := &out[i]
		if versions[i] == nil {
			continue
		}
		g, ok := grants[*versions[i]]
		if !ok {
			if g, err = s.scriptGrants(ctx, s.DB, *versions[i]); err != nil {
				return nil, err
			}
			grants[*versions[i]] = g
		}
		var more int
		if b.Databases, more, err = s.dbRunMatches(ctx, b.ID, b.Folder.ID, b.Folder.Name, g); err != nil {
			return nil, err
		}
		b.DatabasesNote = dbRunNote(g, len(b.Databases), more)
	}
	return out, nil
}

// scriptIdentityCaps sets what the script's identity may do beyond its
// grants: share links, when a granted links.create right allows them.
func scriptIdentityCaps(ctx context.Context, tx pgx.Tx, principal uuid.UUID, grants []scriptdecl.Right) error {
	public, upload := false, false
	for _, r := range grants {
		if r.Name != "links.create" {
			continue
		}
		rt, _ := scriptapi.RightByName(r.Name)
		public = public || rt.Allows(r.Only, "view") || rt.Allows(r.Only, "download")
		upload = upload || rt.Allows(r.Only, "upload")
	}
	_, err := tx.Exec(ctx, `UPDATE users SET capabilities = coalesce(capabilities, '{}'::jsonb) ||
		jsonb_build_object('public_links', $2::boolean, 'upload_links', $3::boolean) WHERE id = $1`, principal, public, upload)
	return err
}
