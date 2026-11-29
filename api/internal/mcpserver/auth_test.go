package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// A token that can't be checked because central access control is down is
// not a bad token: 503, so a client retries instead of dropping it.
func TestMCPAccessDownIsNotAnInvalidToken(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{&core.Error{Code: core.ErrAccessDown, Msg: "central access control is unreachable; try again shortly"}, http.StatusServiceUnavailable},
		{core.ErrUnauthorized, http.StatusUnauthorized},
	} {
		h := Handler(nil, func(context.Context, string, *http.Request) (core.Actor, error) { return core.Actor{}, c.err })
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Authorization", "Bearer odt_x")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Fatalf("%v: status %d, want %d: %s", c.err, w.Code, c.want, w.Body)
		}
		if c.want == http.StatusServiceUnavailable && !strings.Contains(w.Body.String(), `"error":"access_unavailable"`) {
			t.Fatalf("503 without its code: %s", w.Body)
		}
	}
}
