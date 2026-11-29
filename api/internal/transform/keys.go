package transform

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// StepInput names a provider input port and its logical file name. Exactly one
// of VersionID+Rel (source) or StepKey+Output (upstream port) is populated.
// Output selects the published file: the port name for a scalar or the
// <port>/<relative name> for a set member. Name is Rel for sources;
// aggregated fan-out outputs use their element path to distinguish members.
type StepInput struct {
	Port, Name      string
	VersionID, Rel  string
	StepKey, Output string
}

type PlannedStep struct {
	ID, NodeID, Op, ProviderID, Digest, Key string
	Settings                                json.RawMessage
	Inputs                                  []StepInput
	Element                                 string
}

type PlannedOutput struct {
	Path            string
	StepKey, Output string
	Open            bool
}

type Plan struct {
	Steps     []PlannedStep
	Outputs   []PlannedOutput
	Key       string
	Expansion *planRecipe `json:",omitempty"`
}

// WithOverrides checks settings supplied by the binding and applies them to a
// copy of the graph. BuildPlan validates the rest of the graph for the item.
func WithOverrides(g Graph, r Registry, overrides json.RawMessage) (Graph, []Problem) {
	over, err := settingsObject(overrides)
	if err != nil {
		return Graph{}, []Problem{{"settings", err.Error()}}
	}
	if len(over) == 0 {
		return g, nil
	}
	g.Nodes = append([]Node(nil), g.Nodes...)
	var problems []Problem
	for i, n := range g.Nodes {
		replacement, exists := over[n.ID]
		if !exists {
			continue
		}
		delete(over, n.ID)
		settings, ps := nodeOverride(n, r, replacement)
		if len(ps) > 0 {
			problems = append(problems, ps...)
			continue
		}
		g.Nodes[i].Settings = settings
	}
	for _, name := range sortedKeys(over) {
		problems = append(problems, Problem{"settings." + name, fmt.Sprintf("overrides reference unknown node %q", name)})
	}
	return g, problems
}

// nodeOverride merges one node's overrides into its settings and checks the
// result, reporting each bad key at settings.<node id>.<key>.
func nodeOverride(n Node, r Registry, replacement any) (json.RawMessage, []Problem) {
	at := "settings." + n.ID
	props, ok := replacement.(map[string]any)
	if !ok {
		return nil, []Problem{{at, "override must be an object"}}
	}
	settings, err := settingsObject(n.Settings)
	if err != nil {
		return nil, []Problem{{at, err.Error()}}
	}
	for name, value := range props {
		settings[name] = value
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return nil, []Problem{{at, err.Error()}}
	}
	_, op, ok := r.Operation(n.Op)
	if !ok {
		return nil, []Problem{{at, fmt.Sprintf("unknown operation %q", n.Op)}}
	}
	value, ps := validateSettings(op.Settings, raw, at)
	if len(ps) > 0 {
		return nil, ps
	}
	out, err := json.Marshal(value)
	if err != nil {
		return nil, []Problem{{at, err.Error()}}
	}
	return out, nil
}

func BuildPlan(g Graph, r Registry, in map[string][]File, overrides json.RawMessage) (Plan, error) {
	g, problems := WithOverrides(g, r, overrides)
	if len(problems) > 0 {
		return Plan{}, fmt.Errorf("%s: %s", problems[0].Path, problems[0].Message)
	}
	order, domains, problems := analyzeGraph(g, r)
	if len(problems) > 0 {
		return Plan{}, fmt.Errorf("%s: %s", problems[0].Path, problems[0].Message)
	}
	sources := make(map[string][]StepInput, len(g.Inputs))
	for _, name := range sortedKeys(in) {
		if _, exists := g.Inputs[name]; !exists {
			return Plan{}, fmt.Errorf("unknown input %q", name)
		}
	}
	for _, name := range sortedKeys(g.Inputs) {
		spec := g.Inputs[name]
		files := append([]File(nil), in[name]...)
		sortFiles(files)
		if problems := inputCount(name, spec, len(files)); len(problems) > 0 {
			return Plan{}, fmt.Errorf("%s: %s", problems[0].Path, problems[0].Message)
		}
		segments, _ := selectorSegments(spec.Match, true)
		seen := make(map[string]bool)
		source := make([]StepInput, 0, len(files))
		for _, f := range files {
			if f.VersionID == "" || !matchSegments(segments, f.Rel) {
				return Plan{}, fmt.Errorf("input %s: invalid file %q or empty version id", name, f.Rel)
			}
			if seen[f.Rel] {
				return Plan{}, fmt.Errorf("input %s: duplicate file path %q", name, f.Rel)
			}
			seen[f.Rel] = true
			source = append(source, StepInput{Name: f.Rel, Rel: f.Rel, VersionID: f.VersionID})
		}
		sources[name] = source
	}
	return compilePlan(g, r, order, domains, sources)
}

func finishPlan(plan *Plan, contracts []outputContract) {
	sort.Slice(plan.Outputs, func(i, j int) bool {
		a, b := plan.Outputs[i], plan.Outputs[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Open != b.Open {
			return !a.Open
		}
		if a.StepKey != b.StepKey {
			return a.StepKey < b.StepKey
		}
		return a.Output < b.Output
	})
	// Include the unexpanded contract too: even an empty fan-out has a contract.
	sort.Slice(contracts, func(i, j int) bool {
		if contracts[i].Path != contracts[j].Path {
			return contracts[i].Path < contracts[j].Path
		}
		if contracts[i].Port != contracts[j].Port {
			return contracts[i].Port < contracts[j].Port
		}
		return contracts[i].Probe < contracts[j].Probe
	})
	plan.Key = hashJSON(struct {
		Outputs  []PlannedOutput
		Contract []outputContract
	}{plan.Outputs, contracts})
}

func stepKey(step PlannedStep) string {
	type input struct{ Port, Name, Identity string }
	identities := make([]input, 0, len(step.Inputs))
	for _, in := range step.Inputs {
		identity := "v:" + in.VersionID + "|" + in.Rel
		if in.StepKey != "" {
			identity = "s:" + in.StepKey + "|" + in.Output
		}
		identities = append(identities, input{in.Port, in.Name, identity})
	}
	return hashJSON(struct {
		Op       string
		Settings json.RawMessage
		Digest   string
		Inputs   []input
	}{step.Op, step.Settings, step.Digest, identities})
}

func hashJSON(v any) string {
	// All callers pass structs containing only JSON-compatible, validated values.
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// PlanIndex indexes a plan's output paths and step keys for repeated pruning.
// Rebuild the index if the source plan changes.
type PlanIndex struct {
	plan      Plan
	stepByKey map[string]int
	declared  map[string][]PlannedOutput
	open      []PlannedOutput
}

// Index builds a reusable lookup for the outputs and steps in p.
func (p Plan) Index() PlanIndex {
	ix := PlanIndex{plan: p, stepByKey: make(map[string]int, len(p.Steps)), declared: make(map[string][]PlannedOutput)}
	for i, step := range p.Steps {
		if _, exists := ix.stepByKey[step.Key]; !exists {
			ix.stepByKey[step.Key] = i
		}
	}
	for _, out := range p.Outputs {
		if out.Open {
			ix.open = append(ix.open, out)
		} else {
			ix.declared[out.Path] = append(ix.declared[out.Path], out)
		}
	}
	return ix
}

// For returns the same plan as p.Index().For(path).
func (p Plan) For(path string) Plan {
	return p.Index().For(path)
}

// For preserves the whole result's key while restricting work to one output.
// A missing declared path yields an empty plan, unless an open output can own
// it. Declared paths take precedence over open outputs. Directory templates
// restrict an open lookup to producers whose directory contains the path. Steps
// sharing a key are emitted once, in the original plan order.
func (ix PlanIndex) For(path string) Plan {
	if !safeRelative(path) {
		return ix.ForOutputs()
	}
	outputs := ix.declared[path]
	if len(outputs) == 0 {
		for _, open := range ix.open {
			prefix := strings.TrimSuffix(open.Path, "*")
			if strings.HasPrefix(path, prefix) && len(path) > len(prefix) {
				outputs = append(outputs, open)
			}
		}
	}
	return ix.ForOutputs(outputs...)
}

// ForOutputs prunes to known producers. Once an open name is published, the
// listing knows which output owns it and can omit unrelated fan-out elements.
func (ix PlanIndex) ForOutputs(outputs ...PlannedOutput) Plan {
	result := Plan{Key: ix.plan.Key, Steps: []PlannedStep{}, Outputs: append([]PlannedOutput{}, outputs...)}

	for _, out := range outputs {
		if !safeRelative(out.Path) {
			result.Outputs = result.Outputs[:0]
			return result
		}
	}
	seen := make(map[int]bool)
	var positions []int
	var visit func(string)
	visit = func(key string) {
		i, ok := ix.stepByKey[key]
		if !ok || seen[i] {
			return
		}
		seen[i] = true
		positions = append(positions, i)
		for _, in := range ix.plan.Steps[i].Inputs {
			if in.StepKey != "" {
				visit(in.StepKey)
			}
		}
	}
	for _, out := range outputs {
		visit(out.StepKey)
	}
	sort.Ints(positions)
	for _, i := range positions {
		result.Steps = append(result.Steps, ix.plan.Steps[i])
	}
	return result
}

func normalizeNumbers(v any) (any, error) {
	switch value := v.(type) {
	case json.Number:
		s, err := canonicalNumber(string(value))
		return json.Number(s), err
	case map[string]any:
		for _, key := range sortedKeys(value) {
			n, err := normalizeNumbers(value[key])
			if err != nil {
				return nil, err
			}
			value[key] = n
		}
	case []any:
		for i, child := range value {
			n, err := normalizeNumbers(child)
			if err != nil {
				return nil, err
			}
			value[i] = n
		}
	}
	return v, nil
}

// Normalize decimal JSON numbers without float64 rounding. Bound exponents so
// schema comparisons cannot allocate unbounded big integers from tiny inputs.
func canonicalNumber(s string) (string, error) {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	exponent := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		var err error
		exponent, err = strconv.Atoi(s[i+1:])
		if err != nil || exponent < -10000 || exponent > 10000 {
			return "", fmt.Errorf("JSON number exponent out of range")
		}
		s = s[:i]
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		exponent -= len(s) - i - 1
		s = s[:i] + s[i+1:]
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0", nil
	}
	trimmed := strings.TrimRight(s, "0")
	exponent += len(s) - len(trimmed)
	s = trimmed
	point := len(s) + exponent
	if point > 0 && point <= 21 {
		if point >= len(s) {
			return sign + s + strings.Repeat("0", point-len(s)), nil
		}
		return sign + s[:point] + "." + s[point:], nil
	}
	if point <= 0 && point > -6 {
		return sign + "0." + strings.Repeat("0", -point) + s, nil
	}
	mantissa := s[:1]
	if len(s) > 1 {
		mantissa += "." + s[1:]
	}
	return sign + mantissa + "e" + strconv.Itoa(point-1), nil
}
