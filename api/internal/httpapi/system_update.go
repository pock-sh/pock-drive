package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/updater"
)

// trackInFlight counts active HTTP requests (uploads, downloads, API writes) excluding
// long-lived SSE event streams and health/update status checks so Smart Auto-Update waits cleanly for idle.
func (h *Server) trackInFlight(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		ignore := p == "/healthz" || p == "/readyz" ||
			strings.HasPrefix(p, "/api/v1/system/update") ||
			strings.HasPrefix(p, "/api/worker/v1/claim") ||
			strings.HasPrefix(p, "/api/worker/v1/heartbeat") ||
			strings.HasPrefix(p, "/api/v1/p2p/nearby/heartbeat") ||
			strings.HasSuffix(p, "/events") ||
			strings.Contains(p, "/stream")
		if !ignore {
			h.activeReq.Add(1)
			defer h.activeReq.Add(-1)
		}
		next.ServeHTTP(w, r)
	})
}

// systemUpdateCheck is the server's version and update state. Only an admin
// checks for a release (forced or the first check): anyone else reads the
// state as the last check left it, without its errors or what keeps the
// server busy, and is refused a forced check.
func (h *Server) systemUpdateCheck(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if a := ActorFrom(r.Context()); !a.User.IsAdmin() {
		if force {
			h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "only an admin can check for updates"})
			return
		}
		st := updater.Status{
			CurrentVersion: updater.NormalizeVersion(updater.Version),
			LatestVersion:  updater.NormalizeVersion(updater.Version),
			AutoUpdate:     h.Cfg.AutoUpdate,
			Channel:        h.Cfg.UpdateChannel,
			Phase:          "idle",
		}
		if h.Updater != nil {
			st = h.Updater.Snapshot(r.Context())
			st.LastError, st.BusyCount, st.BusyReason = "", 0, ""
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	if h.Updater != nil {
		if force || h.Updater.Snapshot(r.Context()).CheckedAt == "" {
			st, _ := h.Updater.CheckNow(r.Context(), force)
			if st != nil {
				writeJSON(w, http.StatusOK, st)
				return
			}
		}
		writeJSON(w, http.StatusOK, h.Updater.Snapshot(r.Context()))
		return
	}
	st, err := updater.Check(r.Context(), h.Cfg.UpdateRepo, h.Cfg.AutoUpdate, force)
	if err != nil {
		writeJSON(w, http.StatusOK, updater.Status{
			CurrentVersion: updater.NormalizeVersion(updater.Version),
			LatestVersion:  updater.NormalizeVersion(updater.Version),
			AutoUpdate:     h.Cfg.AutoUpdate,
			Channel:        h.Cfg.UpdateChannel,
			WaitForIdle:    h.Cfg.UpdateWaitForIdle,
			Phase:          "idle",
			CheckedAt:      time.Now().UTC().Format(time.RFC3339),
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Server) systemUpdateConfig(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if !a.User.IsAdmin() || (a.Scope != nil && a.Scope.ReadOnly) {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	var in updater.RuntimeConfig
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	if in.Repo == "" {
		in.Repo = h.Cfg.UpdateRepo
	}
	saved, err := h.S.SaveAutoUpdateConfig(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if h.Updater != nil {
		h.Updater.UpdateConfig(saved)
		writeJSON(w, http.StatusOK, h.Updater.Snapshot(r.Context()))
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *Server) systemUpdateApply(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if !a.User.IsAdmin() || (a.Scope != nil && a.Scope.ReadOnly) {
		http.Error(w, "admin required", http.StatusForbidden)
		return
	}
	forceNow := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	if h.Updater != nil {
		st, err := h.Updater.CheckNow(r.Context(), true)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if !st.UpdateAvailable {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"current_version":  st.CurrentVersion,
				"latest_version":   st.LatestVersion,
				"update_available": false,
				"restarting":       false,
				"phase":            st.Phase,
			})
			return
		}
		h.Updater.TriggerApply(forceNow)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"current_version":  st.CurrentVersion,
			"latest_version":   st.LatestVersion,
			"update_available": true,
			"restarting":       forceNow,
			"phase":            "downloading",
			"wait_for_idle":    h.Updater.Config().WaitForIdle && !forceNow,
		})
		return
	}
	st, err := updater.Apply(r.Context(), h.Cfg.UpdateRepo)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"current_version":  st.CurrentVersion,
		"latest_version":   st.LatestVersion,
		"update_available": st.UpdateAvailable,
		"restarting":       st.UpdateAvailable,
	})
}
