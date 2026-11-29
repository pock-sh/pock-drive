package core

// The static "can trigger" graph's loops (external review 2026-11,
// lineage): when approving a version or binding a script would make a
// loop possible (a hook whose writes or events can set off, through other
// hooks, the same hook again), the review and the binding say so, with
// the path. A warning, never a refusal: the graph is drawn from rights
// and declarations, not from what runs do (a hook on folder.created that
// makes folders elsewhere looks like a loop), and at run time every loop
// is stopped exactly the first time a hook comes back (loop_detected), or
// after max_repeats for a reentrant hook, within the chain's limits
// (scripts_lineage.go). A refusal would block designs that never loop.

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/pock-sh/pock-drive/api/internal/scriptapi"
	"github.com/pock-sh/pock-drive/api/internal/scriptdecl"
	"github.com/google/uuid"
)

// CycleWarning is one possible loop: the path, binding by binding, with
// the event between each.
type CycleWarning struct {
	Path []string `json:"path"`
	// AllReentrant: every hook on it is reentrant, so at run time it may
	// go round up to each hook's max_repeats, within the chain's limits;
	// otherwise it stops the first time a hook comes back.
	AllReentrant bool   `json:"all_reentrant"`
	Message      string `json:"message"`
}

// declCauses: the event types a declaration's rights can cause, and how
// (writes: a drive write's event; emits: its own declared events).
func declCauses(d *scriptdecl.Declaration) map[string]string {
	out := map[string]string{}
	granted := map[string]scriptdecl.Right{}
	for _, r := range d.Rights {
		granted[r.Name] = r
	}
	for _, op := range scriptapi.HostOps() {
		r, ok := granted[op.Right]
		if !ok || op.Class != scriptapi.Write {
			continue
		}
		for _, typ := range scriptapi.Causes[op.Name] {
			if typ != "script.*" {
				out[typ] = "writes"
				continue
			}
			if d.Events == nil {
				continue
			}
			for name := range d.Events.Emits {
				if len(r.Only) == 0 || slices.Contains(r.Only, name) {
					out["script."+d.Events.Namespace+"."+name] = "emits"
				}
			}
		}
	}
	return out
}

// cycleNode is a binding (or a version not bound yet) in the loop search.
type cycleNode struct {
	id     uuid.UUID
	anchor *uuid.UUID // nil: anywhere (a version being approved)
	label  string
	decl   *scriptdecl.Declaration
}

// approvedCycleNodes are the bindings of approved, unrevoked scripts.
func (s *Service) approvedCycleNodes(ctx context.Context, q querier, except *uuid.UUID) ([]cycleNode, error) {
	rows, err := q.Query(ctx, `SELECT sb.id, sb.anchor_id, sc.source, sc.path, n.name, v.declaration FROM script_bindings sb JOIN scripts sc ON sc.id = sb.script_id
		JOIN script_versions v ON v.id = sc.approved_version_id JOIN nodes n ON n.id = sb.anchor_id
		WHERE sc.revoked_at IS NULL AND ($1::uuid IS NULL OR sc.id <> $1) LIMIT 1000`, except)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cycleNode
	for rows.Next() {
		var c cycleNode
		var anchor uuid.UUID
		var source, path, name string
		var raw []byte
		if err := rows.Scan(&c.id, &anchor, &source, &path, &name, &raw); err != nil {
			return nil, err
		}
		d, err := scriptdecl.Parse(declJSON(raw))
		if err != nil {
			continue
		}
		c.anchor, c.decl, c.label = &anchor, d, source+"/"+path+" on "+name
		out = append(out, c)
	}
	return out, rows.Err()
}

// overlapping: which anchors are one inside the other (or the same), so
// what one binding's runs write can reach the other's hooks.
func (s *Service) overlapping(ctx context.Context, q querier, nodes []cycleNode) (func(a, b cycleNode) bool, error) {
	var ids []uuid.UUID
	for _, n := range nodes {
		if n.anchor != nil {
			ids = append(ids, *n.anchor)
		}
	}
	rows, err := q.Query(ctx, `SELECT ancestor_id, descendant_id FROM node_paths WHERE ancestor_id = ANY($1) AND descendant_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	in := map[[2]uuid.UUID]bool{}
	for rows.Next() {
		var a, d uuid.UUID
		if err := rows.Scan(&a, &d); err != nil {
			return nil, err
		}
		in[[2]uuid.UUID{a, d}] = true
	}
	return func(a, b cycleNode) bool {
		if a.anchor == nil || b.anchor == nil || *a.anchor == *b.anchor {
			return true
		}
		return in[[2]uuid.UUID{*a.anchor, *b.anchor}] || in[[2]uuid.UUID{*b.anchor, *a.anchor}]
	}, rows.Err()
}

// findCycles: the loops through any of start (indexes into nodes), at most
// five, each at most ChainMaxDepth+1 bindings long.
func findCycles(nodes []cycleNode, start []int, reach func(a, b cycleNode) bool) []CycleWarning {
	type edge struct {
		to  int
		typ string
	}
	adj := make([][]edge, len(nodes))
	for i, x := range nodes {
		causes := declCauses(x.decl)
		types := make([]string, 0, len(causes))
		for t := range causes {
			types = append(types, t)
		}
		sort.Strings(types)
		for j, y := range nodes {
			if !reach(x, y) {
				continue
			}
			for _, t := range types {
				if _, ok := y.decl.On[t]; ok {
					adj[i] = append(adj[i], edge{j, t})
				}
			}
		}
	}
	var out []CycleWarning
	seen := map[string]bool{}
	for _, s0 := range start {
		var path []edge
		var walk func(at int)
		walk = func(at int) {
			if len(out) >= 5 || len(path) > scriptapi.ChainMaxDepth+1 {
				return
			}
			for _, e := range adj[at] {
				if e.to == s0 {
					full := append(append([]edge{}, path...), e)
					labels := []string{nodes[s0].label}
					all := true
					for _, p := range full {
						labels = append(labels, "—"+p.typ+"→", nodes[p.to].label)
						if !nodes[p.to].decl.On[p.typ].Reentrant {
							all = false
						}
					}
					key := fmt.Sprint(labels)
					if seen[key] {
						continue
					}
					seen[key] = true
					msg := "a possible loop; at run time the drive stops it the first time a hook comes back (loop_detected)"
					if all {
						msg = "a possible loop, and every hook on it is reentrant: at run time it may go round up to each hook's max_repeats, within the chain's limits"
					}
					out = append(out, CycleWarning{Path: labels, AllReentrant: all, Message: msg})
					continue
				}
				onPath := false
				for _, p := range path {
					if p.to == e.to {
						onPath = true
					}
				}
				if onPath || slices.Contains(start, e.to) && e.to != s0 {
					continue
				}
				path = append(path, e)
				walk(e.to)
				path = path[:len(path)-1]
			}
		}
		walk(s0)
	}
	return out
}

// versionCycles: the loops approving decl (of script) would make possible,
// anchors aside (where it will be bound is not known yet).
func (s *Service) versionCycles(ctx context.Context, q querier, script uuid.UUID, title string, decl *scriptdecl.Declaration) ([]CycleWarning, error) {
	if decl == nil || len(decl.On) == 0 {
		return nil, nil // nothing can set it off
	}
	nodes, err := s.approvedCycleNodes(ctx, q, &script)
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		nodes[i].anchor = nil // anywhere: this version's bindings are not known
	}
	nodes = append(nodes, cycleNode{id: script, label: "this version (" + title + ")", decl: decl})
	return findCycles(nodes, []int{len(nodes) - 1}, func(a, b cycleNode) bool { return true }), nil
}

// bindingCycles: the loops through a binding, with every approved
// binding where it is bound.
func (s *Service) bindingCycles(ctx context.Context, q querier, binding uuid.UUID) ([]CycleWarning, error) {
	nodes, err := s.approvedCycleNodes(ctx, q, nil)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(nodes, func(n cycleNode) bool { return n.id == binding })
	if at < 0 || len(nodes[at].decl.On) == 0 {
		return nil, nil
	}
	reach, err := s.overlapping(ctx, q, nodes)
	if err != nil {
		return nil, err
	}
	return findCycles(nodes, []int{at}, reach), nil
}
