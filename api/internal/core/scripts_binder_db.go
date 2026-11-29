package core

// The binder rule for db.run, operation by operation (external review
// 2026-11, finding B). A run with no person (a hook, a schedule) runs the
// operations its approved db.run right names as the script's identity,
// without the operation's own role or principal check a person's request
// gets (Actor.DBOps). What stands in for that check is the binder: whoever
// binds (or resumes) the script must be able to run each operation it
// names on each database it matches, with a power held only through the
// admin override counting only when they ask for it (use_override), as for
// every other right (spec S-05). And since the databases and operations
// change after binding, a personless run checks it again, as the admin who
// last confirmed the binding: an operation made stricter than that admin
// may run (or may run only through an override they did not ask for) is
// refused until an admin who can confirms the binding again (resume).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

// binderDBOp judges one operation on one database for the binder:
// "" if they may run it with their own access, overrideOnly if only through
// the admin override, else why not.
func (s *Service) binderDBOp(ctx context.Context, a Actor, db *Node, op DBOperation) string {
	plain := Actor{User: a.User, Channel: a.Channel}
	if s.dbMayCall(ctx, plain, db, op) != nil {
		return "you can't run it"
	}
	own := *db
	own.Can = db.OwnCan(a)
	if s.dbMayCall(ctx, plain, &own, op) != nil {
		return overrideOnly
	}
	return ""
}

// binderDBProblems is the binder check of one db.run right at a folder:
// each operation it names, on each database below n its scope matches now.
func (s *Service) binderDBProblems(ctx context.Context, q querier, a Actor, n *Node, r scriptdecl.Right, useOverride bool) (reason string, override bool, err error) {
	if s.dbOn() != nil || !scriptdecl.DBRunScope(r.Scope) {
		return "", false, nil
	}
	rows, err := q.Query(ctx, `SELECT d.node_id,
		(SELECT array_agg(x.name ORDER BY p2.depth DESC) FROM node_paths p2 JOIN nodes x ON x.id = p2.ancestor_id
			WHERE p2.descendant_id = d.node_id AND p2.depth < p.depth)
		FROM databases d JOIN nodes n ON n.id = d.node_id
		JOIN node_paths p ON p.descendant_id = d.node_id AND p.ancestor_id = $1 AND p.depth > 0
		WHERE n.trashed_at IS NULL ORDER BY d.node_id LIMIT 5000`, n.ID)
	if err != nil {
		return "", false, err
	}
	type match struct {
		id  uuid.UUID
		rel []string
	}
	var dbs []match
	for rows.Next() {
		var m match
		if err := rows.Scan(&m.id, &m.rel); err != nil {
			rows.Close()
			return "", false, err
		}
		if scriptdecl.MatchGlob(strings.TrimPrefix(r.Scope, "binding:"), m.rel) {
			dbs = append(dbs, m)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	for _, m := range dbs {
		db, err := s.loadNode(ctx, q, a, m.id, false)
		if errors.Is(err, ErrNotFound) {
			return fmt.Sprintf("you can't see the database %s", strings.Join(m.rel, "/")), false, nil
		}
		if err != nil {
			return "", false, err
		}
		ops, err := s.dbRegisteredOps(ctx, q, m.id)
		if err != nil {
			return "", false, err
		}
		for _, op := range ops {
			named := slices.Contains(r.Only, op.Name)
			if len(r.Only) > 0 && !named {
				continue
			}
			switch why := s.binderDBOp(ctx, a, db, op); {
			case why == "":
			case why == overrideOnly && useOverride:
				override = true
			default:
				return fmt.Sprintf("%s: the operation “%s” on %s", why, op.Name, strings.Join(m.rel, "/")), false, nil
			}
		}
	}
	return "", override, nil
}

// confirmerMayRunOp is the run-time half (finding B): in a run with no
// person, the operation is one the admin who last confirmed the binding
// (bound or resumed it) may run on that database now, with the override
// only if they asked for it then.
func (h *scriptHost) confirmerMayRunOp(ctx context.Context, dbID uuid.UUID, opName string) *scriptexec.HostError {
	if h.caller.User != nil || opName == "" {
		return nil // a person's run: the operation is checked as them (personMay)
	}
	refused := hostErr(scriptexec.CodeForbidden, "the operation “"+opName+"” changed since this script was bound, beyond what the admin who bound it confirmed; an admin confirms the binding again (resume) to let it run")
	var by *uuid.UUID
	var withOverride bool
	if err := h.s.DB.QueryRow(ctx, `SELECT coalesce(confirmed_by, created_by), bound_with_override FROM script_bindings WHERE id = $1`, h.binding).Scan(&by, &withOverride); err != nil {
		return h.fail(err)
	}
	if by == nil {
		return refused
	}
	u, err := h.s.UserByID(ctx, *by)
	if err != nil || u.DisabledAt != nil || !u.IsAdmin() {
		return refused
	}
	a := Actor{User: u, Channel: "script"}
	db, err := h.s.loadNode(ctx, h.s.DB, a, dbID, false)
	if err != nil {
		return refused
	}
	ops, err := h.s.dbRegisteredOps(ctx, h.s.DB, dbID)
	if err != nil {
		return h.fail(err)
	}
	k := slices.IndexFunc(ops, func(o DBOperation) bool { return o.Name == opName })
	if k < 0 {
		return nil // no such operation: the transaction refuses it as for anyone
	}
	switch why := h.s.binderDBOp(ctx, a, db, ops[k]); {
	case why == "", why == overrideOnly && withOverride:
		return nil
	}
	return refused
}
