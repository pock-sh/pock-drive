//go:build !js

// Package sqlitedb runs SQL on one private SQLite file under a hardened
// connection: an authorizer allowlist per mode (always on, also for the
// drive's own statements), defensive mode, no attached databases, no
// extensions, no temp files on disk, no virtual-table modules (so no
// virtual table from the file can run), low
// engine limits, and size, time and result limits (docs/databases.md,
// "Safety"). The drive runs it only inside a database worker process
// (package sqlexec), which is killed at its deadline and has its own memory
// cap; every caller gives it a file nobody else has open.
package sqlitedb

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"modernc.org/libc"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Mode is what user SQL on a connection may do.
type Mode int

const (
	// Read runs one SELECT-like statement on a read-only, immutable file.
	Read Mode = iota
	// Write adds INSERT, UPDATE and DELETE (named statements, row edits).
	Write
	// Manage adds schema changes (migrations, a new database's schema).
	Manage
)

func (m Mode) String() string {
	switch m {
	case Read:
		return "read"
	case Write:
		return "write"
	}
	return "manage"
}

// Limits bound one connection's work.
type Limits struct {
	MaxBytes       int64         // the file may not grow past this
	Statement      time.Duration // one statement
	MaxRows        int           // rows one statement may return
	MaxResultBytes int           // bytes (as JSON, roughly) one statement may return
	MaxValue       int           // the largest string or BLOB (SQLITE_LIMIT_LENGTH)
}

// Engine limits every connection gets (docs/databases.md, "Limits"). They
// bound what one statement can make SQLite do; memory itself is bounded by
// the heap limit of the worker process (SetHeapLimit).
const (
	DefaultMaxValue  = 8 << 20 // SQLITE_LIMIT_LENGTH unless Limits.MaxValue
	limitSQLLength   = 1 << 20 // the API takes SQL up to 1 MiB
	limitColumns     = 1000    // columns in a table, result, index, ORDER BY
	limitExprDepth   = 100     // expression tree depth
	limitCompound    = 50      // terms in a compound SELECT
	limitVDBEOps     = 100_000 // opcodes in one prepared statement
	limitFunctionArg = 100     // arguments to one function
	limitLikePattern = 1000    // bytes in a LIKE or GLOB pattern
	limitVariables   = 999     // bound parameters
	limitTriggers    = 16      // trigger recursion depth
	cachePagesKiB    = 2048    // page cache per connection
)

// Errors callers map to responses.
var (
	ErrNotDatabase    = errors.New("not a SQLite database")
	ErrTimeout        = errors.New("statement timed out")
	ErrFull           = errors.New("database is full")
	ErrNoMemory       = errors.New("the statement needed more memory than allowed")
	ErrTooBig         = errors.New("a string or BLOB is over the value size limit")
	ErrResultTooLarge = errors.New("one row is larger than the result size limit")
)

// SQLError is SQLite refusing a statement (syntax, constraint, authorizer).
type SQLError struct{ Msg string }

func (e *SQLError) Error() string { return e.Msg }

// Magic is the first 16 bytes of every SQLite 3 database file.
var Magic = []byte("SQLite format 3\x00")

// IsSQLite reports whether the file starts with the SQLite header.
func IsSQLite(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(Magic))
	if _, err := io.ReadFull(f, b); err != nil {
		return false
	}
	return bytes.Equal(b, Magic)
}

// SetHeapLimit caps all SQLite memory in this process (sqlite3_hard_heap_limit64):
// an allocation past hard fails and the statement ends with SQLITE_NOMEM
// (ErrNoMemory); past soft SQLite first gives back cache. It turns memory
// statistics on, which works only before SQLite is initialised, so call it
// before the first Open. The database worker process calls it at start.
func SetHeapLimit(hard, soft int64) error {
	tls := libc.NewTLS()
	defer tls.Close()
	if rc := sqlite3.Xsqlite3_shutdown(tls); rc != sqlite3.SQLITE_OK {
		return fmt.Errorf("sqlite shutdown: %d", rc)
	}
	va := libc.NewVaList(int32(1))
	rc := sqlite3.Xsqlite3_config(tls, sqlite3.SQLITE_CONFIG_MEMSTATUS, va)
	libc.Xfree(tls, va)
	if rc != sqlite3.SQLITE_OK {
		return fmt.Errorf("sqlite memstatus: %d", rc)
	}
	if rc := sqlite3.Xsqlite3_initialize(tls); rc != sqlite3.SQLITE_OK {
		return fmt.Errorf("sqlite initialize: %d", rc)
	}
	sqlite3.Xsqlite3_hard_heap_limit64(tls, hard)
	sqlite3.Xsqlite3_soft_heap_limit64(tls, soft)
	return nil
}

// MemoryUsed is SQLite's memory in use (0 unless SetHeapLimit ran).
func MemoryUsed() int64 {
	tls := libc.NewTLS()
	defer tls.Close()
	return sqlite3.Xsqlite3_memory_used(tls)
}

// MemoryHighwater is the most SQLite memory in use at once so far.
func MemoryHighwater() int64 {
	tls := libc.NewTLS()
	defer tls.Close()
	return sqlite3.Xsqlite3_memory_highwater(tls, 0)
}

// HeapLimit is the hard heap limit in force (0: none).
func HeapLimit() int64 {
	tls := libc.NewTLS()
	defer tls.Close()
	return sqlite3.Xsqlite3_hard_heap_limit64(tls, -1)
}

// layers lets the package's tests remove one safety layer at a time and
// show that a test fails without it (sqlitedb_test.go, "layers"). Nothing
// else touches it.
var layers struct {
	noAuthorizer, noReadOnly, noQueryOnly, noDefensive, fileTemp, attach, trustedSchema bool
	noVirtualDeny                                                                       bool // the authorizer lets virtual tables be read and written
	noListVirtual                                                                       bool // virtual tables are not found from SQLite's table_list
	noTextVirtual                                                                       bool // virtual tables are not found from the schema text
	alterAnyMode                                                                        bool // ALTER TABLE is authorised in any mode
	keepModules                                                                         bool // the connection keeps every virtual-table module (no sqlite3_drop_modules)
	// alterFunctionsAnyMode: the engine's rename functions are allowed in
	// any mode (tests use it to reach the ALTER rule on its own).
	alterFunctionsAnyMode bool
}

// DB is one hardened connection to one file.
type DB struct {
	db   *sql.DB
	conn *sql.Conn
	pol  *policy
	lim  Limits
	// jsonRows: Query and Exec return their rows as JSON (Result.JSON),
	// counted at their real size, instead of as values.
	jsonRows bool
}

// SetJSONRows makes Query and Exec return rows as one JSON array
// (Result.JSON) whose real size is what MaxResultBytes counts; Rows stays
// nil. A worker's reply is then bytes, not values to decode.
func (d *DB) SetJSONRows(on bool) { d.jsonRows = on }

// Open opens path for mode. create makes a new empty file (Manage only).
func Open(ctx context.Context, path string, mode Mode, lim Limits, create bool) (*DB, error) {
	if lim.MaxValue <= 0 {
		lim.MaxValue = DefaultMaxValue
	}
	q := url.Values{}
	if !layers.noDefensive {
		q.Set("_defensive", "1")
	}
	switch {
	case mode == Read && !layers.noReadOnly:
		q.Set("mode", "ro")
		q.Set("immutable", "1")
	case create:
		q.Set("mode", "rwc")
	default:
		q.Set("mode", "rw")
	}
	if !create && !IsSQLite(path) {
		return nil, ErrNotDatabase
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, classify(err)
	}
	d := &DB{db: db, conn: conn, pol: &policy{mode: mode, virtual: map[string]bool{}, shadow: map[string]bool{}}, lim: lim}
	if err := d.harden(ctx, mode); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// keptModules are the only virtual-table modules a connection keeps:
// eponymous-only table-valued functions whose rows come from their
// arguments, never from tables in the file (no xCreate, no shadow tables).
// pragma_* table-valued functions are not in the list because SQLite
// registers each on first use, after the drop.
var keptModules = []string{"json_each", "json_tree"}

// dropModules removes every other virtual-table module (fts3/4/5, rtree,
// geopoly, dbstat, sqlite_dbpage, fts5vocab, ...) from the connection with
// sqlite3_drop_modules, before any statement touches the file's schema. A
// virtual table the file defines then can't be connected: preparing
// anything that reaches it (a SELECT, a view, a trigger, table_info,
// integrity_check, SQLite's own table_list column probe) fails with "no
// such module" before any module code runs, so no module ever parses the
// file's shadow data (docs/databases.md, "Virtual tables").
//
// modernc.org/sqlite has no exported handle, so the sqlite3* is read from
// its connection's unexported db field (by reflection, read-only); Open
// fails if that ever stops working.
func dropModules(c *sql.Conn) error {
	return c.Raw(func(dc any) error {
		v := reflect.ValueOf(dc)
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return fmt.Errorf("sqlite: cannot drop modules from %T", dc)
		}
		f := v.FieldByName("db")
		if !f.IsValid() || f.Kind() != reflect.Uintptr || f.Uint() == 0 {
			return fmt.Errorf("sqlite: no connection handle in %T", dc)
		}
		tls := libc.NewTLS()
		defer tls.Close()
		names := make([]uintptr, 0, len(keptModules)+1)
		defer func() {
			for _, p := range names {
				libc.Xfree(tls, p)
			}
		}()
		for _, m := range keptModules {
			p, err := libc.CString(m)
			if err != nil {
				return err
			}
			names = append(names, p)
		}
		list := append(append(make([]uintptr, 0, len(names)+1), names...), 0)
		var pin runtime.Pinner
		pin.Pin(&list[0])
		defer pin.Unpin()
		if rc := sqlite3.Xsqlite3_drop_modules(tls, uintptr(f.Uint()), uintptr(unsafe.Pointer(&list[0]))); rc != sqlite3.SQLITE_OK {
			return fmt.Errorf("sqlite drop modules: %d", rc)
		}
		return nil
	})
}

func (d *DB) harden(ctx context.Context, mode Mode) error {
	if !layers.keepModules {
		if err := dropModules(d.conn); err != nil {
			return err
		}
	}
	pragmas := []string{
		"PRAGMA trusted_schema = OFF",
		"PRAGMA temp_store = MEMORY", // sorts and temp b-trees never touch disk; their memory counts against the heap limit
		"PRAGMA cell_size_check = ON",
		"PRAGMA mmap_size = 0",
		fmt.Sprintf("PRAGMA cache_size = -%d", cachePagesKiB),
	}
	if layers.trustedSchema {
		pragmas[0] = "PRAGMA trusted_schema = ON"
	}
	if layers.fileTemp {
		pragmas[1] = "PRAGMA temp_store = FILE"
	}
	if mode == Read {
		if !layers.noQueryOnly {
			pragmas = append(pragmas, "PRAGMA query_only = ON")
		}
	} else {
		pragmas = append(pragmas, "PRAGMA foreign_keys = ON", "PRAGMA journal_mode = DELETE", "PRAGMA locking_mode = EXCLUSIVE")
	}
	for _, p := range pragmas {
		if _, err := d.conn.ExecContext(ctx, p); err != nil {
			return classify(err)
		}
	}
	if mode != Read && d.lim.MaxBytes > 0 {
		var pageSize int64
		if err := d.conn.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
			return classify(err)
		}
		if _, err := d.conn.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count = %d", max(1, d.lim.MaxBytes/pageSize))); err != nil {
			return classify(err)
		}
	}
	attached := 0
	if layers.attach {
		attached = 10
	}
	for id, v := range map[int]int{
		sqlite3.SQLITE_LIMIT_ATTACHED:            attached,
		sqlite3.SQLITE_LIMIT_LENGTH:              d.lim.MaxValue,
		sqlite3.SQLITE_LIMIT_SQL_LENGTH:          limitSQLLength,
		sqlite3.SQLITE_LIMIT_COLUMN:              limitColumns,
		sqlite3.SQLITE_LIMIT_EXPR_DEPTH:          limitExprDepth,
		sqlite3.SQLITE_LIMIT_COMPOUND_SELECT:     limitCompound,
		sqlite3.SQLITE_LIMIT_VDBE_OP:             limitVDBEOps,
		sqlite3.SQLITE_LIMIT_FUNCTION_ARG:        limitFunctionArg,
		sqlite3.SQLITE_LIMIT_LIKE_PATTERN_LENGTH: limitLikePattern,
		sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER:     limitVariables,
		sqlite3.SQLITE_LIMIT_TRIGGER_DEPTH:       limitTriggers,
		sqlite3.SQLITE_LIMIT_WORKER_THREADS:      0,
	} {
		if _, err := sqlite.Limit(d.conn, id, v); err != nil {
			return err
		}
	}
	if !layers.noAuthorizer {
		if err := d.conn.Raw(func(dc any) error {
			r, ok := dc.(sqlite.AuthorizerRegisterer)
			if !ok {
				return fmt.Errorf("sqlite driver has no authorizer (%T)", dc)
			}
			return r.RegisterAuthorizer(d.pol.authorize)
		}); err != nil {
			return err
		}
	}
	// Virtual tables the file defines are never read or written: their
	// modules would run on the file's own (possibly hostile) shadow data.
	// The class fix is dropModules above (no module to run); this listing
	// is for describe and a second, authorizer, layer. First what SQLite
	// itself parsed (table_list reports the type from the parsed schema;
	// its probe of a table's columns would connect the module, which is
	// gone, so it fails quietly), then every schema row whose text does not
	// lex as a plain CREATE TABLE, under both its row name and the name its
	// text gives.
	if !layers.noListVirtual {
		if err := d.each(ctx, `PRAGMA main.table_list`, nil, func(v []driver.Value) error {
			// schema, name, type, ncol, wr, strict
			name, _ := v[1].(string)
			typ, _ := v[2].(string)
			if typ != "table" && typ != "view" && typ != "shadow" {
				d.pol.virtual[strings.ToLower(name)] = true
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// Rows of any type are read: SQLite runs a row's text whatever its type
	// column says, so CREATE VIRTUAL TABLE text in a "view" or "index" row
	// is a virtual table too.
	var tables []string
	if err := d.each(ctx, `SELECT type, name, sql FROM sqlite_schema`, nil, func(v []driver.Value) error {
		typ, _ := v[0].(string)
		name, _ := v[1].(string)
		text, _ := v[2].(string)
		if typ == "table" {
			tables = append(tables, strings.ToLower(name))
		}
		if layers.noTextVirtual {
			return nil
		}
		if typ == "table" {
			if plain, named := plainCreateTable(text); !plain {
				d.pol.virtual[strings.ToLower(name)] = true
				if named != "" {
					d.pol.virtual[strings.ToLower(named)] = true
				}
			}
		} else if virtual, named := virtualText(text); virtual {
			d.pol.virtual[strings.ToLower(name)] = true
			if named != "" {
				d.pol.virtual[strings.ToLower(named)] = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Shadow tables (f_data, r_node, ...) are ordinary tables, readable,
	// and inert here (no module reads them), but the drive doesn't change
	// them: a write would silently corrupt the index the file carries for
	// software that does load the module. SQLite's own rule needs the module
	// (xShadowName), so it is matched here by name: <virtual>_<suffix> for
	// the suffixes the built-in modules use.
	for _, t := range tables {
		if d.pol.virtual[t] {
			continue
		}
		if i := strings.LastIndexByte(t, '_'); i > 0 && shadowSuffixes[t[i+1:]] {
			for v := range d.pol.virtual {
				if strings.HasPrefix(t, v+"_") && shadowSuffixes[t[len(v)+1:]] {
					d.pol.shadow[t] = true
				}
			}
		}
	}
	return nil
}

// shadowSuffixes are the shadow-table suffixes of SQLite's built-in modules
// (fts3/4, fts5, rtree, geopoly).
var shadowSuffixes = map[string]bool{
	"content": true, "segments": true, "segdir": true, "docsize": true, "stat": true, // fts3/4
	"data": true, "idx": true, "config": true, // fts5 (and content, docsize)
	"node": true, "parent": true, "rowid": true, // rtree, geopoly
}

// virtualText reports whether a non-table schema row's text creates a
// virtual table (CREATE VIRTUAL TABLE, however spelt), and the name it
// gives. Text that does not lex is treated as virtual, under the row name.
func virtualText(s string) (bool, string) {
	if strings.TrimSpace(s) == "" {
		return false, "" // automatic indexes have no text
	}
	toks, err := lex(s)
	if err != nil || len(toks) < 2 {
		return true, ""
	}
	if !strings.EqualFold(toks[0].text, "CREATE") {
		return false, "" // SQLite runs only CREATE text
	}
	for i := 1; i < len(toks); i++ {
		switch strings.ToUpper(toks[i].text) {
		case "VIRTUAL":
			j := i + 2 // the name, after TABLE [IF NOT EXISTS]
			if j+2 < len(toks) && strings.EqualFold(toks[j].text, "IF") && strings.EqualFold(toks[j+1].text, "NOT") && strings.EqualFold(toks[j+2].text, "EXISTS") {
				j += 3
			}
			if j >= len(toks) || !strings.EqualFold(toks[i+1].text, "TABLE") {
				return true, ""
			}
			name := unquoteIdent(toks[j].text)
			if j+2 < len(toks) && toks[j+1].text == "." {
				name = unquoteIdent(toks[j+2].text)
			}
			return true, name
		case "TEMP", "TEMPORARY", "UNIQUE":
			continue
		}
		return false, ""
	}
	return false, ""
}

// plainCreateTable reports whether a schema row's text is a plain CREATE
// TABLE (comments and odd spacing skipped by the real lexer), and the
// table name the text gives. Anything else, CREATE VIRTUAL TABLE however
// it is spelt or text that does not lex, is treated as virtual.
func plainCreateTable(s string) (bool, string) {
	toks, err := lex(s)
	if err != nil || len(toks) < 3 || !strings.EqualFold(toks[0].text, "CREATE") {
		return false, ""
	}
	if !strings.EqualFold(toks[1].text, "TABLE") {
		name := ""
		for i := 1; i+1 < len(toks); i++ {
			if strings.EqualFold(toks[i].text, "TABLE") {
				name = unquoteIdent(toks[i+1].text)
				break
			}
		}
		return false, name
	}
	i := 2
	if len(toks) > 5 && strings.EqualFold(toks[2].text, "IF") && strings.EqualFold(toks[3].text, "NOT") && strings.EqualFold(toks[4].text, "EXISTS") {
		i = 5
	}
	if i >= len(toks) {
		return false, ""
	}
	name := unquoteIdent(toks[i].text)
	if i+2 < len(toks) && toks[i+1].text == "." {
		name = unquoteIdent(toks[i+2].text)
	}
	return true, name
}

func unquoteIdent(s string) string {
	if len(s) >= 2 {
		switch s[0] {
		case '"', '`':
			return strings.ReplaceAll(s[1:len(s)-1], s[:1]+s[:1], s[:1])
		case '[':
			return s[1 : len(s)-1]
		}
	}
	return s
}

// Virtual reports whether name is a virtual table of the file (listed, but
// never read).
func (d *DB) Virtual(name string) bool { return d.pol.virtual[strings.ToLower(name)] }

// Close closes the connection (rolling back anything open).
func (d *DB) Close() error {
	if d.conn != nil {
		d.conn.Close()
	}
	return d.db.Close()
}

// txn lets the drive's own BEGIN and COMMIT past the authorizer; nothing
// else is let through (the authorizer still checks everything they touch).
func (d *DB) txn(fn func() error) error {
	d.pol.txn.Store(true)
	defer d.pol.txn.Store(false)
	return fn()
}

func (d *DB) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if d.lim.Statement > 0 {
		return context.WithTimeout(ctx, d.lim.Statement)
	}
	return context.WithCancel(ctx)
}

// Begin starts the transaction user statements run in.
func (d *DB) Begin(ctx context.Context) error {
	ctx, cancel := d.deadline(ctx)
	defer cancel()
	return d.txn(func() error { _, err := d.conn.ExecContext(ctx, "BEGIN IMMEDIATE"); return classifyCtx(ctx, err) })
}

// Commit commits it (deferred foreign keys are checked here).
func (d *DB) Commit(ctx context.Context) error {
	ctx, cancel := d.deadline(ctx)
	defer cancel()
	return d.txn(func() error { _, err := d.conn.ExecContext(ctx, "COMMIT"); return classifyCtx(ctx, err) })
}

// QuickCheck runs PRAGMA quick_check on every ordinary table (with its
// indexes, shadow tables included: they are plain b-trees) and wants "ok".
// Virtual tables are skipped: checking one would run its module's
// xIntegrity (with the modules dropped it is skipped by SQLite too). It
// runs under ctx's deadline, interrupted when it passes.
func (d *DB) QuickCheck(ctx context.Context) error {
	var tables []string
	if err := d.each(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name`, nil, func(v []driver.Value) error {
		if name, _ := v[0].(string); !d.Virtual(name) {
			tables = append(tables, name)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, t := range tables {
		var bad []string
		if err := d.each(ctx, "PRAGMA quick_check("+QuoteString(t)+")", nil, func(v []driver.Value) error {
			if s, _ := v[0].(string); s != "ok" {
				bad = append(bad, s)
			}
			return nil
		}); err != nil {
			return err
		}
		if len(bad) > 0 {
			return fmt.Errorf("%w: quick_check: %s", ErrNotDatabase, strings.Join(bad, "; "))
		}
	}
	return nil
}

// Select runs drive-written SQL (introspection, the grid; identifiers from
// the file's own schema, values bound) under the same authorizer and limits
// as user SQL.
func (d *DB) Select(ctx context.Context, query string, args ...any) (*Result, error) {
	return d.run(ctx, query, args, BlobsBase64, true, false)
}

// Blobs says how query results carry BLOB values.
type Blobs int

const (
	BlobsBase64 Blobs = iota // {"$blob": base64}
	BlobsSize                // {"$blob_size": n}
)

// Blob is a BLOB value in a result; JSON as {"$blob": base64}.
type Blob []byte

// BlobSize stands in for a BLOB when only its size is wanted.
type BlobSize struct {
	Size int `json:"$blob_size"`
}

// Result is what one statement returned.
type Result struct {
	Columns   []string `json:"columns,omitempty"`
	Rows      [][]any  `json:"rows,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	// Changes is total_changes() across the statement (triggers included);
	// LastInsertRowID is last_insert_rowid() after it.
	Changes         int64 `json:"changes"`
	LastInsertRowID int64 `json:"last_insert_rowid"`
	// Bytes is the rows' size as counted against MaxResultBytes.
	Bytes int `json:"-"`
	// JSON is the rows as a JSON array (SetJSONRows), Count how many.
	JSON  []byte `json:"-"`
	Count int    `json:"-"`
}

// SetMaxResultBytes lowers the bytes the next statements may return (a
// write's statements share one budget).
func (d *DB) SetMaxResultBytes(n int) { d.lim.MaxResultBytes = max(n, 0) }

// SetMaxRows lowers the rows one statement may return (0 keeps the limit).
func (d *DB) SetMaxRows(n int) {
	if n > 0 && (d.lim.MaxRows <= 0 || n < d.lim.MaxRows) {
		d.lim.MaxRows = n
	}
}

// Check compiles a statement under the connection's authorizer without
// running it (a named statement being registered).
func (d *DB) Check(ctx context.Context, query string) error {
	ctx, cancel := d.deadline(ctx)
	defer cancel()
	st, err := d.conn.PrepareContext(ctx, query)
	if err != nil {
		return classifyCtx(ctx, err)
	}
	return st.Close()
}

// Init gives a brand-new file its header (an empty database has no pages
// until something is written). Manage connections only.
func (d *DB) Init(ctx context.Context) error {
	ctx, cancel := d.deadline(ctx)
	defer cancel()
	_, err := d.conn.ExecContext(ctx, "PRAGMA user_version = 0")
	return classifyCtx(ctx, err)
}

// Query runs one read-only statement (the connection must be Read).
func (d *DB) Query(ctx context.Context, query string, params map[string]any, blobs Blobs) (*Result, error) {
	if d.pol.mode != Read {
		return nil, errors.New("sqlitedb: Query needs a read connection")
	}
	if err := CheckReadOnly(query); err != nil {
		return nil, err
	}
	return d.run(ctx, query, named(params), blobs, true, d.jsonRows)
}

// Exec runs one user statement in the open transaction and reports its
// changes and any rows it returns (RETURNING, or a SELECT).
func (d *DB) Exec(ctx context.Context, query string, params map[string]any) (*Result, error) {
	if d.pol.mode == Read {
		return nil, errors.New("sqlitedb: Exec needs a write connection")
	}
	before, err := d.counter(ctx)
	if err != nil {
		return nil, err
	}
	// A write's returned rows are a report: past the budget they are cut
	// (Truncated), and the write still happens.
	res, err := d.run(ctx, query, named(params), BlobsBase64, false, d.jsonRows)
	if err != nil {
		return nil, err
	}
	after, err := d.counter(ctx)
	if err != nil {
		return nil, err
	}
	res.Changes = after[0] - before[0]
	res.LastInsertRowID = after[1]
	return res, nil
}

func (d *DB) counter(ctx context.Context) ([2]int64, error) {
	var c [2]int64
	err := d.each(ctx, "SELECT total_changes(), last_insert_rowid()", nil, func(v []driver.Value) error {
		c[0], _ = v[0].(int64)
		c[1], _ = v[1].(int64)
		return nil
	})
	return c, err
}

func named(params map[string]any) []any {
	args := make([]any, 0, len(params))
	for k, v := range params {
		args = append(args, sql.Named(k, v))
	}
	return args
}

// driverArgs converts args as database/sql would (int to int64 and so on).
func driverArgs(args []any) ([]driver.NamedValue, error) {
	out := make([]driver.NamedValue, 0, len(args))
	for i, a := range args {
		nv := driver.NamedValue{Ordinal: i + 1, Value: a}
		if n, ok := a.(sql.NamedArg); ok {
			nv.Name, nv.Value = n.Name, n.Value
		}
		v, err := driver.DefaultParameterConverter.ConvertValue(nv.Value)
		if err != nil {
			return nil, &SQLError{Msg: fmt.Sprintf("parameter %d: %v", i+1, err)}
		}
		nv.Value = v
		out = append(out, nv)
	}
	return out, nil
}

// each runs a statement and calls fn with every row's driver values, which
// are valid only during the call. It reads at the driver level, so a value
// is copied out of SQLite once (database/sql would copy it again).
func (d *DB) each(ctx context.Context, query string, args []any, fn func([]driver.Value) error) error {
	return d.rows(ctx, query, args, func([]string) error { return nil }, fn)
}

func (d *DB) rows(ctx context.Context, query string, args []any, cols func([]string) error, fn func([]driver.Value) error) error {
	ctx, cancel := d.deadline(ctx)
	defer cancel()
	err := d.conn.Raw(func(dc any) error {
		q, ok := dc.(driver.QueryerContext)
		if !ok {
			return fmt.Errorf("sqlite driver can't query (%T)", dc)
		}
		nv, err := driverArgs(args)
		if err != nil {
			return err
		}
		rows, err := q.QueryContext(ctx, query, nv)
		if err != nil {
			return err
		}
		defer rows.Close()
		names := rows.Columns()
		if err := cols(names); err != nil {
			return err
		}
		dest := make([]driver.Value, len(names))
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := rows.Next(dest); err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			if err := fn(dest); err != nil {
				return err
			}
		}
	})
	return classifyCtx(ctx, err)
}

var errStop = errors.New("stop")

// run reads a statement's rows into a Result, counting their size row by
// row: past MaxResultBytes it stops (Truncated); strict refuses a first row
// that alone is over it (ErrResultTooLarge) instead of returning none.
func (d *DB) run(ctx context.Context, query string, args []any, blobs Blobs, strict, asJSON bool) (*Result, error) {
	res := &Result{}
	size := 0
	var buf []byte
	if asJSON {
		buf = append(buf, '[')
	}
	err := d.rows(ctx, query, args, func(c []string) error { res.Columns = c; return nil }, func(v []driver.Value) error {
		if d.lim.MaxRows > 0 && res.Count >= d.lim.MaxRows {
			res.Truncated = true
			return errStop
		}
		row := make([]any, len(v))
		n := 0
		for i, x := range v {
			var k int
			row[i], k = jsonValue(x, blobs)
			n += k
		}
		var enc []byte
		if asJSON {
			// Counted at its real size (and the comma), not an estimate.
			var err error
			if enc, err = EncodeJSON(row); err != nil {
				return err
			}
			n = len(enc) + 1
		}
		if d.lim.MaxResultBytes > 0 && size+n > d.lim.MaxResultBytes {
			if res.Count == 0 && strict {
				return ErrResultTooLarge
			}
			res.Truncated = true
			return errStop
		}
		size += n
		res.Count++
		if asJSON {
			if res.Count > 1 {
				buf = append(buf, ',')
			}
			buf = append(buf, enc...)
			return nil
		}
		res.Rows = append(res.Rows, row)
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return nil, err
	}
	if len(res.Columns) == 0 {
		res.Columns = nil
	}
	res.Bytes = size
	if asJSON {
		res.JSON = append(buf, ']')
	}
	return res, nil
}

// jsonValue makes a driver value JSON-ready and estimates its JSON size.
// Strings and BLOBs from the driver are its own copies, kept as they are.
func jsonValue(v any, blobs Blobs) (any, int) {
	switch x := v.(type) {
	case nil:
		return nil, 4
	case int64:
		return x, 8
	case float64:
		if math.IsInf(x, 1) {
			return "Infinity", 8
		}
		if math.IsInf(x, -1) {
			return "-Infinity", 9
		}
		if math.IsNaN(x) {
			return nil, 4
		}
		return x, 8
	case string:
		return x, len(x) + 2
	case []byte:
		if blobs == BlobsSize {
			return BlobSize{Size: len(x)}, 16
		}
		return Blob(x), len(x)*4/3 + 12
	case time.Time:
		// The driver parses text in DATE/DATETIME/TIMESTAMP columns.
		return x.Format(time.RFC3339Nano), 32
	case bool:
		if x {
			return int64(1), 1
		}
		return int64(0), 1
	}
	s := fmt.Sprint(v)
	return s, len(s)
}

// classify turns driver errors into the package's errors.
func classify(err error) error {
	if err == nil {
		return nil
	}
	for _, own := range []error{ErrResultTooLarge, ErrNotDatabase, ErrTimeout, ErrFull, ErrNoMemory, ErrTooBig} {
		if errors.Is(err, own) {
			return err
		}
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_INTERRUPT:
			return ErrTimeout
		case sqlite3.SQLITE_FULL:
			return ErrFull
		case sqlite3.SQLITE_NOMEM:
			return ErrNoMemory
		case sqlite3.SQLITE_TOOBIG:
			return ErrTooBig
		case sqlite3.SQLITE_NOTADB, sqlite3.SQLITE_CORRUPT:
			return ErrNotDatabase
		}
		return &SQLError{Msg: strings.TrimPrefix(se.Error(), "SQL logic error: ")}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	return err
}

func classifyCtx(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || isInterrupt(err)) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ErrTimeout
		}
		return ctx.Err()
	}
	return classify(err)
}

func isInterrupt(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_INTERRUPT
}

// policy is the authorizer: an allowlist per mode. txn is set only around
// the drive's own BEGIN and COMMIT.
type policy struct {
	mode    Mode
	txn     atomic.Bool
	virtual map[string]bool // the file's virtual tables, lower-cased
	shadow  map[string]bool // their shadow tables (read, never changed), lower-cased
}

// Functions user SQL may never call. load_extension is also off at the
// C level; fts3_tokenizer's two-argument form takes a pointer.
var deniedFunctions = map[string]bool{
	"load_extension": true, "fts3_tokenizer": true, "readfile": true, "writefile": true,
	"edit": true, "fsdir": true, "zipfile": true, "sqlar_compress": true, "sqlar_uncompress": true,
}

// The functions SQLite itself calls to run ALTER TABLE ... RENAME and DROP
// COLUMN (internal: user SQL can't name them), allowed to migrations only.
var alterFunctions = map[string]bool{
	"sqlite_rename_column": true, "sqlite_rename_table": true, "sqlite_rename_test": true,
	"sqlite_drop_column": true, "sqlite_rename_quotefix": true,
}

// Pragmas that only report and take a table, index or check argument.
var infoPragmas = map[string]bool{
	"table_info": true, "table_xinfo": true, "table_list": true, "index_list": true, "index_info": true,
	"index_xinfo": true, "foreign_key_list": true, "foreign_key_check": true, "quick_check": true,
	"integrity_check": true, "collation_list": true,
}

// Pragmas that are a setting: readable (no value) by anyone.
var settingPragmas = map[string]bool{
	"user_version": true, "application_id": true, "schema_version": true, "page_size": true,
	"page_count": true, "freelist_count": true, "encoding": true, "foreign_keys": true,
	"defer_foreign_keys": true, "journal_mode": true, "auto_vacuum": true,
}

// Settings a write may change: only the transaction-scoped FK deferral.
var writeSettable = map[string]bool{"defer_foreign_keys": true}

// Settings a migration may change as well.
var manageSettable = map[string]bool{"user_version": true, "application_id": true, "foreign_keys": true}

func (p *policy) authorize(action sqlite.AuthorizerActionCode, arg1, arg2, dbName, _ string) sqlite.AuthorizerReturnCode {
	ok, deny := sqlite.AuthorizerOK, sqlite.AuthorizerDeny
	lower := strings.ToLower
	if action == sqlite.AuthAlterTable {
		// arg1 is the schema, arg2 the table; SQLite passes DROP COLUMN's
		// column where other actions pass the schema.
		if (p.mode == Manage || layers.alterAnyMode) && arg1 == "main" && !p.virtual[lower(arg2)] && !p.shadow[lower(arg2)] {
			return ok
		}
		return deny
	}
	if dbName != "" && dbName != "main" {
		// Only main exists (no ATTACH, no TEMP objects). ALTER TABLE in a
		// migration reads and rewrites the (empty) temp catalogue too.
		t := lower(arg1)
		if !(p.mode == Manage && dbName == "temp" && (t == "sqlite_temp_master" || t == "sqlite_temp_schema")) {
			return deny
		}
	}
	switch action {
	case sqlite.AuthTransaction:
		if p.txn.Load() {
			return ok
		}
		return deny
	case sqlite.AuthSelect, sqlite.AuthRecursive:
		return ok
	case sqlite.AuthRead:
		t := lower(arg1)
		if t == "sqlite_dbpage" || (p.virtual[t] && !layers.noVirtualDeny) {
			return deny
		}
		return ok
	case sqlite.AuthFunction:
		f := lower(arg2)
		if deniedFunctions[f] {
			return deny
		}
		if alterFunctions[f] && p.mode != Manage && !layers.alterFunctionsAnyMode {
			return deny
		}
		return ok
	case sqlite.AuthPragma:
		name := lower(arg1)
		switch {
		case infoPragmas[name]:
			return ok
		case settingPragmas[name] && arg2 == "":
			return ok
		case p.mode >= Write && writeSettable[name]:
			return ok
		case p.mode == Manage && manageSettable[name]:
			return ok
		}
		return deny
	case sqlite.AuthInsert, sqlite.AuthUpdate, sqlite.AuthDelete:
		if p.mode < Write {
			return deny
		}
		t := lower(arg1)
		if (p.virtual[t] || p.shadow[t]) && !layers.noVirtualDeny {
			return deny
		}
		if t == "sqlite_master" || t == "sqlite_schema" || t == "sqlite_temp_master" || t == "sqlite_temp_schema" {
			// Schema statements write the catalogue themselves.
			if p.mode == Manage {
				return ok
			}
			return deny
		}
		if t == "sqlite_dbpage" || (strings.HasPrefix(t, "sqlite_") && t != "sqlite_sequence" && t != "sqlite_stat1") {
			return deny
		}
		return ok
	case sqlite.AuthCreateTable, sqlite.AuthCreateIndex, sqlite.AuthCreateView, sqlite.AuthCreateTrigger,
		sqlite.AuthDropTable, sqlite.AuthDropIndex, sqlite.AuthDropView, sqlite.AuthDropTrigger,
		sqlite.AuthReindex, sqlite.AuthAnalyze:
		if action == sqlite.AuthDropTable && p.shadow[lower(arg1)] {
			return deny
		}
		if p.mode == Manage {
			return ok
		}
		return deny
	}
	// ATTACH, DETACH, SAVEPOINT, virtual tables, TEMP objects and anything
	// SQLite adds later.
	return deny
}
