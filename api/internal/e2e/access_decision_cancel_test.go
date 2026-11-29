package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// stallingDecider answers only when the request is gone.
type stallingDecider struct{ asked chan struct{} }

func (d stallingDecider) Check(ctx context.Context, _ *core.User) (auth.Decision, error) {
	d.asked <- struct{}{}
	<-ctx.Done()
	return auth.Decision{}, ctx.Err()
}

type statusTap struct {
	http.ResponseWriter
	status int
}

func (s *statusTap) WriteHeader(code int) { s.status = code; s.ResponseWriter.WriteHeader(code) }

// Coordinator S8: a list route answered 503 "access control is
// unreachable" for a request whose caller had gone away while the access
// decision was being made (the web cancels a query it no longer needs: a
// row menu closed, a folder left, React's double mount in development),
// and logged and counted it as access control being down. A cancelled
// request gets no answer and is not an access failure.
func TestAccessDecisionOfACancelledRequestIsNotAnOutage(t *testing.T) {
	e := setup(t, "")
	e.scriptsOn(t)
	a := e.as(admin)
	tower := a.mkdir(a.root(), "Avengers Tower")
	d := stallingDecider{asked: make(chan struct{}, 1)}
	e.srv.Decider = d
	done := make(chan int, 1)
	router := e.ts.Config.Handler
	e.ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tap := &statusTap{ResponseWriter: w}
		router.ServeHTTP(tap, r)
		done <- tap.status
	})
	for _, path := range []string{"/api/v1/nodes/" + tower + "/actions", "/api/v1/admin/scripts/" + tower + "/runs"} {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+path, nil)
		go func() {
			<-d.asked
			cancel()
		}()
		if resp, err := a.http.Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("%s: answered %d to a cancelled request", path, resp.StatusCode)
		}
		select {
		case status := <-done:
			if status == http.StatusServiceUnavailable {
				t.Errorf("%s: a cancelled request was answered 503, as if access control were down", path)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the handler did not finish", path)
		}
		cancel()
	}
}
