package scriptdecl

// Wizard steps (docs/scripts-v2-spec.md, S-20). Workstream F3 owns this
// file. An action has a form (one untitled step) or steps, never both. A
// step may apply only when an earlier answer matches (`when`); no script
// code runs between steps.

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Limits of a wizard (spec §7.5).
const (
	maxSteps         = 10
	maxFieldsPerStep = 20
	maxAnyOf         = 50
)

// parseSteps reads an action's steps into a.Steps (f names the action, as
// "actions.<name>"). Field names are unique across the action's steps and
// its form (the form's are already in a.Form).
func parseSteps(c *checker, f string, raw json.RawMessage, a *Action) {
	if len(a.Form) > 0 {
		c.bad(f, "an action has a form or steps, not both")
		return
	}
	steps := c.list(f+".steps", raw, maxSteps)
	if len(steps) == 0 {
		c.bad(f+".steps", "lists 1 to %d steps", maxSteps)
		return
	}
	byName := map[string]Field{}
	total := 0
	for i, sr := range steps {
		sf := fmt.Sprintf("%s.steps[%d]", f, i+1)
		m := c.obj(sf, sr, []string{"title", "description", "fields", "when"}, nil)
		if m == nil {
			continue
		}
		st := Step{Fields: []Field{}}
		st.Title = c.str(sf+".title", m["title"], true, 60)
		st.Description = c.str(sf+".description", m["description"], false, 300)
		// when looks only at fields of earlier steps.
		if m["when"] != nil {
			st.When = c.when(sf+".when", m["when"], byName)
		}
		before := len(c.problems)
		fields := c.list(sf+".fields", m["fields"], maxFieldsPerStep)
		if len(fields) == 0 && len(c.problems) == before {
			c.bad(sf+".fields", "lists 1 to %d fields", maxFieldsPerStep)
		}
		var here []Field
		for j, fr := range fields {
			ff := fmt.Sprintf("%s.fields[%d]", sf, j+1)
			fld, ok := c.field(ff, fr)
			if !ok {
				continue
			}
			if _, dup := byName[fld.Name]; dup || slices.ContainsFunc(here, func(x Field) bool { return x.Name == fld.Name }) {
				c.bad(ff, "a second field named %s", fld.Name)
				continue
			}
			here = append(here, fld)
		}
		total += len(here)
		for _, fld := range here {
			byName[fld.Name] = fld
		}
		st.Fields = append(st.Fields, here...)
		a.Steps = append(a.Steps, st)
	}
	if total > maxFields {
		c.bad(f+".steps", "has more than %d fields in all", maxFields)
	}
}

// whenTypes: the field types a step's `when` may look at. Their values are
// a single string, number or boolean, so the browser's rule (when.ts) and
// the server's compare the same text.
var whenTypes = []string{"select", "number", "checkbox"}

// when reads a step's condition. earlier holds the fields of the steps
// before it.
func (c *checker) when(f string, raw json.RawMessage, earlier map[string]Field) *When {
	m := c.obj(f, raw, []string{"field", "is", "is_not", "any_of", "checked"}, nil)
	if m == nil {
		return nil
	}
	w := &When{Field: c.str(f+".field", m["field"], true, 40)}
	fld, ok := earlier[w.Field]
	switch {
	case w.Field == "":
		return nil
	case !ok:
		c.bad(f+".field", "%s is not a field of an earlier step", w.Field)
		return nil
	case !slices.Contains(whenTypes, fld.Type):
		c.bad(f+".field", "a step can depend only on a select, number or checkbox field; %s is a %s field", w.Field, fld.Type)
		return nil
	}
	set := 0
	for _, k := range []string{"is", "is_not", "any_of", "checked"} {
		if m[k] != nil {
			set++
		}
	}
	if set != 1 {
		c.bad(f, "says one of is, is_not, any_of or checked")
		return nil
	}
	// value reads one compared value and checks it can match the field.
	value := func(vf string, r json.RawMessage) (string, bool) {
		var v any
		if err := json.Unmarshal(r, &v); err != nil {
			c.bad(vf, "must be text, a number or true or false")
			return "", false
		}
		s, ok := whenText(v)
		if !ok {
			c.bad(vf, "must be text, a number or true or false")
			return "", false
		}
		switch fld.Type {
		case "select":
			if !slices.ContainsFunc(fld.Options, func(o Option) bool { return o.Value == s }) {
				c.bad(vf, "%q is not one of %s's options", s, fld.Name)
				return "", false
			}
		case "number":
			x, err := parseNumberText(s)
			if err != nil {
				c.bad(vf, "%s is a number field", fld.Name)
				return "", false
			}
			s = jsNumber(x) // "3.0" and 3 are the number 3, written "3"
		}
		return s, true
	}
	switch {
	case m["checked"] != nil:
		if fld.Type != "checkbox" {
			c.bad(f+".checked", "checked is for a checkbox field")
			return nil
		}
		b := c.boolean(f+".checked", m["checked"])
		w.Checked = &b
	case fld.Type == "checkbox":
		c.bad(f, "a step that depends on a checkbox says checked = true or checked = false")
		return nil
	case m["is"] != nil:
		s, ok := value(f+".is", m["is"])
		if !ok {
			return nil
		}
		w.Is = &s
	case m["is_not"] != nil:
		s, ok := value(f+".is_not", m["is_not"])
		if !ok {
			return nil
		}
		w.IsNot = &s
	default:
		vals := c.list(f+".any_of", m["any_of"], maxAnyOf)
		if len(vals) == 0 {
			c.bad(f+".any_of", "lists 1 to %d values", maxAnyOf)
			return nil
		}
		for i, r := range vals {
			s, ok := value(fmt.Sprintf("%s.any_of[%d]", f, i+1), r)
			if !ok {
				return nil
			}
			if !slices.Contains(w.AnyOf, s) {
				w.AnyOf = append(w.AnyOf, s)
			}
		}
	}
	return w
}

// Fields are every field of the action: its form's, or its steps' in
// order.
func (a Action) Fields() []Field {
	if len(a.Steps) == 0 {
		return a.Form
	}
	var out []Field
	for _, s := range a.Steps {
		out = append(out, s.Fields...)
	}
	return out
}

// Wizard is the action's steps; a form is one untitled step.
func (a Action) Wizard() []Step {
	if len(a.Steps) > 0 {
		return a.Steps
	}
	return []Step{{Fields: a.Form}}
}
