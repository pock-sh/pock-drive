package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// Registered operations (docs/databases.md, "Registered operations"): a
// named, ordered group of registered statements with declared params, run
// only as a whole in one transaction. Statements marked internal run only
// as an operation's steps. An operation names who may call it: a minimum
// role and, optionally, only certain people, service accounts or groups.
// The drive knows nothing of what they mean; a project's rules live in the
// SQL and in which operations exist.

type DBOpStep struct {
	Statement string `json:"statement"`
	// Each: the step runs once per object in this array param (a set-based
	// write); the object's fields are the statement's params, falling back
	// to the operation's own.
	Each string `json:"each,omitempty"`
}

type DBPrincipal struct {
	Type string    `json:"type"` // user (a person or a service account) | group
	ID   uuid.UUID `json:"id"`
}

type DBOperationIn struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Params      []string      `json:"params"`
	Steps       []DBOpStep    `json:"steps"`
	MinRole     string        `json:"min_role"` // editor (default) | manager
	Principals  []DBPrincipal `json:"principals"`
}

type DBOperation struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Params      []string      `json:"params"`
	Steps       []DBOpStep    `json:"steps"`
	MinRole     string        `json:"min_role"`
	Principals  []DBPrincipal `json:"principals"`
	// MayCall: the caller may call it (describe only; the server checks
	// regardless).
	MayCall   bool      `json:"may_call"`
	UpdatedBy *UserRef  `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// validateOperations checks a set of operations against the statements
// registered with them.
func validateOperations(in []DBOperationIn, sts []DBStatement, maxSteps int) ([]DBOperation, error) {
	if len(in) > 200 {
		return nil, errf(ErrInvalid, "at most 200 operations per database")
	}
	byName := map[string]DBStatement{}
	for _, st := range sts {
		byName[st.Name] = st
	}
	seen := map[string]bool{}
	out := make([]DBOperation, 0, len(in))
	for _, op := range in {
		if !statementName.MatchString(op.Name) {
			return nil, errf(ErrInvalid, fmt.Sprintf("operation name %q: letters, digits, _ . - (up to 64, starting with a letter)", op.Name))
		}
		if seen[op.Name] {
			return nil, errf(ErrInvalid, fmt.Sprintf("operation %q is listed twice", op.Name))
		}
		if _, clash := byName[op.Name]; clash {
			return nil, errf(ErrInvalid, fmt.Sprintf("%q names both a statement and an operation", op.Name))
		}
		seen[op.Name] = true
		bad := func(msg string) error { return errf(ErrInvalid, fmt.Sprintf("operation %q: %s", op.Name, msg)) }
		if len(op.Description) > 2000 {
			return nil, bad("the description is too long")
		}
		if len(op.Steps) == 0 || len(op.Steps) > maxSteps {
			return nil, bad(fmt.Sprintf("needs 1 to %d steps", maxSteps))
		}
		role := op.MinRole
		if role == "" {
			role = "editor"
		}
		if role != "editor" && role != "manager" {
			return nil, bad("min_role is editor or manager")
		}
		params := slices.Clone(op.Params)
		if params == nil {
			params = []string{}
		}
		for i, p := range params {
			if !paramName.MatchString(p) || slices.Index(params, p) != i {
				return nil, bad(fmt.Sprintf("param %q: a name, listed once", p))
			}
		}
		eachParams := map[string]bool{}
		for _, step := range op.Steps {
			if step.Each != "" {
				eachParams[step.Each] = true
			}
		}
		for i, step := range op.Steps {
			st, ok := byName[step.Statement]
			if !ok {
				return nil, bad(fmt.Sprintf("step %d: no statement %q in this set", i+1, step.Statement))
			}
			if step.Each != "" && !slices.Contains(params, step.Each) {
				return nil, bad(fmt.Sprintf("step %d: each names %q, not one of its params", i+1, step.Each))
			}
			// An array param is the objects an each step runs over, never a
			// statement's value: not its own step's (each item's fields
			// are), nor another step's (it would bind the whole array).
			for _, p := range st.Params {
				if eachParams[p] {
					return nil, bad(fmt.Sprintf("step %d (%s) takes :%s, which is an array param (each): a statement takes a field of its objects, not the array", i+1, st.Name, p))
				}
			}
			for _, p := range st.Params {
				// An each step's statement may take its params from the
				// array's objects; any other must be the operation's.
				if step.Each == "" && !slices.Contains(params, p) {
					return nil, bad(fmt.Sprintf("step %d (%s) takes :%s, which the operation doesn't declare", i+1, st.Name, p))
				}
			}
		}
		principals := op.Principals
		if principals == nil {
			principals = []DBPrincipal{}
		}
		for _, p := range principals {
			if (p.Type != "user" && p.Type != "group") || p.ID == uuid.Nil {
				return nil, bad(`principals are {"type": "user" or "group", "id": …}`)
			}
		}
		out = append(out, DBOperation{Name: op.Name, Description: op.Description, Params: params, Steps: op.Steps, MinRole: role, Principals: principals})
	}
	return out, nil
}

func (s *Service) dbRegisteredOps(ctx context.Context, q querier, nodeID uuid.UUID) ([]DBOperation, error) {
	rows, err := q.Query(ctx, `SELECT o.name, o.description, o.params, o.steps, o.min_role, o.principals, o.updated_by, u.name, o.updated_at
		FROM database_registered_operations o LEFT JOIN users u ON u.id = o.updated_by WHERE o.node_id = $1 ORDER BY o.name`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DBOperation{}
	for rows.Next() {
		var op DBOperation
		var steps, principals []byte
		var by *uuid.UUID
		var byName *string
		if err := rows.Scan(&op.Name, &op.Description, &op.Params, &steps, &op.MinRole, &principals, &by, &byName, &op.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(steps, &op.Steps); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(principals, &op.Principals); err != nil {
			return nil, err
		}
		if by != nil && byName != nil {
			op.UpdatedBy = &UserRef{ID: *by, Name: *byName}
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *Service) storeOperations(ctx context.Context, tx pgx.Tx, a Actor, nodeID uuid.UUID, ops []DBOperation) error {
	if _, err := tx.Exec(ctx, `DELETE FROM database_registered_operations WHERE node_id = $1`, nodeID); err != nil {
		return err
	}
	for _, op := range ops {
		steps, _ := json.Marshal(op.Steps)
		principals, _ := json.Marshal(op.Principals)
		if _, err := tx.Exec(ctx, `INSERT INTO database_registered_operations (node_id, name, description, params, steps, min_role, principals, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, nodeID, op.Name, op.Description, op.Params, steps, op.MinRole, principals, a.userID()); err != nil {
			return err
		}
	}
	return nil
}

// dbMayCall reports whether a may call op on n.
func (s *Service) dbMayCall(ctx context.Context, a Actor, n *Node, op DBOperation) error {
	if a.DBOps != "" && slices.Contains(strings.Split(a.DBOps, "\n"), op.Name) {
		return nil // a script's approved db.run right names it (Actor.DBOps)
	}
	manage := dbManageRight(a, n.Can)
	if op.MinRole == "manager" && !manage {
		return errf(ErrForbidden, fmt.Sprintf("operation %q needs the manage right", op.Name))
	}
	if len(op.Principals) == 0 || manage {
		return nil
	}
	uid := a.userID()
	if uid != nil {
		var groups []uuid.UUID
		for _, p := range op.Principals {
			if p.Type == "user" && p.ID == *uid {
				return nil
			}
			if p.Type == "group" {
				groups = append(groups, p.ID)
			}
		}
		if len(groups) > 0 {
			var in bool
			if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM group_members WHERE user_id = $1 AND group_id = ANY($2))`, *uid, groups).Scan(&in); err != nil {
				return err
			}
			if in {
				return nil
			}
		}
	}
	return errf(ErrForbidden, fmt.Sprintf("operation %q is only for the people it names", op.Name))
}

var paramName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// ---- planning a transaction ----

// dbCall is one decoded call of a transaction: a statement (with params,
// or a set of param objects) or an operation.
type dbCall struct {
	statement, operation string
	params               map[string]any
	sets                 []map[string]any // a statement over param sets
	raw                  map[string]json.RawMessage
}

// decodeCalls decodes a transaction's calls without the registry: what the
// request hash and a replay need. It enforces the size limits.
func (s *Service) decodeCalls(in []DBCallIn) ([]dbCall, []any, error) {
	l := s.Databases.Limits
	calls := make([]dbCall, 0, len(in))
	hashed := []any{}
	size := 0
	for i, c := range in {
		where := func(msg string) error {
			return &Error{Code: ErrInvalid, Msg: fmt.Sprintf("statement %d: %s", i+1, msg), Extra: map[string]any{"statement_index": i}}
		}
		if (c.Name == "") == (c.Operation == "") {
			return nil, nil, where("give a statement name or an operation, not both")
		}
		size += len(c.Params)
		for _, p := range c.ParamSets {
			size += len(p)
		}
		if size > l.MaxParamsBytes {
			return nil, nil, errf(ErrInvalid, fmt.Sprintf("params are over %d bytes in all", l.MaxParamsBytes))
		}
		call := dbCall{statement: c.Name, operation: c.Operation}
		switch {
		case c.Operation != "":
			if c.ParamSets != nil {
				return nil, nil, where("param_sets is for a statement; an operation takes array params")
			}
			raw := map[string]json.RawMessage{}
			if t := bytes.TrimSpace(c.Params); len(t) > 0 && string(t) != "null" {
				if err := json.Unmarshal(t, &raw); err != nil {
					return nil, nil, where("params must be an object of name → value")
				}
			}
			call.raw = raw
			canon := map[string]any{}
			for k, v := range raw {
				var x any
				dec := json.NewDecoder(bytes.NewReader(v))
				dec.UseNumber()
				if err := dec.Decode(&x); err != nil {
					return nil, nil, where(fmt.Sprintf("param %q: %v", k, err))
				}
				canon[k] = x
			}
			hashed = append(hashed, []any{"operation", c.Operation, canon})
		case c.ParamSets != nil:
			if len(bytes.TrimSpace(c.Params)) > 0 && string(bytes.TrimSpace(c.Params)) != "null" {
				return nil, nil, where("give params or param_sets, not both")
			}
			sets := []any{}
			for j, raw := range c.ParamSets {
				p, err := decodeParams(raw)
				if err != nil {
					return nil, nil, where(fmt.Sprintf("param set %d: %v", j+1, err))
				}
				call.sets = append(call.sets, p)
				sets = append(sets, canonical(p))
			}
			hashed = append(hashed, []any{"sets", c.Name, sets})
		default:
			p, err := decodeParams(c.Params)
			if err != nil {
				return nil, nil, err
			}
			call.params = p
			hashed = append(hashed, []any{c.Name, canonical(p)})
		}
		calls = append(calls, call)
	}
	return calls, hashed, nil
}

// dbPlan is a transaction's calls expanded into worker steps.
type dbPlan struct {
	steps      []sqlexec.Step
	sqls       []string // each distinct statement's SQL once (Step.Stmt)
	stepNames  []string // the statement each step runs
	group      []int    // the call each step belongs to
	opStep     []int    // the operation step it is (-1: a statement call)
	stepsOf    []int    // per call: its operation's steps (0: a statement call)
	callNames  []string // per call: the statement, or the operation
	statements []string // for the log: each statement named (per call, an operation's steps) once, with a count (dbLogNames)
	operations []string // the operations called, each once with a count
	runs       int      // statement executions in all (the bulk budget)
	// jobBytes bounds the job's encoded size (sqlexec.Job.Bytes), counted
	// by arithmetic before each call is expanded.
	jobBytes int64
}

// planCalls checks calls against the registry and a's grants, and expands
// operations and param sets into steps. What a call expands to (statement
// executions, and the bytes of every execution's params, an each step's
// fallback to the operation's own params included) is counted before it is
// built: a request that would expand past MaxBulk executions or
// sqlexec.MaxJobBytes is refused without allocating its expansion.
func (s *Service) planCalls(ctx context.Context, a Actor, n *Node, calls []dbCall, sts []DBStatement, ops []DBOperation) (*dbPlan, error) {
	l := s.Databases.Limits
	byName := map[string]DBStatement{}
	for _, st := range sts {
		byName[st.Name] = st
	}
	opByName := map[string]DBOperation{}
	for _, op := range ops {
		opByName[op.Name] = op
	}
	p := &dbPlan{}
	stmtOf := map[string]int{}
	// reserve counts n executions of bytes in all against the limits.
	reserve := func(i int, name string, n int, bytes int64) error {
		if p.runs+n > l.MaxBulk {
			return &Error{Code: ErrInvalid, Msg: fmt.Sprintf("statement %d (%s): a transaction runs at most %d statements in all (param sets and operation steps counted); this one would run %d",
				i+1, name, l.MaxBulk, p.runs+n), Extra: map[string]any{"statement_index": i, "statement": name}}
		}
		if p.jobBytes+bytes > sqlexec.MaxJobBytes-sqlexec.JobBase {
			return &Error{Code: ErrInvalid, Msg: fmt.Sprintf("statement %d (%s): the transaction expands to over %d bytes of params (every execution's own copy: a large param an each step falls back to is copied into each of its executions); send fewer sets or smaller params",
				i+1, name, sqlexec.MaxJobBytes), Extra: map[string]any{"statement_index": i, "statement": name}}
		}
		p.runs += n
		p.jobBytes += bytes
		return nil
	}
	// stepBytes: one execution of st, its params' sizes found by get.
	stepBytes := func(st DBStatement, get func(string) (any, bool)) int64 {
		b := sqlexec.StepBytes(0, st.Name)
		for _, k := range st.Params {
			if v, ok := get(k); ok {
				b += sqlexec.ParamBytes(k, v)
			}
		}
		if _, ok := stmtOf[st.Name]; !ok {
			b += sqlexec.TextBytes(st.SQL) // sent once
		}
		return b
	}
	add := func(call, opStep int, st DBStatement, params map[string]any) {
		idx, ok := stmtOf[st.Name]
		if !ok {
			p.sqls = append(p.sqls, st.SQL)
			idx = len(p.sqls)
			stmtOf[st.Name] = idx
		}
		p.steps = append(p.steps, sqlexec.Step{Stmt: idx, Params: sqlexec.Values(params)})
		p.stepNames = append(p.stepNames, st.Name)
		p.group = append(p.group, call)
		p.opStep = append(p.opStep, opStep)
	}
	for i, c := range calls {
		// fail locates a refusal: the call, and the step it would have been.
		fail := func(err error, name string, step int) error {
			var e *Error
			if errors.As(err, &e) {
				e.Msg = fmt.Sprintf("statement %d (%s): %s", i+1, name, e.Msg)
				e.Extra = map[string]any{"statement_index": i, "statement": name}
				if step >= 0 {
					e.Extra["step_index"] = step
				}
			}
			return err
		}
		if c.operation != "" {
			op, ok := opByName[c.operation]
			if !ok {
				return nil, &Error{Code: ErrInvalid, Msg: fmt.Sprintf("statement %d: no registered operation %q", i+1, c.operation), Extra: map[string]any{"statement_index": i}}
			}
			if err := s.dbMayCall(ctx, a, n, op); err != nil {
				return nil, err
			}
			// The whole operation's expansion, counted before any of it is
			// built: its executions first, each array's items counted
			// without decoding them (opRuns), so a call past MaxBulk is
			// refused before its sets are decoded or their bytes counted.
			counted, err := dbOpRuns(op, c.raw)
			if err != nil {
				return nil, fail(err, op.Name, -1)
			}
			if err := reserve(i, op.Name, counted, 0); err != nil {
				return nil, err
			}
			params, sets, err := opParams(op, c.raw)
			if err != nil {
				return nil, fail(err, op.Name, -1)
			}
			size, runs := sqlexec.TextBytes(op.Name)+10, 0
			for _, step := range op.Steps {
				st := byName[step.Statement]
				if step.Each == "" {
					runs++
					size += stepBytes(st, func(k string) (any, bool) { v, ok := params[k]; return v, ok })
					continue
				}
				for _, set := range sets[step.Each] {
					if runs++; runs%1024 == 0 && ctx.Err() != nil {
						return nil, ctx.Err()
					}
					size += stepBytes(st, func(k string) (any, bool) {
						if v, ok := set[k]; ok {
							return v, true
						}
						v, ok := params[k]
						return v, ok
					})
				}
			}
			// The executions it decoded to replace the count before
			// decoding, and are held to MaxBulk themselves: a count that
			// disagreed with the decoding cannot carry a call past it.
			p.runs -= counted
			if err := reserve(i, op.Name, runs, size); err != nil {
				return nil, err
			}
			names := []string{}
			for si, step := range op.Steps {
				st := byName[step.Statement]
				names = append(names, st.Name)
				runs := []map[string]any{params}
				if step.Each != "" {
					runs = sets[step.Each]
				}
				for _, r := range runs {
					args := map[string]any{}
					for _, k := range st.Params {
						v, ok := r[k]
						if !ok && step.Each != "" {
							v, ok = params[k]
						}
						if !ok {
							return nil, fail(errf(ErrInvalid, fmt.Sprintf("step %d (%s): missing param %q", si+1, st.Name, k)), op.Name, len(p.steps))
						}
						args[k] = v
					}
					add(i, si, st, args)
				}
			}
			p.callNames = append(p.callNames, op.Name)
			p.stepsOf = append(p.stepsOf, len(op.Steps))
			p.statements = append(p.statements, names...)
			p.operations = append(p.operations, op.Name)
			continue
		}
		st, ok := byName[c.statement]
		if !ok {
			return nil, &Error{Code: ErrInvalid, Msg: fmt.Sprintf("statement %d: no registered statement %q", i+1, c.statement), Extra: map[string]any{"statement_index": i}}
		}
		if st.Internal {
			return nil, &Error{Code: ErrForbidden, Msg: fmt.Sprintf("statement %d: %q is internal: it runs only inside a registered operation", i+1, st.Name),
				Extra: map[string]any{"statement_index": i, "statement": st.Name}}
		}
		sets := c.sets
		if c.sets == nil {
			sets = []map[string]any{c.params}
		}
		// Its executions first, then their bytes.
		if err := reserve(i, st.Name, len(sets), 0); err != nil {
			return nil, err
		}
		size := sqlexec.CallBytes(st.Name)
		for _, params := range sets {
			size += stepBytes(st, func(k string) (any, bool) { v, ok := params[k]; return v, ok })
		}
		if err := reserve(i, st.Name, 0, size); err != nil {
			return nil, err
		}
		for _, params := range sets {
			if err := checkParams(st.Params, params); err != nil {
				return nil, fail(err, c.statement, len(p.steps))
			}
			add(i, -1, st, params)
		}
		p.callNames = append(p.callNames, st.Name)
		p.stepsOf = append(p.stepsOf, 0)
		p.statements = append(p.statements, st.Name)
	}
	// The log keeps each distinct name once, with a count, and refuses an
	// entry over its caps here, before any worker runs (databases_lists.go).
	p.statements, p.operations = dbLogNames(p.statements), dbLogNames(p.operations)
	if err := dbLogCheck(p.statements, p.operations); err != nil {
		return nil, err
	}
	return p, nil
}

// dbOpRuns is opRuns; tests replace it to show the check after decoding
// holds on its own.
var dbOpRuns = opRuns

// opRuns is the statement executions an operation call runs: one per plain
// step, and one per item of its each param's array per each step. The
// items are counted, not decoded (an array of 80,000 empty objects fits in
// 256 KiB of params). A param missing or not an array counts 0 here and is
// refused by opParams; an array whose items cannot be counted is refused
// here, never counted low.
func opRuns(op DBOperation, raw map[string]json.RawMessage) (int, error) {
	items := map[string]int{}
	runs := 0
	for _, st := range op.Steps {
		if st.Each == "" {
			runs++
			continue
		}
		n, ok := items[st.Each]
		if !ok {
			var err error
			if n, err = dbArrayLen(raw[st.Each]); err != nil {
				return 0, errf(ErrInvalid, fmt.Sprintf("param %q is an array of objects: %v", st.Each, err))
			}
			items[st.Each] = n
		}
		runs += n
	}
	return runs, nil
}

// dbArrayLen counts a JSON array's items without decoding them (0: absent
// or not an array). It reads numbers as text, as decodeParams does, so an
// item the decoding accepts is never one it fails on; an item it cannot
// pass over, or anything after the array, is an error.
func dbArrayLen(raw json.RawMessage) (int, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if tok != json.Delim('[') {
		return 0, nil
	}
	n := 0
	for dec.More() {
		if err := dbSkip(dec); err != nil {
			return 0, err
		}
		n++
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return 0, fmt.Errorf("unterminated array: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return 0, errors.New("data after the array")
	}
	return n, nil
}

// opParams decodes an operation call's params: each declared param is
// required; an each-param is an array of objects. planCalls counts the
// arrays' items against MaxBulk (opRuns) before it is called.
func opParams(op DBOperation, raw map[string]json.RawMessage) (map[string]any, map[string][]map[string]any, error) {
	eachOf := map[string]bool{}
	for _, st := range op.Steps {
		if st.Each != "" {
			eachOf[st.Each] = true
		}
	}
	for k := range raw {
		if !slices.Contains(op.Params, k) {
			return nil, nil, errf(ErrInvalid, fmt.Sprintf("unknown param %q (the operation takes %s)", k, listOrNone(op.Params)))
		}
	}
	params := map[string]any{}
	sets := map[string][]map[string]any{}
	for _, k := range op.Params {
		v, ok := raw[k]
		if !ok {
			return nil, nil, errf(ErrInvalid, fmt.Sprintf("missing param %q", k))
		}
		if eachOf[k] {
			var items []json.RawMessage
			if err := json.Unmarshal(v, &items); err != nil {
				return nil, nil, errf(ErrInvalid, fmt.Sprintf("param %q is an array of objects", k))
			}
			for j, it := range items {
				m, err := decodeParams(it)
				if err != nil {
					return nil, nil, errf(ErrInvalid, fmt.Sprintf("param %q item %d: %v", k, j+1, err))
				}
				sets[k] = append(sets[k], m)
			}
			continue
		}
		m, err := decodeParams(json.RawMessage(`{"v":` + string(v) + `}`))
		if err != nil {
			return nil, nil, errf(ErrInvalid, fmt.Sprintf("param %q: %v", k, strings.TrimPrefix(err.Error(), `param "v": `)))
		}
		params[k] = m["v"]
	}
	return params, sets, nil
}
