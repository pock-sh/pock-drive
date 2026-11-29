package transform

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
)

// The recipe is retained only for plans with deferred names. It snapshots the
// validated wiring, settings and source identities for repeatable expansion.
type planRecipe struct {
	Nodes    []planNode
	Sources  map[string][]StepInput
	Outputs  []OutputSpec
	SetPorts map[string][]string
	Domains  map[string]Ref
}

type planNode struct {
	Step      PlannedStep
	Ports     []planPort
	Domain    Ref
	ProbePort string
}

type planPort struct {
	Port
	Ref       Ref
	SourceSet bool
}

type members struct {
	byProducer map[string][]StepInput
	inputs     []StepInput
	complete   bool
}

type stepGroup struct {
	partial  map[string]PlannedStep // when incomplete, only these elements are ready
	steps    []PlannedStep
	complete bool
}

type planning struct {
	*planRecipe
	lists      map[string][]string
	groups     map[string]stepGroup
	sets       map[Ref]members
	probeSteps map[probeElement]PlannedStep
	probes     map[Ref]Ref
	listPorts  map[string]string
	needs      map[string]Need
	bad        map[string]string
	checked    map[string]bool
	origins    map[Ref]map[string]memberOrigin
}

type memberOrigin struct {
	parent, name, listKey string
}

type probeElement struct{ node, element string }

type outputContract struct {
	Path, Port string
	Probe      string `json:",omitempty"`
}

func compilePlan(g Graph, r Registry, order []Node, domains map[string]Ref, sources map[string][]StepInput) (Plan, error) {
	recipe := &planRecipe{SetPorts: make(map[string][]string), Domains: domains, Sources: sources, Outputs: append([]OutputSpec(nil), g.Outputs...)}
	probePorts := make(map[string]string)
	deferred := false
	nodes := make(map[string]Node, len(order))
	for _, n := range order {
		nodes[n.ID] = n
	}
	for i, out := range recipe.Outputs {
		if out.Probe != nil {
			probe := *out.Probe
			recipe.Outputs[i].Probe = &probe
			probePorts[probe.Node] = probe.Port
			deferred = true
		}
	}
	var probes, rest []planNode
	for _, n := range order {
		p, op, _ := r.Operation(n.Op)
		if p.ID == "" || p.Digest == "" {
			return Plan{}, fmt.Errorf("node %s: provider id and digest are required", n.ID)
		}
		settings, err := resolveSettings(op.Settings, n.Settings)
		if err != nil {
			return Plan{}, fmt.Errorf("node %s: %w", n.ID, err)
		}
		node := planNode{Step: PlannedStep{NodeID: n.ID, Op: n.Op, ProviderID: p.ID, Digest: p.Digest, Settings: settings}, Domain: domains[n.ID]}
		for _, port := range op.Outputs {
			if port.Set {
				recipe.SetPorts[n.ID] = append(recipe.SetPorts[n.ID], port.Name)
			}
		}
		ports := make(map[string]Port, len(op.Inputs))
		for _, port := range op.Inputs {
			ports[port.Name] = port
		}
		for _, name := range sortedKeys(n.In) {
			ref := n.In[name]
			source, _ := referencePort(ref, g, nodes, r)
			node.Ports = append(node.Ports, planPort{ports[name], ref, source.Set && ref.Node != ""})
			deferred = deferred || source.Set && ref.Node != ""
		}
		deferred = deferred || node.Domain.Node != ""
		if node.ProbePort = probePorts[n.ID]; node.ProbePort != "" {
			probes = append(probes, node)
		} else {
			rest = append(rest, node)
		}
	}
	// Probes depend only on sources and can precede every set consumer,
	// including one that comes first in the graph's topological order.
	recipe.Nodes = append(probes, rest...)
	for _, out := range recipe.Outputs {
		deferred = deferred || out.Path == "*" || strings.HasSuffix(out.Path, "/")
	}
	plan, _, _, err := recipe.expand(nil)
	if deferred {
		plan.Expansion = recipe
	}
	return plan, err
}

// ExpandProbed uses a complete snapshot of discovery results. An absent key
// defers its consumers. A non-nil empty slice is a successful empty set.
// DecodeProbeList returns nil for a malformed result, which reports a problem
// for that key. Probe and single-set producer lists contain relative names.
// For a producer with multiple set ports, supply its set entries together,
// qualified as <port>/<relative name>. Pruned plans lack a discovery recipe.
func ExpandProbed(plan Plan, lists map[string][]string) (Plan, []ProbeProblem, error) {
	if plan.Expansion == nil {
		return Plan{}, nil, fmt.Errorf("expansion requires a full plan with a discovery recipe")
	}
	p, problems, _, err := plan.Expansion.expand(lists)
	p.Expansion = plan.Expansion
	return p, problems, err
}

func (r *planRecipe) expand(lists map[string][]string) (Plan, []ProbeProblem, []Need, error) {
	bad := make(map[string]string)
	for {
		b := planning{
			planRecipe: r, lists: lists, bad: bad, checked: make(map[string]bool),
			groups: make(map[string]stepGroup), sets: make(map[Ref]members),
			probes: make(map[Ref]Ref), probeSteps: make(map[probeElement]PlannedStep),
			listPorts: make(map[string]string), needs: make(map[string]Need),
			origins: make(map[Ref]map[string]memberOrigin),
		}
		for _, out := range r.Outputs {
			if out.Probe != nil {
				b.probes[out.From] = *out.Probe
			}
		}
		count := len(bad)
		plan, err := b.build()
		if err != nil {
			return Plan{}, nil, nil, err
		}
		// Rebuild without any consumers of a rejected list.
		if len(bad) != count {
			continue
		}
		var problems []ProbeProblem
		for _, key := range sortedKeys(bad) {
			problems = append(problems, ProbeProblem{key, bad[key]})
		}
		var needs []Need
		for _, key := range sortedKeys(b.needs) {
			needs = append(needs, b.needs[key])
		}
		return plan, problems, needs, nil
	}
}

func (b *planning) build() (Plan, error) {
	plan := Plan{Steps: []PlannedStep{}, Outputs: []PlannedOutput{}}
	for _, node := range b.Nodes {
		start := len(plan.Steps)
		elements := members{inputs: []StepInput{{}}, complete: true}
		if node.Domain != (Ref{}) {
			var err error
			elements, err = b.members(node.Domain, true)
			if err != nil {
				return Plan{}, err
			}
		}
		group := stepGroup{complete: elements.complete}
		for i, element := range elements.inputs {
			step, ready, err := b.step(node, i, element)
			if err != nil {
				return Plan{}, err
			}
			if !ready {
				group.complete = false
				continue
			}
			plan.Steps = append(plan.Steps, step)
			if node.ProbePort != "" {
				b.probeSteps[probeElement{step.NodeID, step.Element}] = step
				if names, known := b.lists[step.Key]; known {
					b.validList(step.Key, names, false)
				} else {
					b.needs[step.Key] = Need{step.Key, "probe", step}
				}
			}
		}
		group.steps = plan.Steps[start:]
		if !group.complete {
			group.partial = make(map[string]PlannedStep, len(group.steps))
			for _, s := range group.steps {
				group.partial[s.Element] = s
			}
		}
		b.groups[node.Step.NodeID] = group
	}
	return b.outputs(plan)
}

// upstreamInputs selects the producing step for an aligned fan-out, or the
// entire group for a collection. A missing list can defer an individual
// element; collecting the whole group waits until all elements are known.
func (b *planning) upstreamInputs(port planPort, domain Ref, index int, element string) ([]StepInput, bool, error) {
	group := b.groups[port.Ref.Node]
	aligned := domain != (Ref{}) && b.Domains[port.Ref.Node] == domain
	upstream := group.steps
	if aligned {
		if group.complete {
			upstream = upstream[index : index+1]
		} else {
			s, ok := group.partial[element]
			if !ok {
				return nil, false, nil
			}
			upstream = []PlannedStep{s}
		}
	} else if !group.complete {
		return nil, false, nil
	}
	if port.SourceSet {
		m, err := b.members(port.Ref, true)
		if err != nil {
			return nil, false, err
		}
		if aligned {
			inputs, known := m.byProducer[upstream[0].Key]
			return inputs, known, nil
		}
		return m.inputs, m.complete, nil
	}
	inputs := make([]StepInput, 0, len(upstream))
	for _, s := range upstream {
		name := port.Ref.Port
		if port.Set && s.Element != "" {
			name = s.Element
		}
		inputs = append(inputs, StepInput{Name: name, StepKey: s.Key, Output: port.Ref.Port})
	}
	return inputs, true, nil
}

func (b *planning) step(node planNode, index int, element StepInput) (PlannedStep, bool, error) {
	step := node.Step
	id, _ := json.Marshal([]string{step.NodeID, element.Name})
	step.ID, step.Element, step.Inputs = string(id), element.Name, []StepInput{}
	for _, port := range node.Ports {
		var selected []StepInput
		switch {
		case port.Ref == node.Domain:
			selected = []StepInput{element}
		case port.Ref.Input != "":
			selected = b.Sources[port.Ref.Input]
		default:
			var ready bool
			var err error
			selected, ready, err = b.upstreamInputs(port, node.Domain, index, element.Name)
			if err != nil || !ready {
				return PlannedStep{}, false, err
			}
		}
		if !port.Set && len(selected) != 1 {
			return PlannedStep{}, false, fmt.Errorf("node %s port %s requires one file, got %d", step.NodeID, port.Name, len(selected))
		}
		for _, in := range selected {
			in.Port = port.Name
			step.Inputs = append(step.Inputs, in)
		}
	}
	step.Key = stepKey(step)
	return step, true, nil
}

func (b *planning) members(ref Ref, required bool) (members, error) {
	if ref.Input != "" {
		return members{inputs: b.Sources[ref.Input], complete: true}, nil
	}
	if m, ok := b.sets[ref]; ok {
		return m, nil
	}
	group := b.groups[ref.Node]
	m := members{complete: group.complete, byProducer: make(map[string][]StepInput)}
	origins := make(map[string]memberOrigin)
	for _, s := range group.steps {
		discovery, port, kind := s, ref.Port, "set"
		if probe, ok := b.probes[ref]; ok {
			discovery = b.probeSteps[probeElement{probe.Node, s.Element}]
			port, kind = probe.Port, "probe"
		}
		// A multi-set producer publishes one flat manifest. Its entries are
		// qualified by port; a single set accepts its relative member names.
		multi := kind == "set" && len(b.SetPorts[ref.Node]) > 1
		listID := kind + "/" + port
		if multi {
			listID = kind
		}
		key := discovery.Key
		if previous, exists := b.listPorts[key]; exists && previous != listID {
			return members{}, fmt.Errorf("step key %s identifies different lists %q and %q", key, previous, listID)
		}
		b.listPorts[key] = listID
		names, known := b.lists[key]
		if !known {
			if required {
				b.needs[key] = Need{key, kind, discovery}
			}
			m.complete = false
			continue
		}
		if !b.validList(key, names, multi) {
			m.complete = false
			continue
		}
		var local []StepInput
		for _, name := range names {
			if multi {
				portName, rel, qualified := strings.Cut(name, "/")
				if !qualified || !slices.Contains(b.SetPorts[ref.Node], portName) {
					b.bad[key] = "expected a port-qualified set member"
					break
				}
				if portName != ref.Port {
					continue
				}
				name = rel
			}
			element := name
			if s.Element != "" {
				element = s.Element + "/" + name
			}
			if _, exists := origins[element]; exists {
				b.bad[key] = fmt.Sprintf("duplicate element identity %q", element)
				break
			}
			origins[element] = memberOrigin{s.Element, name, key}
			local = append(local, StepInput{Name: element, StepKey: s.Key, Output: ref.Port + "/" + name})
		}
		sort.Slice(local, func(i, j int) bool { return local[i].Name < local[j].Name })
		m.byProducer[s.Key] = local
		m.inputs = append(m.inputs, local...)
	}
	sort.Slice(m.inputs, func(i, j int) bool { return m.inputs[i].Name < m.inputs[j].Name })
	b.origins[ref] = origins
	b.sets[ref] = m
	return m, nil
}

// Each discovery key is validated once, even when several ports consume it.
func (b *planning) validList(key string, names []string, multi bool) bool {
	if !b.checked[key] {
		if err := checkNames(names, multi); err != nil {
			b.bad[key] = err.Error()
		}
		b.checked[key] = true
	}
	_, bad := b.bad[key]
	return !bad
}

// Replace template variables in one pass so a source name containing braces
// is always literal, including when two fan-out levels occur in one template.
func (b *planning) expandPath(tmpl string, domain Ref, element string) (string, error) {
	if domain.Node == "" {
		return expandOutput(tmpl, domainName(domain), element)
	}
	var pairs []string
	for domain != (Ref{}) {
		rel := element
		parent := b.Domains[domain.Node]
		if domain.Node != "" {
			o := b.origins[domain][element]
			rel, element = o.name, o.parent
		}
		name := path.Base(rel)
		ext := path.Ext(name)
		prefix := "{" + domainName(domain) + "."
		pairs = append(pairs, prefix+"name}", name, prefix+"stem}", strings.TrimSuffix(name, ext), prefix+"ext}", strings.TrimPrefix(ext, "."))
		domain = parent
	}
	expanded := strings.NewReplacer(pairs...).Replace(tmpl)
	if !safeRelative(expanded) {
		return "", fmt.Errorf("invalid expanded output path %q", expanded)
	}
	return expanded, nil
}

type outputEntry struct {
	path      string
	directory bool
}

// Reserve a file or directory and its parents in this batch. Earlier accepted
// lists and declared paths live in occupied; a failed batch is discarded.
func (p outputEntry) reserve(batch, occupied outputPaths) error {
	name := strings.ToLower(p.path)
	if file, exists := occupied[name]; exists && (file || !p.directory) {
		return fmt.Errorf("conflicting output path %q", p.path)
	}
	if file, exists := batch[name]; exists && (file || !p.directory) {
		return fmt.Errorf("conflicting output path %q", p.path)
	}
	for i, c := range name {
		if c == '/' {
			parent := name[:i]
			if occupied[parent] || batch[parent] {
				return fmt.Errorf("output file used as folder %q", parent)
			}
			batch[parent] = false
		}
	}
	batch[name] = !p.directory
	return nil
}

func (b *planning) outputs(plan Plan) (Plan, error) {
	contracts := make([]outputContract, 0, len(b.Outputs))
	// Preserve stage 1's comparison for declared paths. Discovery compares
	// each candidate with the case-folded namespace of declared entries.
	declared := make(outputPaths)
	templates := make(map[string][]outputEntry)
	names := make(map[string][]outputEntry)
	for _, out := range b.Outputs {
		domain := b.Domains[out.From.Node]
		contract := outputContract{Path: out.Path, Port: out.From.Port}
		directory := strings.HasSuffix(out.Path, "/")
		open := out.Probe == nil && (directory || out.Path == "*")
		group := b.groups[out.From.Node]
		tmpl := strings.TrimSuffix(out.Path, "/")
		// A declared path stays reserved while a missing sibling list delays
		// its producer. Its fan-out variables may already be known.
		declaredFile := !open && out.Probe == nil
		if !group.complete && declaredFile {
			elements := []StepInput{{}}
			if domain != (Ref{}) {
				m, err := b.members(domain, true)
				if err != nil {
					return Plan{}, err
				}
				elements = m.inputs
			}
			for _, element := range elements {
				if _, ready := group.partial[element.Name]; ready {
					continue
				}
				owner := b.origins[domain][element.Name].listKey
				if _, err := b.claimTemplate(tmpl, domain, element.Name, owner, false, templates, declared); err != nil {
					return Plan{}, err
				}
			}
		}
		var pairs [][2]string
		for _, s := range group.steps {
			key := s.Key
			if out.Probe != nil {
				key = b.probeSteps[probeElement{out.Probe.Node, s.Element}].Key
				pairs = append(pairs, [2]string{key, s.Key})
			}
			owner := b.origins[domain][s.Element].listKey
			prefix := ""
			if directory {
				owner = key
			}
			if directory || declaredFile {
				name, err := b.claimTemplate(tmpl, domain, s.Element, owner, directory, templates, declared)
				if err != nil {
					return Plan{}, err
				}
				if name == "" {
					continue
				}
				if !directory {
					plan.Outputs = append(plan.Outputs, PlannedOutput{name, s.Key, out.From.Port, false})
					continue
				}
				prefix = name + "/"
			}
			_, known := b.lists[key]
			if open && !known {
				plan.Outputs = append(plan.Outputs, PlannedOutput{prefix + "*", s.Key, out.From.Port, true})
				continue
			}
			if open && !slices.Contains(b.SetPorts[s.NodeID], out.From.Port) {
				list := b.lists[key]
				if b.validList(key, list, false) && slices.Contains(list, out.From.Port) {
					name := prefix + out.From.Port
					names[key] = append(names[key], outputEntry{name, false})
					plan.Outputs = append(plan.Outputs, PlannedOutput{name, s.Key, out.From.Port, false})
				}
				continue
			}
			m, err := b.members(out.From, !open)
			if err != nil {
				return Plan{}, err
			}
			for _, in := range m.byProducer[s.Key] {
				o := b.origins[out.From][in.Name]
				name := prefix + o.name
				names[o.listKey] = append(names[o.listKey], outputEntry{name, false})
				plan.Outputs = append(plan.Outputs, PlannedOutput{name, s.Key, in.Output, false})
			}
		}
		if out.Probe != nil {
			contract.Probe = hashJSON(struct {
				Port string
				Keys [][2]string
			}{out.Probe.Port, pairs})
		}
		contracts = append(contracts, contract)
	}
	if len(templates)+len(names) > 0 {
		b.checkPaths(declared, templates, names)
	}
	finishPlan(&plan, contracts)
	return plan, nil
}

// claimTemplate records visible and deferred declared paths alike. Invalid
// substitutions from a discovered name are attributed to that name's list.
func (b *planning) claimTemplate(tmpl string, domain Ref, element, owner string, directory bool, templates map[string][]outputEntry, declared outputPaths) (string, error) {
	name, err := b.expandPath(tmpl, domain, element)
	if err != nil {
		if owner == "" {
			return "", err
		}
		if _, known := b.lists[owner]; known {
			b.bad[owner] = err.Error()
		}
		return "", nil
	}
	if owner == "" && !directory {
		if err := declared.add(name); err != nil {
			return "", fmt.Errorf("expanded output: %w", err)
		}
	} else {
		templates[owner] = append(templates[owner], outputEntry{name, directory})
	}
	return name, nil
}

func reservePaths(occupied outputPaths, groups ...[]outputEntry) (outputPaths, error) {
	batch := make(outputPaths)
	for _, group := range groups {
		for _, p := range group {
			if err := p.reserve(batch, occupied); err != nil {
				return nil, err
			}
		}
	}
	return batch, nil
}

func (b *planning) checkPaths(declared outputPaths, templates, names map[string][]outputEntry) {
	fixed := make(outputPaths, len(declared))
	for name, file := range declared {
		name = strings.ToLower(name)
		fixed[name] = fixed[name] || file
	}
	// Check each entire list against itself and the fixed paths first. Its
	// valid-looking entries must never displace entries from a healthy list.
	for key, paths := range names {
		if _, err := reservePaths(fixed, templates[key], paths); err != nil {
			b.bad[key] = err.Error()
		}
	}
	// Declared templates (even those depending on discovery) take priority
	// over published names. Resolve ties between lists in stable key order.
	for _, groups := range []map[string][]outputEntry{templates, names} {
		for _, key := range sortedKeys(groups) {
			if _, bad := b.bad[key]; bad {
				continue
			}
			batch, err := reservePaths(fixed, groups[key])
			if err != nil {
				if _, known := b.lists[key]; known {
					b.bad[key] = err.Error()
				}
				continue
			}
			maps.Copy(fixed, batch)
		}
	}
}
