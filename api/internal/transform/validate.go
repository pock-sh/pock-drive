package transform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"strings"
)

func Validate(g Graph, r Registry) []Problem {
	_, _, problems := analyzeGraph(g, r)
	return problems
}

func analyzeGraph(g Graph, r Registry) ([]Node, map[string]Ref, []Problem) {
	problems := r.Problems()
	add := func(path, message string) { problems = append(problems, Problem{path, message}) }
	if len(g.Nodes) == 0 {
		add("nodes", "Add at least one step.")
	}
	if len(g.Outputs) == 0 {
		add("outputs", "Choose at least one output.")
	}
	for _, name := range sortedKeys(g.Inputs) {
		s := g.Inputs[name]
		p := "inputs." + name
		if name == "" {
			add(p, "input name is empty")
		}
		if _, err := selectorSegments(s.Match, true); err != nil {
			add(p+".match", "invalid match: "+err.Error())
		}
		if s.Min < 0 || s.Max != nil && (*s.Max < 0 || *s.Max < s.Min) {
			add(p, "invalid min/max bounds")
		}
		if !validKind(s.Kind) {
			add(p+".kind", "unknown kind")
		}
	}
	nodes := make(map[string]Node, len(g.Nodes))
	indexes := make(map[string]int, len(g.Nodes))
	for i, n := range g.Nodes {
		p := fmt.Sprintf("nodes[%d]", i)
		if n.ID == "" {
			add(p+".id", "node id is empty")
		}
		if _, exists := nodes[n.ID]; exists {
			add(p+".id", "duplicate node id")
		}
		nodes[n.ID], indexes[n.ID] = n, i
	}
	for i, n := range g.Nodes {
		p := fmt.Sprintf("nodes[%d]", i)
		_, op, ok := r.Operation(n.Op)
		if !ok {
			add(p+".op", "unknown operation "+n.Op)
			continue
		}
		if op.Class != "inline" && op.Class != "job" && op.Class != "dedicated" {
			add(p+".op", "unknown operation class")
		}
		_, ps := validateSettings(op.Settings, n.Settings, p+".settings")
		problems = append(problems, ps...)
		ports := make(map[string]Port, len(op.Inputs))
		for _, port := range op.Inputs {
			ports[port.Name] = port
			if _, exists := n.In[port.Name]; !exists {
				add(p+".in."+port.Name, "missing input port")
			}
		}
		for _, name := range sortedKeys(n.In) {
			ref := n.In[name]
			at := p + ".in." + name
			dest, exists := ports[name]
			if !exists {
				add(at, "unknown input port")
			}
			source, err := referencePort(ref, g, nodes, r)
			if err != nil {
				add(at, err.Error())
			} else if exists && !compatible(source.Kind, dest.Kind) {
				add(at, fmt.Sprintf("kind mismatch: %s to %s", source.Kind, dest.Kind))
			}
		}
	}
	order, cycle := nodeOrder(nodes)
	if cycle != "" {
		add(fmt.Sprintf("nodes[%d].in", indexes[cycle]), "cycle in graph")
	}
	domains, ps := fanDomains(g, r, order, nodes, indexes)
	problems = append(problems, ps...)
	probed := make(map[Ref]bool)
	listPorts := make(map[string]string)
	paths := make(outputPaths)
	for i, out := range g.Outputs {
		p := fmt.Sprintf("outputs[%d]", i)
		from, err := referencePort(out.From, g, nodes, r)
		if err != nil {
			add(p+".from", err.Error())
		} else if out.From.Node == "" {
			add(p+".from", "output reference must name a node port")
		}
		if out.Probe != nil {
			probe := *out.Probe
			if !from.Set || out.From.Node == "" {
				add(p+".from", "a probed output requires a set output port")
			}
			if err := validateProbe(probe, g, nodes, r); err != nil {
				add(p+".probe", err.Error())
			}
			if domains[probe.Node] != domains[out.From.Node] {
				add(p+".probe", "probe and producer must have the same fan-out")
			}
			if probed[out.From] {
				add(p+".from", "duplicate probed output port")
			}
			if port, exists := listPorts[probe.Node]; exists && port != probe.Port {
				add(p+".probe", "a probe step key identifies one list port")
			}
			probed[out.From], listPorts[probe.Node] = true, probe.Port
		}
		domain := domains[out.From.Node]
		directory := strings.HasSuffix(out.Path, "/")
		dynamic := out.Probe != nil || directory || out.Path == "*"
		if from.Set && !dynamic {
			add(p+".path", "a set output requires a probed or open member path")
		}
		if dynamic && domain != (Ref{}) && !directory {
			add(p+".path", "a fanned-out probed or open output requires a directory template ending in /")
		}
		if out.Probe != nil && !directory && out.Path != "" {
			add(p+".path", "a probed path must be a directory template")
		}
		if out.Probe != nil && out.Path == "" {
			continue
		}
		tmpl := strings.TrimSuffix(out.Path, "/")
		vars, err := templateVars(tmpl)
		if err != nil || directory && tmpl == "*" {
			add(p+".path", "invalid output path or directory template")
			continue
		}
		required := make(map[string]bool)
		for d := domain; d != (Ref{}); d = domains[d.Node] {
			name := domainName(d)
			if _, seen := required[name]; seen {
				break
			}
			required[name] = false
			if d.Node == "" {
				break
			}
		}
		for _, input := range vars {
			if _, ok := required[input]; !ok {
				add(p+".path", "template variable requires each over input "+input)
			}
			required[input] = true
		}
		for _, name := range sortedKeys(required) {
			if !required[name] && (dynamic || len(vars) == 0) {
				add(p+".path", fmt.Sprintf("output requires a template variable for fan-out input %q", name))
			}
		}
		if !directory {
			if err := paths.add(out.Path); err != nil {
				add(p+".path", err.Error())
			}
		}
	}
	return order, domains, problems
}

// An omitted kind is unconstrained, as in the design's input examples.
func validKind(k Kind) bool {
	switch k {
	case "", "image", "image-set", "usd", "glb", "video", "audio", "any", "json":
		return true
	}
	return false
}

func compatible(source, dest Kind) bool {
	return source == dest || source == "" || source == "any" || dest == "" || dest == "any"
}

func referencePort(ref Ref, g Graph, nodes map[string]Node, r Registry) (Port, error) {
	if ref.Input != "" {
		if ref.Node != "" || ref.Port != "" {
			return Port{}, fmt.Errorf("reference must name either an input or a node port")
		}
		s, ok := g.Inputs[ref.Input]
		if !ok {
			return Port{}, fmt.Errorf("unknown input %q", ref.Input)
		}
		return Port{Name: ref.Input, Kind: s.Kind, Set: isSet(s)}, nil
	}
	if ref.Node == "" || ref.Port == "" {
		return Port{}, fmt.Errorf("reference requires a node and port")
	}
	n, ok := nodes[ref.Node]
	if !ok {
		return Port{}, fmt.Errorf("unknown node %q", ref.Node)
	}
	_, op, _ := r.Operation(n.Op)
	for _, port := range op.Outputs {
		if port.Name == ref.Port {
			return port, nil
		}
	}
	return Port{}, fmt.Errorf("unknown output port %q", ref.Port)
}

func nodeOrder(nodes map[string]Node) ([]Node, string) {
	state := make(map[string]int)
	var order []Node
	var visit func(string) string
	visit = func(id string) string {
		if state[id] == 1 {
			return id
		}
		if state[id] == 2 {
			return ""
		}
		n, exists := nodes[id]
		if !exists {
			return ""
		}
		state[id] = 1
		for _, name := range sortedKeys(n.In) {
			if ref := n.In[name]; ref.Node != "" {
				if cycle := visit(ref.Node); cycle != "" {
					return cycle
				}
			}
		}
		state[id] = 2
		order = append(order, n)
		return ""
	}
	for _, id := range sortedKeys(nodes) {
		if cycle := visit(id); cycle != "" {
			return order, cycle
		}
	}
	return order, ""
}

func decodeJSON(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("invalid JSON: trailing value")
	}
	return normalizeNumbers(v)
}

func settingsObject(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("settings must be a JSON object")
	}
	return obj, nil
}

func resolveSettings(schema, raw json.RawMessage) (json.RawMessage, error) {
	value, ps := validateSettings(schema, raw, "settings")
	if len(ps) > 0 {
		return nil, fmt.Errorf("%s: %s", ps[0].Path, ps[0].Message)
	}
	return json.Marshal(value)
}

func validateSettings(schema, raw json.RawMessage, at string) (map[string]any, []Problem) {
	value, err := settingsObject(raw)
	if err != nil {
		return nil, []Problem{{at, err.Error()}}
	}
	s, err := settingsObject(schema)
	if err == nil {
		err = checkSchema(s)
	}
	if err != nil {
		return nil, []Problem{{at, err.Error()}}
	}
	var ps []Problem
	checkValue(s, value, at, &ps)
	return value, ps
}

// Reject unsupported assertions rather than silently accepting settings that
// a provider's schema says are invalid. Metadata keywords carry no assertions.
func checkSchema(s map[string]any) error {
	for _, key := range sortedKeys(s) {
		v := s[key]
		switch key {
		case "$schema", "title", "description", "default":
		case "type":
			types := []any{v}
			if a, ok := v.([]any); ok {
				types = a
			}
			if len(types) == 0 {
				return fmt.Errorf("empty schema type")
			}
			for _, typ := range types {
				switch typ {
				case "object", "array", "string", "number", "integer", "boolean", "null":
				default:
					return fmt.Errorf("invalid schema type %v", typ)
				}
			}
		case "minimum", "maximum":
			if _, ok := v.(json.Number); !ok {
				return fmt.Errorf("schema %s must be a number", key)
			}
		case "enum":
			if a, ok := v.([]any); !ok || len(a) == 0 {
				return fmt.Errorf("schema enum must be a nonempty array")
			}
		case "required":
			a, ok := v.([]any)
			if !ok {
				return fmt.Errorf("schema required must be an array")
			}
			for _, name := range a {
				if _, ok := name.(string); !ok {
					return fmt.Errorf("schema required entries must be strings")
				}
			}
		case "additionalProperties":
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("schema additionalProperties must be boolean")
			}
		case "properties":
			props, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("schema properties must be an object")
			}
			for _, name := range sortedKeys(props) {
				child, ok := props[name].(map[string]any)
				if !ok {
					return fmt.Errorf("schema property %s must be an object", name)
				}
				if err := checkSchema(child); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unsupported settings schema keyword %q", key)
		}
	}
	return nil
}

func applySchema(s map[string]any, value any, at string) error {
	var ps []Problem
	checkValue(s, value, at, &ps)
	if len(ps) > 0 {
		return fmt.Errorf("%s: %s", ps[0].Path, ps[0].Message)
	}
	return nil
}

func checkValue(s map[string]any, value any, at string, problems *[]Problem) {
	add := func(path, message string) { *problems = append(*problems, Problem{path, message}) }
	if typ, exists := s["type"]; exists {
		types := []any{typ}
		if a, ok := typ.([]any); ok {
			types = a
		}
		ok := false
		for _, typ := range types {
			ok = ok || hasType(value, typ.(string))
		}
		if !ok {
			add(at, fmt.Sprintf("Choose a value of type %v.", typ))
			return
		}
	}
	if obj, ok := value.(map[string]any); ok {
		props, _ := s["properties"].(map[string]any)
		for _, name := range sortedKeys(obj) {
			if _, exists := props[name]; !exists && props != nil && s["additionalProperties"] != true {
				add(at+"."+name, "This operation has no setting named "+name+".")
			}
		}
		for _, name := range sortedKeys(props) {
			child := props[name].(map[string]any)
			v, exists := obj[name]
			if !exists {
				v, exists = child["default"]
				if exists {
					obj[name] = v
				}
			}
			if exists {
				checkValue(child, v, at+"."+name, problems)
			}
		}
		if required, ok := s["required"].([]any); ok {
			for _, name := range required {
				if _, exists := obj[name.(string)]; !exists {
					add(at+"."+name.(string), "Enter a value for this required setting.")
				}
			}
		}
	}
	if choices, ok := s["enum"].([]any); ok {
		found := false
		for _, choice := range choices {
			found = found || reflect.DeepEqual(choice, value)
		}
		if !found {
			add(at, fmt.Sprintf("Choose one of %v.", choices))
		}
	}
	if number, ok := value.(json.Number); ok {
		n, _ := new(big.Rat).SetString(string(number))
		for _, bound := range []string{"minimum", "maximum"} {
			if limit, ok := s[bound].(json.Number); ok {
				b, _ := new(big.Rat).SetString(string(limit))
				cmp := n.Cmp(b)
				if bound == "minimum" && cmp < 0 || bound == "maximum" && cmp > 0 {
					add(at, fmt.Sprintf("The %s value is %s.", bound, limit))
				}
			}
		}
	}
}

func hasType(v any, typ string) bool {
	switch typ {
	case "null":
		return v == nil
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number", "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		return typ == "number" || numberIsInteger(n)
	}
	return false
}

func numberIsInteger(n json.Number) bool {
	r, ok := new(big.Rat).SetString(string(n))
	return ok && r.IsInt()
}
