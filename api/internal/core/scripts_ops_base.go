package core

// Workstream F0's host operations: the groundwork's calls under their
// scripting v2 names (docs/scripts-v2-spec.md S-01), with their previews.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.nodes.get", opNodesGet, nil)
	registerOp("drive.nodes.list", opNodesList, nil)
	registerOp("drive.nodes.find", opNodesFind, nil)
	registerOp("drive.folders.create", opFoldersCreate, planFolders(false, false))
	registerOp("drive.folders.ensure", opFoldersEnsure, planFolders(true, false))
	registerOp("drive.folders.ensure_path", opFoldersEnsurePath, planFolders(true, true))
	registerOp("drive.db.describe", opDBDescribe, nil)
	registerOp("drive.db.run", opDBRun, planDBRun)
	registerOp("run.reveal", opReveal, nil)
	registerOp("run.caller_can", opCallerCan, nil)
	registerStubs("F0")
}

// placeholderArg: argument i is a placeholder (ok), and its planned item
// (nil, with errOutside, when it isn't one of this preview's).
func (h *scriptHost) placeholderArg(a []json.RawMessage, i int) (*PlanItem, bool, *scriptexec.HostError) {
	var s string
	if i >= len(a) || json.Unmarshal(a[i], &s) != nil || !isPlaceholder(s) {
		return nil, false, nil
	}
	if !h.preview {
		return nil, true, hostErr(scriptexec.CodeInvalid, "a planned item exists only in a preview")
	}
	it := h.planned(s)
	if it == nil {
		return nil, true, errOutside
	}
	return it, true, nil
}

func opNodesGet(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	if it, ok, herr := e.H.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return []any{plannedNode(it)}, nil
	}
	return e.H.node(ctx, e.Args)
}

func opNodesList(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	if it, ok, herr := e.H.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		items := []any{}
		for _, c := range e.H.plannedChildren(*it.Result) {
			items = append(items, plannedNode(c))
		}
		return []any{map[string]any{"items": items, "next": nil}}, nil
	}
	return e.H.children(ctx, e.Args)
}

// opNodesFind walks the path; in a preview, through planned folders too.
func opNodesFind(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	it, isPlan, herr := h.placeholderArg(e.Args, 0)
	if herr != nil {
		return nil, herr
	}
	if !h.preview || h.plan == nil {
		return h.find(ctx, e.Args)
	}
	p, herr := argString(e.Args, 1, "path", 1000)
	if herr != nil {
		return nil, herr
	}
	segs, herr := splitPath(p)
	if herr != nil {
		return nil, herr
	}
	var cur any // a node map (real) or a *PlanItem
	if isPlan {
		cur = it
	} else {
		id, herr := argID(e.Args, 0, "folder")
		if herr != nil {
			return nil, herr
		}
		if _, _, herr := h.target(ctx, id, "drive.read"); herr != nil {
			return nil, herr
		}
		cur = map[string]any{"id": id}
	}
	for _, seg := range segs {
		switch c := cur.(type) {
		case *PlanItem:
			pc := h.plannedChild(*c.Result, seg)
			if pc == nil {
				return []any{nil}, nil
			}
			cur = pc
		case map[string]any:
			pid := c["id"].(uuid.UUID)
			args := []json.RawMessage{mustJSON(pid.String()), mustJSON(seg)}
			out, herr := h.find(ctx, args)
			if herr != nil {
				return nil, herr
			}
			if m, ok := out[0].(map[string]any); ok {
				cur = m
				continue
			}
			pc := h.plannedChild(pid.String(), seg)
			if pc == nil {
				return []any{nil}, nil
			}
			cur = pc
		}
	}
	if c, ok := cur.(*PlanItem); ok {
		return []any{plannedNode(c)}, nil
	}
	return []any{cur}, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func opFoldersEnsure(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	return e.H.ensureFolder(ctx, e.Args)
}

func opFoldersEnsurePath(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	return e.H.ensurePath(ctx, e.Args)
}

// opFoldersCreate makes a new folder: a name already there, whoever holds
// it, is "taken" (rule 1's one outcome). Without drive.write_beyond_caller
// the person must be able to make it themselves, checked first, so someone
// who can't learns nothing of what is there.
func opFoldersCreate(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	id, herr := argID(e.Args, 0, "parent")
	if herr != nil {
		return nil, herr
	}
	raw, herr := argString(e.Args, 1, "name", 1000)
	if herr != nil {
		return nil, herr
	}
	name, herr := folderName(raw)
	if herr != nil {
		return nil, herr
	}
	rel, herr := h.ensureParent(ctx, id)
	if herr != nil {
		return nil, herr
	}
	crel := append(slices.Clone(rel), name)
	if !h.inScope("drive.create", crel) {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not make a folder named "+name+" there")
	}
	if herr := h.mayCreateIn(ctx, id, crel, true); herr != nil {
		return nil, herr
	}
	n, err := h.s.CreateFolder(ctx, h.as, id, name, "")
	if errors.Is(err, ErrConflict) {
		return nil, hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
	}
	if err != nil {
		return nil, h.fail(err)
	}
	h.created[n.ID] = "folder"
	h.callCreated = append(h.callCreated, n.ID)
	return []any{scriptNode(n, crel)}, nil
}

// mayCreateIn: the person could make an item in parent themselves, unless
// the script may go beyond them at crel (spec S-08).
// With direct (parent is the new folder's own parent, a real folder), the
// drive's own create is rehearsed as the person too (personMay): every
// check CreateFolder makes for them, the tag rules on what it would
// inherit included; a name taken there is "taken", as for them.
func (h *scriptHost) mayCreateIn(ctx context.Context, parent uuid.UUID, crel []string, direct bool) *scriptexec.HostError {
	if h.inScope(scriptdecl.WriteBeyondCaller, crel) {
		return nil
	}
	ok, err := h.callerMayCreate(ctx, parent)
	if err != nil {
		return h.fail(err)
	}
	if !ok {
		return errNoCreate
	}
	if direct && len(crel) > 0 {
		name := crel[len(crel)-1]
		if herr := h.personMay(ctx, "create folders there", name, func(a Actor) error { return h.s.rehearseCreateFolder(ctx, a, parent, name) }, crel); herr != nil {
			return herr
		}
	}
	return nil
}

// planFolders is the preview of folders.create (reuse false), ensure
// (reuse) and ensure_path (reuse, path): the same checks, in the same
// order, as the real call, then a planned folder for each name missing.
func planFolders(reuse, path bool) PlanFunc {
	return func(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
		h := e.H
		var names []string
		if path {
			var raw []string
			if len(e.Args) < 2 || json.Unmarshal(e.Args[1], &raw) != nil || len(raw) == 0 || len(raw) > 10 {
				return nil, hostErr(scriptexec.CodeInvalid, `drive.folders.ensure_path takes a list of 1 to 10 folder names, e.g. { "Models", name }`)
			}
			names = raw
		} else {
			raw, herr := argString(e.Args, 1, "name", 1000)
			if herr != nil {
				return nil, herr
			}
			names = []string{raw}
		}
		for i, v := range names {
			var herr *scriptexec.HostError
			if names[i], herr = folderName(v); herr != nil {
				return nil, herr
			}
		}
		// The parent: a folder this preview plans, or a real one the person
		// can see inside the binding (rule 2).
		var curReal *Node
		var curPlan *PlanItem
		var rel []string
		var base uuid.UUID
		if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
			if herr != nil {
				return nil, herr
			}
			if it.kind != "folder" {
				return nil, hostErr(scriptexec.CodeInvalid, "not a folder")
			}
			curPlan, rel, base = it, slices.Clone(it.path), it.realBase
		} else {
			id, herr := argID(e.Args, 0, "parent")
			if herr != nil {
				return nil, herr
			}
			if rel, herr = h.ensureParent(ctx, id); herr != nil {
				return nil, herr
			}
			n, err := h.s.loadNode(ctx, h.s.DB, h.as, id, false)
			if err != nil {
				return nil, h.fail(err)
			}
			curReal, base = n, id
		}
		created := false
		for _, name := range names {
			crel := append(slices.Clone(rel), name)
			if !h.inScope("drive.create", crel) && (!reuse || !h.inScope("drive.read", crel)) {
				return nil, hostErr(scriptexec.CodeForbidden, "this script may not make a folder named "+name+" there")
			}
			parentKey, parentName := "", ""
			if curReal != nil {
				parentKey, parentName = curReal.ID.String(), curReal.Name
				// As ensureChild: a folder the person can see is used (a
				// file of theirs is in the way); a hidden one is "taken".
				n, rest, err := h.s.ResolveUnder(ctx, h.as, curReal.ID, []string{name})
				if err != nil && !errors.Is(err, ErrNotFound) {
					return nil, h.fail(err)
				}
				if err == nil && len(rest) == 0 && reuse {
					ok, err := h.usable(ctx, n.ID)
					if err != nil {
						return nil, h.fail(err)
					}
					if ok && n.Kind != "folder" {
						return nil, hostErr(scriptexec.CodeConflict, "a file named "+name+" is in the way")
					}
					if ok {
						curReal, rel, base = n, crel, n.ID
						continue
					}
				}
			} else {
				parentKey, parentName = *curPlan.Result, curPlan.name
			}
			if pc := h.plannedChild(parentKey, name); pc != nil {
				if !reuse {
					return nil, hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
				}
				curReal, curPlan, rel = nil, pc, crel
				continue
			}
			if !h.inScope("drive.create", crel) {
				return nil, hostErr(scriptexec.CodeForbidden, "this script may not make a folder named "+name+" there")
			}
			// The person could make it (on the nearest real folder: a new
			// folder inherits its parent's access).
			if herr := h.mayCreateIn(ctx, base, crel, curReal != nil); herr != nil {
				return nil, herr
			}
			if curReal != nil {
				var taken bool
				if err := h.s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE parent_id = $1 AND lower(name) = lower($2) AND trashed_at IS NULL)`,
					curReal.ID, name).Scan(&taken); err != nil {
					return nil, h.fail(err)
				}
				if taken {
					return nil, hostErr(scriptexec.CodeConflict, "the name "+name+" is taken there")
				}
				// Everything but the act: the drive's create as the identity.
				parentID := curReal.ID
				if herr := h.identityMay(func(a Actor) error { return h.s.rehearseCreateFolder(ctx, a, parentID, name) }, name); herr != nil {
					return nil, herr
				}
			}
			pi := e.Plan(PlanItem{Summary: "Create the folder “" + name + "” in “" + parentName + "”",
				Target: PlanTarget{ID: parentKey, Name: parentName, Path: strings.Join(rel, "/")},
				name:   name, parent: parentKey, path: crel, realBase: base}, "folder")
			curReal, curPlan, rel, created = nil, pi, crel, true
		}
		var node map[string]any
		if curReal != nil {
			node = scriptNode(curReal, rel)
		} else {
			node = plannedNode(curPlan)
		}
		if !reuse {
			return []any{node}, nil
		}
		return []any{node, created}, nil
	}
}

func opDBDescribe(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	return e.H.dbDescribe(ctx, e.Args)
}

func opDBRun(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	return e.H.dbRun(ctx, e.Args)
}

// planDBRun: the real call's checks (the database, the person's right to
// edit it, the arguments), then one planned commit.
func planDBRun(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return h.planDBRunOnPlanned(ctx, e, it)
	}
	id, rel, in, herr := h.dbRunCheck(ctx, e.Args)
	if herr != nil {
		return nil, herr
	}
	call := in.Statements[0]
	// Everything but the act: the transaction's checks as the identity,
	// answered as the real call answers them.
	if err := h.s.checkTransaction(ctx, h.dbActor(rel), id, in); err != nil {
		return nil, h.fail(err)
	}
	n, err := h.s.loadNode(ctx, h.s.DB, h.as, id, false)
	if err != nil {
		return nil, h.fail(err)
	}
	what := dbCallWords(call)
	e.Plan(PlanItem{Summary: "Run " + what + " on “" + n.Name + "”", Target: PlanTarget{ID: id.String(), Name: n.Name, Path: strings.Join(rel, "/")}}, "")
	return []any{map[string]any{"version_id": nil, "seq": nil, "replayed": false, "planned": true}}, nil
}

// dbCallWords is a planned database call in words: "the operation
// “add_row”", "the statement “close_week”" (coordinator S4).
func dbCallWords(call DBCallIn) string {
	if call.Operation != "" {
		return "the operation “" + call.Operation + "”"
	}
	return "the statement “" + call.Name + "”"
}

// planDBRunOnPlanned: drive.db.run, in a preview, on a database the same
// preview plans to make (G2). The call is checked against the registry
// that drive.db.create is about to install (its operation or statement,
// its params, and whether the identity may call it: Actor.DBOps), as the
// drive's own transaction planning checks it, and listed. The person's own
// standing on a database that doesn't exist yet is checked when it runs.
func (h *scriptHost) planDBRunOnPlanned(ctx context.Context, e *OpEnv, it *PlanItem) ([]any, *scriptexec.HostError) {
	if it.kind != "database" || it.db == nil {
		return nil, hostErr(scriptexec.CodeInvalid, "drive.db.run takes a database")
	}
	if h.s.Databases == nil {
		return nil, hostErr(scriptexec.CodeUnavailable, "databases are not available on this drive")
	}
	if !h.inScope("db.run", it.path) {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not change that database")
	}
	call, herr := scriptDBCall(e.Args)
	if herr != nil {
		return nil, herr
	}
	calls, _, err := h.s.decodeCalls([]DBCallIn{call})
	if err != nil {
		return nil, h.fail(err)
	}
	sts, err := validateStatements(it.db.Statements)
	if err != nil {
		return nil, h.fail(err)
	}
	ops, err := validateOperations(it.db.Operations, sts, h.s.Databases.Limits.MaxStatements)
	if err != nil {
		return nil, h.fail(err)
	}
	if _, err := h.s.planCalls(ctx, h.dbActor(it.path), &Node{Name: it.name}, calls, sts, ops); err != nil {
		return nil, h.fail(err)
	}
	what := dbCallWords(call)
	e.Plan(PlanItem{Summary: "Run " + what + " on “" + it.name + "”", Target: PlanTarget{ID: *it.Result, Name: it.name, Path: strings.Join(it.path, "/")}}, "")
	return []any{map[string]any{"version_id": nil, "seq": nil, "replayed": false, "planned": true}}, nil
}

func opReveal(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	if it, ok, herr := e.H.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		_ = it // a planned item would be revealed by the real run
		return []any{true}, nil
	}
	return e.H.reveal(ctx, e.Args)
}

func opCallerCan(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	if it, ok, herr := e.H.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		// A planned folder inherits its nearest real folder's access.
		args := slices.Clone(e.Args)
		args[0] = mustJSON(it.realBase.String())
		return e.H.callerCan(ctx, args)
	}
	return e.H.callerCan(ctx, e.Args)
}
