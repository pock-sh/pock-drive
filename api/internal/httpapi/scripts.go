package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// Scripts (docs/scripts.md, docs/guide-scripts.md). Every route answers
// 404 unless DRIVE_SCRIPTS=1.

// scriptRoutes: actions on folders and runs, for people.
func (h *Server) scriptRoutes(r chi.Router) {
	r = r.With(h.scriptsOn)
	r.Get("/nodes/{id}/actions", h.nodeActions)
	r.With(refuseMountWrites).Post("/nodes/{id}/actions/{binding}/{action}/runs", h.runScriptAction)
	r.Get("/script-runs/{id}", h.scriptRun)
	h.scriptWizardRoutes(r) // scripts_wizard.go (F3)
}

// adminScriptRoutes: review, approval, bindings and the stop switch
// (under /admin, admins only).
func (h *Server) adminScriptRoutes(r chi.Router) {
	r = r.With(h.scriptsOn)
	r.Get("/scripts", h.adminScripts)
	r.Post("/scripts/bundles", h.adminUploadScriptBundle)
	r.Get("/scripts/state", h.adminScriptsState)
	r.Put("/scripts/state", h.adminSetScriptsState)
	r.Get("/scripts/{id}", h.adminScript)
	r.Get("/scripts/{id}/runs", h.adminScriptRuns)
	r.Post("/scripts/{id}/revoke", h.adminRevokeScript)
	r.Post("/scripts/{id}/bindings", h.adminBindScript)
	r.Get("/script-bindings", h.adminScriptBindings)
	r.Delete("/script-bindings/{id}", h.adminUnbindScript)
	r.Post("/script-bindings/{id}/pause", h.adminPauseScriptBinding)
	r.Post("/script-bindings/{id}/resume", h.adminResumeScriptBinding)
	r.Get("/script-versions/{id}", h.adminScriptVersion)
	r.Post("/script-versions/{id}/approve", h.adminApproveScriptVersion)
	r.Post("/script-versions/{id}/reject", h.adminRejectScriptVersion)
	h.scriptAutomationRoutes(r) // scripts_automation.go (F2)
	h.scriptStoreRoutes(r)      // scripts_store.go (F1)
}

func (h *Server) scriptsOn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.S.Scripts == nil {
			h.fail(w, r, core.ErrNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Server) nodeActions(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		out, err := h.S.NodeActions(r.Context(), a, id)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) runScriptAction(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		binding, err := pathID(r, "binding")
		if err != nil {
			return err
		}
		// The request limiter, per person (review M1), before anything is
		// read or started.
		if a.User != nil && !h.limiter.allow("script-run:"+a.User.ID.String()) {
			return core.ErrRateLimited
		}
		var in core.ScriptRunIn
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, scriptdecl.MaxInputBytes+4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			return &core.Error{Code: core.ErrInvalid, Msg: "invalid JSON body: " + err.Error()}
		}
		run, err := h.S.RunScriptAction(r.Context(), a, id, binding, chi.URLParam(r, "action"), in)
		return send(w, 200, run, err)
	})(w, r)
}

func (h *Server) scriptRun(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		run, err := h.S.GetScriptRun(r.Context(), a, id)
		return send(w, 200, run, err)
	})(w, r)
}

func (h *Server) adminScripts(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ListScripts(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, items(out), err)
}

func (h *Server) adminUploadScriptBundle(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, scriptdecl.MaxBundleBytes))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "a bundle is a .tar.gz of at most 8 MiB"})
		return
	}
	out, err := h.S.UploadScriptBundle(r.Context(), ActorFrom(r.Context()), b, r.URL.Query().Get("source"))
	status := http.StatusCreated
	if out != nil && out.Existed {
		status = http.StatusOK
	}
	h.reply(w, r, status, out, err)
}

func (h *Server) adminScriptsState(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.ScriptsStatus(r.Context(), ActorFrom(r.Context()))
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminSetScriptsState(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Stopped bool   `json:"stopped"`
		Reason  string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.StopScripts(r.Context(), ActorFrom(r.Context()), in.Stopped, in.Reason)
	h.reply(w, r, 200, out, err)
}

func (h *Server) adminScript(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		out, err := h.S.GetScript(r.Context(), a, id)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) adminScriptRuns(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		out, err := h.S.ScriptRuns(r.Context(), a, id)
		return send(w, 200, items(out), err)
	})(w, r)
}

func (h *Server) adminRevokeScript(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in reasonIn
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.RevokeScript(r.Context(), a, id, in.Reason)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) adminBindScript(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			FolderID uuid.UUID `json:"folder_id"`
			// UseOverride: grant rights the admin holds on the folder only
			// through their admin override (spec S-05); recorded.
			UseOverride bool `json:"use_override"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.BindScriptWith(r.Context(), a, id, in.FolderID, core.ScriptBindIn{UseOverride: in.UseOverride})
		return send(w, http.StatusCreated, out, err)
	})(w, r)
}

func (h *Server) adminScriptBindings(w http.ResponseWriter, r *http.Request) {
	var f core.BindingFilter
	for k, dst := range map[string]**uuid.UUID{"script": &f.Script, "folder": &f.Folder} {
		if v := r.URL.Query().Get(k); v != "" {
			id, err := uuid.Parse(v)
			if err != nil {
				h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: k + " is not an id"})
				return
			}
			*dst = &id
		}
	}
	f.State = r.URL.Query().Get("state")
	out, err := h.S.ListScriptBindings(r.Context(), ActorFrom(r.Context()), f)
	h.reply(w, r, 200, map[string]any{"bindings": out}, err)
}

func (h *Server) adminPauseScriptBinding(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in reasonIn
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.PauseScriptBinding(r.Context(), a, id, in.Reason)
		return send(w, 200, map[string]any{"binding": out}, err)
	})(w, r)
}

func (h *Server) adminResumeScriptBinding(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			UseOverride bool `json:"use_override"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.ResumeScriptBinding(r.Context(), a, id, in.UseOverride)
		return send(w, 200, map[string]any{"binding": out}, err)
	})(w, r)
}

func (h *Server) adminUnbindScript(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.UnbindScript(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) adminScriptVersion(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		// ?rights=<a JSON list of rights, as an approval sends them>: the
		// review of that grant instead of the default one (external review
		// 2026-11, finding D: restoring what the last approver withheld is
		// shown as a change before it is committed).
		var sel *[]scriptdecl.Right
		if q := r.URL.Query().Get("rights"); q != "" {
			var rs []scriptdecl.Right
			if err := json.Unmarshal([]byte(q), &rs); err != nil {
				return send(w, 0, nil, &core.Error{Code: core.ErrInvalid, Msg: "rights must be a JSON list of rights"})
			}
			sel = &rs
		}
		out, err := h.S.ScriptVersionFor(r.Context(), a, id, sel)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) adminApproveScriptVersion(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.ScriptApproveIn
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.ApproveScriptVersion(r.Context(), a, id, in)
		return send(w, 200, out, err)
	})(w, r)
}

func (h *Server) adminRejectScriptVersion(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in struct {
			Note string `json:"note"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		out, err := h.S.RejectScriptVersion(r.Context(), a, id, in.Note)
		return send(w, 200, out, err)
	})(w, r)
}
