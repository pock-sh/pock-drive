package transform

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type FolderParams map[string]Param

// Param binds a placeholder to node.setting. Use either a list of JSON scalar
// values or an inclusive integer range. An omitted step is one.
type Param struct {
	Setting string            `json:"setting"`
	Values  []json.RawMessage `json:"values,omitempty"`
	Min     *int64            `json:"min,omitempty"`
	Max     *int64            `json:"max,omitempty"`
	Step    *int64            `json:"step,omitempty"`
	Presets []json.RawMessage `json:"presets,omitempty"`
}

type Concrete struct {
	Name      string
	Overrides json.RawMessage
}

type FolderName struct {
	parts  []folderPart
	params []folderParam // first appearance in the template
}

type folderPart struct {
	literal string
	param   int // index when literal is empty
}

type folderValue struct {
	name string
	raw  json.RawMessage
}

type folderParam struct {
	node, setting  string
	values         map[string]folderValue
	min, max, step int64
	presets        []folderValue
}

// Match Drive's single path component rules without a dependency on core.
func validFolder(name string) bool {
	return len(name) <= 255 && utf8.ValidString(name) && !strings.Contains(name, "/") && safeRelative(name) && strings.TrimSpace(name) == name
}

// FolderError is a problem with a folder name template: Path is
// "folder_name" for the template itself, else "params.<name>" and the field
// of that parameter it concerns.
type FolderError Problem

func (e *FolderError) Error() string { return e.Message }

func folderError(path, format string, args ...any) *FolderError {
	return &FolderError{Path: path, Message: fmt.Sprintf(format, args...)}
}

// ParamError is a problem with one parameter's own fields (Field is
// "setting", "values", "min", "max", "step" or "presets").
type ParamError struct {
	Field   string
	Message string
}

func (e *ParamError) Error() string { return e.Message }

func paramError(field, format string, args ...any) *ParamError {
	return &ParamError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// paramProblem places a compileParam error under params.<name>.<field>.
func paramProblem(name string, err error) Problem {
	at := "params." + name
	if e, ok := err.(*ParamError); ok && e.Field != "" {
		at += "." + e.Field
	}
	return Problem{at, err.Error()}
}

// ParseFolderName compiles the template once for both listing and lookup.
// Its errors are *FolderError.
func ParseFolderName(tmpl string, p FolderParams) (FolderName, error) {
	tmpl = strings.TrimSpace(tmpl)
	if !validFolder(tmpl) {
		return FolderName{}, folderError("folder_name", "invalid folder name %q", tmpl)
	}
	var f FolderName
	if len(p) == 0 {
		// A stage 1 literal may itself contain braces.
		f.parts = []folderPart{{literal: tmpl}}
		return f, nil
	}
	indexes := make(map[string]int)
	settings := make(map[string]bool)
	var names []string // by index
	for rest := tmpl; rest != ""; {
		i := strings.IndexAny(rest, "{}")
		if i < 0 {
			f.parts = append(f.parts, folderPart{literal: rest})
			break
		}
		if rest[i] != '{' {
			return FolderName{}, folderError("folder_name", "unmatched folder name brace")
		}
		if i > 0 {
			f.parts = append(f.parts, folderPart{literal: rest[:i]})
		}
		end := strings.IndexByte(rest[i:], '}')
		if end < 0 {
			return FolderName{}, folderError("folder_name", "unmatched folder name brace")
		}
		name := rest[i+1 : i+end]
		spec, ok := p[name]
		if name == "" || strings.Contains(name, "{") {
			return FolderName{}, folderError("folder_name", "invalid folder parameter %q", name)
		}
		if !ok {
			return FolderName{}, folderError("params."+name, "unknown folder parameter %q", name)
		}
		idx, seen := indexes[name]
		if !seen {
			param, err := compileParam(spec)
			if err != nil {
				e := FolderError(paramProblem(name, err))
				return FolderName{}, &e
			}
			if settings[spec.Setting] {
				return FolderName{}, folderError("params."+name+".setting", "duplicate parameter setting %q", spec.Setting)
			}
			settings[spec.Setting] = true
			idx = len(f.params)
			indexes[name] = idx
			names = append(names, name)
			f.params = append(f.params, param)
		}
		f.parts = append(f.parts, folderPart{param: idx})
		rest = rest[i+end+1:]
	}
	for _, name := range sortedKeys(p) {
		if _, ok := indexes[name]; !ok {
			return FolderName{}, folderError("params."+name, "unused folder parameter %q", name)
		}
	}
	// A binding lists the Cartesian product of its presets. Bound the actual
	// listing size independently of the (possibly very large) allowed ranges.
	count := 1
	for _, param := range f.params {
		if len(param.presets) == 0 {
			return f, nil
		}
	}
	for i, param := range f.params {
		if len(param.presets) > 4096/count {
			return FolderName{}, folderError("params."+names[i]+".presets", "more than 4096 preset folder names")
		}
		count *= len(param.presets)
	}
	for _, preset := range f.Presets() {
		resolved, ok := f.Resolve(preset.Name)
		if !ok || string(resolved.Overrides) != string(preset.Overrides) {
			// The combination is at fault; name the first parameter.
			return FolderName{}, folderError("params."+names[0]+".presets", "invalid or ambiguous preset folder %q", preset.Name)
		}
	}
	return f, nil
}

func scalarValue(raw json.RawMessage) (folderValue, error) {
	v, err := decodeJSON(raw)
	if err != nil {
		return folderValue{}, err
	}
	var name string
	switch value := v.(type) {
	case string:
		name = value
	case json.Number:
		name = string(value)
	case bool:
		name = strconv.FormatBool(value)
	default:
		return folderValue{}, fmt.Errorf("expected a string, number or boolean")
	}
	if !validFolder(name) {
		return folderValue{}, fmt.Errorf("invalid parameter value %q", name)
	}
	data, err := json.Marshal(v)
	return folderValue{name, data}, err
}

func compileParam(p Param) (folderParam, error) {
	dot := strings.LastIndexByte(p.Setting, '.')
	if dot < 1 || dot == len(p.Setting)-1 {
		return folderParam{}, paramError("setting", "expected a node.setting path")
	}
	param := folderParam{node: p.Setting[:dot], setting: p.Setting[dot+1:]}
	if p.Values != nil {
		if len(p.Values) == 0 || p.Min != nil || p.Max != nil || p.Step != nil {
			return param, paramError("values", "expected either nonempty values or an integer range")
		}
		param.values = make(map[string]folderValue, len(p.Values))
		for _, raw := range p.Values {
			value, err := scalarValue(raw)
			if err != nil {
				return param, paramError("values", "%s", err)
			}
			key := strings.ToLower(value.name)
			if _, exists := param.values[key]; exists {
				return param, paramError("values", "duplicate value %q", value.name)
			}
			param.values[key] = value
		}
	} else {
		switch {
		case p.Min == nil:
			return param, paramError("min", "enter the lowest value as a whole number")
		case p.Max == nil:
			return param, paramError("max", "enter the highest value as a whole number")
		case *p.Min > *p.Max:
			return param, paramError("min", "the lowest value (%d) is above the highest (%d)", *p.Min, *p.Max)
		}
		param.min, param.max, param.step = *p.Min, *p.Max, 1
		if p.Step != nil {
			param.step = *p.Step
		}
		if param.step <= 0 {
			return param, paramError("step", "the step must be a whole number above 0")
		}
	}
	seen := make(map[string]bool)
	for _, raw := range p.Presets {
		preset, err := scalarValue(raw)
		if err != nil {
			return param, paramError("presets", "%s", err)
		}
		value, ok := param.lookup(preset.name)
		switch {
		case !ok:
			return param, paramError("presets", "%s", param.outside(preset.name))
		case string(value.raw) != string(preset.raw):
			return param, paramError("presets", "%s should be written as %s", preset.raw, value.raw)
		case seen[value.name]:
			return param, paramError("presets", "%s is listed twice", preset.name)
		}
		seen[value.name] = true
		param.presets = append(param.presets, value)
	}
	return param, nil
}

// outside says why a name is not one of the parameter's values.
func (p folderParam) outside(name string) string {
	if p.values != nil {
		return fmt.Sprintf("%s is not one of the values", name)
	}
	if p.step == 1 {
		return fmt.Sprintf("%s is not between %d and %d", name, p.min, p.max)
	}
	return fmt.Sprintf("%s is not between %d and %d in steps of %d", name, p.min, p.max, p.step)
}

func (p folderParam) lookup(name string) (folderValue, bool) {
	if p.values != nil {
		value, ok := p.values[strings.ToLower(name)]
		return value, ok
	}
	n, err := strconv.ParseInt(name, 10, 64)
	if err != nil || n < p.min || n > p.max || strconv.FormatInt(n, 10) != name {
		return folderValue{}, false
	}
	// Unsigned subtraction gives the exact nonnegative distance even for
	// [MinInt64, MaxInt64].
	if (uint64(n)-uint64(p.min))%uint64(p.step) != 0 {
		return folderValue{}, false
	}
	return folderValue{name, json.RawMessage(name)}, true
}

func (f FolderName) concrete(values []folderValue) Concrete {
	var name strings.Builder
	for _, part := range f.parts {
		if part.literal != "" {
			name.WriteString(part.literal)
		} else {
			name.WriteString(values[part.param].name)
		}
	}
	over := make(map[string]map[string]json.RawMessage)
	for i, p := range f.params {
		if over[p.node] == nil {
			over[p.node] = make(map[string]json.RawMessage)
		}
		over[p.node][p.setting] = values[i].raw
	}
	raw, _ := json.Marshal(over)
	return Concrete{name.String(), raw}
}

func (f FolderName) Presets() []Concrete {
	var result []Concrete
	values := make([]folderValue, len(f.params))
	var walk func(int)
	walk = func(i int) {
		if i == len(values) {
			result = append(result, f.concrete(values))
			return
		}
		for _, value := range f.params[i].presets {
			values[i] = value
			walk(i + 1)
		}
	}
	// Avoid traversing a large partial product when the final product is empty.
	for _, p := range f.params {
		if len(p.presets) == 0 {
			return result
		}
	}
	walk(0)
	return result
}

// Resolve considers only substrings of the requested name. Memoizing suffixes
// bounds work for adjacent placeholders without ever enumerating a range.
// A name with ambiguous field boundaries does not identify a concrete folder.
func (f FolderName) Resolve(name string) (Concrete, bool) {
	if !validFolder(name) {
		return Concrete{}, false
	}
	name = strings.ToLower(name)
	// Suffixes depend only on assignments that appear again. Folder
	// components cannot contain NUL, so it safely delimits the memo key.
	last := make([]int, len(f.params))
	values := make([]folderValue, len(f.params))
	for i, part := range f.parts {
		if part.literal == "" {
			last[part.param] = i
		}
	}
	type position struct {
		part, offset int
		bindings     string
	}
	type match struct {
		count, end int
		value      folderValue
	}
	memo := make(map[position]match)
	var visit func(int, int) match
	visit = func(i, start int) match {
		if i == len(f.parts) {
			if start == len(name) {
				return match{count: 1}
			}
			return match{}
		}
		var bindings strings.Builder
		for j, value := range values {
			if last[j] >= i {
				bindings.WriteString(value.name)
				bindings.WriteByte(0)
			}
		}
		pos := position{i, start, bindings.String()}
		if m, ok := memo[pos]; ok {
			return m
		}
		part := f.parts[i]
		var m match
		if part.literal != "" {
			literal := strings.ToLower(part.literal)
			if strings.HasPrefix(name[start:], literal) {
				m.end = start + len(literal)
				m.count = visit(i+1, m.end).count
			}
		} else {
			for end := start + 1; end <= len(name); end++ {
				value, ok := f.params[part.param].lookup(name[start:end])
				previous := values[part.param]
				if !ok || previous.name != "" && previous.name != value.name {
					continue
				}
				values[part.param] = value
				count := visit(i+1, end).count
				values[part.param] = previous
				if count > 0 {
					m = match{m.count + count, end, value}
					if m.count > 1 {
						break
					}
				}
			}
		}
		memo[pos] = m
		return m
	}
	if len(f.parts) == 0 || visit(0, 0).count != 1 {
		return Concrete{}, false
	}
	offset := 0
	for i, part := range f.parts {
		m := visit(i, offset)
		if part.literal == "" {
			values[part.param] = m.value
		}
		offset = m.end
	}
	c := f.concrete(values)
	return c, validFolder(c.Name)
}

// Matches includes allowed names outside the listed presets.
func (f FolderName) Matches(name string) bool {
	_, ok := f.Resolve(name)
	return ok
}

func (f FolderName) Literal() (string, bool) {
	if len(f.params) == 0 && len(f.parts) == 1 {
		return f.parts[0].literal, true
	}
	return "", false
}

// MergeOverrides overlays the concrete folder's settings one level per node.
func MergeOverrides(binding json.RawMessage, concrete Concrete) (json.RawMessage, error) {
	merged := map[string]map[string]any{}
	for _, raw := range []json.RawMessage{binding, concrete.Overrides} {
		nodes, err := settingsObject(raw)
		if err != nil {
			return nil, err
		}
		for _, node := range sortedKeys(nodes) {
			settings, ok := nodes[node].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("settings.%s must be an object", node)
			}
			if merged[node] == nil {
				merged[node] = settings
				continue
			}
			for key, value := range settings {
				merged[node][key] = value
			}
		}
	}
	return json.Marshal(merged)
}

// FolderNameProblems reports every problem with a folder name template and
// its parameters as Problems: the template's own under folder_name, each
// parameter's under params.<name> (Validate adds the graph's view of them).
func FolderNameProblems(tmpl string, p FolderParams) []Problem {
	var problems []Problem
	for _, name := range sortedKeys(p) {
		if _, err := compileParam(p[name]); err != nil {
			problems = append(problems, paramProblem(name, err))
		}
	}
	if _, err := ParseFolderName(tmpl, p); err != nil {
		e, ok := err.(*FolderError)
		if !ok {
			e = folderError("folder_name", "%s", err)
		}
		if !slices.Contains(problems, Problem(*e)) {
			problems = append(problems, Problem(*e))
		}
	}
	return problems
}

// Validate checks the whole allowed domain, including unlisted values.
func (p FolderParams) Validate(g Graph, r Registry, bindingSettings json.RawMessage) []Problem {
	binding, err := settingsObject(bindingSettings)
	if err != nil {
		return []Problem{{"settings", err.Error()}}
	}
	ops := make(map[string]string)
	for _, n := range g.Nodes {
		ops[n.ID] = n.Op
	}
	var problems []Problem
	for _, name := range sortedKeys(p) {
		at := "params." + name
		param, err := compileParam(p[name])
		if err != nil {
			problems = append(problems, paramProblem(name, err))
			continue
		}
		if settings, ok := binding[param.node].(map[string]any); ok {
			if _, set := settings[param.setting]; set {
				problems = append(problems, Problem{"settings." + p[name].Setting, "setting is supplied by a folder parameter"})
			}
		}
		opID, found := ops[param.node]
		_, op, ok := r.Operation(opID)
		if !found || !ok {
			problems = append(problems, Problem{at + ".setting", "unknown node or operation"})
			continue
		}
		schema, err := settingsObject(op.Settings)
		if err == nil {
			err = checkSchema(schema)
		}
		if err != nil {
			problems = append(problems, Problem{at, err.Error()})
			continue
		}
		props, _ := schema["properties"].(map[string]any)
		child, ok := props[param.setting].(map[string]any)
		if !ok {
			problems = append(problems, Problem{at + ".setting", "unknown operation setting"})
			continue
		}
		if err := param.checkDomain(child); err != nil {
			problems = append(problems, Problem{at, err.Error()})
		}
	}
	return problems
}

func (p folderParam) checkDomain(schema map[string]any) error {
	if p.values != nil {
		for _, name := range sortedKeys(p.values) {
			v, err := decodeJSON(p.values[name].raw)
			if err != nil {
				return err
			}
			if err := applySchema(schema, v, p.setting); err != nil {
				return err
			}
		}
		return nil
	}
	// Endpoints suffice for the type and continuous bounds. For a finite
	// enum, check the stepped sequence only if the enum can cover it.
	limits := maps.Clone(schema)
	delete(limits, "enum")
	for _, n := range []int64{p.min, p.max} {
		if err := applySchema(limits, json.Number(strconv.FormatInt(n, 10)), p.setting); err != nil {
			return err
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		distance := (uint64(p.max) - uint64(p.min)) / uint64(p.step)
		if distance >= uint64(len(enum)) {
			return fmt.Errorf("%s range exceeds the enum", p.setting)
		}
		allowed := make(map[json.Number]bool, len(enum))
		for _, v := range enum {
			if n, ok := v.(json.Number); ok {
				allowed[n] = true
			}
		}
		for i := uint64(0); i <= distance; i++ {
			n := p.min + int64(i*uint64(p.step))
			if !allowed[json.Number(strconv.FormatInt(n, 10))] {
				return fmt.Errorf("%s value %d is not in enum", p.setting, n)
			}
		}
	}
	return nil
}
