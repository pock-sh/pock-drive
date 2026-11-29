package scriptdecl

// Server validation of what a person sends to run an action
// (docs/scripts-v2-spec.md, S-20 and §7.2). Workstream F3 owns this file.
// Everything here comes from the stored declaration; nothing the browser
// says about the input is trusted. The drive then checks the references in
// it (folders, people, tags) as the person running it (core,
// checkInputRefs).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// now is the clock date bounds are read against (tests set it).
var now = time.Now

// maxProblems bounds the problems one validation reports.
const maxProblems = 50

// ValidateAction checks raw, the input sent to run a, against a's form or
// steps: the steps that apply are worked out from their `when`
// (ActiveSteps), values of steps that do not apply are dropped, names that
// are no field of the action are refused, and every field of an applying
// step is typed and bounded. Problems name the field.
func ValidateAction(a Action, raw json.RawMessage) (*Input, []Problem) {
	return ValidateSteps(a, raw, -1)
}

// ValidateSteps is ValidateAction up to the step upTo (an index into the
// action's steps; -1 every step): what the per-step check of a wizard
// answers. Fields of later steps are not checked; names that are no field
// of the action are refused whatever the step. Input.Active lists every
// step that applies to the answers given.
func ValidateSteps(a Action, raw json.RawMessage, upTo int) (*Input, []Problem) {
	in := &Input{Values: map[string]any{}, Stored: map[string]any{}, Folders: map[string]uuid.UUID{},
		People: map[string][]uuid.UUID{}, Tags: map[string][]string{}}
	if len(raw) > MaxInputBytes {
		return nil, []Problem{{"input", fmt.Sprintf("is over %d bytes", MaxInputBytes)}}
	}
	m := map[string]json.RawMessage{}
	if len(raw) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			return nil, []Problem{{"input", "must be an object of field values"}}
		}
	}
	var probs []Problem
	bad := func(f, format string, args ...any) {
		if len(probs) < maxProblems {
			probs = append(probs, Problem{f, fmt.Sprintf(format, args...)})
		}
	}
	fields := a.Fields()
	for _, k := range sortedKeys(m) {
		if !slices.ContainsFunc(fields, func(f Field) bool { return f.Name == k }) {
			bad(k, "is not a field of this action")
		}
	}
	// What the person answered, with each left-out field's default, as
	// the steps' conditions read it.
	answers := map[string]any{}
	for _, f := range fields {
		if v, ok := m[f.Name]; ok && string(bytes.TrimSpace(v)) != "null" {
			answers[f.Name] = decodeLoose(v)
		} else if f.Default != nil {
			answers[f.Name] = f.Default
		}
	}
	steps := a.Wizard()
	in.Active = ActiveSteps(steps, answers)
	for _, i := range in.Active {
		if upTo >= 0 && i > upTo {
			break
		}
		for _, f := range steps[i].Fields {
			v, ok := m[f.Name]
			if !ok || string(bytes.TrimSpace(v)) == "null" {
				if f.Default != nil {
					v, _ = json.Marshal(f.Default)
				} else {
					if f.Required {
						bad(f.Name, "is required")
					}
					continue
				}
			}
			out, msg := in.value(f, v)
			if msg != "" {
				bad(f.Name, "%s", msg)
				continue
			}
			in.Values[f.Name] = out
			if !f.Secret {
				in.Stored[f.Name] = out
			}
		}
	}
	return in, probs
}

// decodeLoose is a JSON value with numbers kept as written.
func decodeLoose(raw json.RawMessage) any {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return nil
	}
	return v
}

var addressKeys = []string{"label", "line1", "line2", "locality", "region", "postcode", "country", "lat", "lon", "pin_source"}

// value checks one field's value; msg says what is wrong with it.
func (in *Input) value(f Field, v json.RawMessage) (out any, msg string) {
	switch f.Type {
	case "text", "textarea":
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return nil, "must be text"
		}
		s = strings.TrimSpace(s)
		switch {
		case !utf8.ValidString(s):
			return nil, "is not valid text"
		case f.Required && s == "":
			return nil, "is required"
		case utf8.RuneCountInString(s) > f.MaxLength:
			return nil, fmt.Sprintf("is longer than %d characters", f.MaxLength)
		case strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsControl(r) && (f.Type == "text" || r != '\n' && r != '\r' && r != '\t')
		}) >= 0:
			return nil, "must not contain control characters"
		}
		if f.Pattern != "" && s != "" {
			// The pattern is matched against the whole value.
			if re, err := regexp.Compile(`^(?:` + f.Pattern + `)$`); err != nil || !re.MatchString(s) {
				return nil, "does not have the expected form"
			}
		}
		return s, ""
	case "number":
		var n json.Number
		if err := json.Unmarshal(v, &n); err != nil {
			return nil, "must be a number"
		}
		x, err := n.Float64()
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1<<53 {
			return nil, "must be a finite number within ±2^53"
		}
		switch {
		case f.Integer && x != math.Trunc(x):
			return nil, "must be a whole number"
		case f.Min != nil && x < *f.Min:
			return nil, fmt.Sprintf("must be at least %v", *f.Min)
		case f.Max != nil && x > *f.Max:
			return nil, fmt.Sprintf("must be at most %v", *f.Max)
		}
		if f.Step != nil {
			base := 0.0
			if f.Min != nil {
				base = *f.Min
			}
			k := (x - base) / *f.Step
			if math.Abs(k-math.Round(k)) > 1e-9*math.Max(1, math.Abs(k)) {
				return nil, fmt.Sprintf("must be in steps of %v", *f.Step)
			}
		}
		return json.Number(jsNumber(x)), ""
	case "select":
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return nil, "must be one of the options"
		}
		if !slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == s }) {
			return nil, "must be one of the options"
		}
		return s, ""
	case "checkbox":
		var b bool
		if err := json.Unmarshal(v, &b); err != nil {
			return nil, "must be true or false"
		}
		if f.Required && !b {
			return nil, "must be ticked"
		}
		return b, ""
	case "date":
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return nil, "must be a date (YYYY-MM-DD)"
		}
		d, err := time.Parse("2006-01-02", s)
		if err != nil || len(s) != 10 {
			return nil, "must be a date (YYYY-MM-DD)"
		}
		t := now()
		if lo, err := dateBound(f.DateMin, t); f.DateMin != "" && (err != nil || d.Before(lo)) {
			return nil, "must be on or after " + lo.Format("2006-01-02")
		}
		if hi, err := dateBound(f.DateMax, t); f.DateMax != "" && (err != nil || d.After(hi)) {
			return nil, "must be on or before " + hi.Format("2006-01-02")
		}
		return s, ""
	case "folder":
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return nil, "must be a folder id"
		}
		id, err := uuid.Parse(s)
		if err != nil || len(s) != 36 {
			return nil, "must be a folder id"
		}
		in.Folders[f.Name] = id
		return id.String(), ""
	case "people":
		var ss []string
		if err := json.Unmarshal(v, &ss); err != nil {
			return nil, "must be a list of people"
		}
		if len(ss) > f.MaxItems {
			return nil, fmt.Sprintf("lists more than %d people", f.MaxItems)
		}
		if f.Required && len(ss) == 0 {
			return nil, "is required"
		}
		ids := []uuid.UUID{}
		strs := []string{}
		for _, s := range ss {
			id, err := uuid.Parse(s)
			if err != nil || len(s) != 36 {
				return nil, "pick people from the list"
			}
			if slices.Contains(ids, id) {
				return nil, "lists someone twice"
			}
			ids = append(ids, id)
			strs = append(strs, id.String())
		}
		in.People[f.Name] = ids
		return strs, ""
	case "tags":
		var ss []string
		if err := json.Unmarshal(v, &ss); err != nil {
			return nil, "must be a list of tags"
		}
		if len(ss) > f.MaxItems {
			return nil, fmt.Sprintf("lists more than %d tags", f.MaxItems)
		}
		if f.Required && len(ss) == 0 {
			return nil, "is required"
		}
		tags := []string{}
		for _, s := range ss {
			s = strings.TrimSpace(s)
			if s == "" || utf8.RuneCountInString(s) > 200 || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
				return nil, "holds a tag that is empty, too long or not text"
			}
			if f.Prefix != "" && !TagHasPrefix(s, f.Prefix) {
				return nil, "every tag must start with " + f.Prefix
			}
			if !slices.Contains(tags, s) {
				tags = append(tags, s)
			}
		}
		in.Tags[f.Name] = tags
		return tags, ""
	case "address":
		return addressValue(f, v)
	}
	return nil, "is of an unknown type"
}

// TagHasPrefix: tag is prefix, or starts with it on a dot or colon
// boundary (the tags.write rule, spec S-03), compared without case.
func TagHasPrefix(tag, prefix string) bool {
	t, p := strings.ToLower(tag), strings.ToLower(prefix)
	if t == p {
		return true
	}
	return strings.HasPrefix(t, p) && (t[len(p)] == '.' || t[len(p)] == ':')
}

// optionalAddressParts: the parts an address may lack unless its field
// requires them (required_parts), in words.
var optionalAddressParts = map[string]string{"line2": "second line", "region": "state or region", "postcode": "postcode"}

// addressValue checks an address (spec S-20): its parts bounded text,
// line1, locality and country required, the coordinates on the globe.
func addressValue(f Field, v json.RawMessage) (any, string) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(v, &m); err != nil || m == nil {
		return nil, "must be an address"
	}
	for k := range m {
		if !slices.Contains(addressKeys, k) {
			return nil, "has a part an address doesn't have: " + cutForMessage(k)
		}
	}
	out := map[string]any{}
	for _, k := range []string{"label", "line1", "line2", "locality", "region", "postcode", "country", "pin_source"} {
		r, ok := m[k]
		if !ok || string(r) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(r, &s); err != nil {
			return nil, "the address's " + k + " must be text"
		}
		s = strings.TrimSpace(s)
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxAddressPart || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return nil, fmt.Sprintf("the address's %s must be text of at most %d characters", k, maxAddressPart)
		}
		if s != "" {
			out[k] = s
		}
	}
	for _, k := range []string{"line1", "locality", "country"} {
		if out[k] == nil {
			return nil, "the address needs its " + map[string]string{"line1": "street", "locality": "town or suburb", "country": "country"}[k]
		}
	}
	for _, k := range f.RequiredParts {
		if out[k] == nil {
			return nil, "the address needs its " + optionalAddressParts[k]
		}
	}
	cc := out["country"].(string)
	if !countryRE.MatchString(cc) {
		return nil, "the address's country is a two-letter code, like AU"
	}
	if len(f.Countries) > 0 && !slices.Contains(f.Countries, cc) {
		return nil, "the address must be in " + strings.Join(f.Countries, ", ")
	}
	ps, _ := out["pin_source"].(string)
	if ps != "geocoder:nominatim" && ps != "manual" {
		return nil, "the address's pin_source is geocoder:nominatim or manual"
	}
	for k, lim := range map[string]float64{"lat": 90, "lon": 180} {
		var x float64
		if r, ok := m[k]; !ok || json.Unmarshal(r, &x) != nil || math.IsNaN(x) || math.IsInf(x, 0) || x < -lim || x > lim {
			return nil, fmt.Sprintf("the address's %s must be a number from -%v to %v", k, lim, lim)
		}
		out[k] = x
	}
	if out["label"] == nil {
		out["label"] = out["line1"].(string) + ", " + out["locality"].(string)
	}
	return out, ""
}

func cutForMessage(s string) string {
	if utf8.RuneCountInString(s) > 40 {
		return string([]rune(s)[:40]) + "…"
	}
	return s
}

// ActiveSteps is the server's `when` evaluator (spec S-20): the indexes of
// the steps that apply to the answers in values, in order. It is the
// browser's rule (web/src/scripts/when.ts) and must agree with it on
// testdata/when_vectors.json:
//
//   - a step with no `when` always applies;
//   - is: the field's value, as text, equals it; is_not: it doesn't (a
//     missing value is not anything); any_of: equals one of them;
//     checked: the value is true (checked = true) or isn't (false);
//   - a value from a step that does not apply counts as missing, so a later
//     step can't be switched on by an answer the person no longer sees.
func ActiveSteps(steps []Step, values map[string]any) []int {
	seen := map[string]any{}
	out := []int{}
	for i, s := range steps {
		if !whenHolds(s.When, seen) {
			continue
		}
		out = append(out, i)
		for _, f := range s.Fields {
			if v, ok := values[f.Name]; ok {
				seen[f.Name] = v
			}
		}
	}
	return out
}

func whenHolds(w *When, seen map[string]any) bool {
	if w == nil {
		return true
	}
	v := seen[w.Field]
	switch {
	case w.Checked != nil:
		b, _ := v.(bool)
		return b == *w.Checked
	case w.Is != nil:
		return whenSame(v, *w.Is)
	case w.IsNot != nil:
		return !whenSame(v, *w.IsNot)
	case w.AnyOf != nil:
		return slices.ContainsFunc(w.AnyOf, func(x string) bool { return whenSame(v, x) })
	}
	return true
}

// whenSame: v, as text, is want (a missing value is nothing).
func whenSame(v any, want string) bool {
	s, ok := whenText(v)
	return ok && s == want
}

// whenText is a single value as JavaScript's String() writes it; ok is
// false for a missing value, a list or a table (no `when` can look at one:
// whenTypes).
func whenText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		return jsNumber(x), true
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return jsNumber(f), true
		}
		return x.String(), true
	case int:
		return strconv.Itoa(x), true
	}
	return "", false
}

func parseNumberText(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("not a number")
	}
	return f, nil
}

// jsNumber is x as JavaScript's Number.prototype.toString writes it.
func jsNumber(x float64) string {
	if x == 0 {
		return "0"
	}
	if a := math.Abs(x); a >= 1e21 || a < 1e-6 {
		s := strconv.FormatFloat(x, 'e', -1, 64) // 1e-07, 1.5e+21
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[0]
		exp = strings.TrimLeft(exp[1:], "0")
		return mant + "e" + string(sign) + exp
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}
