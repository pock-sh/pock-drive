package core

// Workstream F1: drive.db.query and drive.db.create (spec §7.3, S-27).
// drive.db.describe and drive.db.run stay as F0 left them.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.db.query", opDBQuery, nil)
	registerOp("drive.db.create", opDBCreate, planDBCreate)
}

// scriptQueryRows: the most rows one drive.db.query returns (the host's
// answer is capped at 512 KiB too).
const scriptQueryRows = 1000

// opDBQuery runs one read-only statement through the drive's sandboxed
// query path, as the identity, on a database both it and the person
// running it can read (dbTarget: the read rule first). Blobs come back as
// their sizes. R1: the drive records no read of a script's (emitNow and
// dbNoteRead skip a script's actor).
func opDBQuery(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	if _, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		return nil, errPlannedNoContent
	}
	id, herr := h.dbTarget(ctx, e.Args, "db.read")
	if herr != nil {
		return nil, herr
	}
	sql, herr := argString(e.Args, 1, "sql", 64<<10)
	if herr != nil {
		return nil, herr
	}
	in := DBQueryIn{SQL: sql, Limit: scriptQueryRows, Blobs: "size"}
	if len(e.Args) > 2 && string(e.Args[2]) != "null" {
		if len(e.Args[2]) == 0 || e.Args[2][0] != '{' {
			return nil, hostErr(scriptexec.CodeInvalid, "drive.db.query: params are a table of named values")
		}
		in.Params = e.Args[2]
	}
	out, err := h.s.DatabaseQuery(ctx, h.as, id, in)
	if err != nil {
		return nil, h.fail(err)
	}
	var res map[string]any
	dec := json.NewDecoder(bytes.NewReader(append(append([]byte("{"), out.Out...), '}')))
	dec.UseNumber()
	if err := dec.Decode(&res); err != nil {
		return nil, h.fail(err)
	}
	return []any{map[string]any{"columns": res["columns"], "rows": res["rows"], "truncated": res["truncated"]}}, nil
}

// scriptDBCreate is drive.db.create's third argument.
type scriptDBCreate struct {
	SchemaSQL  string          `json:"schema_sql"`
	Operations []DBOperationIn `json:"operations"`
	Statements []DBStatementIn `json:"statements"`
}

type dbCreateCheck struct {
	parent *Node
	pPlan  *PlanItem
	rel    []string
	name   string
	in     scriptDBCreate
}

// realBase: the real folder the new database is in, or under (a planned
// parent's nearest real one).
func (c *dbCreateCheck) realBase() uuid.UUID {
	if c.pPlan != nil {
		return c.pPlan.realBase
	}
	return c.parent.ID
}

// checkDBCreate: the parent is a folder inside the binding the person can
// see (a hidden one reads as missing); the new database's path is in the
// right's scope; the person could add an item there themselves (Upload),
// unless the script may go beyond them; the name is one name, a database's.
func (h *scriptHost) checkDBCreate(ctx context.Context, e *OpEnv) (*dbCreateCheck, *scriptexec.HostError) {
	if h.s.Databases == nil {
		return nil, hostErr(scriptexec.CodeUnavailable, "databases are not available on this drive")
	}
	raw, herr := argString(e.Args, 1, "name", 1000)
	if herr != nil {
		return nil, herr
	}
	name, err := ValidateName(raw)
	if err != nil || name != raw || !IsDatabaseName(name) {
		return nil, hostErr(scriptexec.CodeInvalid, "“"+cutString(raw, 100)+"” is not a database's name (one name ending in .sqlite, .sqlite3, .db or .db3)")
	}
	c := &dbCreateCheck{name: name}
	if len(e.Args) > 2 && string(e.Args[2]) != "null" {
		dec := json.NewDecoder(bytes.NewReader(e.Args[2]))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c.in); err != nil {
			return nil, hostErr(scriptexec.CodeInvalid, "drive.db.create: the third argument is { schema_sql, statements, operations }")
		}
	}
	if it, ok, herr := h.placeholderArg(e.Args, 0); ok {
		if herr != nil {
			return nil, herr
		}
		if it.kind != "folder" {
			return nil, hostErr(scriptexec.CodeInvalid, "databases are created in a folder")
		}
		c.pPlan, c.rel = it, slices.Clone(it.path)
	} else {
		id, herr := argID(e.Args, 0, "parent")
		if herr != nil {
			return nil, herr
		}
		rel, herr := h.ensureParent(ctx, id)
		if herr != nil {
			return nil, herr
		}
		n, err := h.s.loadNode(ctx, h.s.DB, h.as, id, false)
		if err != nil {
			return nil, h.writeRefusal(err, name)
		}
		if n.Kind != "folder" {
			return nil, hostErr(scriptexec.CodeInvalid, "databases are created in a folder")
		}
		c.parent, c.rel = n, rel
	}
	crel := append(slices.Clone(c.rel), name)
	if !h.inScope("db.create", crel) {
		return nil, hostErr(scriptexec.CodeForbidden, "this script may not make a database named "+name+" there")
	}
	ok, err := h.callerCould(ctx, c.realBase(), func(c Can) bool { return c.Upload }, crel)
	if err != nil {
		return nil, h.fail(err)
	}
	if !ok {
		return nil, errNotHere("create a database there")
	}
	if c.parent != nil {
		if herr := h.personMay(ctx, "create a database there", name, func(a Actor) error { return h.s.rehearseCreateDatabase(ctx, a, c.parent.ID, name) }, crel); herr != nil {
			return nil, herr
		}
	}
	// What the drive would refuse in the request itself: statements and
	// operations (checked again, with the schema, by the create).
	sts, err := validateStatements(c.in.Statements)
	if err != nil {
		return nil, h.fail(err)
	}
	if _, err := validateOperations(c.in.Operations, sts, h.s.Databases.Limits.MaxStatements); err != nil {
		return nil, h.fail(err)
	}
	return c, nil
}

func opDBCreate(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkDBCreate(ctx, e)
	if herr != nil {
		return nil, herr
	}
	// The operation id comes from the run and this call, so a retried run
	// finds the database it made rather than making a second.
	op := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|db.create", h.run, h.seq)))
	info, err := h.s.CreateDatabase(ctx, h.as, c.parent.ID, DBCreateIn{Name: c.name, SchemaSQL: c.in.SchemaSQL, Statements: c.in.Statements,
		Operations: c.in.Operations, OperationID: "script:" + hex.EncodeToString(op[:20])})
	if err != nil {
		return nil, h.writeRefusal(err, c.name)
	}
	h.created[info.NodeID] = "database"
	h.callCreated = append(h.callCreated, info.NodeID)
	n, err := h.s.loadNode(ctx, h.s.DB, h.as, info.NodeID, false)
	if err != nil {
		return nil, h.fail(err)
	}
	return []any{scriptNode(n, append(slices.Clone(c.rel), n.Name))}, nil
}

func planDBCreate(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkDBCreate(ctx, e)
	if herr != nil {
		return nil, herr
	}
	key, pname, base := "", "", c.parent
	if c.parent != nil {
		key, pname = c.parent.ID.String(), c.parent.Name
	} else {
		key, pname = *c.pPlan.Result, c.pPlan.name
		base = nil
	}
	if herr := h.planNameFree(ctx, base, key, c.name, nil); herr != nil {
		return nil, herr
	}
	if c.parent != nil {
		if herr := h.identityMay(func(a Actor) error { return h.s.rehearseCreateDatabase(ctx, a, c.parent.ID, c.name) }, c.name); herr != nil {
			return nil, herr
		}
	}
	ops := ""
	if len(c.in.Operations) > 0 {
		ops = ", with " + scriptapi.Count(len(c.in.Operations), "operation", "operations")
	}
	pi := e.Plan(PlanItem{Summary: "Create the database “" + c.name + "” in “" + pname + "”" + ops,
		Target: PlanTarget{ID: key, Name: pname, Path: strings.Join(c.rel, "/")},
		name:   c.name, parent: key, path: append(slices.Clone(c.rel), c.name), realBase: c.realBase(), db: &c.in}, "database")
	return []any{plannedNode(pi)}, nil
}
