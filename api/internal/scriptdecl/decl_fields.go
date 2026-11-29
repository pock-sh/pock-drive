package scriptdecl

// Form fields: their declaration and options (docs/scripts-v2-spec.md, S-20
// and §7.2). Workstream F3 owns this file. Every option a field declares is
// enforced on the server by validate.go: the browser's checks are hints.

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Field is one input of an action's form or of a wizard's step.
type Field struct {
	Name     string
	Type     string // text | textarea | number | select | checkbox | date | people | folder | address | tags
	Label    string
	Help     string
	Required bool
	// Default: the value the form starts with, and the value used when the
	// input leaves the field out (text, textarea, number, select, checkbox).
	Default     any
	Placeholder string
	// text, textarea: MaxLength (characters) and Pattern (RE2, matched
	// against the whole value); Secret: not stored on the run.
	MaxLength int
	Pattern   string
	Secret    bool
	// number: Min, Max, Integer, Step.
	Min, Max *float64
	Integer  bool
	Step     *float64
	// date: DateMin, DateMax: YYYY-MM-DD, today, today+N or today-N.
	DateMin, DateMax string
	// people, tags: MaxItems, how many may be chosen.
	MaxItems int
	// select: Options.
	Options []Option
	// folder: Under, a glob below the bound folder the picked folder must
	// match ("" anywhere in it); CallerRole, the role the person must have
	// on it (viewer by default).
	Under      string
	CallerRole string
	// address: Countries, the ISO 3166-1 alpha-2 codes allowed ("" any);
	// RequiredParts, the optional parts it must have too (coordinator E1:
	// a script that needs a postcode says so in its form, which then
	// refuses an address without one, at its step).
	Countries     []string
	RequiredParts []string
	// tags: Prefix every tag must start with (on a dot or colon boundary).
	Prefix string
}

// Option is one choice of a select field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// fieldWire is a field as the web app and MCP read it: min and max are a
// number (number), a date bound (date) or a count (people, tags).
type fieldWire struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Help        string   `json:"help,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	MaxLength   int      `json:"max_length,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	Min         any      `json:"min,omitempty"`
	Max         any      `json:"max,omitempty"`
	Integer     bool     `json:"integer,omitempty"`
	Step        *float64 `json:"step,omitempty"`
	Options     []Option `json:"options,omitempty"`
	Under       string   `json:"under,omitempty"`
	CallerRole  string   `json:"caller_role,omitempty"`
	Countries   []string `json:"countries,omitempty"`
	Parts       []string `json:"required_parts,omitempty"`
	Prefix      string   `json:"prefix,omitempty"`
}

// MarshalJSON writes the field in the shape of spec §7.2.
func (f Field) MarshalJSON() ([]byte, error) {
	w := fieldWire{Name: f.Name, Type: f.Type, Label: f.Label, Help: f.Help, Required: f.Required, Default: f.Default,
		Placeholder: f.Placeholder, MaxLength: f.MaxLength, Pattern: f.Pattern, Secret: f.Secret, Integer: f.Integer, Step: f.Step,
		Options: f.Options, Under: f.Under, CallerRole: f.CallerRole, Countries: f.Countries, Parts: f.RequiredParts, Prefix: f.Prefix}
	switch f.Type {
	case "number":
		if f.Min != nil {
			w.Min = *f.Min
		}
		if f.Max != nil {
			w.Max = *f.Max
		}
	case "date":
		if f.DateMin != "" {
			w.Min = f.DateMin
		}
		if f.DateMax != "" {
			w.Max = f.DateMax
		}
	case "people", "tags":
		w.Max = f.MaxItems
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads the shape MarshalJSON writes (a stored declaration
// is read back this way before it is parsed again, core declJSON).
func (f *Field) UnmarshalJSON(b []byte) error {
	var w fieldWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*f = Field{Name: w.Name, Type: w.Type, Label: w.Label, Help: w.Help, Required: w.Required, Default: w.Default,
		Placeholder: w.Placeholder, MaxLength: w.MaxLength, Pattern: w.Pattern, Secret: w.Secret, Integer: w.Integer, Step: w.Step,
		Options: w.Options, Under: w.Under, CallerRole: w.CallerRole, Countries: w.Countries, RequiredParts: w.Parts, Prefix: w.Prefix}
	bound := func(v any) (*float64, string, int) {
		switch x := v.(type) {
		case float64:
			return &x, "", int(x)
		case string:
			return nil, x, 0
		}
		return nil, "", 0
	}
	switch w.Type {
	case "number":
		f.Min, _, _ = bound(w.Min)
		f.Max, _, _ = bound(w.Max)
	case "date":
		_, f.DateMin, _ = bound(w.Min)
		_, f.DateMax, _ = bound(w.Max)
	case "people", "tags":
		_, _, f.MaxItems = bound(w.Max)
	}
	return nil
}

var fieldTypes = []string{"text", "textarea", "number", "select", "checkbox", "date", "people", "folder", "address", "tags"}

// renamedTypes: the groundwork's field type names (nothing shipped).
var renamedTypes = map[string]string{"choice": "select", "boolean": "checkbox"}

// Limits of fields (spec §7.2).
const (
	maxTextLength     = 1000
	maxTextareaLength = 10000
	maxPeople         = 50
	maxTags           = 20
	maxOptions        = 50
	maxCountries      = 250
	maxAddressPart    = 200
	maxDateOffset     = 36600 // days: a hundred years
)

var (
	dateBoundRE = regexp.MustCompile(`^today([+-][0-9]{1,5})?$`)
	countryRE   = regexp.MustCompile(`^[A-Z]{2}$`)
)

// fieldOptions: the options each type takes, besides name, type, label,
// help and required.
var fieldOptions = map[string][]string{
	"text":     {"default", "max_length", "pattern", "placeholder", "secret"},
	"textarea": {"default", "max_length", "pattern", "placeholder", "secret"},
	"number":   {"default", "min", "max", "integer", "step", "placeholder"},
	"select":   {"default", "options"},
	"checkbox": {"default"},
	"date":     {"min", "max"},
	"people":   {"max"},
	"folder":   {"under", "caller_role"},
	"address":  {"countries", "required_parts"},
	"tags":     {"max", "prefix"},
}

func (c *checker) field(f string, raw json.RawMessage) (Field, bool) {
	all := []string{"name", "type", "label", "help", "required"}
	for _, opts := range fieldOptions {
		for _, o := range opts {
			if !slices.Contains(all, o) {
				all = append(all, o)
			}
		}
	}
	m := c.obj(f, raw, all, nil)
	if m == nil {
		return Field{}, false
	}
	fl := Field{}
	fl.Name = c.str(f+".name", m["name"], true, 40)
	if fl.Name != "" && !nameRE.MatchString(fl.Name) {
		c.bad(f+".name", "a field's name is 1 to 40 of a-z, 0-9 and _")
	}
	fl.Type = c.str(f+".type", m["type"], true, 20)
	if to, ok := renamedTypes[fl.Type]; ok {
		c.bad(f+".type", "use %s", to)
		return fl, false
	} else if !slices.Contains(fieldTypes, fl.Type) {
		c.bad(f+".type", "must be one of %s", strings.Join(fieldTypes, ", "))
		return fl, false
	}
	fl.Label = c.str(f+".label", m["label"], true, 80)
	fl.Help = c.str(f+".help", m["help"], false, 200)
	fl.Required = c.boolean(f+".required", m["required"])
	// Options of another type are a mistake worth naming.
	for k := range m {
		if !slices.Contains([]string{"name", "type", "label", "help", "required"}, k) && !slices.Contains(fieldOptions[fl.Type], k) {
			c.bad(f+"."+k, "is not an option of a %s field", fl.Type)
			delete(m, k)
		}
	}
	num := func(name string) *float64 {
		if m[name] == nil {
			return nil
		}
		var v float64
		if err := json.Unmarshal(m[name], &v); err != nil || math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1<<53 {
			c.bad(f+"."+name, "must be a number within ±2^53")
			return nil
		}
		return &v
	}
	count := func(name string, max, def int) int {
		if m[name] == nil {
			return def
		}
		var n int
		if err := json.Unmarshal(m[name], &n); err != nil || n < 1 || n > max {
			c.bad(f+"."+name, "must be 1 to %d", max)
			return def
		}
		return n
	}
	switch fl.Type {
	case "text", "textarea":
		limit, def := maxTextLength, 200
		if fl.Type == "textarea" {
			limit, def = maxTextareaLength, 2000
		}
		fl.MaxLength = count("max_length", limit, def)
		if fl.Pattern = c.str(f+".pattern", m["pattern"], false, 200); fl.Pattern != "" {
			// Go's regexp (RE2) runs in time linear in the input.
			if _, err := regexp.Compile(fl.Pattern); err != nil {
				c.bad(f+".pattern", "is not a valid pattern: %v", err)
			}
		}
		fl.Placeholder = c.str(f+".placeholder", m["placeholder"], false, 200)
		fl.Secret = c.boolean(f+".secret", m["secret"])
		if m["default"] != nil {
			if s := c.str(f+".default", m["default"], false, fl.MaxLength); s != "" {
				fl.Default = s
			}
		}
	case "number":
		fl.Min, fl.Max = num("min"), num("max")
		fl.Integer = c.boolean(f+".integer", m["integer"])
		if fl.Step = num("step"); fl.Step != nil && *fl.Step <= 0 {
			c.bad(f+".step", "must be more than 0")
		}
		if fl.Min != nil && fl.Max != nil && *fl.Min > *fl.Max {
			c.bad(f, "min is more than max")
		}
		fl.Placeholder = c.str(f+".placeholder", m["placeholder"], false, 200)
		if d := num("default"); d != nil {
			if fl.Min != nil && *d < *fl.Min || fl.Max != nil && *d > *fl.Max || fl.Integer && *d != math.Trunc(*d) {
				c.bad(f+".default", "is outside the field's own bounds")
			}
			fl.Default = json.Number(strconv.FormatFloat(*d, 'f', -1, 64))
		}
	case "select":
		for i, o := range c.list(f+".options", m["options"], maxOptions) {
			of := fmt.Sprintf("%s.options[%d]", f, i+1)
			var op Option
			if len(o) > 0 && o[0] == '"' {
				// A plain string is its own value and label.
				op.Value = c.str(of, o, true, 80)
				op.Label = op.Value
			} else if om := c.obj(of, o, []string{"value", "label"}, nil); om != nil {
				op.Value = c.str(of+".value", om["value"], true, 80)
				op.Label = c.str(of+".label", om["label"], true, 80)
			}
			if op.Value == "" {
				continue
			}
			if slices.ContainsFunc(fl.Options, func(x Option) bool { return x.Value == op.Value }) {
				c.bad(of, "a second option with the value %q", op.Value)
				continue
			}
			fl.Options = append(fl.Options, op)
		}
		if len(fl.Options) == 0 {
			c.bad(f+".options", "a select needs options")
		}
		if m["default"] != nil {
			d := c.str(f+".default", m["default"], true, 80)
			if d != "" && !slices.ContainsFunc(fl.Options, func(x Option) bool { return x.Value == d }) {
				c.bad(f+".default", "%q is not one of the options", d)
			}
			fl.Default = d
		}
	case "checkbox":
		if m["default"] != nil {
			fl.Default = c.boolean(f+".default", m["default"])
		}
	case "date":
		bound := func(name string) string {
			if m[name] == nil {
				return ""
			}
			s := c.str(f+"."+name, m[name], true, 20)
			if _, err := dateBound(s, time.Now()); s != "" && err != nil {
				c.bad(f+"."+name, "%v", err)
			}
			return s
		}
		fl.DateMin, fl.DateMax = bound("min"), bound("max")
	case "people":
		fl.MaxItems = count("max", maxPeople, 1)
	case "tags":
		fl.MaxItems = count("max", maxTags, maxTags)
		if fl.Prefix = c.str(f+".prefix", m["prefix"], false, 200); fl.Prefix != "" && !tagPrefixRE.MatchString(fl.Prefix) {
			c.bad(f+".prefix", "%q is not a tag name or prefix", fl.Prefix)
		}
	case "folder":
		if fl.Under = c.str(f+".under", m["under"], false, maxGlobLength); fl.Under != "" {
			if err := ValidScope("binding:" + fl.Under); err != nil {
				c.bad(f+".under", "a path below the bound folder, like */Models or Projects/**")
			}
		}
		fl.CallerRole = "viewer"
		if m["caller_role"] != nil {
			fl.CallerRole = c.str(f+".caller_role", m["caller_role"], true, 20)
			if !slices.Contains([]string{"viewer", "contributor", "editor", "manager"}, fl.CallerRole) {
				c.bad(f+".caller_role", "must be viewer, contributor, editor or manager")
			}
		}
	case "address":
		for i, e := range c.list(f+".countries", m["countries"], maxCountries) {
			cc := c.str(fmt.Sprintf("%s.countries[%d]", f, i+1), e, true, 2)
			if cc != "" && !countryRE.MatchString(cc) {
				c.bad(fmt.Sprintf("%s.countries[%d]", f, i+1), "a country is a two-letter ISO 3166-1 code in capitals, like AU")
				continue
			}
			if cc != "" && !slices.Contains(fl.Countries, cc) {
				fl.Countries = append(fl.Countries, cc)
			}
		}
		for i, e := range c.list(f+".required_parts", m["required_parts"], len(optionalAddressParts)) {
			part := c.str(fmt.Sprintf("%s.required_parts[%d]", f, i+1), e, true, 20)
			if _, ok := optionalAddressParts[part]; !ok {
				c.bad(fmt.Sprintf("%s.required_parts[%d]", f, i+1), "a part an address may lack: line2, region or postcode")
				continue
			}
			if !slices.Contains(fl.RequiredParts, part) {
				fl.RequiredParts = append(fl.RequiredParts, part)
			}
		}
	}
	return fl, true
}

// dateBound is a date field's min or max on the day now falls on (UTC):
// YYYY-MM-DD, today, today+N or today-N.
func dateBound(s string, now time.Time) (time.Time, error) {
	if m := dateBoundRE.FindStringSubmatch(s); m != nil {
		day := now.UTC().Truncate(24 * time.Hour)
		if m[1] == "" {
			return day, nil
		}
		n, _ := strconv.Atoi(m[1])
		if n > maxDateOffset || n < -maxDateOffset {
			return time.Time{}, fmt.Errorf("today±N is at most %d days", maxDateOffset)
		}
		return day.AddDate(0, 0, n), nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("a date bound is YYYY-MM-DD, today, today+N or today-N")
	}
	return t, nil
}
