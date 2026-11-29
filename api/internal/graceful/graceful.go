// Package graceful stops an HTTP server without cutting what is in flight,
// for rolling deploys behind an ingress: uploads streaming through the API
// (WebDAV PUTs) finish on the old pod while new requests go to the new one.
package graceful

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Options sets how a stop proceeds.
type Options struct {
	// Drain: how long the server still accepts new requests after the stop
	// signal, unready, while the ingress learns this replica is going (an
	// endpoint update takes a second or two to reach Traefik).
	Drain time.Duration
	// Grace: how long in-flight requests then get to finish before their
	// connections are closed. Keep Drain + Grace (+ anything run after) under
	// the pod's terminationGracePeriodSeconds, or the kubelet kills it first.
	Grace time.Duration
	// Log, if set, hears each phase.
	Log func(msg string, args ...any)
}

// Server tracks whether it is draining, for the readiness probe.
type Server struct {
	draining atomic.Bool
}

// Draining is true from the stop signal on: /readyz should answer 503 then.
func (s *Server) Draining() bool { return s.draining.Load() }

// Serve runs hs on l until ctx ends, then stops it gracefully:
//  1. readiness turns unready and keep-alives go off, so every response from
//     here on says Connection: close and clients reconnect, through the
//     ingress, to a replica that stays;
//  2. new requests are still served for Drain (ones routed here before the
//     ingress learnt are not refused);
//  3. Shutdown: the listener closes, idle connections close, and requests in
//     flight get up to Grace to finish. Only those still running then are cut.
//
// It returns nil after a clean stop, or context.DeadlineExceeded when Grace
// ran out with requests still in flight.
func (s *Server) Serve(ctx context.Context, hs *http.Server, l net.Listener, o Options) error {
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(l) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	s.draining.Store(true)
	hs.SetKeepAlivesEnabled(false)
	logf("draining", "for", o.Drain)
	time.Sleep(o.Drain)
	logf("shutting down", "grace", o.Grace)
	sctx, cancel := context.WithTimeout(context.Background(), o.Grace)
	defer cancel()
	err := hs.Shutdown(sctx)
	if errors.Is(err, context.DeadlineExceeded) {
		logf("grace ran out with requests in flight; closing them")
		_ = hs.Close()
	}
	if serr := <-errc; serr != nil && !errors.Is(serr, http.ErrServerClosed) && err == nil {
		err = serr
	}
	return err
}
