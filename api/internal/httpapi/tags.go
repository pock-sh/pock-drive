package httpapi

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Tags on nodes: read (own and inherited), write one node or many.

// nodeTags is a node's effective tags; ?format=sidecar gives just the
// canonical strings under "tags", the form tags travel in with a file.
func (h *Server) nodeTags(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		tags, err := h.S.Tags(r.Context(), a, id)
		if err != nil {
			return err
		}
		switch r.URL.Query().Get("format") {
		case "":
			writeJSON(w, 200, map[string]any{"tags": tags})
		case "sidecar":
			out := make([]string, len(tags))
			for i, t := range tags {
				out[i] = t.Tag
			}
			writeJSON(w, 200, map[string]any{"tags": out})
		default:
			return &core.Error{Code: core.ErrInvalid, Msg: "format is sidecar or absent"}
		}
		return nil
	})(w, r)
}

func (h *Server) tagNode(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		var in core.TagsIn
		if err := decode(r, &in); err != nil {
			return err
		}
		in.Strict = in.Strict || queryBool(r, "strict")
		tags, hints, err := h.S.ApplyTags(r.Context(), a, []uuid.UUID{id}, in)
		if err != nil {
			return err
		}
		writeJSON(w, 200, core.TagsOut{Tags: tags[id], Hints: hints})
		return nil
	})(w, r)
}

type tagsApplyIn struct {
	IDs []uuid.UUID `json:"ids"`
	core.TagsIn
}

type taggedItem struct {
	ID   uuid.UUID  `json:"id"`
	Tags []core.Tag `json:"tags"`
}

// applyTags tags up to 500 nodes at once: all of them, or none.
func (h *Server) applyTags(w http.ResponseWriter, r *http.Request) {
	var in tagsApplyIn
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	in.Strict = in.Strict || queryBool(r, "strict")
	tags, hints, err := h.S.ApplyTags(r.Context(), ActorFrom(r.Context()), in.IDs, in.TagsIn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := []taggedItem{}
	seen := map[uuid.UUID]bool{}
	for _, id := range in.IDs {
		if !seen[id] {
			seen[id] = true
			items = append(items, taggedItem{ID: id, Tags: tags[id]})
		}
	}
	writeJSON(w, 200, map[string]any{"items": items, "hints": hints})
}

// ---- namespace rules and admin clean-up ----

func (h *Server) tagRules(w http.ResponseWriter, r *http.Request) {
	rules, err := h.S.TagRules(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": rules})
}

func (h *Server) adminPutTagRule(w http.ResponseWriter, r *http.Request) {
	var in core.TagRule
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	rule, err := h.S.PutTagRule(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, rule)
}

func (h *Server) adminDeleteTagRule(w http.ResponseWriter, r *http.Request) {
	if err := h.S.DeleteTagRule(r.Context(), ActorFrom(r.Context()), r.URL.Query().Get("prefix")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// adminRenameTags renames a tag name (and below): {from, to}; or one value
// of a property: {name, from_value, to_value}.
func (h *Server) adminRenameTags(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From      string `json:"from"`
		To        string `json:"to"`
		Name      string `json:"name"`
		FromValue string `json:"from_value"`
		ToValue   string `json:"to_value"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	a := ActorFrom(r.Context())
	if in.Name != "" {
		n, err := h.S.RenameTagValue(r.Context(), a, in.Name, in.FromValue, in.ToValue)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, 200, map[string]any{"changed": n})
		return
	}
	n, rules, err := h.S.RenameTag(r.Context(), a, in.From, in.To)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"changed": n, "rules_moved": rules})
}

func (h *Server) adminDeleteTags(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string  `json:"name"`
		Value *string `json:"value"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	n, err := h.S.DeleteTag(r.Context(), ActorFrom(r.Context()), in.Name, in.Value)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"changed": n})
}

// ---- vocabulary, values, facets, suggestions ----

// tagVocabulary: GET /tags?prefix=&q=&folder_id=&limit=. With q, autocomplete
// matches ({matches}); otherwise the names directly below prefix ({items}).
func (h *Server) tagVocabulary(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	folder, err := queryID(r, "folder_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	if q.Has("q") {
		matches, err := h.S.TagSearch(r.Context(), a, q.Get("q"), folder, queryInt(r, "limit"))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		writeJSON(w, 200, map[string]any{"matches": matches})
		return
	}
	items, err := h.S.TagTree(r.Context(), a, q.Get("prefix"), folder, queryInt(r, "limit"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// tagValues: GET /tags/values?name=&q=&folder_id=&limit=
func (h *Server) tagValues(w http.ResponseWriter, r *http.Request) {
	folder, err := queryID(r, "folder_id")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	vals, err := h.S.TagValuesOf(r.Context(), ActorFrom(r.Context()), q.Get("name"), q.Get("q"), folder, queryInt(r, "limit"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, vals)
}

// tagFacets: GET /tags/facets with the parameters /search takes.
func (h *Server) tagFacets(w http.ResponseWriter, r *http.Request) {
	in, err := searchParams(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	f, err := h.S.TagFacets(r.Context(), ActorFrom(r.Context()), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, f)
}

func (h *Server) tagSuggestions(w http.ResponseWriter, r *http.Request) {
	h.withID("id", func(w http.ResponseWriter, r *http.Request, a core.Actor, id uuid.UUID) error {
		items, err := h.S.SuggestTags(r.Context(), a, id)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"items": items})
		return nil
	})(w, r)
}
