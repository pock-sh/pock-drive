package core

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Review 2, High 1 (b): what approvers see of actions.call targets that
// read beyond the person. At run time an untainted caller learns nothing
// from such a target (scripts_ops_f3.go, withheldCallAnswer); approval
// still names them, and a target that gains the right sends its callers
// back to their folders' managers.

// CallsBeyondTrust: one per actions.call target whose approved version
// reads beyond the person running it.
const CallsBeyondTrust = "It calls %s, which can read items the person running it cannot see; this script can write where other people will see it: " +
	"approving it means trusting both scripts' authors with everything that one can read."

// callTargetsReadingBeyond lists the targets of decl's actions.call rights
// (a script of source source) whose script's approved version holds
// drive.read_beyond_caller.
func (s *Service) callTargetsReadingBeyond(ctx context.Context, q querier, decl *scriptdecl.Declaration, source string) ([]string, error) {
	var out []string
	for _, r := range decl.Rights {
		if r.Name != "actions.call" {
			continue
		}
		for _, target := range r.Only {
			src, path, _, ok := splitTarget(target, source)
			if !ok {
				continue
			}
			var approved *uuid.UUID
			if err := q.QueryRow(ctx, `SELECT approved_version_id FROM scripts WHERE source = $1 AND path = $2`, src, path).Scan(&approved); err != nil || approved == nil {
				continue
			}
			grants, err := s.scriptGrants(ctx, q, *approved)
			if err != nil {
				return nil, err
			}
			if runTainted(grants, false) && !slices.Contains(out, target) {
				out = append(out, target)
			}
		}
	}
	return out, nil
}

// rateCallsBeyond raises a version's risk to high and adds the trust line
// for each target that reads beyond the person.
func (s *Service) rateCallsBeyond(ctx context.Context, d *ScriptVersionDetail, source string) error {
	targets, err := s.callTargetsReadingBeyond(ctx, s.DB, d.Declaration, source)
	if err != nil || len(targets) == 0 {
		return err
	}
	reason := fmt.Sprintf("calls %s, which reads beyond the person running it", quotedList(targets))
	if d.Risk.Level != "high" {
		d.Risk.Level, d.Risk.Reason = "high", reason
	} else {
		d.Risk.Reason = reason + "; " + d.Risk.Reason
	}
	d.Trust += " " + fmt.Sprintf(CallsBeyondTrust, quotedList(targets))
	return nil
}

func quotedList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "“" + n + "”"
	}
	switch len(q) {
	case 1:
		return q[0]
	default:
		out := q[0]
		for _, x := range q[1 : len(q)-1] {
			out += ", " + x
		}
		return out + " and " + q[len(q)-1]
	}
}

// callersOf: scripts other than scriptID whose approved version may call
// one of its actions (an actions.call right naming it).
func (s *Service) callersOf(ctx context.Context, q querier, scriptID uuid.UUID) ([]uuid.UUID, error) {
	var source, path string
	if err := q.QueryRow(ctx, `SELECT source, path FROM scripts WHERE id = $1`, scriptID).Scan(&source, &path); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT sc.id, sc.source, g.only_values FROM script_grants g JOIN scripts sc ON sc.approved_version_id = g.version_id
		WHERE g.right_name = 'actions.call' AND sc.id <> $1`, scriptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		var src string
		var only []string
		if err := rows.Scan(&id, &src, &only); err != nil {
			return nil, err
		}
		for _, target := range only {
			if ts, tp, _, ok := splitTarget(target, src); ok && ts == source && tp == path && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out, rows.Err()
}

// callsBeyondAdded: a target that gains drive.read_beyond_caller sends
// every binding of its callers back to their folders' managers.
func callsBeyondAdded(path string) BinderProblem {
	return BinderProblem{Right: "actions.call", Scope: "binding",
		Reason: "it calls " + path + ", which can now read items the person running it cannot see; bind it again to agree"}
}
