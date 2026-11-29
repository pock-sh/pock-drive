// Package dav is the drive over WebDAV (docs/api.md "WebDAV"), so a Mac
// mounts it in Finder with nothing installed: Go → Connect to Server →
// https://drive.pock.example/dav, with a personal token as the password.
//
// It shows the mount manifest's view of the drive (docs/mount.md): the
// caller's tree at the top, items shared with them from elsewhere under
// "Shared with me" (or at the top for guests), restricted areas only where
// the caller holds a grant. Every read and change goes through the same
// core calls as the web app, recorded with channel "dav".
package dav

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Methods are the WebDAV methods beyond plain HTTP. chi only routes
// methods it knows, so they are registered before any router is built.
var Methods = []string{"PROPFIND", "PROPPATCH", "MKCOL", "COPY", "MOVE", "LOCK", "UNLOCK"}

func init() {
	for _, m := range Methods {
		chi.RegisterMethod(m)
	}
}

const (
	// credTTL is how long a checked token is trusted before the token and
	// central access control are asked again (the mount rechecks every 15 s).
	// Finder sends many small requests; each would otherwise cost both.
	credTTL = 15 * time.Second
	// maxNoise bounds a macOS bookkeeping file that is read and dropped.
	maxNoise = 64 << 20
	// listPage is how many children PROPFIND reads per query.
	listPage = 500
)

// Handler serves WebDAV under Prefix.
type Handler struct {
	S      *core.Service
	Log    *slog.Logger
	Prefix string // "/dav"
	Realm  string // Basic auth realm (default: Pock Drive)
	// Verify resolves a personal token (odt_…) to its owner, checked with
	// central access control, as the HTTP API does for bearer tokens.
	Verify func(ctx context.Context, token string, r *http.Request) (core.Actor, error)
	// Serve streams a version's bytes with Range support (the API's
	// download path).
	Serve func(w http.ResponseWriter, r *http.Request, c *core.Content) error

	mu    sync.Mutex
	creds map[[32]byte]cred
}

type cred struct {
	actor core.Actor
	until time.Time
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		h.options(w)
		return
	}
	a, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	segs, ok := h.segments(r.URL.Path)
	if !ok {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	if a.Scope != nil && a.Scope.ReadOnly && writes(r.Method) {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "this token is read-only"})
		return
	}
	if !writes(r.Method) {
		r = r.WithContext(h.S.WithGeneratedListing(r.Context(), a))
	}
	var err error
	switch r.Method {
	case "PROPFIND":
		err = h.propfind(w, r, a, segs)
	case "PROPPATCH":
		err = h.proppatch(w, r, a, segs)
	case http.MethodGet, http.MethodHead:
		err = h.get(w, r.WithContext(core.ForContent(r.Context())), a, segs)
	case http.MethodPut:
		err = h.put(w, r, a, segs)
	case "MKCOL":
		err = h.mkcol(w, r, a, segs)
	case http.MethodDelete:
		err = h.delete(w, r, a, segs)
	case "MOVE", "COPY":
		err = h.moveOrCopy(w, r, a, segs)
	case "LOCK":
		err = h.lock(w, r, a, segs)
	case "UNLOCK":
		err = h.unlock(w, r, a, segs)
	default:
		w.Header().Set("Allow", allow)
		err = &core.Error{Code: errMethod, Msg: "WebDAV doesn't support " + r.Method + " here"}
	}
	if err != nil {
		h.fail(w, r, err)
	}
}

const allow = "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, MKCOL, COPY, MOVE, LOCK, UNLOCK"

func writes(method string) bool {
	switch method {
	case http.MethodPut, http.MethodDelete, "MKCOL", "MOVE", "COPY", "LOCK", "PROPPATCH":
		return true
	}
	return false
}

// options needs no credentials: it says only what the server speaks.
// Class 2 (locks) matters: Finder mounts read-only without it.
func (h *Handler) options(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("DAV", "1, 2")
	hd.Set("MS-Author-Via", "DAV")
	hd.Set("Allow", allow)
	hd.Set("Content-Length", "0")
	w.WriteHeader(http.StatusOK)
}

// ---- Auth ----

// authenticate takes HTTP Basic (Finder) with a personal token as the
// password; the user name is ignored. A bearer token works too (curl).
// Mounting needs the person's mount capability, as the drive app does.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (core.Actor, bool) {
	_, tok, ok := r.BasicAuth()
	if !ok {
		tok, ok = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	tok = strings.TrimSpace(tok)
	if !ok || tok == "" {
		h.fail(w, r, core.ErrUnauthorized)
		return core.Actor{}, false
	}
	key := sha256.Sum256([]byte(tok))
	now := time.Now()
	h.mu.Lock()
	c, hit := h.creds[key]
	h.mu.Unlock()
	if !hit || now.After(c.until) {
		a, err := h.Verify(r.Context(), tok, r)
		if err != nil {
			h.fail(w, r, err)
			return core.Actor{}, false
		}
		if !a.User.Capabilities.Mount {
			h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "mounting the drive isn't enabled for you; ask an admin"})
			return core.Actor{}, false
		}
		a.Channel = "dav"
		c = cred{actor: a, until: now.Add(credTTL)}
		h.remember(key, c, now)
		if a.Scope != nil && a.Scope.Kind == "mount" {
			// A drive-app token: show the device as mounted over WebDAV.
			_ = h.S.Heartbeat(r.Context(), a, core.HeartbeatIn{State: "mounted", MountPath: "webdav"})
		}
	}
	a := c.actor
	a.IP, a.Agent = clientIP(r), r.UserAgent()
	return a, true
}

func (h *Handler) remember(key [32]byte, c cred, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.creds == nil {
		h.creds = map[[32]byte]cred{}
	}
	if len(h.creds) > 1000 {
		for k, v := range h.creds {
			if now.After(v.until) {
				delete(h.creds, k)
			}
		}
	}
	h.creds[key] = c
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	if i := strings.LastIndexByte(r.RemoteAddr, ':'); i > 0 {
		return strings.Trim(r.RemoteAddr[:i], "[]")
	}
	return r.RemoteAddr
}

// ---- Errors ----

// errMethod is a method the resource doesn't allow (405).
var errMethod = errors.New("method_not_allowed")

// errPrecondition is a failed If-Match / If-None-Match / Overwrite (412).
var errPrecondition = errors.New("precondition_failed")

// errTimeout: a request body stopped arriving (408).
var errTimeout = errors.New("request_timeout")

// errNotImplemented is a WebDAV feature the drive doesn't offer (501).
var errNotImplemented = errors.New("not_implemented")

// errGenerated refuses a change to a generated folder or file.
var errGenerated = &core.Error{Code: core.ErrForbidden, Msg: "generated items are read-only"}

// statusFor maps the drive's errors onto what WebDAV clients understand.
// Legal holds and retention are 423 Locked, as in the JSON API; a pause is
// 403 (Finder reads 403 as "no permission"); a full quota is 507. A managed
// folder's refusal is 403, not 423: Explorer reads 423 as a file in use and
// offers to try again, while 403 gives its "you need permission" dialog and
// Finder's "you don't have permission", and both stop there.
var statusFor = []struct {
	err    error
	status int
}{
	{core.ErrManagedTree, http.StatusForbidden},
	{core.ErrUnauthorized, http.StatusUnauthorized},
	{core.ErrNotFound, http.StatusNotFound},
	{core.ErrPaused, http.StatusForbidden},
	{core.ErrForbidden, http.StatusForbidden},
	{core.ErrGeneratedWriteRecorded, http.StatusForbidden},
	{core.ErrHeld, http.StatusLocked},
	{core.ErrManaged, http.StatusLocked},
	{core.ErrRetained, http.StatusLocked},
	{core.ErrLocked, http.StatusLocked},
	{core.ErrQuota, http.StatusInsufficientStorage},
	{core.ErrStale, http.StatusPreconditionFailed},
	{errPrecondition, http.StatusPreconditionFailed},
	{core.ErrConflict, http.StatusConflict},
	{core.ErrArchived, http.StatusConflict},
	{core.ErrInvalid, http.StatusBadRequest},
	{core.ErrIncomplete, http.StatusConflict},
	{core.ErrGone, http.StatusConflict},
	{core.ErrRateLimited, http.StatusTooManyRequests},
	{core.ErrBusy, http.StatusServiceUnavailable},
	{core.ErrAccessDown, http.StatusServiceUnavailable},
	{core.ErrNotConfigured, http.StatusNotImplemented},
	{errNotImplemented, http.StatusNotImplemented},
	{errMethod, http.StatusMethodNotAllowed},
	{errTimeout, http.StatusRequestTimeout},
}

// fail answers with a status and the drive's message as plain text.
// File names never reach the log.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	status := http.StatusInternalServerError
	msg := "something went wrong"
	// A generated file that couldn't be built (502) or is still being built
	// (503), as in the HTTP API.
	var retry *core.RunRetry
	if errors.As(err, &retry) {
		w.Header().Set("Retry-After", strconv.Itoa(retry.Seconds))
	}
	var failed *core.ErrBuildFailed
	if errors.As(err, &failed) {
		status, msg = http.StatusBadGateway, "couldn't be generated: "+failed.Error()
	} else if errors.Is(err, core.ErrBuilding) {
		status, msg = http.StatusServiceUnavailable, "being generated; try again in a moment"
	}
	for _, s := range statusFor {
		if status != http.StatusInternalServerError {
			break
		}
		if errors.Is(err, s.err) {
			status, msg = s.status, s.err.Error()
			var e *core.Error
			if errors.As(err, &e) && e.Msg != "" {
				msg = e.Msg
			}
			break
		}
	}
	if status == http.StatusInternalServerError {
		h.Log.Error("dav request failed", "method", r.Method, "err", err)
	}
	if status == http.StatusUnauthorized {
		realm := h.Realm
	if realm == "" {
		realm = "Pock Drive"
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`", charset="UTF-8"`)
		msg = "sign in with a drive token as the password (drive.pock.example → Tokens)"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, msg+"\n")
	}
}

// ---- Paths and names ----

// segments splits a request path under the prefix into NFC names.
func (h *Handler) segments(p string) ([]string, bool) {
	rest, ok := strings.CutPrefix(p, h.Prefix)
	if !ok || (rest != "" && rest[0] != '/') {
		return nil, false
	}
	var out []string
	for _, s := range strings.Split(rest, "/") {
		switch s {
		case "", ".":
			continue
		case "..":
			return nil, false
		}
		out = append(out, norm.NFC.String(s))
	}
	return out, true
}

// href is the escaped URL path for segments; folders end in a slash.
func (h *Handler) href(segs []string, dir bool) string {
	var b strings.Builder
	b.WriteString(h.Prefix)
	for _, s := range segs {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	if dir || len(segs) == 0 {
		b.WriteByte('/')
	}
	return b.String()
}

// destination reads a MOVE/COPY Destination (an absolute URL or path) and
// Overwrite header (default T).
func (h *Handler) destination(r *http.Request) ([]string, bool, error) {
	u, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || u.Path == "" {
		return nil, false, &core.Error{Code: core.ErrInvalid, Msg: "a Destination header is required"}
	}
	segs, ok := h.segments(u.Path)
	if !ok {
		return nil, false, &core.Error{Code: core.ErrForbidden, Msg: "the destination is outside the drive"}
	}
	return segs, !strings.EqualFold(r.Header.Get("Overwrite"), "F"), nil
}

// noise reports macOS bookkeeping (core.MacNoise): AppleDouble companions,
// folder view settings, and Spotlight, Trash and fsevents stores. They are
// never stored: writes are accepted and dropped, reads find nothing, so
// they never reach the drive or the web app.
func noise(segs []string) bool {
	for _, s := range segs {
		if core.MacNoise(s) {
			return true
		}
	}
	return false
}

// discard reads and drops a body (a noise write).
func discard(r *http.Request) error {
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, maxNoise+1))
	if err != nil {
		return err
	}
	if n > maxNoise {
		return &core.Error{Code: core.ErrInvalid, Msg: "too large for a macOS bookkeeping file"}
	}
	return nil
}

// etagOf is a file's version, or a generated file's result key once it is
// built (none before: its bytes don't exist yet).
func etagOf(n *core.Node) string {
	if n.Generated != nil {
		if !n.Generated.Built {
			return ""
		}
		return n.GeneratedETag()
	}
	if n.CurrentVersion == nil {
		return ""
	}
	return `"v-` + n.CurrentVersion.ID.String() + `"`
}

// versionFromETag reads the version id out of a "v-<id>" ETag.
func versionFromETag(tag string) (uuid.UUID, bool) {
	tag = strings.TrimPrefix(strings.TrimSpace(tag), "W/")
	id, err := uuid.Parse(strings.TrimPrefix(strings.Trim(tag, `"`), "v-"))
	return id, err == nil
}
