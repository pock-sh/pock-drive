package core

// Taint (reviews A and B; docs/scripts.md, "Taint"). A run is tainted when
// what it knows may include what the person running it can't see: its
// script holds drive.read_beyond_caller, or it has no person (a hook, a
// schedule, an action one of them called: its reads are the identity's
// own, review of #140, item 1), or its input came from a tainted run (an
// action called by one, a hook set off by one's event). One notion, one
// helper, applied wherever data can flow out of a run:
//
//   - its record is withheld (result_private): the person reads neither
//     its result nor its input; a run called by a tainted run is withheld
//     too, and a caller of a withheld run is (scripts_ops_f3.go);
//   - what it remembers (drive.store) is marked beyond, and only a tainted
//     run reads it back; an approval that drops the beyond-read right
//     clears it;
//   - the rights that carry data to places other people can see
//     (actions.call, events.emit, store, and every drive write) count as
//     writes for its risk and approval sentence (scriptdecl.CarriesOut).

import (
	"context"
	"slices"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// taintNow taints a running run from here on (review 2, High 1): its live
// flag (what it stores is marked beyond, it reads marked values back), the
// mark on the events it causes, and its record (withheld). It is done
// before the host call that learned something returns to the script, on
// every path, so an untainted run never holds data from a tainted one.
func (h *scriptHost) taintNow(ctx context.Context) error {
	h.mu.Lock()
	h.tainted = true
	if h.as.Cause != nil {
		h.as.Cause.Tainted = true
	}
	h.mu.Unlock()
	_, err := h.s.DB.Exec(context.WithoutCancel(ctx), `UPDATE script_runs SET result_private = true WHERE id = $1`, h.run)
	return err
}

// isTainted reads the live flag (taintNow may have set it mid-run).
func (h *scriptHost) isTainted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tainted
}

// runPrivate: the record of a run of a script with these grants is
// withheld from its person: it is tainted, or it writes beyond the person.
func runPrivate(grants []scriptdecl.Right, inherited bool) bool {
	return runTainted(grants, inherited) || slices.ContainsFunc(grants, func(r scriptdecl.Right) bool { return slices.Contains(scriptdecl.BeyondCaller, r.Name) })
}

// runTainted: a run of a script with these grants, called (inherited) or
// not by a tainted run.
func runTainted(grants []scriptdecl.Right, inherited bool) bool {
	return inherited || slices.ContainsFunc(grants, func(r scriptdecl.Right) bool { return r.Name == scriptdecl.ReadBeyondCaller })
}

// personless: a run with no person (a hook, a schedule, a call one of them
// made) reads everything its binding reaches, restricted folders the binder
// crossed included: it is tainted (review of #140, item 1).
func personless(spec RunSpec) bool { return spec.Person == nil }

// keepsBeyond: a version whose runs can still read what tainted runs
// stored: it holds the beyond-read right, or it runs on its own (its hooks
// and schedules have no person, and are tainted).
func keepsBeyond(d *scriptdecl.Declaration, grant []scriptdecl.Right) bool {
	return runTainted(grant, false) || d != nil && len(d.On)+len(d.Every) > 0
}
