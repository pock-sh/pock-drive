package core

// Wizards (docs/scripts-v2-spec.md S-20, §6.1; workstream F3): the
// per-step check a wizard makes before its next screen, and what the
// actions list says about each action's script and preview.

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// ScriptRef names an action's script for the people who see the action.
type ScriptRef struct {
	ID     uuid.UUID `json:"id"`
	Title  string    `json:"title"`
	Source string    `json:"source"`
	Path   string    `json:"path"`
}

func (s *Service) scriptRefOf(ctx context.Context, b *boundScript) (ScriptRef, error) {
	ref := ScriptRef{ID: b.script, Title: b.decl.Title, Path: b.path}
	err := s.DB.QueryRow(ctx, `SELECT source FROM scripts WHERE id = $1`, b.script).Scan(&ref.Source)
	return ref, err
}

// previewOf is whether a preview of the version's actions shows its plan to
// the person (spec S-19): "withheld" when it reads beyond them (only admins
// see the plan), "none" when it holds no right to change anything, else
// "available".
func previewOf(grants []scriptdecl.Right) string {
	switch {
	case slices.ContainsFunc(grants, func(r scriptdecl.Right) bool { return r.Name == scriptdecl.ReadBeyondCaller }):
		return "withheld"
	case !scriptdecl.HasWriteRight(grants):
		return "none"
	}
	return "available"
}

// ScriptValidateIn is a wizard's per-step check: the answers so far and the
// step just finished (nil: every step).
type ScriptValidateIn struct {
	Input json.RawMessage `json:"input"`
	Step  *int            `json:"step"`
}

// ScriptValidateOut answers it: ok when there are no problems, and the
// steps that apply to these answers.
type ScriptValidateOut struct {
	OK          bool                 `json:"ok"`
	Problems    []scriptdecl.Problem `json:"problems"`
	ActiveSteps []int                `json:"active_steps"`
}

// ValidateScriptAction runs an action's input checks up to a step, as a run
// would (the gate, the token's folder, the declaration's rules, the
// references as the caller), with no script code, no run record, no slot
// and no event. The run checks the whole input again.
func (s *Service) ValidateScriptAction(ctx context.Context, a Actor, nodeID, bindingID uuid.UUID, action string, in ScriptValidateIn) (*ScriptValidateOut, error) {
	if err := s.scriptsOn(); err != nil {
		return nil, err
	}
	if err := s.scriptCaller(ctx, a); err != nil {
		return nil, err
	}
	n, err := s.loadNode(ctx, s.DB, a, nodeID, false)
	if err != nil {
		return nil, err
	}
	b, act, err := s.gatedAction(ctx, a, n, bindingID, action)
	if err != nil {
		return nil, err
	}
	step := -1
	if in.Step != nil {
		step = *in.Step
		if step < 0 || step >= len(act.Wizard()) {
			return nil, errf(ErrInvalid, "step is the index of one of the action's steps")
		}
	}
	input, probs, err := s.actionInput(ctx, &a, b, act, in.Input, step)
	if err != nil {
		return nil, err
	}
	out := &ScriptValidateOut{OK: len(probs) == 0, Problems: probs, ActiveSteps: []int{}}
	if out.Problems == nil {
		out.Problems = []scriptdecl.Problem{}
	}
	if input != nil && input.Active != nil {
		out.ActiveSteps = input.Active
	}
	return out, nil
}

// gatedAction is an action of a binding that covers n and that a may run
// there, checked as RunScriptAction does: an action a may neither see nor
// run is missing; one they may see but not run is forbidden; so is one
// beyond a folder-limited token.
func (s *Service) gatedAction(ctx context.Context, a Actor, n *Node, bindingID uuid.UUID, action string) (*boundScript, scriptdecl.Action, error) {
	bound, err := s.boundScripts(ctx, s.DB, n.ID, &bindingID)
	if err != nil {
		return nil, scriptdecl.Action{}, err
	}
	if len(bound) == 0 {
		return nil, scriptdecl.Action{}, ErrNotFound
	}
	b := bound[0]
	act, ok := b.decl.Actions[action]
	if !ok {
		return nil, scriptdecl.Action{}, ErrNotFound
	}
	if ok, err := s.whereAt(ctx, &a, &b, act.Where, n.ID); err != nil {
		return nil, scriptdecl.Action{}, err
	} else if !ok {
		return nil, scriptdecl.Action{}, ErrNotFound
	}
	p, err := s.gateFor(ctx, a, n, b)
	if err != nil {
		return nil, scriptdecl.Action{}, err
	}
	if !p.admits(act.Who.See) && !p.admits(act.Who.Run) {
		return nil, scriptdecl.Action{}, ErrNotFound
	}
	if !p.admits(act.Who.Run) {
		return nil, scriptdecl.Action{}, errf(ErrForbidden, "you may not run this action")
	}
	if ok, err := s.tokenCovers(ctx, a, b.anchor); err != nil {
		return nil, scriptdecl.Action{}, err
	} else if !ok {
		return nil, scriptdecl.Action{}, errf(ErrForbidden, "this token is limited to a folder, and this action reaches beyond it")
	}
	return &b, act, nil
}
