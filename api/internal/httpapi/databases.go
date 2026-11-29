package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/mcpserver"
)

// Databases (docs/databases.md). Every route answers 404 while
// DRIVE_DATABASES is off (core checks the switch first).

// dbReadRequest: the read-only POSTs, which read-only tokens may send.
func dbReadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/v1/nodes/") {
		return false
	}
	return strings.HasSuffix(r.URL.Path, "/database/query") || strings.HasSuffix(r.URL.Path, "/database/rows")
}

func queryVersion(r *http.Request) (*uuid.UUID, error) {
	v := r.URL.Query().Get("version_id")
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Msg: "version_id is not an id"}
	}
	return &id, nil
}

// Every database route is registered through dbRoute (or mcpRoute), which
// records it (Server.dbRoutes) and serves it through dbHandler: its slots
// are held until its response is written, a body declared over the cap is
// refused before it is read, and a body is read only by
// core.DecodeDatabaseRequest (h.dbDecode) under the route's slot.
// TestDatabaseRoutesHeld walks the router against the record;
// TestDatabaseBodyCap sends every recorded route a body over the cap.
func (h *Server) databaseRoutes(r chi.Router) {
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/databases", core.DBSlotWrite, core.DBRightUpload, dbHeld(h.createDatabase))
	h.dbRoute(r, http.MethodGet, "/nodes/{id}/database", core.DBSlotNone, core.DBRightNone, dbHeld(h.databaseInfo))
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/database/query", core.DBSlotRead, core.DBRightRead, dbHeld(h.databaseQuery))
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/database/rows", core.DBSlotRead, core.DBRightRead, dbHeld(h.databaseRows))
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/database/transactions", core.DBSlotWrite, core.DBRightWrite, dbHeld(h.databaseTransaction))
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/database/edits", core.DBSlotWrite, core.DBRightEditRows, dbHeld(h.databaseEdits))
	h.dbRoute(r, http.MethodPost, "/nodes/{id}/database/migrate", core.DBSlotWrite, core.DBRightManage, dbHeld(h.databaseMigrate))
	h.dbRoute(r, http.MethodPut, "/nodes/{id}/database/statements", core.DBSlotWrite, core.DBRightManage, dbHeld(h.databaseStatements))
	h.dbRoute(r, http.MethodPatch, "/nodes/{id}/database/settings", core.DBSlotNone, core.DBRightNone, dbHeld(h.databaseSettings))
	h.dbRoute(r, http.MethodGet, "/nodes/{id}/database/changes", core.DBSlotNone, core.DBRightNone, dbList(core.DBListChanges, h.databaseChanges))
}

// adminDatabaseRoutes: the monitor (under /admin, admins only).
func (h *Server) adminDatabaseRoutes(r chi.Router) {
	h.dbRoute(r, http.MethodGet, "/databases", core.DBSlotNone, core.DBRightNone, dbList(core.DBListAdminDatabases, h.adminDatabases))
	h.dbRoute(r, http.MethodGet, "/databases/inflight", core.DBSlotNone, core.DBRightNone, dbList(core.DBListAdminInflight, h.adminDatabaseInflight))
	h.dbRoute(r, http.MethodGet, "/databases/operations", core.DBSlotNone, core.DBRightNone, dbList(core.DBListAdminOperations, h.adminDatabaseOperations))
	h.dbRoute(r, http.MethodGet, "/databases/{id}", core.DBSlotNone, core.DBRightNone, dbList(core.DBListAdminDatabase, h.adminDatabase))
}

// dbRoute is one database route as registered. Pattern is relative to
// where it is mounted.
type dbRoute struct {
	Method, Pattern string
	// Slot: the gate its body is decoded under (core.DBSlot).
	Slot core.DBSlot
	// Right: the caller's right on {id}, checked before the slot is taken
	// (core.DatabaseAccess).
	Right core.DBRight
	// MCP: /mcp, whose database tool calls mcpserver.directDB reads
	// (through the same core.DecodeDatabaseRequest).
	MCP bool
}

type dbRouteKey struct{}

// dbRoute registers and records a database route; d is dbHeld or dbList.
func (h *Server) dbRoute(r chi.Router, method, pattern string, slot core.DBSlot, right core.DBRight, d http.Handler) {
	rt := &dbRoute{Method: method, Pattern: pattern, Slot: slot, Right: right}
	dh := d.(dbHandler)
	dh.h, dh.route = h, rt
	h.dbRoutes = append(h.dbRoutes, rt)
	r.Method(method, pattern, dh)
}

// mcpRoute registers and records /mcp (every method).
func (h *Server) mcpRoute(r chi.Router) {
	rt := &dbRoute{Method: "*", Pattern: "/mcp", MCP: true}
	h.dbRoutes = append(h.dbRoutes, rt)
	r.Handle("/mcp", dbHandler{next: h.MCP, mcp: true, h: h, route: rt})
}

// dbDecode reads the request's body into v: only through
// core.DecodeDatabaseRequest, under the slot its route was registered
// with, the caller's right on {id} checked before the slot is taken.
// Outside a recorded route it refuses, so a handler wired around dbRoute
// cannot read a body unchecked.
func (h *Server) dbDecode(r *http.Request, a core.Actor, v any) error {
	rt, _ := r.Context().Value(dbRouteKey{}).(*dbRoute)
	if rt == nil || rt.MCP {
		return errors.New("databases: a body read outside a database route")
	}
	var access func(context.Context) error
	if rt.Right != core.DBRightNone {
		access = func(ctx context.Context) error {
			id, err := pathID(r, "id")
			if err != nil {
				return err
			}
			return h.S.DatabaseAccess(ctx, a, id, rt.Right)
		}
	}
	return h.S.DecodeDatabaseRequest(r.Context(), a, rt.Slot, access, r.Body, v)
}

// dbList is dbHeld for a list route, tagged with the core list it serves
// (core.DBListCapsOf: its row and byte caps). TestDatabaseListsBounded
// fails on a database GET route that is neither a list nor a listed
// single-object read.
func dbList(list string, next http.HandlerFunc) http.Handler {
	return dbHandler{next: next, list: list}
}

// DatabaseLists maps each list route of the feature in router (method and
// pattern) to the core list it serves.
func DatabaseLists(router http.Handler) (map[string]string, error) {
	routes, ok := router.(chi.Routes)
	if !ok {
		return nil, errors.New("not a chi router")
	}
	out := map[string]string{}
	err := chi.Walk(routes, func(method, route string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		for {
			c, ok := handler.(*chi.ChainHandler)
			if !ok {
				break
			}
			handler = c.Endpoint
		}
		if d, ok := handler.(dbHandler); ok && d.list != "" {
			out[method+" "+route] = d.list
		}
		return nil
	})
	return out, err
}

// dbWriteWindow (mcpserver.DBWriteWindow) bounds writing one database
// response, from its first byte: its slots (and the reply in memory) are held until the write ends,
// so a slow reader holds a slot for at most this past the work (the work
// itself is bounded by the statement or transaction limit). Ten seconds
// is an 8 MiB answer at about 7 Mbit/s.
var dbWriteWindow = mcpserver.DBWriteWindow

// dbHandler holds the request's database slots from before its work
// starts until its response is written (core.HoldDatabaseSlots), and gives
// the write a deadline from its first byte (dbWriteWindow). mcp: /mcp,
// where only POSTs are held (a GET is its event stream, which runs no
// tool) and a database tool's answer sets the same deadline itself
// (mcpserver.directDB): another tool's event stream may rightly run long.
// A route's body declared over the cap (Content-Length) is refused before
// a byte is read; /mcp's is not (another tool's call may be larger, and
// directDB refuses a database tool call over the cap itself).
type dbHandler struct {
	next  http.Handler
	mcp   bool
	list  string   // a list route: the core list it serves (dbList)
	h     *Server  // set by dbRoute (nil: the hold alone, in tests)
	route *dbRoute // likewise
}

func dbHeld(next http.HandlerFunc) http.Handler { return dbHandler{next: next} }

func (d dbHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.mcp && r.Method != http.MethodPost {
		d.next.ServeHTTP(w, r)
		return
	}
	if !d.mcp && d.h != nil && d.h.S.Databases != nil {
		if limit := d.h.S.Databases.Limits.BodyBytes(); r.ContentLength > limit {
			d.h.fail(w, r, core.DBBodyTooLarge(limit))
			return
		}
	}
	ctx, done := core.HoldDatabaseSlots(r.Context())
	defer done()
	if d.route != nil {
		ctx = context.WithValue(ctx, dbRouteKey{}, d.route)
	}
	if d.mcp {
		d.next.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	d.next.ServeHTTP(&dbWriter{ResponseWriter: w}, r.WithContext(ctx))
}

// dbWriter starts the write deadline at the response's first byte.
type dbWriter struct {
	http.ResponseWriter
	started bool
}

func (d *dbWriter) start() {
	if !d.started {
		d.started = true
		_ = http.NewResponseController(d.ResponseWriter).SetWriteDeadline(time.Now().Add(dbWriteWindow))
	}
}

func (d *dbWriter) WriteHeader(code int) {
	d.start()
	d.ResponseWriter.WriteHeader(code)
}

func (d *dbWriter) Write(b []byte) (int, error) {
	d.start()
	return d.ResponseWriter.Write(b)
}

func (d *dbWriter) Flush() {
	d.start()
	_ = http.NewResponseController(d.ResponseWriter).Flush()
}

func (d *dbWriter) Unwrap() http.ResponseWriter { return d.ResponseWriter }

func (h *Server) createDatabase(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBCreateIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		info, err := h.S.CreateDatabase(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		status := http.StatusCreated
		if info.Replayed {
			status = http.StatusOK // a retry: the database the first try made
		}
		writeJSON(w, status, info)
		return nil
	})(w, r)
}

func (h *Server) databaseInfo(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		v, err := queryVersion(r)
		if err != nil {
			return err
		}
		info, err := h.S.DatabaseInfo(r.Context(), a, id, v)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, info)
		return nil
	})(w, r)
}

func (h *Server) databaseQuery(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBQueryIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.DatabaseQuery(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseRows(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBRowsIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.DatabaseRows(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseTransaction(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBTransactionIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.DatabaseTransaction(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseEdits(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBEditsIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.DatabaseEdits(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseMigrate(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBMigrateIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.DatabaseMigrate(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseStatements(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Statements []core.DBStatementIn `json:"statements"`
			// Operations: the complete new set; absent keeps the current one.
			Operations *[]core.DBOperationIn `json:"operations"`
		}
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		var ops []core.DBOperationIn
		if in.Operations != nil {
			ops = *in.Operations
			if ops == nil {
				ops = []core.DBOperationIn{}
			}
		}
		out, err := h.S.SetDatabaseStatements(r.Context(), a, id, in.Statements, ops)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseSettings(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.DBSettingsIn
		if err := h.dbDecode(r, a, &in); err != nil {
			return err
		}
		out, err := h.S.SetDatabaseSettings(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

func (h *Server) databaseChanges(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out, err := h.S.DatabaseChanges(r.Context(), a, id, after, queryInt(r, "limit"))
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}

// ---- admin monitor ----

func (h *Server) adminDatabases(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.S.AdminDatabases(r.Context(), ActorFrom(r.Context()), q.Get("q"), q.Get("sort"), queryInt(r, "limit"), q.Get("cursor"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) adminDatabaseInflight(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.AdminDatabaseInflight(r.Context(), ActorFrom(r.Context()), queryInt(r, "limit"), r.URL.Query().Get("cursor"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) adminDatabaseOperations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := core.DBOperationFilter{Kind: q.Get("kind"), Outcome: q.Get("outcome"), Limit: queryInt(r, "limit"), Cursor: q.Get("cursor")}
	bad := func(what string) { h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: what}) }
	for key, dst := range map[string]**uuid.UUID{"node_id": &f.NodeID, "actor_id": &f.ActorID} {
		if v := q.Get(key); v != "" {
			id, err := uuid.Parse(v)
			if err != nil {
				bad(key + " is not an id")
				return
			}
			*dst = &id
		}
	}
	for key, dst := range map[string]**time.Time{"since": &f.Since, "until": &f.Until, "before": &f.Before} {
		if v := q.Get(key); v != "" {
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				bad(key + " is an RFC 3339 time")
				return
			}
			*dst = &t
		}
	}
	out, err := h.S.AdminDatabaseOperations(r.Context(), ActorFrom(r.Context()), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) adminDatabase(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		q := r.URL.Query()
		out, err := h.S.AdminDatabase(r.Context(), a, id, core.DBAdminCursors{Operations: q.Get("operations_cursor"),
			Changes: q.Get("changes_cursor"), Statements: q.Get("statements_cursor"), Deliveries: q.Get("deliveries_cursor")})
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})(w, r)
}
