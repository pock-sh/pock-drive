package httpapi

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Changes feed limits, per API process: each credential (a device or API
// token, or the person's browser sessions together) and, on top, each person
// across all their credentials, so many devices can't be used to flood.
const (
	changesPerCredential = 60
	changesPerPerson     = 240
)

var (
	changesLimitOnce sync.Once
	changesCredLimit *limiter
	changesUserLimit *limiter
)

func changesAllowed(a core.Actor) bool {
	changesLimitOnce.Do(func() {
		changesCredLimit = newLimiter(changesPerCredential, time.Minute)
		changesUserLimit = newLimiter(changesPerPerson, time.Minute)
	})
	cred := "web:" + a.User.ID.String()
	if a.Scope != nil {
		cred = "token:" + a.Scope.TokenID.String()
	}
	// Both are counted: a refused request still spends the person's budget.
	okCred := changesCredLimit.allow(cred)
	okUser := changesUserLimit.allow(a.User.ID.String())
	return okCred && okUser
}

// changes is GET /api/v1/changes (core/changes.go, docs/api.md).
func (h *Server) changes(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil {
		h.fail(w, r, core.ErrUnauthorized)
		return
	}
	if !changesAllowed(a) {
		w.Header().Set("Retry-After", "60")
		h.fail(w, r, core.ErrRateLimited)
		return
	}
	q := r.URL.Query()
	var in core.ChangesIn
	if v := q.Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "since must be a cursor from a previous answer (an integer)"})
			return
		}
		in.Since = &n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > core.ChangesMaxLimit {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "limit must be between 1 and " + strconv.Itoa(core.ChangesMaxLimit)})
			return
		}
		in.Limit = n
	}
	if v := q.Get("folder"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			h.fail(w, r, core.ErrNotFound)
			return
		}
		in.Folder = &id
	}
	page, err := h.S.Changes(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if page.Held {
		w.Header().Set("Retry-After", "1")
	}
	writeJSON(w, http.StatusOK, page)
}
