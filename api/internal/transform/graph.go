// Package transform models and plans transforms without storage or execution.
package transform

import (
	"encoding/json"
	"fmt"
	"sort"
)

type Kind string

// Port, Operation and Provider tags are the provider manifest format
// (transform_providers.manifest) and the management API's shape.
type Port struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	Set  bool   `json:"set,omitempty"`
}

type Operation struct {
	ID             string          `json:"id"`
	Inputs         []Port          `json:"inputs"`
	Outputs        []Port          `json:"outputs"`
	Settings       json.RawMessage `json:"settings,omitempty"`
	Class          string          `json:"class"`
	TimeoutSeconds int             `json:"timeout_seconds,omitempty"`
	MemoryMB       int             `json:"memory_mb,omitempty"`
	Deterministic  bool            `json:"deterministic"`
}

type Provider struct {
	Available  bool        `json:"available"`
	ID         string      `json:"id"`
	Digest     string      `json:"digest"`
	Operations []Operation `json:"operations"`
}

type Registry map[string]Provider

func (r Registry) Operation(id string) (Provider, Operation, bool) {
	var provider Provider
	var operation Operation
	found := false
	for _, p := range r {
		for _, op := range p.Operations {
			if op.ID == id {
				if found {
					return Provider{}, Operation{}, false
				}
				provider, operation, found = p, op, true
			}
		}
	}
	return provider, operation, found
}

// Problems reports repeated declarations in stable provider and manifest order.
func (r Registry) Problems() []Problem {
	var problems []Problem
	first := make(map[string]string)
	for _, name := range sortedKeys(r) {
		for i, op := range r[name].Operations {
			if previous, exists := first[op.ID]; exists {
				problems = append(problems, Problem{
					Path:    fmt.Sprintf("registry.%s.operations[%d].id", name, i),
					Message: fmt.Sprintf("duplicate operation id %q (first declared by %q)", op.ID, previous),
				})
			} else {
				first[op.ID] = name
			}
		}
	}
	return problems
}

type Graph struct {
	Inputs  map[string]InputSpec `json:"inputs"`
	Nodes   []Node               `json:"nodes"`
	Outputs []OutputSpec         `json:"outputs"`
}

type InputSpec struct {
	Match string `json:"match"`
	Min   int    `json:"min"`
	Max   *int   `json:"max,omitempty"`
	Kind  Kind   `json:"kind,omitempty"`
}

// Each names a source input set or an upstream set port ("node.port"). Downstream scalar
// ports inherit that input's fan-out; a set port can collect all its elements.
// Different fan-out inputs cannot be combined through scalar ports.
type Node struct {
	ID       string          `json:"id"`
	Op       string          `json:"op"`
	Settings json.RawMessage `json:"settings,omitempty"`
	In       map[string]Ref  `json:"in"`
	Each     string          `json:"each,omitempty"`
}

type Ref struct {
	Input string `json:"input,omitempty"`
	Node  string `json:"node,omitempty"`
	Port  string `json:"port,omitempty"`
}

type OutputSpec struct {
	Path  string `json:"path"`
	From  Ref    `json:"from"`
	Probe *Ref   `json:"probe,omitempty"`
}

type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Class returns inline for an empty graph. Validate must succeed before use.
func Class(g Graph, r Registry) string {
	class := "inline"
	rank := map[string]int{"inline": 0, "job": 1, "dedicated": 2}
	for _, n := range g.Nodes {
		_, op, _ := r.Operation(n.Op)
		if rank[op.Class] > rank[class] {
			class = op.Class
		}
	}
	return class
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isSet(s InputSpec) bool { return s.Max == nil || *s.Max > 1 }
