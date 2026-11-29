// Package httpapi is the drive's HTTP surface: the JSON API the SPA and
// agents use (docs/api.md), public share links, live updates and ops.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/updater"
	"github.com/pock-sh/pock-drive/api/internal/dav"
	"github.com/pock-sh/pock-drive/api/internal/geocode"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
)

type Server struct {
	S       *core.Service
	Cfg     config.Config
	Log     *slog.Logger
	Metrics *metrics.M
	Decider auth.Decider
	Granter core.AccessGranter
	Dev     *auth.Dev  // dev mode only
	OIDC    *auth.OIDC // oidc mode only
	Hub     *Hub
	MCP     http.Handler // mounted at /mcp; bearer auth applied here
	Webhooks core.WebhookPolicy
	Geocoder       *geocode.Client // nil: address search off
	// DatabasesOff: why the databases feature, switched on, stays off
	// ("disabled: sandbox unavailable: landlock"); the config endpoint
	// tells the web app, whose admin page shows it.
	DatabasesOff string
	// ScriptsOff: the same for scripts (DRIVE_SCRIPTS=1 but the worker
	// sandbox check failed): config's scripts_off.
	ScriptsOff string
	// Stopping closes when the server shuts down: event streams end then, so
	// browsers reconnect to the replica that stays (Shutdown alone waits for
	// them and the process exits mid-stream).
	Stopping chan struct{}
	Updater  *updater.Manager
	activeReq atomic.Int64
	// Draining, when set, is true from the stop signal on: /readyz answers
	// 503 so the ingress stops sending new requests here.
	Draining func() bool
	SFTPPortFn func() int

	// UploadCheckPerMin is how many POST /uploads/check calls one person may
	// make a minute (0: PublicRatePerMin).
	UploadCheckPerMin int

	limiter  *limiter
	signIns  signInThrottle // failed password attempts (signin_throttle.go)

	// dbRoutes: the database routes, recorded as they are registered
	// (dbRoute, databases.go); TestDatabaseRoutesHeld reads it.
	dbRoutes []*dbRoute
}

const sessionCookie = "drive_session"

// roleGranter is the granter when an external access service owns base roles, so role
// changes made in the drive go through it; nil when drive admins own them.
func (h *Server) roleGranter() core.AccessGranter {
	return nil
}

func (h *Server) brandName() string {
	if h.Cfg.BrandName != "" {
		return h.Cfg.BrandName
	}
	return "Pock Drive"
}

func (h *Server) mcpName() string {
	if h.Cfg.MCPName != "" {
		return h.Cfg.MCPName
	}
	return "pock-drive"
}

type ctxKey struct{}

// ActorFrom returns the authenticated caller for a request.
func ActorFrom(ctx context.Context) core.Actor {
	a, _ := ctx.Value(ctxKey{}).(core.Actor)
	return a
}

// forced reports ?force=true: the caller confirmed overriding the automation
// that manages a file (core.Actor.ForceManaged).
func forced(r *http.Request) bool {
	v := r.URL.Query().Get("force")
	return v == "true" || v == "1"
}

func WithActor(ctx context.Context, a core.Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A value that writes itself streams (database rows are passed on as
	// the worker's bytes, not copied into an encoder's buffer).
	if s, ok := v.(interface{ WriteJSON(io.Writer) error }); ok {
		_ = s.WriteJSON(w)
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func items[T any](xs []T) map[string]any {
	if xs == nil {
		xs = []T{}
	}
	return map[string]any{"items": xs}
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON body: " + err.Error()}
	}
	return nil
}

var statusFor = map[error]int{
	core.ErrUnauthorized:         http.StatusUnauthorized,
	core.ErrForbidden:            http.StatusForbidden,
	core.ErrNotFound:             http.StatusNotFound,
	core.ErrConflict:             http.StatusConflict,
	core.ErrArchived:             http.StatusConflict,
	core.ErrInvalid:              http.StatusUnprocessableEntity,
	core.ErrModifiedAt:           http.StatusUnprocessableEntity,
	core.ErrSealed:               http.StatusForbidden,
	core.ErrProcessingNotAllowed: http.StatusForbidden,
	core.ErrName:                 http.StatusUnprocessableEntity,
	core.ErrChecksum:             http.StatusUnprocessableEntity,
	core.ErrReleaseNotNewer:      http.StatusConflict,
	core.ErrArtifactMismatch:     http.StatusUnprocessableEntity,
	core.ErrRateLimited:          http.StatusTooManyRequests,
	core.ErrLinkPassword:         http.StatusUnauthorized,
	core.ErrLinkExpired:          http.StatusGone,
	core.ErrEmbedderDown:         http.StatusServiceUnavailable,
	core.ErrNotConfigured:        http.StatusNotImplemented,
	core.ErrAccessDown:           http.StatusServiceUnavailable,
	core.ErrLinkPending:          http.StatusPreconditionRequired,
	core.ErrStale:                http.StatusConflict,
	core.ErrIncomplete:           http.StatusConflict,
	core.ErrGone:                 http.StatusGone,
	core.ErrHeld:                 http.StatusLocked,
	core.ErrRetained:             http.StatusLocked,
	core.ErrPaused:               http.StatusLocked,
	core.ErrManaged:              http.StatusLocked,
	core.ErrSimilarTag:           http.StatusConflict,
	core.ErrBusy:                 http.StatusServiceUnavailable,
	core.ErrQuota:                http.StatusRequestEntityTooLarge,
	core.ErrNotDatabase:          http.StatusUnprocessableEntity,
	core.ErrDatabaseTooLarge:     http.StatusRequestEntityTooLarge,
	core.ErrRequestTooLarge:      http.StatusRequestEntityTooLarge,
	core.ErrSQL:                  http.StatusUnprocessableEntity,
	core.ErrStatementTimeout:     http.StatusUnprocessableEntity,
	core.ErrStatementMemory:      http.StatusUnprocessableEntity,
	core.ErrResultTooLarge:       http.StatusUnprocessableEntity,
	core.ErrOperationReused:      http.StatusConflict,

	core.ErrTransformInUse:         http.StatusConflict,
	core.ErrGeneratedWriteRecorded: http.StatusForbidden,
	core.ErrGeneratedNoVersions:    http.StatusUnprocessableEntity,
	core.ErrTooManyEntries:         http.StatusInsufficientStorage,
}

// specificCodes are codes that are also a general one in statusFor (a
// sealed refusal is a forbidden one): matched first, so the body names the
// specific code whatever order the map iterates in.
var specificCodes = []error{core.ErrSealed, core.ErrName, core.ErrProcessingNotAllowed}

func codeFor(err error) (error, int, bool) {
	for _, c := range specificCodes {
		if errors.Is(err, c) {
			return c, statusFor[c], true
		}
	}
	for c, status := range statusFor {
		if errors.Is(err, c) {
			return c, status, true
		}
	}
	return nil, 0, false
}

var defaultMsg = map[error]string{
	core.ErrUnauthorized: "sign in to continue",
	core.ErrForbidden:    "you don't have permission to do that",
	core.ErrNotFound:     "not found",
	core.ErrConflict:     "an item with that name already exists",
	core.ErrRateLimited:  "too many requests; slow down",
}

func (h *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var failed *core.ErrBuildFailed
	if errors.As(err, &failed) {
		writeJSON(w, http.StatusBadGateway, failed)
		return
	}
	var retry *core.RunRetry
	if errors.As(err, &retry) {
		w.Header().Set("Retry-After", strconv.Itoa(retry.Seconds))
	}
	if errors.Is(err, core.ErrBuilding) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "building", "message": "The generated file is being built."})
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		err = core.ErrNotFound
	}
	if errors.Is(err, core.ErrForbidden) {
		err = explainForbidden(r, err)
	}
	if code, status, ok := codeFor(err); ok {
		msg := defaultMsg[code]
		var e *core.Error
		body := map[string]any{}
		if errors.As(err, &e) {
			msg = e.Msg
			for k, v := range e.Extra {
				body[k] = v
			}
		}
		if msg == "" {
			msg = code.Error()
		}
		if code == core.ErrSealed {
			if f := h.S.SealedFolder(r.Context(), ActorFrom(r.Context()), err); f != nil {
				body["sealed_folder"] = f
			}
		}
		body["error"], body["message"] = code.Error(), msg
		writeJSON(w, status, body)
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	h.Log.Error("request failed", "method", r.Method, "route", routePattern(r), "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": "something went wrong"})
}

// explainForbidden tells someone whose writes are paused why a change was
// refused (core does this for most checks; this catches the rest). Admin
// routes refuse for not being an admin, which a pause doesn't change.
func explainForbidden(r *http.Request, err error) error {
	if strings.HasPrefix(r.URL.Path, "/api/v1/admin/") {
		return err
	}
	if a := ActorFrom(r.Context()); a.User != nil && a.User.WritesPausedAt != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		return core.Forbidden(a)
	}
	return err
}

func pathID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		return uuid.Nil, core.ErrNotFound
	}
	return id, nil
}

func queryID(r *http.Request, name string) (*uuid.UUID, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, &core.Error{Code: core.ErrInvalid, Msg: name + " is not a valid id"}
	}
	return &id, nil
}

func queryInt(r *http.Request, name string) int {
	n, _ := strconv.Atoi(r.URL.Query().Get(name))
	return n
}

func queryBool(r *http.Request, name string) bool {
	v := r.URL.Query().Get(name)
	return v == "1" || v == "true"
}

func clientIP(r *http.Request) string {
	// The API sits behind Traefik (prod) or gerry's proxy (local); both set
	// X-Forwarded-For. Only the first hop is trusted to be the client.
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}

// ---- Middleware ----

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(s int) {
	if w.status == 0 {
		w.status = s
	}
	w.ResponseWriter.WriteHeader(s)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// observe logs and measures every request. File names never reach the log:
// only the route pattern, never the raw path's query.
func (h *Server) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					// Deliberate abort mid-stream: let net/http cut the
					// connection so the client sees a failed download.
					h.Metrics.Requests.WithLabelValues(routePattern(r), r.Method, "aborted").Inc()
					panic(p)
				}
				h.Log.Error("panic", "route", routePattern(r), "panic", p)
				if sw.status == 0 {
					writeJSON(sw, http.StatusInternalServerError, map[string]string{"error": "internal", "message": "something went wrong"})
				}
			}
			route := routePattern(r)
			if sw.status == 0 {
				sw.status = http.StatusOK
			}
			h.Metrics.Requests.WithLabelValues(route, r.Method, strconv.Itoa(sw.status)).Inc()
			h.Metrics.Duration.WithLabelValues(route).Observe(time.Since(start).Seconds())
			if route == "/healthz" || route == "/readyz" || route == "/metrics" {
				return
			}
			lvl := slog.LevelInfo
			if sw.status >= 500 {
				lvl = slog.LevelError
			}
			h.Log.Log(r.Context(), lvl, "http", "method", r.Method, "route", route, "status", sw.status,
				"bytes", sw.bytes, "ms", time.Since(start).Milliseconds())
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(sw, r)
	})
}

// authenticate resolves the caller from a bearer token or session cookie and
// asks central access control whether they may still use the drive.
func (h *Server) authenticate(channel string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a := core.Actor{Channel: channel, IP: clientIP(r), Agent: r.UserAgent()}
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				u, scope, err := h.S.TokenUser(r.Context(), strings.TrimSpace(bearer))
				if err != nil {
					h.fail(w, r, err)
					return
				}
				a.User, a.Scope = u, scope
				switch {
				case scope.Kind == "mount":
					a.Channel = "mount"
				case channel == "web":
					a.Channel = "api"
				}
			} else if c, err := r.Cookie(sessionCookie); err == nil && channel == "web" {
				u, err := h.S.SessionUser(r.Context(), c.Value)
				if err != nil {
					h.fail(w, r, err)
					return
				}
				if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Drive-Request") != "1" {
					h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "missing X-Drive-Request header"})
					return
				}
				a.User = u
			} else {
				h.fail(w, r, core.ErrUnauthorized)
				return
			}
			dec, err := h.decide(r.Context(), a.User)
			if err == nil && dec.Allowed {
				err = h.S.SyncRole(r.Context(), a.User, dec.Role)
			}
			switch {
			case err != nil && r.Context().Err() != nil:
				// The caller went away while the decision was asked (the
				// web cancels a query it no longer needs): no answer, and
				// not an access-control outage (coordinator S8).
				return
			case err != nil:
				h.Metrics.Access.WithLabelValues("error").Inc()
				h.Log.Error("access decision failed", "err", err)
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "access_unavailable",
					"message": "access control is unreachable; try again shortly"})
				return
			case !dec.Allowed:
				h.Metrics.Access.WithLabelValues("denied").Inc()
				h.fail(w, r, &core.Error{Code: core.ErrUnauthorized, Msg: "your access to the drive has ended"})
				return
			}
			h.Metrics.Access.WithLabelValues("allowed").Inc()
			h.S.TouchUser(r.Context(), a.User.ID)
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), a)))
		})
	}
}

// decide asks central access control whether a person may still use the drive.
// Service accounts are the drive's own: their tokens and the disabled flag,
// both in drive admins' hands, are the whole decision.
func (h *Server) decide(ctx context.Context, u *core.User) (auth.Decision, error) {
	if u.IsService() {
		return auth.Decision{Allowed: true}, nil
	}
	return h.Decider.Check(ctx, u)
}

// readOnlyTokens refuses writes through read-only tokens before any handler.
// readPosts are POSTs that only read (their body is a list too long for a
// query string), so read-only tokens may send them.
var readPosts = map[string]bool{"/api/v1/index-states": true}

func readOnlyTokens(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := ActorFrom(r.Context())
		if a.Scope != nil && a.Scope.ReadOnly && r.Method != http.MethodGet && r.Method != http.MethodHead && !buildReadRequest(r) && !dbReadRequest(r) &&
			!(r.Method == http.MethodPost && readPosts[r.URL.Path]) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "this token is read-only"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// VerifyToken authenticates an MCP request: a live personal token whose
// owner may still use the drive.
func (h *Server) VerifyToken(ctx context.Context, token string, r *http.Request) (core.Actor, error) {
	return h.verifyToken(ctx, token, r, "mcp")
}

// davHandler is WebDAV at /dav (internal/dav): Finder's Connect to Server,
// with a personal token as the password, served like any other request.
func (h *Server) davHandler() http.Handler {
	return &dav.Handler{S: h.S, Log: h.Log, Prefix: "/dav", Realm: h.Cfg.DAVRealm,
		Verify: func(ctx context.Context, token string, r *http.Request) (core.Actor, error) {
			return h.verifyToken(ctx, token, r, "dav")
		},
		Serve: func(w http.ResponseWriter, r *http.Request, c *core.Content) error {
			return h.serveContent(w, r, c, "")
		},
	}
}

func (h *Server) verifyToken(ctx context.Context, token string, r *http.Request, channel string) (core.Actor, error) {
	u, scope, err := h.S.TokenUser(ctx, token)
	if err != nil {
		return core.Actor{}, err
	}
	dec, err := h.decide(ctx, u)
	if err != nil && ctx.Err() != nil {
		return core.Actor{}, ctx.Err() // the caller went away (S8): not an outage
	}
	if err != nil {
		// 503, not 401: Finder would take a 401 as a wrong password.
		h.Log.Warn("access decision failed", "channel", channel, "err", err)
		return core.Actor{}, &core.Error{Code: core.ErrAccessDown, Msg: "access control is unreachable; try again shortly"}
	}
	if !dec.Allowed {
		return core.Actor{}, core.ErrUnauthorized
	}
	if err := h.S.SyncRole(ctx, u, dec.Role); err != nil {
		return core.Actor{}, err
	}
	h.S.TouchUser(ctx, u.ID)
	return core.Actor{User: u, Scope: scope, Channel: channel, IP: clientIP(r), Agent: r.UserAgent()}, nil
}


// InFlightRequests returns the number of active non-SSE HTTP requests (uploads, downloads, mutations).
func (h *Server) InFlightRequests() int {
	return int(h.activeReq.Load())
}
