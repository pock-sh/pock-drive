package httpapi

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
)

// endpoint is the handler a chi route ends in.
func endpoint(handler http.Handler) http.Handler {
	for {
		c, ok := handler.(*chi.ChainHandler)
		if !ok {
			return handler
		}
		handler = c.Endpoint
	}
}

// Every database route, the admin monitor's and /mcp included, is tagged
// as it is registered (dbRoute, mcpRoute: Server.dbRoutes) and holds its
// slots until its response is written (dbHandler). Walk the real router
// against the record: a recorded route missing from it, a held route not
// recorded, and anything the database registration functions register
// around dbRoute all fail.
func TestDatabaseRoutesHeld(t *testing.T) {
	h := &Server{S: &core.Service{}, Log: slog.New(slog.DiscardHandler), Metrics: metrics.New(), MCP: http.NotFoundHandler()}
	routes, ok := h.Router().(chi.Routes)
	if !ok {
		t.Fatal("the router is not a chi router")
	}
	seen := map[*dbRoute]int{}
	for _, rt := range h.dbRoutes {
		seen[rt] = 0
	}
	err := chi.Walk(routes, func(method, route string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		d, ok := endpoint(handler).(dbHandler)
		if !ok {
			return nil
		}
		if _, recorded := seen[d.route]; d.route == nil || !recorded {
			t.Errorf("%s %s is held but not recorded: register it with dbRoute", method, route)
			return nil
		}
		if !strings.HasSuffix(route, d.route.Pattern) || (!d.route.MCP && method != d.route.Method) {
			t.Errorf("%s %s is recorded as %s %s", method, route, d.route.Method, d.route.Pattern)
		}
		seen[d.route]++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rt, n := range seen {
		if n == 0 {
			t.Errorf("%s %s is recorded but not served held", rt.Method, rt.Pattern)
		}
	}
	// What the database registration functions register is all recorded
	// and held: a route added there around dbRoute fails here.
	alone := &Server{S: &core.Service{}}
	r := chi.NewRouter()
	alone.databaseRoutes(r)
	r.Route("/admin", alone.adminDatabaseRoutes)
	n := 0
	_ = chi.Walk(r, func(method, route string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		n++
		if d, ok := endpoint(handler).(dbHandler); !ok || d.route == nil {
			t.Errorf("%s %s is registered around dbRoute", method, route)
		}
		return nil
	})
	if n != len(alone.dbRoutes) {
		t.Errorf("the database registration functions register %d routes, %d recorded", n, len(alone.dbRoutes))
	}
	// 10 database routes, 4 admin monitor routes, /mcp.
	if len(h.dbRoutes) < 15 {
		t.Fatalf("%d database routes recorded", len(h.dbRoutes))
	}
	t.Logf("%d database routes, all recorded and held", len(h.dbRoutes))
}

// Every route whose body takes a slot checks the caller's right on {id}
// first (dbDecode, core.DatabaseAccess), the right its work starts with:
// a caller without it never holds a slot.
func TestDatabaseRoutesCheckAccess(t *testing.T) {
	h := &Server{S: &core.Service{}}
	r := chi.NewRouter()
	h.databaseRoutes(r)
	want := map[string]core.DBRight{
		"POST /nodes/{id}/databases":             core.DBRightUpload,
		"POST /nodes/{id}/database/query":        core.DBRightRead,
		"POST /nodes/{id}/database/rows":         core.DBRightRead,
		"POST /nodes/{id}/database/transactions": core.DBRightWrite,
		"POST /nodes/{id}/database/edits":        core.DBRightEditRows,
		"POST /nodes/{id}/database/migrate":      core.DBRightManage,
		"PUT /nodes/{id}/database/statements":    core.DBRightManage,
	}
	for _, rt := range h.dbRoutes {
		key := rt.Method + " " + rt.Pattern
		if rt.Slot != core.DBSlotNone && rt.Right != want[key] {
			t.Errorf("%s takes a slot checking right %d, want %d", key, rt.Right, want[key])
		}
		delete(want, key)
	}
	if len(want) > 0 {
		t.Errorf("not registered: %v", want)
	}
}

// A slow reader holds a database response's slot for at most the write
// window from its first byte: the handler returns (and the slot with it)
// though the client never reads.
func TestDatabaseWriteWindow(t *testing.T) {
	saved := dbWriteWindow
	dbWriteWindow = 300 * time.Millisecond
	defer func() { dbWriteWindow = saved }()
	returned := make(chan time.Duration, 1)
	ts := httptest.NewServer(dbHeld(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		chunk := make([]byte, 1<<20)
		for i := 0; i < 256; i++ { // 256 MiB: far past any socket buffer
			if _, err := w.Write(chunk); err != nil {
				break
			}
		}
		returned <- time.Since(start)
	}))
	defer ts.Close()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")) // and never read
	select {
	case took := <-returned:
		t.Logf("the handler returned after %v", took)
	case <-time.After(5 * time.Second):
		t.Fatal("a reader that never reads held the response (and its slot) past 5s")
	}
}
