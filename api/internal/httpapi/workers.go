package httpapi

import (
	"crypto/subtle"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) workerRoutes(r chi.Router) {
	r.Use(h.authenticateWorker)
	r.Post("/register", h.workerRegister)
	r.Post("/heartbeat", h.workerHeartbeat)
	r.Post("/claim", h.workerClaim)
	r.Post("/jobs/{id}/progress", h.workerJobProgress)
	r.Post("/jobs/{id}/complete", h.workerJobComplete)
	r.Post("/jobs/{id}/suspend", h.workerJobSuspend)
	r.Post("/jobs/{id}/fail", h.workerJobFail)
}

func (h *Server) adminWorkerRoutes(r chi.Router) {
	r.Get("/workers", h.adminWorkers)
	r.Post("/workers/push", h.adminRegisterPushWorker)
	r.Post("/workers/{id}/pause", h.adminPauseWorker)
	r.Post("/workers/{id}/resume", h.adminResumeWorker)
	r.Post("/jobs/run-script", h.adminRunPsychoscript)
	r.Post("/jobs/{id}/retry", h.adminRetryWorkerJob)
	r.Post("/jobs/{id}/cancel", h.adminCancelWorkerJob)
}

func (h *Server) authenticateWorker(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Dedicated DRIVE_WORKER_TOKEN bearer secret (for native M4, remote RTX, Lambda, Firecracker)
		if tok := strings.TrimSpace(h.Cfg.WorkerToken); tok != "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
				if len(got) == len(tok) && subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		// 2. Logged-in admin session cookie (allows Browser Web Worker tabs to join seamlessly).
		// It goes through the same checks as every other cookie request
		// (authenticate: X-Drive-Request on writes, central access
		// control), then must be an enabled admin's.
		if _, err := r.Cookie(sessionCookie); err == nil {
			cr := r.Clone(r.Context())
			cr.Header.Del("Authorization") // the cookie is the credential here, not some other bearer
			h.authenticate("web")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a := ActorFrom(r.Context())
				if a.User == nil || !a.User.IsAdmin() || a.User.DisabledAt != nil {
					workerUnauthorized(w)
					return
				}
				next.ServeHTTP(w, r)
			})).ServeHTTP(w, cr)
			return
		}
		workerUnauthorized(w)
	})
}

func workerUnauthorized(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "valid worker token or admin session required"})
}

func (h *Server) workerRegister(w http.ResponseWriter, r *http.Request) {
	var in core.WorkerRegisterIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	node, err := h.S.RegisterWorker(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, node)
}

func (h *Server) workerHeartbeat(w http.ResponseWriter, r *http.Request) {
	var in core.WorkerHeartbeatIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	status, err := h.S.HeartbeatWorker(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": status})
}

func (h *Server) workerClaim(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID     string   `json:"worker_id"`
		Capabilities []string `json:"capabilities"`
		WaitSeconds  int      `json:"wait_seconds"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	wait := 12 * time.Second
	if in.WaitSeconds > 0 && in.WaitSeconds <= 25 {
		wait = time.Duration(in.WaitSeconds) * time.Second
	}
	env, err := h.S.ClaimWorkerJob(r.Context(), in.WorkerID, in.Capabilities, wait)
	if err != nil {
		if r.Context().Err() != nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.fail(w, r, err)
		return
	}
	if env == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, env)
}

func (h *Server) workerJobProgress(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID    string `json:"worker_id"`
		LeaseToken  string `json:"lease_token"`
		Progress    int    `json:"progress"`
		Stage       string `json:"stage"`
		DisplayName string `json:"display_name"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.ProgressWorkerJob(r.Context(), chi.URLParam(r, "id"), in.WorkerID, in.LeaseToken, in.Progress, in.Stage, in.DisplayName); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) workerJobComplete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID   string         `json:"worker_id"`
		LeaseToken string         `json:"lease_token"`
		Result     map[string]any `json:"result"`
		Logs       []string       `json:"logs"`
		RunMs      int64          `json:"run_ms"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.CompleteWorkerJob(r.Context(), chi.URLParam(r, "id"), in.WorkerID, in.LeaseToken, in.Result, in.Logs, in.RunMs); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) workerJobSuspend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID    string   `json:"worker_id"`
		LeaseToken  string   `json:"lease_token"`
		SnapshotB64 string   `json:"snapshot_b64"`
		Logs        []string `json:"logs"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.SuspendWorkerJob(r.Context(), chi.URLParam(r, "id"), in.WorkerID, in.LeaseToken, in.SnapshotB64, in.Logs); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) workerJobFail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkerID   string   `json:"worker_id"`
		LeaseToken string   `json:"lease_token"`
		Error      string   `json:"error"`
		Logs       []string `json:"logs"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.S.FailWorkerJob(r.Context(), chi.URLParam(r, "id"), in.WorkerID, in.LeaseToken, in.Error, in.Logs); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Admin Monitoring & Control Endpoints ---

func (h *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	a := ActorFrom(r.Context())
	if a.User == nil || !a.User.IsAdmin() {
		h.fail(w, r, core.ErrForbidden)
		return false
	}
	return true
}

func (h *Server) adminWorkers(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	ov, err := h.S.WorkerMeshOverview(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, ov)
}

func (h *Server) adminRegisterPushWorker(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	var in core.WorkerRegisterIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if in.Kind == "" {
		in.Kind = "lambda"
	}
	if strings.TrimSpace(in.EndpointURL) == "" {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "endpoint_url is required for push workers"})
		return
	}
	in.ByAdmin = true // an admin chose this endpoint, so it may be on this machine or the LAN's edge
	node, err := h.S.RegisterWorker(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, node)
}

func (h *Server) adminPauseWorker(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if err := h.S.SetWorkerStatus(r.Context(), chi.URLParam(r, "id"), "paused"); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) adminResumeWorker(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if err := h.S.SetWorkerStatus(r.Context(), chi.URLParam(r, "id"), "online"); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) adminRunPsychoscript(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	var in struct {
		Name         string   `json:"name"`
		Script       string   `json:"script"`
		RequiredCaps []string `json:"required_caps"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	jobID, err := h.S.RunAdhocPsychoscript(r.Context(), in.Name, in.Script, in.RequiredCaps)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 202, map[string]string{"job_id": jobID, "status": "queued"})
}

func (h *Server) adminRetryWorkerJob(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if err := h.S.RetryWorkerJob(r.Context(), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) adminCancelWorkerJob(w http.ResponseWriter, r *http.Request) {
	if !h.requireAdmin(w, r) {
		return
	}
	if err := h.S.CancelWorkerJob(r.Context(), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// serveExtensionThumbnail serves a cached or freshly generated WebP thumbnail from the
// unified extension worker mesh. Returns true if it handled the HTTP response.
func (h *Server) serveExtensionThumbnail(w http.ResponseWriter, r *http.Request, nodeID uuid.UUID, c *core.Content) bool {
	if c == nil {
		return false
	}
	if _, ok := core.ExtensionThumbnailRecipe(c.Name, c.Mime); !ok {
		return false
	}
	tkey, ready, err := h.S.EnsureThumbnail(r.Context(), nodeID, c, 3500*time.Millisecond)
	if err != nil {
		return false
	}
	if !ready {
		w.Header().Set("Retry-After", "2")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "key": tkey})
		return true
	}
	rc, err := h.S.Blob.Open(r.Context(), tkey)
	if err != nil {
		return false
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
	return true
}

func (h *Server) warmFolderThumbnails(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		limit := 400
		if q := strings.TrimSpace(r.URL.Query().Get("limit")); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n > 0 {
				limit = n
			}
		}
		res, err := h.S.WarmFolderThumbnails(r.Context(), a, id, limit)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, res)
		return nil
	})(w, r)
}
