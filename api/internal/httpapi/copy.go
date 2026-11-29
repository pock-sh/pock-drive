package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

const (
	copyTick = 250 * time.Millisecond
	copyIdle = 15 * time.Second
)

// POST /nodes/{id}/copy (docs/api.md "Copy"). Refusals found while checking
// come back as ordinary errors. Asked for with Accept: application/x-ndjson,
// the copy itself streams its progress as JSON lines
// (a line at least every copyIdle, so proxies keep the request open) and
// ends with a "done" or "error" line; otherwise the answer is the result.
// An Idempotency-Key header makes a repeat return the first copy's result.
func (h *Server) copyNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.CopyIn
		if err := decode(r, &in); err != nil {
			return err
		}
		in.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		plan, err := h.S.PrepareCopy(r.Context(), a, id, in)
		if err != nil {
			return err
		}
		stream := strings.Contains(r.Header.Get("Accept"), "application/x-ndjson")
		if plan.Done != nil {
			w.Header().Set("Idempotent-Replayed", "true")
			if !stream {
				writeJSON(w, http.StatusCreated, plan.Done)
				return nil
			}
			out := newCopyStream(w)
			out.line(map[string]any{"type": "done", "result": plan.Done})
			return nil
		}
		if !stream {
			res, err := plan.Run(r.Context(), nil)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusCreated, res)
			return nil
		}
		out := newCopyStream(w)
		out.line(map[string]any{"type": "start", "items": plan.Items, "files": plan.Files, "bytes": plan.Bytes})
		var files, bytes atomic.Int64
		stop := make(chan struct{})
		var ticking sync.WaitGroup
		ticking.Add(1)
		go func() {
			defer ticking.Done()
			t := time.NewTicker(copyTick)
			defer t.Stop()
			last, at := int64(-1), time.Now()
			for {
				select {
				case <-stop:
					return
				case now := <-t.C:
					n := bytes.Load() + files.Load()
					if n != last || now.Sub(at) >= copyIdle {
						last, at = n, now
						out.line(map[string]any{"type": "progress", "files": files.Load(), "bytes": bytes.Load()})
					}
				}
			}
		}()
		res, err := plan.Run(r.Context(), func(p core.CopyProgress) {
			files.Store(int64(p.Files))
			bytes.Store(p.Bytes)
		})
		close(stop)
		ticking.Wait()
		if err != nil {
			if r.Context().Err() != nil {
				return nil // the client went away (GET /copy-requests/{key} says what became of it)
			}
			rec := &recordedError{header: http.Header{}}
			h.fail(rec, r, err)
			var body map[string]any
			_ = json.Unmarshal(rec.body, &body)
			if body == nil {
				body = map[string]any{"error": "internal", "message": "something went wrong"}
			}
			body["type"], body["status"] = "error", rec.status
			out.line(body)
			return nil
		}
		out.line(map[string]any{"type": "done", "result": res})
		return nil
	})(w, r)
}

// GET /copy-requests/{key}: what became of the caller's copy sent with
// that Idempotency-Key, without starting one ("done" with its result,
// "running", or "none"). The web app asks after Stop, to say whether the
// copy had already been made.
func (h *Server) copyRequestState(w http.ResponseWriter, r *http.Request) {
	state, res, err := h.S.CopyRequestState(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "key"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "result": res})
}

// copyStream writes JSON lines, one at a time.
type copyStream struct {
	mu sync.Mutex
	w  http.ResponseWriter
}

func newCopyStream(w http.ResponseWriter) *copyStream {
	hd := w.Header()
	hd.Set("Content-Type", "application/x-ndjson")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	return &copyStream{w: w}
}

func (c *copyStream) line(v any) {
	b, _ := json.Marshal(v)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.w.Write(append(b, '\n'))
	if f, ok := c.w.(http.Flusher); ok {
		f.Flush()
	}
}

// recordedError captures what fail would have answered, for an error line.
type recordedError struct {
	header http.Header
	status int
	body   []byte
}

func (e *recordedError) Header() http.Header  { return e.header }
func (e *recordedError) WriteHeader(code int) { e.status = code }
func (e *recordedError) Write(b []byte) (int, error) {
	if e.status == 0 {
		e.status = http.StatusOK
	}
	e.body = append(e.body, b...)
	return len(b), nil
}

