package transform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Use structured refs internally: a dotted source input name still has its
// stage 1 meaning, even when a node and port have the same combined spelling.
func domainName(ref Ref) string {
	if ref.Node != "" {
		return ref.Node + "." + ref.Port
	}
	return ref.Input
}

func fanDomains(g Graph, r Registry, order []Node, nodes map[string]Node, indexes map[string]int) (map[string]Ref, []Problem) {
	sets := make(map[string]Ref)
	for _, n := range order {
		_, op, _ := r.Operation(n.Op)
		for _, port := range op.Outputs {
			if port.Set {
				ref := Ref{Node: n.ID, Port: port.Name}
				name := domainName(ref)
				if _, exists := sets[name]; exists {
					ref = Ref{}
				}
				sets[name] = ref
			}
		}
	}
	domains := make(map[string]Ref)
	var ps []Problem
	for _, n := range order {
		p := fmt.Sprintf("nodes[%d]", indexes[n.ID])
		var domain Ref
		if n.Each != "" {
			if s, ok := g.Inputs[n.Each]; ok {
				domain = Ref{Input: n.Each}
				if !isSet(s) {
					ps = append(ps, Problem{p + ".each", "each requires an input set"})
				}
			} else {
				domain = sets[n.Each]
				if domain.Node == "" {
					ps = append(ps, Problem{p + ".each", "each requires a known, unambiguous input set or upstream set port"})
				}
			}
		}
		_, op, _ := r.Operation(n.Op)
		for _, port := range op.Inputs {
			ref := n.In[port.Name]
			parent := domains[ref.Node]
			if port.Set || parent == (Ref{}) {
				continue
			}
			// A set reaching a scalar port must itself be the selected set.
			// Its producer's outer domain cannot determine the consumer's.
			source, _ := referencePort(ref, g, nodes, r)
			if source.Set {
				continue
			}
			if domain != (Ref{}) && domain != parent {
				ps = append(ps, Problem{p + ".in." + port.Name, "cannot combine different each input sets"})
			} else {
				domain = parent
			}
		}
		domains[n.ID] = domain
		used := false
		for _, port := range op.Inputs {
			ref := n.In[port.Name]
			used = used || ref == domain || domains[ref.Node] == domain
			source, err := referencePort(ref, g, nodes, r)
			if err == nil && source.Set && !port.Set && ref != domain {
				ps = append(ps, Problem{p + ".in." + port.Name, "input set requires a set port or each"})
			}
		}
		if n.Each != "" && !used {
			ps = append(ps, Problem{p + ".each", "each input must be consumed by the node chain"})
		}
	}
	return domains, ps
}

func validateProbe(ref Ref, g Graph, nodes map[string]Node, r Registry) error {
	port, err := referencePort(ref, g, nodes, r)
	if err != nil {
		return err
	}
	if ref.Node == "" || port.Set || !compatible(port.Kind, "json") {
		return fmt.Errorf("probe requires a scalar JSON list output port")
	}
	n := nodes[ref.Node]
	_, op, _ := r.Operation(n.Op)
	if op.Class != "inline" || !op.Deterministic {
		return fmt.Errorf("probe must be inline and deterministic")
	}
	for _, input := range n.In {
		if input.Node != "" {
			return fmt.Errorf("probe must be runnable from source inputs alone")
		}
	}
	return nil
}

// ProbeSteps returns the steps that can discover output names when listing.
// Two graph nodes sharing a cache key require just one probe run.
func (g Graph) ProbeSteps(plan Plan) []PlannedStep {
	nodes := make(map[string]bool)
	for _, out := range g.Outputs {
		if out.Probe != nil {
			nodes[out.Probe.Node] = true
		}
	}
	seen := make(map[string]bool)
	var probes []PlannedStep
	for _, s := range plan.Steps {
		if nodes[s.NodeID] && !seen[s.Key] {
			probes = append(probes, s)
			seen[s.Key] = true
		}
	}
	return probes
}

type ProbeProblem struct{ StepKey, Message string }

type Need struct {
	StepKey string
	Kind    string // "probe" or "set"
	Step    PlannedStep
}

// Pending returns the currently runnable discoveries missing from the supplied
// snapshot, including any newly reachable producers of nested sets.
func (p Plan) Pending(lists map[string][]string) []Need {
	if p.Expansion == nil {
		return nil
	}
	_, _, needs, _ := p.Expansion.expand(lists)
	return needs
}

// Complete means no further lists are outstanding. Supplied invalid lists
// are terminal for this snapshot and reported separately by ExpandProbed.
func (p Plan) Complete(lists map[string][]string) bool {
	if p.Expansion == nil {
		return true
	}
	_, _, needs, err := p.Expansion.expand(lists)
	return err == nil && len(needs) == 0
}

// DecodeProbeList reads the contents of the probe's scalar JSON output.
// On error the nil slice can be placed under the step key in the snapshot,
// preserving the distinction between an unread, empty and malformed result.
func DecodeProbeList(raw json.RawMessage) ([]string, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("invalid UTF-8 in probe result")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('[') {
		return nil, fmt.Errorf("probe result must be a JSON array")
	}
	names := []string{}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return nil, fmt.Errorf("probe name must be a string")
		}
		if len(names) == maxProbeNames {
			return nil, fmt.Errorf("more than %d names", maxProbeNames)
		}
		names = append(names, name)
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') {
		return nil, fmt.Errorf("incomplete probe list")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data after probe list")
	}
	if err := checkNames(names, false); err != nil {
		return nil, err
	}
	return names, nil
}

const maxProbeNames = 10000

func checkNames(names []string, qualified bool) error {
	if names == nil {
		return fmt.Errorf("malformed probe list")
	}
	if len(names) > maxProbeNames {
		return fmt.Errorf("more than %d names", maxProbeNames)
	}
	paths := make(outputPaths, len(names))
	for _, name := range names {
		relative := name
		if qualified {
			_, relative, _ = strings.Cut(name, "/")
		}
		driveAbsolute := len(relative) >= 3 && relative[1] == ':' && relative[2] == '/' &&
			(relative[0] >= 'A' && relative[0] <= 'Z' || relative[0] >= 'a' && relative[0] <= 'z')
		if !utf8.ValidString(name) || !safeRelative(name) || relative == "" || driveAbsolute || len(relative) > 1024 {
			return fmt.Errorf("invalid member name %q", name)
		}
		for seg := range strings.SplitSeq(relative, "/") {
			if len(seg) > 255 {
				return fmt.Errorf("member path segment exceeds 255 bytes")
			}
		}
		if err := paths.add(strings.ToLower(name)); err != nil {
			return err
		}
	}
	return nil
}

// ProbeDirectories returns the output directories owned by this discovery
// key. The empty path means the binding root. A shared key can have aliases.
func (g Graph) ProbeDirectories(plan Plan, key string) []string {
	if plan.Expansion == nil {
		return nil
	}
	var dirs []string
	for _, s := range plan.Steps {
		if s.Key != key {
			continue
		}
		for _, out := range g.Outputs {
			if out.Probe == nil || out.Probe.Node != s.NodeID {
				continue
			}
			dir := strings.TrimSuffix(out.Path, "/")
			if dir != "" {
				var err error
				dir, err = expandOutput(dir, domainName(plan.Expansion.Domains[s.NodeID]), s.Element)
				if err != nil {
					continue
				}
			}
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
