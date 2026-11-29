package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
)

// dbObjectReads are the database GET routes that answer one object, not a
// list: the describe (its statements and operations are bounded by the
// registry's own limits when they are written).
var dbObjectReads = map[string]bool{
	"GET /api/v1/nodes/{id}/database": true,
}

// TestDatabaseListRoutes: every database GET route is either a list
// (dbList: a core list with a row cap and a byte cap, paged with a cursor,
// which e2e TestDatabaseListsBounded drives) or a listed single-object
// read. A new GET added with dbHeld fails here until it is one or the
// other.
func TestDatabaseListRoutes(t *testing.T) {
	h := &Server{S: &core.Service{}, Log: slog.New(slog.DiscardHandler), Metrics: metrics.New(), MCP: http.NotFoundHandler()}
	router := h.Router()
	lists, err := DatabaseLists(router)
	if err != nil {
		t.Fatal(err)
	}
	gets := 0
	err = chi.Walk(router.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method != http.MethodGet || !strings.Contains(route, "/database") {
			return nil
		}
		gets++
		key := method + " " + route
		name, isList := lists[key]
		switch {
		case isList && dbObjectReads[key]:
			t.Errorf("%s is both a list and a single-object read", key)
		case isList:
			caps, ok := core.DBListCapsOf(core.DatabaseLimits{}, name)
			if !ok || caps.Rows <= 0 || caps.Bytes <= 0 {
				t.Errorf("%s: list %q has no row cap or byte cap (%+v)", key, name, caps)
			}
		case !dbObjectReads[key]:
			t.Errorf("%s is a database GET that is neither a list (dbList) nor a listed single-object read", key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The change log, the admin list, open now, the operations log and the
	// drill-down.
	if len(lists) != 5 || gets != len(lists)+len(dbObjectReads) {
		t.Fatalf("%d lists of %d database GET routes: %v", len(lists), gets, lists)
	}
}
