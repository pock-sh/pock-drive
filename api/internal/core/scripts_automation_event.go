package core

// ctx.event for a hook run (workstream F2; spec §6.3 "What a hook sees"):
// only the allow-listed fields of each event type reach the script, and
// any item id among them only when the script's identity reads that item
// through the binding. Nothing about who caused the event beyond its kind
// (person, script, link, system): a hook never learns, and never acts as,
// the person who set it off.

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
)

// hookData lists, per event type, the data a hook sees and where each
// value comes from in the stored event (its key there); an "id:" source is
// an item id, shown only when readable through the binding.
var hookData = map[string][][2]string{
	"file.created":       {{"name", "name"}, {"size", "size"}, {"content_type", "mime"}, {"via_link", "bool:via_link"}},
	"file.updated":       {{"name", "name"}, {"size", "size"}, {"version", "version"}},
	"node.moved":         {{"from_parent_id", "id:from_parent"}, {"to_parent_id", "id:to_parent"}},
	"node.renamed":       {{"from", "from"}, {"to", "to"}},
	"node.trashed":       {{"name", "name"}, {"parent_id", "id:parent_id"}},
	"node.tagged":        {{"tags", "tags"}, {"via", "via"}},
	"node.untagged":      {{"tags", "tags"}, {"via", "via"}},
	"database.committed": {{"version", "version"}, {"operations", "operations"}, {"statements", "statements"}},
	"link.used":          {{"action", "action"}},
	"folder.created":     {{"name", "name"}},
}

// hookEvent builds ctx.event for a delivery of e at node n (read as the
// identity u through the binding at anchor; rel is its path there).
func (s *Service) hookEvent(ctx context.Context, u *User, anchor, binding uuid.UUID, e *evRow, n *Node, rel []string) (map[string]any, error) {
	readable := func(v any) (any, error) {
		str, _ := v.(string)
		id, err := uuid.Parse(str)
		if err != nil {
			return nil, nil
		}
		_, _, ok, err := s.hookReach(ctx, u, anchor, binding, id, false)
		if err != nil || !ok {
			return nil, err
		}
		return id, nil
	}
	data := map[string]any{}
	if _, _, custom := scriptdecl.CustomEventType(e.typ); custom {
		payload, err := s.hookPayload(ctx, readable, e.data["payload"])
		if err != nil {
			return nil, err
		}
		data["payload"] = payload
		by := map[string]any{}
		if sid, ok := e.data["script_id"].(string); ok {
			var source, path string
			if err := s.DB.QueryRow(ctx, `SELECT source, path FROM scripts WHERE id::text = $1`, sid).Scan(&source, &path); err == nil {
				by = map[string]any{"script_id": sid, "source": source, "path": path}
			}
		}
		data["emitted_by"] = by
	}
	for _, f := range hookData[e.typ] {
		key, src := f[0], f[1]
		switch {
		case strings.HasPrefix(src, "id:"):
			v, err := readable(e.data[strings.TrimPrefix(src, "id:")])
			if err != nil {
				return nil, err
			}
			data[key] = v
		case strings.HasPrefix(src, "bool:"):
			data[key] = e.data[strings.TrimPrefix(src, "bool:")] != nil
		default:
			data[key] = plainValue(e.data[src])
		}
	}
	return map[string]any{
		"id":    e.id,
		"type":  e.typ,
		"at":    e.at.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		"node":  map[string]any{"id": n.ID, "name": n.Name, "path": strings.Join(rel, "/"), "kind": hookKind(n)},
		"actor": map[string]any{"kind": hookActorKind(e)},
		"data":  data,
	}, nil
}

// hookPayload is a custom event's payload with every value that names an
// item (a uuid) blanked unless readable through the binding.
func (s *Service) hookPayload(ctx context.Context, readable func(any) (any, error), raw any) (map[string]any, error) {
	in, _ := raw.(map[string]any)
	out := map[string]any{}
	for k, v := range in {
		if l, ok := v.([]any); ok {
			vs := make([]any, 0, len(l))
			for _, x := range l {
				y, err := payloadValue(readable, x)
				if err != nil {
					return nil, err
				}
				vs = append(vs, y)
			}
			out[k] = vs
			continue
		}
		y, err := payloadValue(readable, v)
		if err != nil {
			return nil, err
		}
		out[k] = y
	}
	return out, nil
}

func payloadValue(readable func(any) (any, error), v any) (any, error) {
	str, ok := v.(string)
	if !ok {
		return plainValue(v), nil
	}
	switch id, plain := payloadText(str); {
	case id:
		v, err := readable(str)
		if err != nil || v == nil {
			return nil, err
		}
		return str, nil
	case !plain:
		return nil, nil // an id inside text (stored before the rule): blanked
	}
	return str, nil
}

// plainValue keeps strings, numbers, booleans and lists of them; anything
// else (an object) is dropped.
func plainValue(v any) any {
	switch x := v.(type) {
	case string, float64, bool, nil:
		return x
	case []any:
		out := make([]any, 0, len(x))
		for _, y := range x {
			switch y.(type) {
			case string, float64, bool:
				out = append(out, y)
			}
		}
		return out
	}
	return nil
}

// hookActorKind: person, script, link or system; never who.
func hookActorKind(e *evRow) string {
	switch {
	case e.cause != nil && e.cause.Kind == "script":
		return "script"
	case e.actor == "link":
		return "link"
	case e.actor == "user" || e.actor == "admin_override":
		return "person"
	}
	return "system"
}
