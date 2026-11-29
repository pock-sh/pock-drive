package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) pluginRoutes(r chi.Router) {
	r.Get("/plugins", h.listPluginsOverview)
	r.Post("/plugins", h.upsertPlugin)
	r.Delete("/plugins/{id}", h.deletePlugin)

	r.Get("/plugins/bindings", h.listPluginBindings)
	r.Post("/plugins/bindings", h.createPluginBinding)
	r.Patch("/plugins/bindings/{id}", h.updatePluginBinding)
	r.Delete("/plugins/bindings/{id}", h.deletePluginBinding)

	r.Get("/plugins/quick-actions", h.listPluginQuickActions)
	r.Get("/plugins/runs", h.listPluginRuns)
	r.Get("/plugins/runs/{id}", h.getPluginRun)
	r.Post("/plugins/{binding_id}/actions/{action_id}", h.invokePluginAction)

	r.Get("/nodes/{id}/plugins", h.nodePlugins)

	// Custom plugin-registered REST API routes: /api/v1/p/{binding_id}/...
	r.HandleFunc("/p/{binding_id}", h.dispatchPluginAPIRoute)
	r.HandleFunc("/p/{binding_id}/*", h.dispatchPluginAPIRoute)
}

func (h *Server) listPluginsOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := h.S.PluginsOverview(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (h *Server) upsertPlugin(w http.ResponseWriter, r *http.Request) {
	var in core.PluginDef
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	out, err := h.S.UpsertPlugin(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) deletePlugin(w http.ResponseWriter, r *http.Request) {
	if err := h.S.DeletePlugin(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) listPluginBindings(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.ListPluginBindings(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) createPluginBinding(w http.ResponseWriter, r *http.Request) {
	var in core.CreateBindingIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	b, err := h.S.CreatePluginBinding(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

func (h *Server) updatePluginBinding(w http.ResponseWriter, r *http.Request) {
	var in core.UpdateBindingIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	b, err := h.S.UpdatePluginBinding(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id"), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (h *Server) deletePluginBinding(w http.ResponseWriter, r *http.Request) {
	if err := h.S.DeletePluginBinding(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) listPluginQuickActions(w http.ResponseWriter, r *http.Request) {
	items, err := h.S.AllPluginQuickActions(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) nodePlugins(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid node id"})
		return
	}
	items, err := h.S.NodePluginActions(r.Context(), ActorFrom(r.Context()), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Server) listPluginRuns(w http.ResponseWriter, r *http.Request) {
	bindingID := strings.TrimSpace(r.URL.Query().Get("binding_id"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	runs, err := h.S.PluginRunsFor(r.Context(), ActorFrom(r.Context()), bindingID, limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": runs})
}

func (h *Server) getPluginRun(w http.ResponseWriter, r *http.Request) {
	run, err := h.S.PluginRunFor(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func parsePluginActionInput(r *http.Request) (map[string]any, time.Duration, string) {
	input := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") ||
		strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		_ = r.ParseForm()
		for k, vals := range r.Form {
			if len(vals) > 0 {
				if vals[0] == "true" || vals[0] == "on" {
					input[k] = true
				} else if vals[0] == "false" {
					input[k] = false
				} else {
					input[k] = vals[0]
				}
			}
		}
	} else if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&input)
	}
	for k, vals := range r.URL.Query() {
		if k == "wait" || k == "trigger" || len(vals) == 0 {
			continue
		}
		if _, exists := input[k]; !exists {
			input[k] = vals[0]
		}
	}
	waitDur := time.Duration(0)
	waitQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("wait")))
	if waitQ == "1" || waitQ == "true" || waitQ == "yes" {
		waitDur = 120 * time.Second
	} else if secs, err := strconv.Atoi(waitQ); err == nil && secs > 0 {
		if secs > 300 {
			secs = 300
		}
		waitDur = time.Duration(secs) * time.Second
	}
	if wv, ok := input["wait"]; ok {
		switch x := wv.(type) {
		case bool:
			if x {
				waitDur = 120 * time.Second
			}
		case float64:
			if x > 0 {
				s := int(x)
				if s > 300 {
					s = 300
				}
				waitDur = time.Duration(s) * time.Second
			}
		}
		delete(input, "wait")
	}
	trigger := strings.TrimSpace(r.URL.Query().Get("trigger"))
	if tv, ok := input["trigger"].(string); ok && tv != "" {
		trigger = tv
		delete(input, "trigger")
	}
	return input, waitDur, trigger
}

func (h *Server) invokePluginAction(w http.ResponseWriter, r *http.Request) {
	bindingID := chi.URLParam(r, "binding_id")
	actionID := chi.URLParam(r, "action_id")
	input, waitDur, trigger := parsePluginActionInput(r)
	if trigger == "" {
		trigger = "rest"
	}
	run, err := h.S.InvokePluginAction(r.Context(), ActorFrom(r.Context()), bindingID, actionID, trigger, input, waitDur)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	status := http.StatusAccepted
	if run.Status == "done" {
		status = http.StatusOK
	} else if run.Status == "failed" {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, run)
}

// pluginMethodAllowed answers 405 unless the request uses the method the
// route's kind of action needs: GET (or HEAD) for the read-only built-ins,
// POST for anything that runs an action, so that every action is a request
// the CSRF check covers. It reports whether the request may go on.
func pluginMethodAllowed(w http.ResponseWriter, r *http.Request, rt *core.PluginRoute) bool {
	if core.PluginRouteReads(rt.ActionID) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return true
		}
		w.Header().Set("Allow", "GET, HEAD")
	} else {
		if r.Method == http.MethodPost {
			return true
		}
		w.Header().Set("Allow", "POST")
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed",
		"message": "this plugin route answers " + w.Header().Get("Allow") + " only"})
	return false
}

func matchPluginRoute(routes []core.PluginRoute, kind, method, subPath string) *core.PluginRoute {
	norm := "/" + strings.Trim(subPath, "/")
	for i := range routes {
		rt := &routes[i]
		if rt.Kind != kind {
			continue
		}
		if rt.Method != "" && !strings.EqualFold(rt.Method, method) {
			continue
		}
		rPath := "/" + strings.Trim(rt.Path, "/")
		if rPath == norm {
			return rt
		}
	}
	return nil
}

// dispatchPluginAPIRoute serves plugin-registered REST routes under /api/v1/p/{binding_id}/*
func (h *Server) dispatchPluginAPIRoute(w http.ResponseWriter, r *http.Request) {
	bindingID := chi.URLParam(r, "binding_id")
	subPath := "/" + strings.Trim(chi.URLParam(r, "*"), "/")
	a := ActorFrom(r.Context())
	binding, plugin, err := h.S.GetPluginBindingAndDef(r.Context(), a, bindingID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rt := matchPluginRoute(plugin.Routes, "api", r.Method, subPath)
	if rt == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error":   "not_found",
			"message": fmt.Sprintf("no API route %s %s registered for binding %s", r.Method, subPath, bindingID),
		})
		return
	}
	if !pluginMethodAllowed(w, r, rt) {
		return
	}
	if rt.ActionID == "_status" {
		runs, _ := h.S.PluginRunsFor(r.Context(), a, bindingID, 15)
		writeJSON(w, http.StatusOK, map[string]any{
			"binding": binding,
			"plugin": map[string]any{
				"id":      plugin.ID,
				"name":    plugin.Name,
				"version": plugin.Version,
				"routes":  plugin.Routes,
			},
			"recent_runs": runs,
		})
		return
	}
	input, waitDur, _ := parsePluginActionInput(r)
	run, err := h.S.InvokePluginAction(r.Context(), a, bindingID, rt.ActionID, "rest", input, waitDur)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	status := http.StatusAccepted
	if run.Status == "done" {
		status = http.StatusOK
	} else if run.Status == "failed" {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, run)
}

// dispatchPluginWebRoute serves plugin-registered Web routes under /p/{binding_id}/*
func (h *Server) dispatchPluginWebRoute(w http.ResponseWriter, r *http.Request) {
	bindingID := chi.URLParam(r, "binding_id")
	subPath := "/" + strings.Trim(chi.URLParam(r, "*"), "/")
	a := ActorFrom(r.Context())
	binding, plugin, err := h.S.GetPluginBindingAndDef(r.Context(), a, bindingID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rt := matchPluginRoute(plugin.Routes, "web", r.Method, subPath)
	if rt == nil {
		http.NotFound(w, r)
		return
	}
	if !pluginMethodAllowed(w, r, rt) {
		return
	}
	if rt.ActionID == "_web_form" {
		h.renderPluginWebForm(w, binding, plugin, nil, "")
		return
	}
	input, waitDur, _ := parsePluginActionInput(r)
	if waitDur == 0 {
		waitDur = 60 * time.Second
	}
	run, err := h.S.InvokePluginAction(r.Context(), a, bindingID, rt.ActionID, "web", input, waitDur)
	if err != nil {
		h.renderPluginWebForm(w, binding, plugin, nil, err.Error())
		return
	}
	h.renderPluginWebForm(w, binding, plugin, run, "")
}

func (h *Server) renderPluginWebForm(w http.ResponseWriter, b *core.PluginBinding, p *core.PluginDef, run *core.PluginRun, errMsg string) {
	var fieldsHTML strings.Builder
	submitLabel := "Run"
	if len(p.UIActions) > 0 {
		act := p.UIActions[0]
		if act.SubmitLabel != "" {
			submitLabel = act.SubmitLabel
		}
		for _, f := range act.Fields {
			reqAttr := ""
			if f.Required {
				reqAttr = " required"
			}
			if f.Type == "boolean" {
				fieldsHTML.WriteString(fmt.Sprintf(`<label style="display:flex;align-items:center;gap:8px;margin:10px 0;font-size:13px;color:#d4d4d8"><input type="checkbox" name="%s" value="true"/> %s</label>`,
					html.EscapeString(f.Name), html.EscapeString(f.Label)))
			} else {
				itype := "text"
				if f.Type == "url" {
					itype = "url"
				}
				fieldsHTML.WriteString(fmt.Sprintf(`<label style="display:block;margin:10px 0;font-size:12px;color:#a1a1aa">%s<input type="%s" name="%s" placeholder="%s"%s style="display:block;width:100%%;margin-top:6px;padding:10px 12px;border-radius:8px;border:1px solid #27272a;background:#09090b;color:#f4f4f5;font-size:14px;box-sizing:border-box"/></label>`,
					html.EscapeString(f.Label), itype, html.EscapeString(f.Name), html.EscapeString(f.Placeholder), reqAttr))
			}
		}
	}

	statusHTML := ""
	if errMsg != "" {
		statusHTML = fmt.Sprintf(`<div style="margin-top:14px;padding:10px 12px;border-radius:8px;background:#3f1215;border:1px solid #7f1d1d;color:#fca5a5;font-size:13px">%s</div>`, html.EscapeString(errMsg))
	} else if run != nil {
		msg := fmt.Sprintf("Run %s · status: %s", run.ID[:8], run.Status)
		if run.CreatedFilename != "" {
			msg += " · saved " + run.CreatedFilename
		}
		if run.Error != "" {
			msg += " · error: " + run.Error
		}
		statusHTML = fmt.Sprintf(`<div style="margin-top:14px;padding:10px 12px;border-radius:8px;background:#052e16;border:1px solid #166534;color:#86efac;font-size:13px">%s</div>`, html.EscapeString(msg))
	}

	title := b.Label
	if title == "" {
		title = p.Name + " · " + b.ScopePath
	}
	page := fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s — Pock Drive Plugin</title></head>
<body style="margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0a0a0c;color:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,sans-serif">
  <div style="width:min(460px,92vw);padding:24px;border-radius:14px;background:#111114;border:1px solid #27272a">
    <div style="font-size:11px;font-family:ui-monospace,monospace;color:#22c55e;text-transform:uppercase;letter-spacing:.08em">Pock Drive Plugin · %s</div>
    <h1 style="margin:6px 0 4px;font-size:20px">%s</h1>
    <div style="font-size:12px;color:#a1a1aa;margin-bottom:16px">Target folder: <code style="color:#e4e4e7">%s</code></div>
    <form id="plugin-form" method="POST" action="/p/%s/submit">
      %s
      <button type="submit" style="margin-top:14px;width:100%%;padding:10px 16px;border-radius:8px;border:0;background:#22c55e;color:#052e16;font-weight:600;font-size:14px;cursor:pointer">%s</button>
    </form>
    <div id="plugin-status">%s</div>
    <div style="margin-top:16px;padding-top:12px;border-top:1px solid #27272a;font-size:11px;color:#71717a;font-family:ui-monospace,monospace">
      REST: POST /api/v1/p/%s/download
    </div>
  </div>
<script>
// Sent with fetch so it carries X-Drive-Request, as every signed-in write
// must (a plain form post can't, and is refused).
document.getElementById("plugin-form").addEventListener("submit", async function (ev) {
  ev.preventDefault();
  var form = ev.currentTarget, button = form.querySelector("button"), status = document.getElementById("plugin-status");
  button.disabled = true;
  try {
    var resp = await fetch(form.action, {method: "POST", credentials: "same-origin",
      headers: {"X-Drive-Request": "1", "Content-Type": "application/x-www-form-urlencoded"},
      body: new URLSearchParams(new FormData(form))});
    var text = await resp.text(), shown = null;
    if ((resp.headers.get("Content-Type") || "").indexOf("text/html") === 0) {
      shown = new DOMParser().parseFromString(text, "text/html").getElementById("plugin-status");
    }
    if (shown) {
      status.innerHTML = shown.innerHTML;
    } else {
      var msg = "HTTP " + resp.status;
      try { msg = JSON.parse(text).message || msg; } catch (e) {}
      status.textContent = msg;
    }
  } catch (e) {
    status.textContent = String(e);
  }
  button.disabled = false;
});
</script>
</body></html>`,
		html.EscapeString(title), html.EscapeString(p.ID), html.EscapeString(title),
		html.EscapeString(b.ScopePath), html.EscapeString(b.ID), fieldsHTML.String(),
		html.EscapeString(submitLabel), statusHTML, html.EscapeString(b.ID))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(page))
}

// workerPluginUpload receives the file a plugin run's worker job or webhook
// made, through the run's signed upload URL (single use, expiring). It is
// saved as the person who started the run, once central access control
// says they may still use the drive.
func (h *Server) workerPluginUpload(w http.ResponseWriter, r *http.Request) {
	runID := chi.URLParam(r, "id")
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	rawName := strings.TrimSpace(r.Header.Get("X-Pock-Filename"))
	if rawName == "" {
		rawName = strings.TrimSpace(r.URL.Query().Get("filename"))
	}
	if decoded, err := url.QueryUnescape(rawName); err == nil && decoded != "" {
		rawName = decoded
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	allow := func(ctx context.Context, u *core.User) error {
		dec, err := h.decide(ctx, u)
		if err != nil {
			return &core.Error{Code: core.ErrAccessDown, Msg: "access control is unreachable; try again shortly"}
		}
		if !dec.Allowed {
			return &core.Error{Code: core.ErrUnauthorized, Msg: "the person who started this run can no longer use the drive"}
		}
		return h.S.SyncRole(ctx, u, dec.Role)
	}
	meta, err := h.S.IngestPluginUpload(r.Context(), runID, tok, rawName, ct, r.ContentLength, r.Body, allow)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, meta)
}
