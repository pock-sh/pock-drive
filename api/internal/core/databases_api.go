package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// ---- values ----

// decodeParams reads a statement's params object: integers stay 64-bit
// integers, {"$blob": base64} is a BLOB, booleans are 0/1.
func decodeParams(raw json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return out, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, errf(ErrInvalid, "params must be an object of name → value")
	}
	for k, v := range m {
		x, err := sqlValue(v)
		if err != nil {
			return nil, errf(ErrInvalid, fmt.Sprintf("param %q: %v", k, err))
		}
		out[k] = x
	}
	return out, nil
}

func sqlValue(v any) (any, error) {
	switch x := v.(type) {
	case nil, string:
		return x, nil
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, errors.New("number out of range")
		}
		return f, nil
	case map[string]any:
		if b, ok := x["$blob"].(string); ok && len(x) == 1 {
			raw, err := base64.StdEncoding.DecodeString(b)
			if err != nil {
				return nil, errors.New("$blob is not base64")
			}
			return raw, nil
		}
	}
	return nil, errors.New(`values are strings, numbers, booleans, null or {"$blob": base64}`)
}

// canonical is params re-encoded deterministically (for request hashes).
func canonical(params map[string]any) map[string]any {
	out := make(map[string]any, len(params))
	for k, v := range params {
		if b, ok := v.([]byte); ok {
			v = map[string]string{"$blob": base64.StdEncoding.EncodeToString(b)}
		}
		out[k] = v
	}
	return out
}

func checkParams(names []string, params map[string]any) error {
	for k := range params {
		if !slices.Contains(names, k) {
			return errf(ErrInvalid, fmt.Sprintf("unknown param %q (the statement takes %s)", k, listOrNone(names)))
		}
	}
	for _, n := range names {
		if _, ok := params[n]; !ok {
			return errf(ErrInvalid, fmt.Sprintf("missing param %q", n))
		}
	}
	return nil
}

func listOrNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

// ---- info ----

// Tables are read by the worker (internal/sqlexec); a virtual table is
// listed with virtual: true and nothing else read from it.
type (
	DBColumn     = sqlexec.Column
	DBForeignKey = sqlexec.ForeignKey
	DBTable      = sqlexec.Table
)

type DBStatement struct {
	Name        string   `json:"name"`
	SQL         string   `json:"sql"`
	Description string   `json:"description"`
	Params      []string `json:"params"`
	// Internal: runs only as a step of a registered operation.
	Internal  bool      `json:"internal"`
	UpdatedBy *UserRef  `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DBCan struct {
	Read     bool `json:"read"`
	Write    bool `json:"write"`     // run named statements
	Manage   bool `json:"manage"`    // statements, migrations, settings
	EditRows bool `json:"edit_rows"` // direct row edits in the grid
}

type DBLimitsInfo struct {
	MaxBytes       int64 `json:"max_bytes"`
	StatementMS    int64 `json:"statement_ms"`
	TransactionMS  int64 `json:"transaction_ms"`
	MaxRows        int   `json:"max_rows"`
	MaxResultBytes int   `json:"max_result_bytes"`
	MaxStatements  int   `json:"max_statements"`
	MaxParamsBytes int   `json:"max_params_bytes"`
	// What a client needs to plan a write: statement executions per
	// request after param_sets and each steps are expanded (MaxBulk), steps
	// per registered operation, edits per batch, the expanded request's
	// encoded size (statements once, every execution's params), and the
	// most bytes one answer may take (the reply cap).
	MaxBulk           int   `json:"max_bulk"`
	MaxOperationSteps int   `json:"max_operation_steps"`
	MaxEdits          int   `json:"max_edits"`
	MaxJobBytes       int64 `json:"max_job_bytes"`
	MaxReplyBytes     int64 `json:"max_reply_bytes"`
	// A write's change-log and operations-log entry: distinct statement and
	// operation names (each once, with a count) and their bytes; a write
	// over either is refused when planned. MaxListBytes: the most one page
	// of the change log (or an admin monitor list) holds, as encoded.
	MaxLogNames  int `json:"max_log_names"`
	MaxLogBytes  int `json:"max_log_bytes"`
	MaxListBytes int `json:"max_list_bytes"`
}

// DBInfo is a database's description. Out is the worker's part (tables,
// user_version, application_id), spliced in by WriteJSON.
type DBInfo struct {
	NodeID        uuid.UUID       `json:"node_id"`
	Name          string          `json:"name"`
	VersionID     uuid.UUID       `json:"version_id"`
	HeadVersionID uuid.UUID       `json:"head_version_id"`
	IsHead        bool            `json:"is_head"`
	Size          int64           `json:"size"`
	Seq           int64           `json:"seq"`
	Out           json.RawMessage `json:"-"`
	Statements    []DBStatement   `json:"statements"`
	Operations    []DBOperation   `json:"operations"`
	// Protected: the database has registered statements or a manager
	// switched protection on (ProtectedSet). Replacing its file outside a
	// transaction needs the manage right, and editors edit rows directly
	// only if EditorsEditRows. A plain database's editors edit rows freely.
	Protected       bool         `json:"protected"`
	ProtectedSet    bool         `json:"protected_set"`
	EditorsEditRows bool         `json:"editors_edit_rows"`
	Can             DBCan        `json:"can"`
	Limits          DBLimitsInfo `json:"limits"`
	// Replayed: a create retried with the same operation_id, answered
	// with the database the first one made.
	Replayed bool `json:"replayed,omitempty"`
}

type dbSettings struct {
	seq             int64
	editorsEditRows bool
	protectedSet    bool // switched on by a manager (or at create)
	protected       bool // protectedSet, or statements are registered
}

func (s *Service) dbSettingsOf(ctx context.Context, q querier, nodeID uuid.UUID) (dbSettings, error) {
	var st dbSettings
	err := q.QueryRow(ctx, `SELECT d.seq, d.editors_edit_rows, d.protected,
			d.protected OR EXISTS (SELECT 1 FROM database_statements st WHERE st.node_id = d.node_id)
		FROM databases d WHERE d.node_id = $1`, nodeID).Scan(&st.seq, &st.editorsEditRows, &st.protectedSet, &st.protected)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	return st, err
}

func (s *Service) dbCan(a Actor, n *Node, st dbSettings) DBCan {
	manage := dbManageRight(a, n.Can)
	return DBCan{Read: n.Can.Read, Write: n.Can.Write, Manage: manage,
		EditRows: manage || (n.Can.Write && (!st.protected || st.editorsEditRows))}
}

// guardProtected refuses replacing a protected database's bytes outside the
// transaction path (a new version uploaded, a WebDAV or mount save, a
// restore) to anyone without the manage right; can is the actor's right on
// it as that path checks rights. It is called where those paths commit,
// whatever the databases switch says.
func (s *Service) guardProtected(ctx context.Context, q querier, a Actor, n *Node, can Can) error {
	st, err := s.dbSettingsOf(ctx, q, n.ID)
	if err != nil || !st.protected || dbManageRight(a, can) {
		return err
	}
	return &Error{Code: ErrForbidden, Extra: map[string]any{"protected": true},
		Msg: fmt.Sprintf("“%s” is a protected database: only someone who can manage it can replace the file; change it through its statements or a migration", n.Name)}
}

// guardProtectedTree refuses renaming, moving or trashing a protected
// database (n, or one inside the folder n) to anyone without the manage
// right on it: otherwise an editor could set it aside and put an
// unprotected file in its place under its name. Protection follows the
// node id: a moved or renamed database stays protected; a new file under
// the old name is a new, plain file.
func (s *Service) guardProtectedTree(ctx context.Context, tx pgx.Tx, a Actor, n *Node, verb string) error {
	rows, err := tx.Query(ctx, `SELECT d.node_id, nd.name FROM databases d JOIN node_paths p ON p.descendant_id = d.node_id JOIN nodes nd ON nd.id = d.node_id
		WHERE p.ancestor_id = $1 AND nd.trashed_at IS NULL
		  AND (d.protected OR EXISTS (SELECT 1 FROM database_statements st WHERE st.node_id = d.node_id)) LIMIT 100`, n.ID)
	if err != nil {
		return err
	}
	type db struct {
		id   uuid.UUID
		name string
	}
	var dbs []db
	for rows.Next() {
		var x db
		if err := rows.Scan(&x.id, &x.name); err != nil {
			rows.Close()
			return err
		}
		dbs = append(dbs, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range dbs {
		can := n.Can
		if d.id != n.ID {
			m, err := s.loadNode(ctx, tx, a, d.id, false)
			if err != nil {
				return err
			}
			can = m.Can
		}
		if !dbManageRight(a, can) {
			return &Error{Code: ErrForbidden, Extra: map[string]any{"protected": true, "node_id": d.id},
				Msg: fmt.Sprintf("“%s” is a protected database: only someone who can manage it can have it %s", d.name, verb)}
		}
	}
	return nil
}

func (s *Service) dbLimitsInfo() DBLimitsInfo {
	l := s.Databases.Limits
	return DBLimitsInfo{MaxBytes: l.MaxBytes, StatementMS: l.Statement.Milliseconds(), TransactionMS: l.Transaction.Milliseconds(),
		MaxRows: l.MaxRows, MaxResultBytes: l.MaxResultBytes, MaxStatements: l.MaxStatements, MaxParamsBytes: l.MaxParamsBytes,
		MaxBulk: l.MaxBulk, MaxOperationSteps: l.MaxStatements, MaxEdits: dbMaxEdits(l), MaxJobBytes: sqlexec.MaxJobBytes, MaxReplyBytes: dbReplyCap(l),
		MaxLogNames: dbLogMaxNames, MaxLogBytes: dbLogMaxBytes, MaxListBytes: s.dbListBytes()}
}

// dbMaxEdits is how many row edits one batch may hold.
func dbMaxEdits(l DatabaseLimits) int { return max(l.MaxStatements, 500) }

// dbReplyCap is the one cap on a worker's answer, as encoded: the rows'
// budget and 4 MiB for the rest (column names, a schema's text, framing).
func dbReplyCap(l DatabaseLimits) int64 { return int64(l.MaxResultBytes) + 4<<20 }

// DatabaseInfo describes a database (or a pinned version of it); a read,
// audited (databases_audit.go).
func (s *Service) DatabaseInfo(ctx context.Context, a Actor, id uuid.UUID, versionID *uuid.UUID) (*DBInfo, error) {
	return s.dbInfo(ctx, a, id, versionID, true)
}

// dbInfo is DatabaseInfo; audit is false for the description a write
// answers with (a new database, new settings), which is not a read.
func (s *Service) dbInfo(ctx context.Context, a Actor, id uuid.UUID, versionID *uuid.UUID, audit bool) (*DBInfo, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	start := time.Now()
	info, err := s.databaseInfo(ctx, a, n, versionID)
	s.dbNoteRead(ctx, a, n.ID, time.Since(start), "", err)
	if err == nil && audit {
		s.dbAuditRead(ctx, a, n, info.VersionID, "info", "")
	}
	return info, err
}

func (s *Service) databaseInfo(ctx context.Context, a Actor, n *Node, versionID *uuid.UUID) (*DBInfo, error) {
	r, vid, err := s.dbRead(ctx, a, n, versionID, &sqlexec.Job{Kind: "info"})
	if err != nil {
		return nil, err
	}
	st, err := s.dbSettingsOf(ctx, s.DB, n.ID)
	if err != nil {
		return nil, err
	}
	info := &DBInfo{NodeID: n.ID, Name: n.Name, VersionID: vid, HeadVersionID: n.CurrentVersion.ID, IsHead: vid == n.CurrentVersion.ID,
		Seq: st.seq, Protected: st.protected, ProtectedSet: st.protectedSet, EditorsEditRows: st.editorsEditRows,
		Can: s.dbCan(a, n, st), Limits: s.dbLimitsInfo()}
	if !info.IsHead {
		info.Can.Write, info.Can.EditRows, info.Can.Manage = false, false, false
	}
	if err := s.dbVersionSize(ctx, vid, &info.Size); err != nil {
		return nil, err
	}
	info.Out = r.Out // tables, user_version, application_id: the worker's bytes
	if len(info.Out) == 0 {
		info.Out = json.RawMessage(`"tables":[],"user_version":0,"application_id":0`)
	}
	if info.Statements, err = s.dbStatements(ctx, s.DB, n.ID); err != nil {
		return nil, err
	}
	if info.Operations, err = s.dbRegisteredOps(ctx, s.DB, n.ID); err != nil {
		return nil, err
	}
	for i := range info.Operations {
		info.Operations[i].MayCall = info.Can.Write && s.dbMayCall(ctx, a, n, info.Operations[i]) == nil
	}
	return info, nil
}

func (s *Service) dbVersionSize(ctx context.Context, vid uuid.UUID, size *int64) error {
	return s.DB.QueryRow(ctx, `SELECT size FROM versions WHERE id = $1`, vid).Scan(size)
}

// ---- reads ----

type DBQueryIn struct {
	SQL       string          `json:"sql"`
	Params    json.RawMessage `json:"params"`
	VersionID *uuid.UUID      `json:"version_id"`
	Limit     int             `json:"limit"`
	Blobs     string          `json:"blobs"` // base64 (default) | size
}

// DBQueryOut is a query's answer. Out is the worker's part (columns, rows,
// truncated), spliced in by WriteJSON (databases_out.go).
type DBQueryOut struct {
	VersionID uuid.UUID
	Limit     int
	Out       json.RawMessage
}

// DatabaseQuery runs one read-only statement.
func (s *Service) DatabaseQuery(ctx context.Context, a Actor, id uuid.UUID, in DBQueryIn) (*DBQueryOut, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.SQL) == "" || len(in.SQL) > 1<<20 {
		return nil, errf(ErrInvalid, "sql is required (at most 1 MiB)")
	}
	if len(in.Params) > s.Databases.Limits.MaxParamsBytes {
		return nil, errf(ErrInvalid, "params are too large")
	}
	params, err := decodeParams(in.Params)
	if err != nil {
		return nil, err
	}
	names, err := sqlitedb.ParamNames(in.SQL)
	if err != nil {
		return nil, dbError(err, -1, "")
	}
	if err := checkParams(names, params); err != nil {
		return nil, err
	}
	start := time.Now()
	out, err := s.databaseQuery(ctx, a, n, in, params)
	s.dbNoteRead(ctx, a, n.ID, time.Since(start), in.SQL, err)
	return out, err
}

func (s *Service) databaseQuery(ctx context.Context, a Actor, n *Node, in DBQueryIn, params map[string]any) (*DBQueryOut, error) {
	lim := s.dbLimits()
	if in.Limit > 0 && in.Limit < lim.MaxRows {
		lim.MaxRows = in.Limit
	}
	blobs := sqlitedb.BlobsBase64
	if in.Blobs == "size" {
		blobs = sqlitedb.BlobsSize
	}
	r, vid, err := s.dbRead(ctx, a, n, in.VersionID, &sqlexec.Job{Kind: "query", SQL: in.SQL, Params: sqlexec.Values(params), Blobs: blobs, Limits: lim})
	if err != nil {
		return nil, err
	}
	s.dbAuditRead(ctx, a, n, vid, "query", in.SQL)
	out := &DBQueryOut{VersionID: vid, Out: r.Out, Limit: lim.MaxRows}
	if len(out.Out) == 0 {
		out.Out = json.RawMessage(`"columns":[],"rows":[],"truncated":false`)
	}
	return out, nil
}

type DBRowsIn struct {
	Table     string     `json:"table"`
	OrderBy   string     `json:"order_by"`
	Desc      bool       `json:"desc"`
	Offset    int        `json:"offset"`
	Limit     int        `json:"limit"`
	VersionID *uuid.UUID `json:"version_id"`
}

// DBRowsOut is a page of the grid. Out is the worker's part (table, type,
// columns, key_columns, keys, rows, total, truncated: the page stopped
// early at the result size limit, the next starts at offset + len(rows)).
type DBRowsOut struct {
	VersionID uuid.UUID
	Offset    int
	Limit     int
	Out       json.RawMessage
}

// dbMaxGridRows is the most rows one grid page asks for.
const dbMaxGridRows = 500

// DatabaseRows pages through one table or view for the grid. Identifiers
// come from the file's own schema, never from the request.
func (s *Service) DatabaseRows(ctx context.Context, a Actor, id uuid.UUID, in DBRowsIn) (*DBRowsOut, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	start := time.Now()
	out, err := s.databaseRows(ctx, a, n, in)
	s.dbNoteRead(ctx, a, n.ID, time.Since(start), "", err)
	return out, err
}

func (s *Service) databaseRows(ctx context.Context, a Actor, n *Node, in DBRowsIn) (*DBRowsOut, error) {
	limit := in.Limit
	switch {
	case limit <= 0:
		limit = 100
	case limit > dbMaxGridRows:
		limit = dbMaxGridRows // capped, not reset to the default
	}
	if in.Offset < 0 {
		in.Offset = 0
	}
	r, vid, err := s.dbRead(ctx, a, n, in.VersionID, &sqlexec.Job{Kind: "rows",
		Grid: sqlexec.GridIn{Table: in.Table, OrderBy: in.OrderBy, Desc: in.Desc, Offset: in.Offset, Limit: limit}})
	if err != nil {
		return nil, err
	}
	s.dbAuditRead(ctx, a, n, vid, "rows", "")
	if len(r.Out) == 0 {
		return nil, errors.New("database worker: no grid in its answer")
	}
	return &DBRowsOut{VersionID: vid, Offset: in.Offset, Limit: limit, Out: r.Out}, nil
}

// ---- changes ----

type DBChange struct {
	Seq           int64      `json:"seq"`
	VersionID     uuid.UUID  `json:"version_id"`
	BaseVersionID *uuid.UUID `json:"base_version_id"`
	// Kind: commit (a transaction, edit or migration) or replaced (the
	// file was replaced outside them: How is upload, webdav or restore).
	Kind        string    `json:"kind"`
	How         string    `json:"how,omitempty"`
	OperationID string    `json:"operation_id,omitempty"`
	Statements  []string  `json:"statements"`
	Operations  []string  `json:"operations"`
	Actor       *UserRef  `json:"actor"`
	At          time.Time `json:"at"`
}

// dbHeadReplaced records a head move outside the transaction path (how:
// upload | webdav | restore) in a database's change log, with its own
// kind, and emits database.replaced, in the transaction that moves the
// head (tx, before the move). A file the database API has never touched
// (no databases row) has no change log, and nothing is recorded; reading
// its change log once starts one.
func (s *Service) dbHeadReplaced(ctx context.Context, tx pgx.Tx, a Actor, nodeID, newVersion uuid.UUID, how string) error {
	var prev *uuid.UUID
	var name string
	err := tx.QueryRow(ctx, `SELECT n.current_version_id, n.name FROM nodes n JOIN databases d ON d.node_id = n.id WHERE n.id = $1`, nodeID).Scan(&prev, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if prev != nil && *prev == newVersion {
		return nil
	}
	var seq int64
	if err := tx.QueryRow(ctx, `UPDATE databases SET seq = seq + 1, updated_at = now() WHERE node_id = $1 RETURNING seq`, nodeID).Scan(&seq); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO database_commits (node_id, seq, kind, request_hash, version_id, base_version_id, statements, how, actor_id)
		VALUES ($1,$2,'replaced','',$3,$4,'{}',$5,$6)`, nodeID, seq, newVersion, prev, how, a.userID()); err != nil {
		return err
	}
	return s.emit(ctx, tx, a, EventIn{Type: "database.replaced", NodeID: &nodeID,
		Data: map[string]any{"name": name, "version_id": newVersion, "base_version_id": prev, "seq": seq, "how": how}})
}

type DBChanges struct {
	Items      []DBChange `json:"items"`
	NextCursor int64      `json:"next_cursor"`
	// More: the page stopped at its row or byte cap (limit,
	// limits.max_list_bytes) and the log goes on after NextCursor.
	More          bool      `json:"more"`
	Seq           int64     `json:"seq"`
	HeadVersionID uuid.UUID `json:"head_version_id"`
	// HeadCommitted: the log's last entry is the head. Every head move is
	// in the log (kind replaced for an upload, WebDAV save or restore), so
	// this is false only for a file whose log started after its last
	// replacement (a plain file never opened as a database before).
	HeadCommitted bool `json:"head_committed"`
}

// dbMaxChanges is the most change-log entries one call returns.
const dbMaxChanges = 1000

// DatabaseChanges lists commits after a cursor, oldest first.
func (s *Service) DatabaseChanges(ctx context.Context, a Actor, id uuid.UUID, after int64, limit int) (*DBChanges, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	switch {
	case limit <= 0:
		limit = 100
	case limit > dbMaxChanges:
		limit = dbMaxChanges // capped, not reset to the default
	}
	// Reading the log starts it: from now on every head move is in it.
	if _, err := s.DB.Exec(ctx, `INSERT INTO databases (node_id) VALUES ($1) ON CONFLICT DO NOTHING`, n.ID); err != nil {
		return nil, err
	}
	release, err := s.dbListSlot(ctx, a)
	if err != nil {
		return nil, err
	}
	defer release()
	items, next, more, err := s.dbChanges(ctx, n.ID, after, limit, s.dbListBytes(), false)
	if err != nil {
		return nil, err
	}
	st, err := s.dbSettingsOf(ctx, s.DB, n.ID)
	if err != nil {
		return nil, err
	}
	out := &DBChanges{Items: items, NextCursor: max(next, after), More: more, Seq: st.seq, HeadVersionID: n.CurrentVersion.ID}
	var last *uuid.UUID
	_ = s.DB.QueryRow(ctx, `SELECT version_id FROM database_commits WHERE node_id = $1 ORDER BY seq DESC LIMIT 1`, n.ID).Scan(&last)
	out.HeadCommitted = last != nil && *last == n.CurrentVersion.ID
	return out, nil
}

// dbChanges pages the change log: oldest first after the seq from, or
// newest first before it (newest; from 0: from the head). At most limit
// entries in bytes (encoded); next is the last seq given (from if none),
// more that the log goes on past it. The SQL asks for limit+1 rows and
// the page stops at the byte cap: never more than one page is read.
func (s *Service) dbChanges(ctx context.Context, nodeID uuid.UUID, from int64, limit, bytes int, newest bool) ([]DBChange, int64, bool, error) {
	cond, order := "c.seq > $2", "ASC"
	if newest {
		cond, order = "($2::bigint = 0 OR c.seq < $2)", "DESC"
	}
	rows, err := s.DB.Query(ctx, `SELECT c.seq, c.version_id, c.base_version_id, c.kind, coalesce(c.how, ''), coalesce(c.operation_id, ''),
			c.statements[1:$4], c.operations[1:$4], c.actor_id, u.name, c.created_at
		FROM database_commits c LEFT JOIN users u ON u.id = c.actor_id WHERE c.node_id = $1 AND `+cond+` ORDER BY c.seq `+order+` LIMIT $3`,
		nodeID, from, limit+1, dbLogMaxNames+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	out := []DBChange{}
	next := from
	page := dbPage{rows: limit, bytes: bytes}
	for rows.Next() {
		var c DBChange
		var aid *uuid.UUID
		var an *string
		if err := rows.Scan(&c.Seq, &c.VersionID, &c.BaseVersionID, &c.Kind, &c.How, &c.OperationID, &c.Statements, &c.Operations, &aid, &an, &c.At); err != nil {
			return nil, 0, false, err
		}
		if aid != nil && an != nil {
			c.Actor = &UserRef{ID: *aid, Name: *an}
		}
		c.Statements, c.Operations = dbClipNames(c.Statements), dbClipNames(c.Operations)
		if !page.fits(c) {
			break
		}
		next = c.Seq
		out = append(out, c)
	}
	return out, next, page.full, rows.Err()
}

// ---- statements ----

var statementName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

type DBStatementIn struct {
	Name        string `json:"name"`
	SQL         string `json:"sql"`
	Description string `json:"description"`
	Internal    bool   `json:"internal"`
}

func (s *Service) dbStatements(ctx context.Context, q querier, nodeID uuid.UUID) ([]DBStatement, error) {
	rows, err := q.Query(ctx, `SELECT st.name, st.sql, st.description, st.params, st.internal, st.updated_by, u.name, st.updated_at
		FROM database_statements st LEFT JOIN users u ON u.id = st.updated_by WHERE st.node_id = $1 ORDER BY st.name`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DBStatement{}
	for rows.Next() {
		var st DBStatement
		var by *uuid.UUID
		var name *string
		if err := rows.Scan(&st.Name, &st.SQL, &st.Description, &st.Params, &st.Internal, &by, &name, &st.UpdatedAt); err != nil {
			return nil, err
		}
		if by != nil && name != nil {
			st.UpdatedBy = &UserRef{ID: *by, Name: *name}
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// validateStatements checks names and SQL shape and returns each one's
// params; compiling against the schema is checkStatementsOn.
func validateStatements(in []DBStatementIn) ([]DBStatement, error) {
	if len(in) > 200 {
		return nil, errf(ErrInvalid, "at most 200 statements per database")
	}
	seen := map[string]bool{}
	out := make([]DBStatement, 0, len(in))
	for _, st := range in {
		if !statementName.MatchString(st.Name) {
			return nil, errf(ErrInvalid, fmt.Sprintf("statement name %q: letters, digits, _ . - (up to 64, starting with a letter)", st.Name))
		}
		if seen[st.Name] {
			return nil, errf(ErrInvalid, fmt.Sprintf("statement %q is listed twice", st.Name))
		}
		seen[st.Name] = true
		if len(st.SQL) > 64<<10 || len(st.Description) > 2000 {
			return nil, errf(ErrInvalid, fmt.Sprintf("statement %q is too long", st.Name))
		}
		if err := sqlitedb.SingleStatement(st.SQL); err != nil {
			return nil, dbError(err, -1, st.Name)
		}
		params, err := sqlitedb.ParamNames(st.SQL)
		if err != nil {
			return nil, dbError(err, -1, st.Name)
		}
		if params == nil {
			params = []string{}
		}
		out = append(out, DBStatement{Name: st.Name, SQL: strings.TrimSpace(st.SQL), Description: st.Description, Params: params, Internal: st.Internal})
	}
	return out, nil
}

// checkStatementsOn compiles each statement against the file at path as a
// write connection would run it (the authorizer included).
func (s *Service) checkStatementsOn(ctx context.Context, path string, sts []DBStatement) error {
	if len(sts) == 0 {
		return nil
	}
	job := &sqlexec.Job{Kind: "check", Path: path}
	for _, st := range sts {
		job.Check = append(job.Check, st.SQL)
	}
	_, err := s.dbJob(ctx, job, func(i int) (string, string) { return "statement", sts[i].Name })
	return err
}

func (s *Service) storeStatements(ctx context.Context, tx pgx.Tx, a Actor, nodeID uuid.UUID, sts []DBStatement) error {
	if _, err := tx.Exec(ctx, `INSERT INTO databases (node_id) VALUES ($1) ON CONFLICT DO NOTHING`, nodeID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM database_statements WHERE node_id = $1`, nodeID); err != nil {
		return err
	}
	for _, st := range sts {
		if _, err := tx.Exec(ctx, `INSERT INTO database_statements (node_id, name, sql, description, params, internal, updated_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			nodeID, st.Name, st.SQL, st.Description, st.Params, st.Internal, a.userID()); err != nil {
			return err
		}
	}
	return nil
}

// DBRegistry is a database's statements and operations, registered
// together.
type DBRegistry struct {
	Statements []DBStatement `json:"items"`
	Operations []DBOperation `json:"operations"`
}

// SetDatabaseStatements replaces the statements and, when ops is not nil,
// the operations (the manage right). With ops nil the operations stay,
// and must still fit the new statements.
func (s *Service) SetDatabaseStatements(ctx context.Context, a Actor, id uuid.UUID, in []DBStatementIn, ops []DBOperationIn) (out *DBRegistry, err error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return dbManageRight(a, c) })
	if err != nil {
		return nil, err
	}
	start := time.Now()
	defer func() {
		o, reason := dbOutcome(err)
		if err == nil {
			o = "committed"
		}
		names := []string{}
		for _, st := range in {
			names = append(names, st.Name)
		}
		for _, op := range ops {
			names = append(names, "operation:"+op.Name)
		}
		s.dbRecordOp(context.WithoutCancel(ctx), a, n.ID, dbOpRecord{kind: "statements", statements: names, outcome: o, reason: reason, run: time.Since(start)})
	}()
	sts, err := validateStatements(in)
	if err != nil {
		return nil, err
	}
	keepOps := ops == nil
	if keepOps {
		cur, err := s.dbRegisteredOps(ctx, s.DB, n.ID)
		if err != nil {
			return nil, err
		}
		for _, op := range cur {
			ops = append(ops, DBOperationIn{Name: op.Name, Description: op.Description, Params: op.Params, Steps: op.Steps, MinRole: op.MinRole, Principals: op.Principals})
		}
	}
	vops, err := validateOperations(ops, sts, s.Databases.Limits.MaxStatements)
	if err != nil {
		if keepOps {
			var e *Error
			if errors.As(err, &e) {
				e.Msg += " (send operations with the statements to change them too)"
			}
		}
		return nil, err
	}
	if err := s.dbWithCopy(ctx, a, n, nil, func(path string) error { return s.checkStatementsOn(ctx, path, sts) }); err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// The node's lock, as commits and uploads take it: a transaction
		// validated against the old registry can't publish across this.
		if err := lockDBNode(ctx, tx, n.ID); err != nil {
			return err
		}
		if err := s.storeStatements(ctx, tx, a, n.ID, sts); err != nil {
			return err
		}
		if err := s.storeOperations(ctx, tx, a, n.ID, vops); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE databases SET registry_seq = registry_seq + 1, updated_at = now() WHERE node_id = $1`, n.ID); err != nil {
			return err
		}
		names := make([]string, 0, len(sts))
		for _, st := range sts {
			names = append(names, st.Name)
		}
		opNames := make([]string, 0, len(vops))
		for _, op := range vops {
			opNames = append(opNames, op.Name)
		}
		return s.emit(ctx, tx, a, EventIn{Type: "database.statements_changed", NodeID: &n.ID, Override: n.overrideFor(RankManager),
			Data: map[string]any{"name": n.Name, "statements": names, "operations": opNames}})
	})
	if err != nil {
		return nil, err
	}
	return s.dbRegistry(ctx, n.ID)
}

func (s *Service) dbRegistry(ctx context.Context, nodeID uuid.UUID) (*DBRegistry, error) {
	sts, err := s.dbStatements(ctx, s.DB, nodeID)
	if err != nil {
		return nil, err
	}
	ops, err := s.dbRegisteredOps(ctx, s.DB, nodeID)
	if err != nil {
		return nil, err
	}
	return &DBRegistry{Statements: sts, Operations: ops}, nil
}

// lockDBNode takes the node's row lock (the one upload completion and a
// commit's publish take) for the rest of tx.
func lockDBNode(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var x uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM nodes WHERE id = $1 AND trashed_at IS NULL FOR NO KEY UPDATE`, id).Scan(&x)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// dbWithCopy runs fn on a private copy of a version (the head by default),
// holding a copy slot.
func (s *Service) dbWithCopy(ctx context.Context, a Actor, n *Node, versionID *uuid.UUID, fn func(path string) error) error {
	release, err := s.Databases.copies.take(ctx, dbActorKey(a))
	if err != nil {
		return err
	}
	defer release()
	v, err := s.dbVersionOf(ctx, s.DB, n.ID, versionID)
	if err != nil {
		return err
	}
	src, done, err := s.dbFile(ctx, v)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(s.Databases.dir, "check-")
	if err != nil {
		done()
		return err
	}
	defer os.RemoveAll(work)
	path := filepath.Join(work, "db.sqlite")
	err = copyFile(src, path)
	done()
	if err != nil {
		return err
	}
	return fn(path)
}

// ---- settings ----

type DBSettingsIn struct {
	EditorsEditRows *bool `json:"editors_edit_rows"`
	Protected       *bool `json:"protected"`
}

func (s *Service) SetDatabaseSettings(ctx context.Context, a Actor, id uuid.UUID, in DBSettingsIn) (*DBInfo, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return dbManageRight(a, c) })
	if err != nil {
		return nil, err
	}
	if in.EditorsEditRows == nil && in.Protected == nil {
		return nil, errf(ErrInvalid, "nothing to change (editors_edit_rows, protected)")
	}
	changed := []string{}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Under the node's lock: a protection switch and a plain upload or
		// an edit's publish (which re-checks the setting) serialise.
		if err := lockDBNode(ctx, tx, n.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO databases (node_id) VALUES ($1) ON CONFLICT DO NOTHING`, n.ID); err != nil {
			return err
		}
		data := map[string]any{"name": n.Name}
		if v := in.EditorsEditRows; v != nil {
			if _, err := tx.Exec(ctx, `UPDATE databases SET editors_edit_rows = $2, updated_at = now() WHERE node_id = $1`, n.ID, *v); err != nil {
				return err
			}
			data["editors_edit_rows"], changed = *v, append(changed, "editors_edit_rows")
		}
		if v := in.Protected; v != nil {
			if _, err := tx.Exec(ctx, `UPDATE databases SET protected = $2, updated_at = now() WHERE node_id = $1`, n.ID, *v); err != nil {
				return err
			}
			st, err := s.dbSettingsOf(ctx, tx, n.ID)
			if err != nil {
				return err
			}
			if !*v && st.protected {
				return errf(ErrInvalid, "a database with registered statements is always protected; remove its statements first")
			}
			data["protected"], changed = st.protected, append(changed, "protected")
		}
		return s.emit(ctx, tx, a, EventIn{Type: "database.settings_changed", NodeID: &n.ID, Override: n.overrideFor(RankManager), Data: data})
	})
	o, reason := dbOutcome(err)
	if err == nil {
		o = "committed"
	}
	s.dbRecordOp(context.WithoutCancel(ctx), a, n.ID, dbOpRecord{kind: "settings", statements: changed, outcome: o, reason: reason})
	if err != nil {
		return nil, err
	}
	return s.dbInfo(ctx, a, id, nil, false)
}

// ---- writes ----

// DBCallIn is one call of a transaction: a registered statement (Name)
// with params, or with ParamSets (it runs once per set), or a registered
// operation (Operation) with its params.
type DBCallIn struct {
	Name      string            `json:"name,omitempty"`
	Operation string            `json:"operation,omitempty"`
	Params    json.RawMessage   `json:"params,omitempty"`
	ParamSets []json.RawMessage `json:"param_sets,omitempty"`
}

type DBTransactionIn struct {
	OperationID   string     `json:"operation_id"`
	BaseVersionID *uuid.UUID `json:"base_version_id"`
	Statements    []DBCallIn `json:"statements"`
}

// DatabaseTransaction runs registered statements and operations as one
// transaction. A retry of a committed operation_id is answered from the
// commit before the calls are checked against today's registry.
func (s *Service) DatabaseTransaction(ctx context.Context, a Actor, id uuid.UUID, in DBTransactionIn) (*DBCommit, error) {
	n, op, prior, err := s.prepareTransaction(ctx, a, id, in, true)
	if prior != nil || err != nil {
		return prior, err
	}
	return s.dbCommit(ctx, a, n, op)
}

// checkTransaction is DatabaseTransaction's every check for a (its right
// on the database, the request, each operation's grant: min_role and
// principals, dbMayCall), without a replay and without running anything:
// what a's own request would be refused for before it ran.
func (s *Service) checkTransaction(ctx context.Context, a Actor, id uuid.UUID, in DBTransactionIn) error {
	n, _, _, err := s.prepareTransaction(ctx, a, id, in, false)
	if err != nil {
		return err
	}
	return checkUnsealed(ctx, s.DB, n.ID, false) // dbCommit's
}

// prepareTransaction checks and plans a transaction; with replay, a commit
// this operation id already made is answered instead (prior).
func (s *Service) prepareTransaction(ctx context.Context, a Actor, id uuid.UUID, in DBTransactionIn, replay bool) (*Node, *dbOp, *DBCommit, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Write })
	if err != nil {
		return nil, nil, nil, err
	}
	l := s.Databases.Limits
	if len(in.Statements) == 0 || len(in.Statements) > l.MaxStatements {
		return nil, nil, nil, errf(ErrInvalid, fmt.Sprintf("send 1 to %d statements", l.MaxStatements))
	}
	calls, hashed, err := s.decodeCalls(in.Statements)
	if err != nil {
		return nil, nil, nil, err
	}
	op := &dbOp{kind: "transaction", operationID: in.OperationID, base: in.BaseVersionID, mode: sqlitedb.Write,
		hash: requestHash([]any{"transaction", in.BaseVersionID, hashed})}
	if err := checkOperationID(op.operationID); err != nil {
		return nil, nil, nil, err
	}
	// The replay first: the statements or operations it ran may have been
	// renamed or removed since, and the answer is still that commit.
	if replay {
		if prior, err := s.dbPrior(ctx, s.DB, a, n.ID, op); prior != nil || err != nil {
			if prior != nil {
				s.dbRecordOp(context.WithoutCancel(ctx), a, n.ID, dbOpRecord{kind: "transaction", statements: prior.statementNames(), operationID: op.operationID,
					outcome: "replayed", version: &prior.VersionID})
			}
			return nil, nil, prior, err
		}
	}
	var registrySeq int64
	if err := s.DB.QueryRow(ctx, `SELECT coalesce((SELECT registry_seq FROM databases WHERE node_id = $1), 0)`, n.ID).Scan(&registrySeq); err != nil {
		return nil, nil, nil, err
	}
	sts, err := s.dbStatements(ctx, s.DB, n.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	ops, err := s.dbRegisteredOps(ctx, s.DB, n.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	plan, err := s.planCalls(ctx, a, n, calls, sts, ops)
	if err != nil {
		return nil, nil, nil, err
	}
	op.names, op.steps, op.logNames, op.operations, op.registrySeq = plan.stepNames, plan.steps, plan.statements, plan.operations, &registrySeq
	op.group, op.callNames, op.sqls = plan.group, plan.callNames, plan.sqls
	// The worker folds the step results into one per call (reply.go).
	op.plan = &sqlexec.ResultPlan{Names: plan.stepNames, Group: plan.group, OpStep: plan.opStep, StepsOf: plan.stepsOf, CallNames: plan.callNames}
	return n, op, nil, nil
}

// statementNames lists the statement names a commit logged.
func (c *DBCommit) statementNames() []string {
	if c.names == nil {
		return []string{}
	}
	return c.names
}

type DBEditIn struct {
	Op     string          `json:"op"` // insert | update | delete
	Table  string          `json:"table"`
	Key    json.RawMessage `json:"key"`
	Values json.RawMessage `json:"values"`
}

type DBEditsIn struct {
	OperationID   string     `json:"operation_id"`
	BaseVersionID *uuid.UUID `json:"base_version_id"`
	Edits         []DBEditIn `json:"edits"`
}

// DatabaseEdits applies grid row edits as one transaction. The drive
// writes the SQL from the table's real schema.
func (s *Service) DatabaseEdits(ctx context.Context, a Actor, id uuid.UUID, in DBEditsIn) (*DBCommit, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	if err != nil {
		return nil, err
	}
	st, err := s.dbSettingsOf(ctx, s.DB, n.ID)
	if err != nil {
		return nil, err
	}
	if !s.dbCan(a, n, st).EditRows {
		return nil, errf(ErrForbidden, "you can't edit rows of this database directly")
	}
	if in.BaseVersionID == nil {
		return nil, errf(ErrInvalid, "base_version_id is required: the version the edits were made on")
	}
	l := s.Databases.Limits
	if len(in.Edits) == 0 || len(in.Edits) > dbMaxEdits(l) {
		return nil, errf(ErrInvalid, fmt.Sprintf("send 1 to %d edits", dbMaxEdits(l)))
	}
	steps := make([]sqlexec.Step, 0, len(in.Edits))
	names := make([]string, 0, len(in.Edits))
	hashed := []any{}
	size := 0
	for i, e := range in.Edits {
		size += len(e.Key) + len(e.Values)
		if size > l.MaxParamsBytes*4 {
			return nil, errf(ErrInvalid, "the edits are too large")
		}
		key, err := decodeParams(e.Key)
		if err != nil {
			return nil, err
		}
		values, err := decodeParams(e.Values)
		if err != nil {
			return nil, err
		}
		switch e.Op {
		case "insert":
		case "update":
			if len(values) == 0 {
				return nil, errf(ErrInvalid, fmt.Sprintf("edit %d: an update needs values", i+1))
			}
			fallthrough
		case "delete":
			if len(key) == 0 {
				return nil, errf(ErrInvalid, fmt.Sprintf("edit %d: %s needs the row's key", i+1, e.Op))
			}
		default:
			return nil, errf(ErrInvalid, fmt.Sprintf("edit %d: op is insert, update or delete", i+1))
		}
		steps = append(steps, sqlexec.Step{Edit: &sqlexec.Edit{Op: e.Op, Table: e.Table, Key: sqlexec.Values(key), Values: sqlexec.Values(values)}})
		names = append(names, "direct:"+e.Op+":"+e.Table)
		hashed = append(hashed, []any{e.Op, e.Table, canonical(key), canonical(values)})
	}
	// The log keeps each distinct edit kind and table once, with a count.
	logNames := dbLogNames(names)
	if err := dbLogCheck(logNames, nil); err != nil {
		return nil, err
	}
	// The worker writes each edit's SQL from the table's real schema
	// (sqlexec.EditSQL) and wants an update or delete to find its row.
	op := &dbOp{kind: "edit", operationID: in.OperationID, base: in.BaseVersionID, mode: sqlitedb.Write, names: names, logNames: logNames,
		hash: requestHash([]any{"edits", in.BaseVersionID, hashed}), steps: steps, label: "edit", editRows: true,
		plan: &sqlexec.ResultPlan{Names: names}}
	return s.dbCommit(ctx, a, n, op)
}

type DBMigrateIn struct {
	OperationID   string     `json:"operation_id"`
	BaseVersionID *uuid.UUID `json:"base_version_id"`
	SQL           string     `json:"sql"`
}

// DatabaseMigrate runs an arbitrary script (the manage right).
func (s *Service) DatabaseMigrate(ctx context.Context, a Actor, id uuid.UUID, in DBMigrateIn) (*DBCommit, error) {
	n, err := s.dbRequire(ctx, a, id, func(c Can) bool { return dbManageRight(a, c) })
	if err != nil {
		return nil, err
	}
	stmts, err := scriptStatements(in.SQL)
	if err != nil {
		return nil, err
	}
	steps := make([]sqlexec.Step, 0, len(stmts))
	for _, q := range stmts {
		steps = append(steps, sqlexec.Step{SQL: q})
	}
	op := &dbOp{kind: "migrate", operationID: in.OperationID, base: in.BaseVersionID, mode: sqlitedb.Manage, names: []string{"migrate"},
		hash: requestHash([]any{"migrate", in.BaseVersionID, in.SQL}), steps: steps,
		plan: &sqlexec.ResultPlan{Total: "migrate"}} // one result: the totals
	return s.dbCommit(ctx, a, n, op)
}

// scriptStatements splits a script and drops its own BEGIN/COMMIT.
func scriptStatements(script string) ([]string, error) {
	if strings.TrimSpace(script) == "" || len(script) > 1<<20 {
		return nil, errf(ErrInvalid, "sql is required (at most 1 MiB)")
	}
	all, err := sqlitedb.SplitScript(script)
	if err != nil {
		return nil, dbError(err, -1, "")
	}
	out := all[:0]
	for _, q := range all {
		if !sqlitedb.IsTransactionControl(q) {
			out = append(out, q)
		}
	}
	if len(out) > 10000 {
		return nil, errf(ErrInvalid, "the script has over 10,000 statements")
	}
	return out, nil
}

// ---- create ----

type DBCreateIn struct {
	Name       string          `json:"name"`
	SchemaSQL  string          `json:"schema_sql"`
	Statements []DBStatementIn `json:"statements"`
	// Operations are registered with the statements, in the same
	// transaction as the database (spec S-27).
	Operations      []DBOperationIn `json:"operations"`
	EditorsEditRows bool            `json:"editors_edit_rows"`
	// Protected switches protection on; a database created with
	// statements is protected anyway.
	Protected   bool   `json:"protected"`
	OperationID string `json:"operation_id"`
}

// dbCreateScope is whose operation_ids a create's is unique among: the
// creator (a user, a service, a link).
func dbCreateScope(a Actor) string {
	scope := a.kind()
	for _, id := range []*uuid.UUID{a.userID(), a.LinkID} {
		if id != nil {
			scope += "/" + id.String()
		}
	}
	return scope
}

// dbPriorCreate answers a create retried with the same operation_id.
func (s *Service) dbPriorCreate(ctx context.Context, a Actor, opID, hash string) (*DBInfo, error) {
	var node uuid.UUID
	var prior string
	err := s.DB.QueryRow(ctx, `SELECT node_id, request_hash FROM database_creates WHERE scope = $1 AND operation_id = $2`,
		dbCreateScope(a), opID).Scan(&node, &prior)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if prior != hash {
		return nil, errf(ErrOperationReused, "that operation_id was already used to create a different database")
	}
	info, err := s.dbInfo(ctx, a, node, nil, false)
	if err != nil {
		return nil, err
	}
	info.Replayed = true
	return info, nil
}

// CreateDatabase makes a new database file in a folder, optionally from a
// schema script, with its first statement set. It is commit seq 1.
// createDatabaseGate is CreateDatabase's checks of who asks and where,
// before any file is built.
func (s *Service) createDatabaseGate(ctx context.Context, q querier, a Actor, parentID uuid.UUID, raw string) (*Node, string, error) {
	if err := s.dbOn(); err != nil {
		return nil, "", err
	}
	parent, err := s.require(ctx, q, a, parentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, "", err
	}
	if parent.Kind != "folder" {
		return nil, "", errf(ErrInvalid, "databases are created in a folder")
	}
	name, err := ValidateName(raw)
	if err != nil {
		return nil, "", err
	}
	if !IsDatabaseName(name) {
		return nil, "", errf(ErrInvalid, "a database's name ends in .sqlite, .sqlite3, .db or .db3")
	}
	if err := checkUnsealed(ctx, q, parent.ID, false); err != nil {
		return nil, "", err
	}
	return parent, name, nil
}

// rehearseCreateDatabase is CreateDatabase's checks that depend on who
// asks (the gate, and the tag rules its transaction applies), for a; the
// rest (the schema, the quota, the name) are the request's and are made
// again by the create itself.
func (s *Service) rehearseCreateDatabase(ctx context.Context, a Actor, parentID uuid.UUID, name string) error {
	return s.rehearse(ctx, func(ctx context.Context, tx pgx.Tx) error {
		parent, name, err := s.createDatabaseGate(ctx, tx, a, parentID, name)
		if err != nil {
			return err
		}
		// As CreateDatabase: a new item, refused in a managed folder.
		if err := s.guardTree(ctx, tx, a, parent.ID, name, "added here", false); err != nil {
			return err
		}
		return s.inheritWriteAllowed(ctx, tx, a, parent.ID, nil, nil)
	})
}

func (s *Service) CreateDatabase(ctx context.Context, a Actor, parentID uuid.UUID, in DBCreateIn) (info *DBInfo, err error) {
	parent, name, err := s.createDatabaseGate(ctx, s.DB, a, parentID, in.Name)
	if err != nil {
		return nil, err
	}
	// A new database is a new item: refused in a managed folder before any
	// work (the insert checks and records again).
	if err := s.guardTree(ctx, s.DB, a, parent.ID, name, "added here", false); err != nil {
		return nil, err
	}
	var stmts []string
	if strings.TrimSpace(in.SchemaSQL) != "" {
		if stmts, err = scriptStatements(in.SchemaSQL); err != nil {
			return nil, err
		}
	}
	sts, err := validateStatements(in.Statements)
	if err != nil {
		return nil, err
	}
	vops, err := validateOperations(in.Operations, sts, s.Databases.Limits.MaxStatements)
	if err != nil {
		return nil, err
	}
	nodeID, vid := newID(), newID()
	opID := in.OperationID
	if opID == "" {
		opID = "create:" + nodeID.String()
	}
	if err := checkOperationID(opID); err != nil {
		return nil, err
	}
	hashed := []any{"create", parent.ID, name, in.SchemaSQL, in.Statements, in.EditorsEditRows, in.Protected}
	if len(in.Operations) > 0 {
		hashed = append(hashed, in.Operations) // a create without them hashes as it always did
	}
	hash := requestHash(hashed)
	if in.OperationID != "" {
		if prior, err := s.dbPriorCreate(ctx, a, opID, hash); prior != nil || err != nil {
			return prior, err
		}
	}
	start := time.Now()
	recNode := uuid.Nil
	defer func() {
		if recNode != uuid.Nil {
			o, reason := dbOutcome(err)
			if err == nil {
				o = "committed"
			}
			s.dbRecordOp(context.WithoutCancel(ctx), a, recNode, dbOpRecord{kind: "create", statements: []string{"create"}, operationID: opID,
				outcome: o, reason: reason, version: &vid, attempts: 1, run: time.Since(start)})
		}
	}()
	release, err := s.Databases.copies.take(ctx, dbActorKey(a))
	if err != nil {
		return nil, err
	}
	defer release()
	work, err := os.MkdirTemp(s.Databases.dir, "create-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	path := filepath.Join(work, "db.sqlite")
	op := &dbOp{kind: "create", operationID: opID, mode: sqlitedb.Manage, names: []string{"create"}, hash: hash}
	if err := s.buildDatabase(ctx, path, stmts); err != nil {
		return nil, err
	}
	if err := s.checkStatementsOn(ctx, path, sts); err != nil {
		return nil, err
	}
	key := "objects/" + vid.String()
	const mime = "application/vnd.sqlite3"
	size, sum, err := s.dbUpload(ctx, path, key, mime, "the new database is over the size limit")
	if err != nil {
		return nil, err
	}
	n := &Node{ID: nodeID, Kind: "file", Name: name, Mime: mime, ParentID: &parent.ID}
	c := &DBCommit{OperationID: opID, NodeID: nodeID, VersionID: vid, Attempts: 1, Statements: json.RawMessage(`[{"name":"create","changes":0,"last_insert_rowid":0}]`)}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// The operation id is claimed first: a concurrent retry of this
		// create blocks here until this one ends, then finds it.
		if in.OperationID != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO database_creates (scope, operation_id, request_hash, node_id) VALUES ($1, $2, $3, $4)`,
				dbCreateScope(a), opID, hash, nodeID); err != nil {
				if isUnique(err) {
					return errCreateRaced
				}
				return err
			}
		}
		if h := s.Databases.BeforeCreate; h != nil {
			h(opID)
		}
		if err := checkUnsealed(ctx, tx, parent.ID, false); err != nil {
			return err
		}
		if err := s.checkQuota(ctx, tx, parent.ID, size); err != nil {
			return err
		}
		if err := s.inheritWriteAllowed(ctx, tx, a, parent.ID, nil, nil); err != nil {
			return err
		}
		if err := s.insertNode(ctx, tx, a, nodeID, parent.ID, "file", name, mime); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "an item with that name already exists")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, sha256, status, created_by, ready_at, immutable_object)
			VALUES ($1,$2,1,$3,$4,$5,$6,'ready',$7,now(),true)`, vid, nodeID, key, size, mime, sum, a.userID()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = $2, size = $3, mime = $4, updated_at = now() WHERE id = $1`,
			nodeID, vid, size, mime); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO databases (node_id, editors_edit_rows, protected) VALUES ($1, $2, $3)`, nodeID, in.EditorsEditRows, in.Protected); err != nil {
			return err
		}
		if err := s.storeStatements(ctx, tx, a, nodeID, sts); err != nil {
			return err
		}
		if err := s.storeOperations(ctx, tx, a, nodeID, vops); err != nil {
			return err
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "file.created", NodeID: &nodeID, Data: map[string]any{"name": name, "parent_id": parent.ID,
			"version_id": vid, "version": 1, "size": size, "mime": mime}}); err != nil {
			return err
		}
		// Indexed like any new file (the extract job reads its text).
		if err := enqueue(ctx, tx, "extract", map[string]any{"version_id": vid}); err != nil {
			return err
		}
		return s.dbRecordCommit(ctx, tx, a, n, op, c, 1)
	})
	if errors.Is(err, errCreateRaced) {
		// The same create, retried while the first was running: the first
		// one won.
		_ = s.Blob.Delete(context.WithoutCancel(ctx), key)
		return s.dbPriorCreate(ctx, a, opID, hash)
	}
	if err != nil {
		_ = s.Blob.Delete(context.WithoutCancel(ctx), key)
		return nil, err
	}
	recNode = nodeID
	s.Databases.cache.put(vid, path)
	return s.dbInfo(ctx, a, nodeID, nil, false)
}

// buildDatabase makes a new file at path from a schema script, in a worker.
func (s *Service) buildDatabase(ctx context.Context, path string, stmts []string) error {
	job := &sqlexec.Job{Kind: "write", Path: path, Mode: sqlitedb.Manage, Create: true}
	for _, q := range stmts {
		job.Steps = append(job.Steps, sqlexec.Step{SQL: q})
	}
	_, err := s.dbJob(ctx, job, func(int) (string, string) { return "statement", "schema" })
	return err
}
