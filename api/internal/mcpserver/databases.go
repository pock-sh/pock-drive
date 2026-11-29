package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Database tools (docs/databases.md). They follow the HTTP API's rules: the
// token's folder limit and read-only flag apply, and while DRIVE_DATABASES
// is off they are not listed and cannot be called.

const dbToolPrefix = "database_"

// dbSwitch hides the database tools while the feature is off. The switch
// is read per request (it is set at start-up, after the server is built).
// While it is on, a database tool call that reached the SDK (not answered
// by directDB: over the cap, a batch, an id directDB does not take) is
// answered here, before the SDK decodes its arguments.
func (t *tools) dbSwitch(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		var call *mcp.CallToolRequest
		if method == "tools/call" {
			if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil && strings.HasPrefix(r.Params.Name, dbToolPrefix) {
				call = r
			}
		}
		if t.s.Databases != nil {
			if call != nil {
				res, _, _ := result(nil, &core.Error{Code: core.ErrInvalid, Msg: fmt.Sprintf("call %s in a POST of its own "+
					"(one tools/call request) of at most %d bytes: its answer is streamed directly",
					call.Params.Name, t.s.Databases.Limits.BodyBytes()+rpcEnvelope)})
				return res, nil
			}
			return next(ctx, method, req)
		}
		if call != nil {
			return nil, &jsonrpcError{"unknown tool " + call.Params.Name}
		}
		res, err := next(ctx, method, req)
		if method == "tools/list" && err == nil {
			if l, ok := res.(*mcp.ListToolsResult); ok {
				kept := l.Tools[:0:0]
				for _, tl := range l.Tools {
					if !strings.HasPrefix(tl.Name, dbToolPrefix) {
						kept = append(kept, tl)
					}
				}
				l.Tools = kept
			}
		}
		return res, err
	}
}

type jsonrpcError struct{ msg string }

func (e *jsonrpcError) Error() string { return e.msg }

type dbDescribeIn struct {
	ID        string `json:"id" jsonschema:"the database file: a drive id, URI or /n/<id> link"`
	VersionID string `json:"version_id,omitempty" jsonschema:"read an older version instead of the current one"`
}

type dbQueryIn struct {
	ID        string         `json:"id" jsonschema:"the database file: a drive id or URI"`
	SQL       string         `json:"sql" jsonschema:"one read-only statement (SELECT, WITH, VALUES, EXPLAIN or an informational PRAGMA); use :name parameters, not literals, for values"`
	Params    map[string]any `json:"params,omitempty" jsonschema:"values for the :name parameters; a BLOB is {\"$blob\": base64}"`
	VersionID string         `json:"version_id,omitempty" jsonschema:"query an older version instead of the current one"`
	Limit     int            `json:"limit,omitempty" jsonschema:"rows to return (default and maximum 200 here); truncated: true means there were more"`
}

type dbCallIn struct {
	Name      string           `json:"name,omitempty" jsonschema:"a registered statement name (see database_describe); give this or operation"`
	Operation string           `json:"operation,omitempty" jsonschema:"a registered operation name: its statements run in order, as one call; give this or name"`
	Params    map[string]any   `json:"params,omitempty" jsonschema:"values for the statement's :name parameters, or the operation's params (an each param is an array of objects)"`
	ParamSets []map[string]any `json:"param_sets,omitempty" jsonschema:"a statement only: run it once per set of params, in order (a set-based write; counted against limits.max_bulk)"`
}

type dbRunIn struct {
	ID            string     `json:"id" jsonschema:"the database file: a drive id or URI"`
	OperationID   string     `json:"operation_id" jsonschema:"a unique id you choose for this change (say job-42/step-3); retrying with the same id and the same statements returns the original result instead of applying it twice"`
	BaseVersionID string     `json:"base_version_id,omitempty" jsonschema:"only commit if the database is still at this version (from database_describe); otherwise the drive re-runs the statements on the newest version"`
	Statements    []dbCallIn `json:"statements" jsonschema:"calls (registered statements or operations), run in order as one transaction: all of them commit or none do"`
}

// The tools' arguments as they are decoded (core.DecodeDatabaseRequest):
// params and param sets stay raw JSON, as the HTTP API's do, so nothing is
// expanded into maps before core checks their size. dbQueryIn and dbRunIn
// above are only the listed schemas; TestDatabaseToolWireTypes keeps the
// two in step.
type dbQueryWire struct {
	ID        string          `json:"id"`
	SQL       string          `json:"sql"`
	Params    json.RawMessage `json:"params,omitempty"`
	VersionID string          `json:"version_id,omitempty"`
	Limit     int             `json:"limit,omitempty"`
}

type dbCallWire struct {
	Name      string            `json:"name,omitempty"`
	Operation string            `json:"operation,omitempty"`
	Params    json.RawMessage   `json:"params,omitempty"`
	ParamSets []json.RawMessage `json:"param_sets,omitempty"`
}

type dbRunWire struct {
	ID            string       `json:"id"`
	OperationID   string       `json:"operation_id"`
	BaseVersionID string       `json:"base_version_id,omitempty"`
	Statements    []dbCallWire `json:"statements"`
}

type dbChangesIn struct {
	ID    string `json:"id" jsonschema:"the database file: a drive id or URI"`
	After int64  `json:"after,omitempty" jsonschema:"the cursor (seq) you last saw; 0 = from the start"`
	Limit int    `json:"limit,omitempty" jsonschema:"at most this many commits (default 100)"`
}

type dbStatementIn struct {
	Name        string `json:"name" jsonschema:"letters, digits, _ . -; starts with a letter"`
	SQL         string `json:"sql" jsonschema:"one statement with :name parameters (INSERT, UPDATE, DELETE, or a SELECT; RETURNING is allowed)"`
	Description string `json:"description,omitempty"`
	Internal    bool   `json:"internal,omitempty" jsonschema:"callable only as a step of a registered operation, never on its own"`
}

type dbOpStepIn struct {
	Statement string `json:"statement" jsonschema:"a statement of this set"`
	Each      string `json:"each,omitempty" jsonschema:"run the step once per object of this array param (its fields are the statement's params)"`
}

type dbPrincipalIn struct {
	Type string `json:"type" jsonschema:"user (a person or service account) or group"`
	ID   string `json:"id" jsonschema:"the user's or group's id"`
}

type dbOperationIn struct {
	Name        string          `json:"name" jsonschema:"letters, digits, _ . -; starts with a letter; not a statement's name"`
	Description string          `json:"description,omitempty"`
	Params      []string        `json:"params,omitempty" jsonschema:"the params a caller passes; every step's statement params must be among them (or, for an each step, in the array's objects)"`
	Steps       []dbOpStepIn    `json:"steps" jsonschema:"the statements it runs, in order"`
	MinRole     string          `json:"min_role,omitempty" jsonschema:"editor (default: the write right) or manager (the manage right)"`
	Principals  []dbPrincipalIn `json:"principals,omitempty" jsonschema:"if set, only these users or groups may call it (managers always may)"`
}

type dbCreateIn struct {
	FolderID        string          `json:"folder_id,omitempty" jsonschema:"the folder to create it in (default: the token's folder or the top level)"`
	Name            string          `json:"name" jsonschema:"the file name, ending .sqlite, .sqlite3, .db or .db3"`
	SchemaSQL       string          `json:"schema_sql,omitempty" jsonschema:"a script of CREATE TABLE/INDEX/VIEW/TRIGGER and PRAGMA user_version/application_id statements"`
	Statements      []dbStatementIn `json:"statements,omitempty" jsonschema:"named statements to register"`
	EditorsEditRows bool            `json:"editors_edit_rows,omitempty" jsonschema:"on a protected database, let editors edit rows directly in the drive's grid"`
	Protected       bool            `json:"protected,omitempty" jsonschema:"protect it even without statements: only managers replace the file or edit rows (a database with statements is protected anyway)"`
	OperationID     string          `json:"operation_id,omitempty" jsonschema:"a unique id for this create: a retry with the same id returns the database the first one made"`
}

type dbSetStatementsIn struct {
	ID         string           `json:"id" jsonschema:"the database file: a drive id or URI"`
	Statements []dbStatementIn  `json:"statements" jsonschema:"the complete new set; statements left out are removed"`
	Operations *[]dbOperationIn `json:"operations,omitempty" jsonschema:"the complete new set of registered operations; leave out to keep the current ones (they must still fit the statements)"`
}

type dbMigrateIn struct {
	ID            string `json:"id" jsonschema:"the database file: a drive id or URI"`
	OperationID   string `json:"operation_id" jsonschema:"a unique id for this migration"`
	BaseVersionID string `json:"base_version_id,omitempty" jsonschema:"only migrate if the database is still at this version"`
	SQL           string `json:"sql" jsonschema:"the migration script (CREATE/ALTER/DROP and writes; no ATTACH, no transaction control besides an optional outer BEGIN/COMMIT)"`
}

func optID(s string) (*uuid.UUID, error) {
	if s == "" {
		return nil, nil
	}
	id, err := parseID(s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func statementsIn(in []dbStatementIn) []core.DBStatementIn {
	out := make([]core.DBStatementIn, 0, len(in))
	for _, s := range in {
		out = append(out, core.DBStatementIn{Name: s.Name, SQL: s.SQL, Description: s.Description, Internal: s.Internal})
	}
	return out
}

func operationsIn(in *[]dbOperationIn) ([]core.DBOperationIn, error) {
	if in == nil {
		return nil, nil
	}
	out := []core.DBOperationIn{}
	for _, op := range *in {
		o := core.DBOperationIn{Name: op.Name, Description: op.Description, Params: op.Params, MinRole: op.MinRole}
		for _, st := range op.Steps {
			o.Steps = append(o.Steps, core.DBOpStep{Statement: st.Statement, Each: st.Each})
		}
		for _, p := range op.Principals {
			id, err := uuid.Parse(p.ID)
			if err != nil {
				return nil, &core.Error{Code: core.ErrInvalid, Msg: "principal id " + p.ID + " is not an id"}
			}
			o.Principals = append(o.Principals, core.DBPrincipal{Type: p.Type, ID: id})
		}
		out = append(out, o)
	}
	return out, nil
}

// dbTool runs one database tool: its answer is written by core (a
// core.JSONWriter splices the worker's bytes in), never decoded here.
type dbTool func(ctx context.Context, a core.Actor, args json.RawMessage) (any, error)

// addDBTool registers a database tool: listed (with Schema as its input
// schema) by the SDK, called through t.direct (databases_direct.go), which
// streams the answer once, compact and escaped as it goes. Its arguments
// are read into In only by core.DecodeDatabaseRequest (capped, counted,
// under slot, the caller's right on the node checked before the slot is
// taken), as an HTTP body is. A call that reaches the SDK instead is
// answered by dbSwitch before its arguments are decoded; the handler here
// never runs.
func addDBTool[Schema, In any](srv *mcp.Server, t *tools, tool *mcp.Tool, slot core.DBSlot, right core.DBRight, run func(context.Context, core.Actor, In) (any, error)) {
	t.dbRights[tool.Name] = right
	t.direct[tool.Name] = func(ctx context.Context, a core.Actor, args json.RawMessage) (any, error) {
		var access func(context.Context) error
		if right != core.DBRightNone {
			access = func(ctx context.Context) error {
				id, ok, err := t.dbTarget(ctx, a, right, args)
				if !ok {
					return err
				}
				return t.s.DatabaseAccess(ctx, a, id, right)
			}
		}
		var in In
		if err := t.s.DecodeDatabaseRequest(ctx, a, slot, access, bytes.NewReader(args), &in); err != nil {
			return nil, err
		}
		return run(ctx, a, in)
	}
	mcp.AddTool(srv, tool, func(ctx context.Context, req *mcp.CallToolRequest, in Schema) (*mcp.CallToolResult, any, error) {
		return result(nil, &core.Error{Code: core.ErrInvalid, Msg: "call " + tool.Name + " in a POST of its own (one tools/call request): its answer is streamed directly"})
	})
}

// dbTarget is the node a database tool's arguments name, for the access
// check before its slot: id (the folder_id, or the default folder, for a
// create). It reads only those fields (encoding/json skips the rest without
// building it), matched as the decoding matches them. Arguments it cannot
// read (malformed, or id or folder_id not a string) are refused here as
// invalid, before the slot: the decoding would refuse them too.
func (t *tools) dbTarget(ctx context.Context, a core.Actor, right core.DBRight, args json.RawMessage) (uuid.UUID, bool, error) {
	var target struct {
		ID       string `json:"id"`
		FolderID string `json:"folder_id"`
	}
	if err := json.Unmarshal(args, &target); err != nil {
		return uuid.Nil, false, &core.Error{Code: core.ErrInvalid, Msg: "invalid arguments: " + err.Error()}
	}
	var id uuid.UUID
	var err error
	if right == core.DBRightUpload {
		id, err = t.folderOr(ctx, a, target.FolderID)
	} else {
		id, err = parseID(target.ID)
	}
	return id, err == nil, err
}

func (t *tools) registerDatabases(srv *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	srv.AddReceivingMiddleware(t.dbSwitch)
	if t.direct == nil {
		t.direct = map[string]dbTool{}
	}
	if t.dbRights == nil {
		t.dbRights = map[string]core.DBRight{}
	}

	addDBTool[dbDescribeIn](srv, t, &mcp.Tool{Name: "database_describe", Annotations: ro, Description: "Describe a SQLite database stored in the drive " +
		"(a .sqlite/.db file): its tables and views with columns, types, keys and row counts, the registered named statements " +
		"you can run with database_run (with their parameters), the current version id, the change cursor (seq), and what you " +
		"may do (can.write, can.manage). Call this first."}, core.DBSlotNone, core.DBRightNone,
		func(ctx context.Context, a core.Actor, in dbDescribeIn) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			v, err := optID(in.VersionID)
			if err != nil {
				return nil, err
			}
			return t.s.DatabaseInfo(ctx, a, id, v)
		})

	addDBTool[dbQueryIn](srv, t, &mcp.Tool{Name: "database_query", Annotations: ro, Description: "Run one read-only SQL query on a drive " +
		"database and get columns and rows. Reads never change the file. Pass values as :name parameters. Results are " +
		"bounded: when truncated is true there were more rows, so narrow the query (WHERE, LIMIT/OFFSET) instead of " +
		"assuming you saw everything. Long text and BLOBs come back whole ({\"$blob\": base64})."}, core.DBSlotRead, core.DBRightRead,
		func(ctx context.Context, a core.Actor, in dbQueryWire) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			v, err := optID(in.VersionID)
			if err != nil {
				return nil, err
			}
			if in.Limit <= 0 || in.Limit > 200 {
				in.Limit = 200
			}
			return t.s.DatabaseQuery(ctx, a, id, core.DBQueryIn{SQL: in.SQL, Params: in.Params, VersionID: v, Limit: in.Limit})
		})

	addDBTool[dbRunIn](srv, t, &mcp.Tool{Name: "database_run", Description: "Change a drive database by running its registered named " +
		"statements (database_describe lists them) as one transaction: all commit together as a new version of the file, " +
		"or nothing changes. Needs edit access. Always pass an operation_id you can reuse: if a call fails or times out, " +
		"call again with the same operation_id and statements, and you get the original result (replayed: true) rather " +
		"than a second change. With base_version_id, a concurrent change makes it fail with version_conflict (re-read " +
		"and decide); without it, the drive re-runs your statements on the newest version. Arbitrary SQL cannot be run here."}, core.DBSlotWrite, core.DBRightWrite,
		func(ctx context.Context, a core.Actor, in dbRunWire) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			base, err := optID(in.BaseVersionID)
			if err != nil {
				return nil, err
			}
			calls := make([]core.DBCallIn, 0, len(in.Statements))
			for _, c := range in.Statements {
				calls = append(calls, core.DBCallIn{Name: c.Name, Operation: c.Operation, Params: c.Params, ParamSets: c.ParamSets})
			}
			return t.s.DatabaseTransaction(ctx, a, id, core.DBTransactionIn{OperationID: in.OperationID, BaseVersionID: base, Statements: calls})
		})

	addDBTool[dbChangesIn](srv, t, &mcp.Tool{Name: "database_changes", Annotations: ro, Description: "The commits made to a drive database " +
		"after a cursor, oldest first: seq, version, operation id, statement names, who and when. Keep next_cursor and pass " +
		"it as after next time to see only what is new. head_committed false means the file was last replaced by an " +
		"ordinary upload, not a commit, so re-read it."}, core.DBSlotNone, core.DBRightNone,
		func(ctx context.Context, a core.Actor, in dbChangesIn) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			return t.s.DatabaseChanges(ctx, a, id, in.After, in.Limit)
		})

	addDBTool[dbCreateIn](srv, t, &mcp.Tool{Name: "database_create", Description: "Create a new SQLite database file in a drive folder, " +
		"optionally from a schema script and with named statements registered. Needs upload access to the folder; you " +
		"become able to manage it if you could manage the folder."}, core.DBSlotWrite, core.DBRightUpload,
		func(ctx context.Context, a core.Actor, in dbCreateIn) (any, error) {
			parent, err := t.folderOr(ctx, a, in.FolderID)
			if err != nil {
				return nil, err
			}
			return t.s.CreateDatabase(ctx, a, parent, core.DBCreateIn{Name: in.Name, SchemaSQL: in.SchemaSQL,
				Statements: statementsIn(in.Statements), EditorsEditRows: in.EditorsEditRows, Protected: in.Protected, OperationID: in.OperationID})
		})

	addDBTool[dbSetStatementsIn](srv, t, &mcp.Tool{Name: "database_set_statements", Description: "Replace the named statements registered on " +
		"a drive database (the full set), and optionally its registered operations: named, ordered groups of statements " +
		"run only as a whole, each with who may call it. Internal statements run only inside an operation. Each statement " +
		"is checked against the schema before it is saved. Needs the database-manage right (database_describe: can.manage)."}, core.DBSlotWrite, core.DBRightManage,
		func(ctx context.Context, a core.Actor, in dbSetStatementsIn) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			ops, err := operationsIn(in.Operations)
			if err != nil {
				return nil, err
			}
			return t.s.SetDatabaseStatements(ctx, a, id, statementsIn(in.Statements), ops)
		})

	addDBTool[dbMigrateIn](srv, t, &mcp.Tool{Name: "database_migrate", Description: "Change a drive database's schema with a SQL script " +
		"(CREATE, ALTER, DROP, PRAGMA user_version, and data fixes), run as one transaction and committed as a new version. " +
		"Needs the database-manage right. Statements that would no longer compile are not removed for you: update them " +
		"with database_set_statements."}, core.DBSlotWrite, core.DBRightManage,
		func(ctx context.Context, a core.Actor, in dbMigrateIn) (any, error) {
			id, err := parseID(in.ID)
			if err != nil {
				return nil, err
			}
			base, err := optID(in.BaseVersionID)
			if err != nil {
				return nil, err
			}
			return t.s.DatabaseMigrate(ctx, a, id, core.DBMigrateIn{OperationID: in.OperationID, BaseVersionID: base, SQL: in.SQL})
		})
}
