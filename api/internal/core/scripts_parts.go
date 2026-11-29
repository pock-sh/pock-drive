package core

// The release switches (external review 2026-11, replacing the single
// clicks-only switch): a person's click is the base (DRIVE_SCRIPTS=1);
// hooks on events, schedules and direct calls between actions are each
// off unless switched on, each on its own. The pilot is clicks and hooks:
// one script sets off another only by an event (drive.events.emit, or a
// change the drive announces), never by calling it.
//
// Each part is enforced at three places, so the web app and MCP (which
// run through the same service) behave alike:
//
//   - approval: a version that declares a part that is off (hooks: `on`;
//     schedules: `every`; calls: a grant of actions.call) can't be
//     approved (422 naming the switch); approve the other rights only for
//     calls;
//   - execution: a run of a part that is off is refused at its start
//     (runScript: an event's run, a tick's run, a call's run), and
//     drive.actions.call fails in any run (a version approved while the
//     switch was on);
//   - the automation itself: the dispatcher queues nothing while hooks are
//     off, and no schedule fires while schedules are off.

import (
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// ScriptParts are the parts of scripting switched on past clicks.
type ScriptParts struct {
	Hooks     bool `json:"hooks"`     // DRIVE_SCRIPTS_HOOKS
	Schedules bool `json:"schedules"` // DRIVE_SCRIPTS_SCHEDULES
	Calls     bool `json:"calls"`     // DRIVE_SCRIPTS_CALLS
}

// partSwitch names each part's switch, for refusals and the admin screens.
var partSwitch = map[string]string{"hooks": "DRIVE_SCRIPTS_HOOKS", "schedules": "DRIVE_SCRIPTS_SCHEDULES", "calls": "DRIVE_SCRIPTS_CALLS"}

var errCallsOff = hostErr(scriptexec.CodeUnavailable, "calling another action is switched off on this drive (DRIVE_SCRIPTS_CALLS); set off the other script with an event instead")

// parts is what is switched on (nothing past clicks when scripts are off).
func (s *Service) parts() ScriptParts {
	if s.Scripts == nil {
		return ScriptParts{}
	}
	return s.Scripts.Parts
}

// ScriptPartsOn is what /config and the admin screens show.
func (s *Service) ScriptPartsOn() map[string]bool {
	p := s.parts()
	return map[string]bool{"clicks": s.Scripts != nil, "hooks": p.Hooks, "schedules": p.Schedules, "calls": p.Calls}
}

// hooksOn and schedulesOn: the part is switched on and automation can run
// (a slot left for people, scripts on).
func (s *Service) hooksOn() bool     { return s.AutomationOn() && s.parts().Hooks }
func (s *Service) schedulesOn() bool { return s.AutomationOn() && s.parts().Schedules }

func partOff(part string) error {
	return errf(ErrInvalid, part+" are switched off on this drive ("+partSwitch[part]+")")
}

// partsApproval refuses a version that declares a part that is off, and a
// grant of actions.call while calls are off.
func (s *Service) partsApproval(d *scriptdecl.Declaration, grant []scriptdecl.Right) error {
	if d == nil {
		return nil
	}
	p := s.parts()
	if len(d.On) > 0 && !p.Hooks {
		return errf(ErrInvalid, "this version has hooks (on), and hooks are switched off on this drive (DRIVE_SCRIPTS_HOOKS): it can't be approved")
	}
	if len(d.Every) > 0 && !p.Schedules {
		return errf(ErrInvalid, "this version has schedules (every), and schedules are switched off on this drive (DRIVE_SCRIPTS_SCHEDULES): it can't be approved")
	}
	if !p.Calls {
		for _, r := range grant {
			if r.Name == "actions.call" {
				return errf(ErrInvalid, "calls between actions are switched off on this drive (DRIVE_SCRIPTS_CALLS): actions.call can't be granted; approve the other rights only")
			}
		}
	}
	return nil
}

// partsRun refuses, at its start, a run of a part that is off.
func (s *Service) partsRun(spec RunSpec) error {
	p := s.parts()
	switch {
	case spec.EntryKind == scriptexec.EntryOn && !p.Hooks:
		return partOff("hooks")
	case spec.EntryKind == scriptexec.EntryEvery && !p.Schedules:
		return partOff("schedules")
	case spec.Trigger == "call" && !p.Calls:
		return partOff("calls")
	}
	return nil
}
