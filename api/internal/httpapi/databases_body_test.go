package httpapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
)

// listBomb is a JSON body of about n bytes: a list of empty objects, which
// decoding expands into one Go struct (or map) each.
func listBomb(prefix, suffix string, n int) []byte {
	var b bytes.Buffer
	b.WriteString(prefix)
	for b.Len() < n-len(suffix)-3 {
		b.WriteString(`{},`)
	}
	b.WriteString(`{}`)
	b.WriteString(suffix)
	return b.Bytes()
}

// heapDelta runs f and reports what it allocated in all (TotalAlloc) and
// what it left live after a GC (HeapAlloc).
func heapDelta(f func()) (total, live int64) {
	var m0, m1, m2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	f()
	runtime.ReadMemStats(&m1)
	runtime.GC()
	runtime.ReadMemStats(&m2)
	return int64(m1.TotalAlloc - m0.TotalAlloc), int64(m2.HeapAlloc) - int64(m0.HeapAlloc)
}

// Every recorded database route (Server.dbRoutes, tagged at registration)
// refuses a body over the cap with 413, before it is decoded and with the
// heap all but unmoved: declared (Content-Length, refused by dbHandler
// unread) and, for a route that takes a body, streamed (no length: read by
// core.DecodeDatabaseRequest to one byte past the cap). A route whose
// handler reads its body any other way answers otherwise and fails.
func TestDatabaseBodyCap(t *testing.T) {
	svc := &core.Service{Databases: &core.Databases{}}
	h := &Server{S: svc, Log: slog.New(slog.DiscardHandler), Metrics: metrics.New()}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler { // signed in (the router's own auth is not under test)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), ctxKey{}, core.Actor{})))
		})
	})
	h.databaseRoutes(r)
	r.Route("/admin", h.adminDatabaseRoutes)
	limit := svc.Databases.Limits.BodyBytes()
	if limit != 1<<20 {
		t.Fatalf("the default cap is %d bytes, not 1 MiB", limit)
	}
	body := listBomb(`{"operation_id":"o","statements":[`, `]}`, 8<<20)
	const totalMax, liveMax = 4 << 20, 1 << 20 // an 8 MiB body; the cap is 1 MiB
	tested := map[*dbRoute]bool{}
	err := chi.Walk(r, func(method, route string, handler http.Handler, _ ...func(http.Handler) http.Handler) error {
		d, ok := endpoint(handler).(dbHandler)
		if !ok || d.route == nil {
			t.Errorf("%s %s is not a recorded database route", method, route)
			return nil
		}
		tested[d.route] = true
		path := strings.ReplaceAll(route, "{id}", "00000000-0000-0000-0000-000000000001")
		modes := []string{"declared"}
		if method != http.MethodGet {
			modes = append(modes, "streamed")
		}
		for _, mode := range modes {
			req := httptest.NewRequest(method, path, bytes.NewReader(body))
			if mode == "streamed" {
				req.Body = io.NopCloser(bytes.NewReader(body))
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			total, live := heapDelta(func() { r.ServeHTTP(rec, req) })
			t.Logf("%s %s (%s, %d MiB): %d, allocated %d KiB, live %+d KiB", method, route, mode, len(body)>>20, rec.Code, total>>10, live>>10)
			if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request_too_large") {
				t.Errorf("%s %s (%s): %d %.200s, want 413 request_too_large", method, route, mode, rec.Code, rec.Body.String())
			}
			if total > totalMax || live > liveMax {
				t.Errorf("%s %s (%s): allocated %d KiB, %+d KiB live after (at most %d and %d)", method, route, mode, total>>10, live>>10, totalMax>>10, liveMax>>10)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range h.dbRoutes {
		if !tested[rt] {
			t.Errorf("%s %s is recorded but was not sent a body", rt.Method, rt.Pattern)
		}
	}
	if len(tested) < 14 {
		t.Fatalf("%d routes tested", len(tested))
	}
}

// A database body read outside a recorded route is refused (the reader
// must be dbRoute's).
func TestDatabaseDecodeOutsideRoute(t *testing.T) {
	h := &Server{S: &core.Service{Databases: &core.Databases{}}}
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	var in core.DBQueryIn
	if err := h.dbDecode(req, core.Actor{}, &in); err == nil {
		t.Fatal("decoded outside a database route")
	}
}
