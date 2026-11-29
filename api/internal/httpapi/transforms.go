package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/transform"
)

// Transforms management: providers, transforms and bindings. core refuses
// anyone who isn't an admin or doesn't hold manage_transforms.
func (h *Server) transformRoutes(r chi.Router) {
	r.Route("/writebacks", h.writeBackRoutes)
	r.Post("/freezes", h.createFreeze)
	r.Get("/freezes", h.listFreezes)
	r.Get("/freezes/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		f, err := h.S.GetFreeze(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, f)
		}
		return err
	}))
	r.Post("/freezes/{id}/retry", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		f, err := h.S.RetryFreeze(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, f)
		}
		return err
	}))
	r.Delete("/freezes/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteFreeze(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}))
	r.Get("/runs", h.transformRuns)
	r.Get("/runs/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		run, err := h.S.GetRun(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, run)
		}
		return err
	}))
	r.Post("/runs/{id}/cancel", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.CancelRun(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	r.Post("/runs/{id}/retry", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.RetryRun(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}))
	r.Get("/items/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		bs, err := h.S.ItemOutputs(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, items(bs))
		}
		return err
	}))
	r.Post("/items/{id}/build", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		count, err := h.S.BuildItem(r.Context(), a, id, r.URL.Query().Get("path"))
		if err != nil {
			return err
		}
		writeJSON(w, 202, count)
		return nil
	}))
	r.Get("/resolve/{id}", h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		info, err := h.S.ResolveGenerated(r.Context(), a, id)
		if err == nil {
			writeJSON(w, 200, info)
		}
		return err
	}))
	r.Get("/providers", h.transformProviders)
	r.Get("/workers", func(w http.ResponseWriter, r *http.Request) {
		status, err := h.S.TransformWorkers(r.Context(), ActorFrom(r.Context()))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, 200, status)
	})
	r.Get("/", h.listTransforms)
	r.Post("/", h.saveTransform)
	r.Post("/validate", h.validateTransform)
	r.Get("/bindings", h.listBindings)
	r.Post("/bindings", h.saveBinding)
	r.Post("/bindings/preview", h.previewBinding)
	r.Put("/bindings/{id}", h.saveBinding)
	r.Delete("/bindings/{id}", h.deleteBinding)
	r.Get("/{id}", h.getTransform)
	r.Put("/{id}", h.saveTransform)
	r.Delete("/{id}", h.deleteTransform)
}

func (h *Server) transformProviders(w http.ResponseWriter, r *http.Request) {
	reg, err := h.S.Providers(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := []transform.Provider{}
	for _, p := range reg {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	writeJSON(w, 200, items(out))
}

func (h *Server) listTransforms(w http.ResponseWriter, r *http.Request) {
	ts, err := h.S.Transforms(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(ts))
}

func (h *Server) getTransform(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		t, err := h.S.GetTransform(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, t)
		return nil
	})(w, r)
}

// saveTransform is POST / (create, 201) and PUT /{id} (replace).
func (h *Server) saveTransform(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in core.TransformIn
	status := http.StatusCreated
	if chi.URLParam(r, "id") != "" {
		id, err := pathID(r, "id")
		if err != nil {
			h.fail(w, r, err)
			return
		}
		in.ID, status = &id, http.StatusOK
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	t, err := h.S.SaveTransform(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, status, t)
}

func (h *Server) deleteTransform(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteTransform(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) validateTransform(w http.ResponseWriter, r *http.Request) {
	// Keep strict decoding for the graph and references, but attach unknown
	// step fields to their form paths along with the other validation problems.
	var in struct {
		Graph json.RawMessage `json:"graph"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	var doc map[string]json.RawMessage
	var nodes []map[string]json.RawMessage
	var extra []transform.Problem
	if json.Unmarshal(in.Graph, &doc) == nil && json.Unmarshal(doc["nodes"], &nodes) == nil {
		for i, node := range nodes {
			for _, key := range slices.Sorted(maps.Keys(node)) {
				switch key {
				case "id", "op", "settings", "in", "each":
					continue
				}
				extra = append(extra, transform.Problem{Path: fmt.Sprintf("nodes[%d].%s", i, key), Message: "This step has no field named " + key + "."})
				delete(node, key)
			}
		}
		if len(extra) > 0 {
			doc["nodes"], _ = json.Marshal(nodes)
			in.Graph, _ = json.Marshal(doc)
		}
	}
	var graph transform.Graph
	if len(in.Graph) > 0 {
		dec := json.NewDecoder(bytes.NewReader(in.Graph))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&graph); err != nil {
			h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "Check the graph format.", Extra: map[string]any{"problems": []transform.Problem{{Path: "graph", Message: err.Error()}}}})
			return
		}
	}
	problems, err := h.S.ValidateTransform(r.Context(), ActorFrom(r.Context()), graph)
	problems = append(problems, extra...)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"problems": problems})
}

func (h *Server) listBindings(w http.ResponseWriter, r *http.Request) {
	anchor, err := queryID(r, "anchor_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	bs, err := h.S.Bindings(r.Context(), ActorFrom(r.Context()), anchor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(bs))
}

// saveBinding is POST /bindings (create, 201) and PUT /bindings/{id} (replace).
func (h *Server) saveBinding(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	a.ForceManaged = forced(r) // inside a managed folder (core.guardBinding)
	var in core.BindingIn
	status := http.StatusCreated
	if chi.URLParam(r, "id") != "" {
		id, err := pathID(r, "id")
		if err != nil {
			h.fail(w, r, err)
			return
		}
		in.ID, status = &id, http.StatusOK
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	b, err := h.S.SaveBinding(r.Context(), a, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, status, b)
}

func (h *Server) deleteBinding(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		if err := h.S.DeleteBinding(r.Context(), a, id); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})(w, r)
}

func (h *Server) previewBinding(w http.ResponseWriter, r *http.Request) {
	var in core.BindingIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.S.PreviewBinding(r.Context(), ActorFrom(r.Context()), in, queryInt(r, "limit"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, p)
}

func (h *Server) transformRuns(w http.ResponseWriter, r *http.Request) {
	b, err := queryID(r, "binding_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	runs, err := h.S.Runs(r.Context(), ActorFrom(r.Context()), core.RunFilter{BindingID: b, Provider: r.URL.Query().Get("provider"), State: r.URL.Query().Get("state"), Limit: queryInt(r, "limit")})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(runs))
}

// This POST warms exactly the cache that a GET on the same output can warm.
func buildReadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/transforms/items/")
	if !ok {
		return false
	}
	id, ok = strings.CutSuffix(id, "/build")
	return ok && uuid.Validate(id) == nil
}

func (h *Server) createFreeze(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FolderID uuid.UUID `json:"folder_id"`
		// RequireSealed (default true) refuses a folder that isn't sealed,
		// so nothing is added to it while it is captured.
		RequireSealed *bool `json:"require_sealed"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	f, err := h.S.CreateFreeze(r.Context(), ActorFrom(r.Context()), in.FolderID, in.RequireSealed == nil || *in.RequireSealed)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}
func (h *Server) listFreezes(w http.ResponseWriter, r *http.Request) {
	var folder *uuid.UUID
	if v := r.URL.Query().Get("folder_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			h.fail(w, r, core.ErrInvalid)
			return
		}
		folder = &id
	}
	fs, err := h.S.Freezes(r.Context(), ActorFrom(r.Context()), folder)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, items(fs))
}
