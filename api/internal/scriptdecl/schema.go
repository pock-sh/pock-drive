package scriptdecl

// An action's input as JSON Schema (2020-12), for assistants over MCP
// (docs/scripts-v2-spec.md S-17). Workstream F3 owns this file. The schema
// is a description: the drive decides with ValidateAction, so a field of a
// conditional step says when it applies in its description, and nothing
// here is enforced from the schema.

import (
	"fmt"
	"strings"
)

// InputSchema is the JSON Schema of a's whole input.
func InputSchema(a Action) map[string]any {
	props := map[string]any{}
	var required []string
	steps := a.Wizard()
	for _, st := range steps {
		cond := whenWords(st.When)
		for _, f := range st.Fields {
			p := fieldSchema(f)
			desc := f.Label
			if f.Help != "" {
				desc += ". " + f.Help
			}
			if cond != "" {
				desc += " (only " + cond + ")"
			}
			p["description"] = desc
			if f.Default != nil {
				p["default"] = f.Default
			}
			props[f.Name] = p
			if f.Required && st.When == nil && f.Default == nil {
				required = append(required, f.Name)
			}
		}
	}
	s := map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object",
		"properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func whenWords(w *When) string {
	switch {
	case w == nil:
		return ""
	case w.Checked != nil && *w.Checked:
		return "when " + w.Field + " is ticked"
	case w.Checked != nil:
		return "when " + w.Field + " is not ticked"
	case w.Is != nil:
		return fmt.Sprintf("when %s is %s", w.Field, *w.Is)
	case w.IsNot != nil:
		return fmt.Sprintf("when %s is not %s", w.Field, *w.IsNot)
	}
	return fmt.Sprintf("when %s is one of %s", w.Field, strings.Join(w.AnyOf, ", "))
}

func fieldSchema(f Field) map[string]any {
	switch f.Type {
	case "text", "textarea":
		p := map[string]any{"type": "string", "maxLength": f.MaxLength}
		if f.Pattern != "" {
			p["pattern"] = "^(?:" + f.Pattern + ")$"
		}
		return p
	case "number":
		p := map[string]any{"type": "number"}
		if f.Integer {
			p["type"] = "integer"
		}
		if f.Min != nil {
			p["minimum"] = *f.Min
		}
		if f.Max != nil {
			p["maximum"] = *f.Max
		}
		if f.Step != nil {
			p["multipleOf"] = *f.Step
		}
		return p
	case "select":
		vals := make([]string, 0, len(f.Options))
		for _, o := range f.Options {
			vals = append(vals, o.Value)
		}
		return map[string]any{"type": "string", "enum": vals}
	case "checkbox":
		return map[string]any{"type": "boolean"}
	case "date":
		p := map[string]any{"type": "string", "format": "date"}
		var bounds []string
		if f.DateMin != "" {
			bounds = append(bounds, "on or after "+f.DateMin)
		}
		if f.DateMax != "" {
			bounds = append(bounds, "on or before "+f.DateMax)
		}
		if len(bounds) > 0 {
			p["$comment"] = "a date " + strings.Join(bounds, " and ") + " (UTC)"
		}
		return p
	case "people":
		return map[string]any{"type": "array", "maxItems": f.MaxItems, "uniqueItems": true,
			"items": map[string]any{"type": "string", "format": "uuid", "description": "a person's user id"}}
	case "folder":
		return map[string]any{"type": "string", "format": "uuid", "$comment": "a folder id inside the folder the script is attached to"}
	case "tags":
		p := map[string]any{"type": "array", "maxItems": f.MaxItems, "uniqueItems": true, "items": map[string]any{"type": "string", "maxLength": 200}}
		if f.Prefix != "" {
			p["$comment"] = "every tag starts with " + f.Prefix
		}
		return p
	case "address":
		part := map[string]any{"type": "string", "maxLength": maxAddressPart}
		country := map[string]any{"type": "string", "pattern": "^[A-Z]{2}$"}
		if len(f.Countries) > 0 {
			country = map[string]any{"type": "string", "enum": f.Countries}
		}
		return map[string]any{"type": "object", "additionalProperties": false,
			"required": append([]string{"line1", "locality", "country", "lat", "lon", "pin_source"}, f.RequiredParts...),
			"properties": map[string]any{
				"label": part, "line1": part, "line2": part, "locality": part, "region": part, "postcode": part,
				"country":    country,
				"lat":        map[string]any{"type": "number", "minimum": -90, "maximum": 90},
				"lon":        map[string]any{"type": "number", "minimum": -180, "maximum": 180},
				"pin_source": map[string]any{"type": "string", "enum": []string{"geocoder:nominatim", "manual"}},
			}}
	}
	return map[string]any{}
}
