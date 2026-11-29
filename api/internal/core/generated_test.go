package core

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/transform"
)

// Ranks count only real rows before a generated entry. Entries can share a
// rank at the front, middle or end, including across an offset boundary.
func TestGeneratedPageWindow(t *testing.T) {
	real := []*Node{{Name: "b"}, {Name: "e"}, {Name: "g"}}
	generated := []Node{{Name: "a"}, {Name: "c"}, {Name: "d"}, {Name: "f"}, {Name: "h"}}
	ranks := []int{0, 1, 1, 2, 3}
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	for offset := range len(want) + 2 {
		for limit := 1; limit <= len(want); limit++ {
			window := generatedWindow(generated, ranks, offset, limit)
			start := min(window.realOffset, len(real))
			items := window.merge(real[start:min(start+window.realLimit, len(real))])
			var names []string
			for _, n := range items {
				names = append(names, n.Name)
			}
			if !slices.Equal(names, want[min(offset, len(want)):min(offset+limit, len(want))]) {
				t.Fatalf("offset %d limit %d: got %v", offset, limit, names)
			}
		}
	}
}

func TestGeneratedOutputProjection(t *testing.T) {
	s := &Service{}
	item := Node{ID: newID()}
	b := resolvedBinding{Binding: Binding{ID: newID(), FolderName: "preview"}}
	files := map[string][]transform.File{"src": {{Rel: "x", VersionID: "v1", Size: 7}, {Rel: "y", VersionID: "v2", Size: 11}}}
	plan := transform.Plan{
		Steps: []transform.PlannedStep{
			{Key: "first", Inputs: []transform.StepInput{{Rel: "x", VersionID: "v1"}}},
			{Key: "last", Inputs: []transform.StepInput{{StepKey: "first"}, {Rel: "x", VersionID: "v1"}}},
			{Key: "open", Inputs: []transform.StepInput{{Rel: "y", VersionID: "v2"}}},
		},
		Outputs: []transform.PlannedOutput{{Path: "dir/copy.txt", StepKey: "last", Output: "out"}, {Path: "*", StepKey: "open", Open: true}},
	}
	results := map[string]stepListing{"first": {state: "failed"}, "last": {state: "not_built"}, "open": {state: "not_built"}}
	project := func(last map[string]int64) map[string]Node {
		nodes := s.projectOutputs(item, b, plan, files, results, sizeHints{last: last}, false)
		byPath := map[string]Node{}
		for _, n := range nodes {
			byPath[n.Generated.Path] = n
		}
		return byPath
	}
	entries := project(nil)
	copy := entries["preview/dir/copy.txt"]
	dir := entries["preview/dir"]
	rootID := generatedID(item.ID, b.ID, "preview")
	if len(entries) != 2 || dir.Kind != "folder" || dir.ParentID == nil || *dir.ParentID != rootID ||
		copy.ID.Version() != 5 || *copy.ParentID != dir.ID || copy.Can != (Can{Read: true}) ||
		copy.Size != 7 || copy.Generated.ResultKey != "last" || copy.Generated.State != "failed" {
		t.Fatalf("declared tree: %+v", entries)
	}
	if open, exists := project(nil)["preview/extra.txt"]; exists {
		t.Fatalf("unbuilt open output: %+v", open)
	}
	results["open"] = stepListing{objects: map[string]cachedOutput{"extra.txt": {Name: "extra.txt", Size: 22, Mime: "text/plain"}, "../escape": {Name: "../escape"}}}
	results["first"] = stepListing{objects: map[string]cachedOutput{"out": {Name: "out"}}} // the retried step completed
	results["last"] = stepListing{objects: map[string]cachedOutput{"out": {Name: "out", Size: 17, Mime: "text/plain"}}}
	entries = project(nil)
	if len(entries) != 3 || entries["preview/extra.txt"].ID != generatedID(item.ID, b.ID, "preview/extra.txt") || entries["preview/extra.txt"].Generated.ResultKey != fmt.Sprintf("%x", sha256.Sum256([]byte("open\x00extra.txt"))) ||
		entries["preview/dir/copy.txt"].Size != 17 || !entries["preview/dir/copy.txt"].Generated.SizeExact {
		t.Fatalf("built tree: %+v", entries)
	}
	results["last"] = stepListing{state: "building"}
	stale := project(map[string]int64{"preview/dir/copy.txt": 17})["preview/dir/copy.txt"]
	if stale.Size != 17 || stale.Generated.SizeExact || stale.Generated.Built || stale.Generated.State != "building" {
		t.Fatalf("stale size: %+v", stale)
	}
}

// An unbuilt size comes from its own last build, then built siblings of the
// same item and extension, then the binding's median, then its inputs.
func TestGeneratedSizeHints(t *testing.T) {
	s := &Service{}
	item := Node{ID: newID()}
	b := resolvedBinding{Binding: Binding{ID: newID(), FolderName: "preview"}, TransformName: "Texture previews"}
	files := map[string][]transform.File{"src": {{Rel: "a", VersionID: "v1", Size: 9000}, {Rel: "b", VersionID: "v2", Size: 9000},
		{Rel: "c", VersionID: "v3", Size: 9000}, {Rel: "d", VersionID: "v4", Size: 9000}}}
	plan := transform.Plan{}
	for _, name := range []string{"a", "b", "c", "d"} {
		plan.Steps = append(plan.Steps, transform.PlannedStep{Key: name, Inputs: []transform.StepInput{{Rel: name, VersionID: "v"}}})
		plan.Outputs = append(plan.Outputs, transform.PlannedOutput{Path: name + ".jpg", StepKey: name, Output: "out"})
	}
	plan.Outputs[3].Path = "d.glb"
	project := func(results map[string]stepListing, hints sizeHints) map[string]Node {
		byPath := map[string]Node{}
		for _, n := range s.projectOutputs(item, b, plan, files, results, hints, false) {
			byPath[n.Generated.Path] = n
		}
		return byPath
	}
	got := project(nil, sizeHints{binding: map[string]int64{".jpg": 70}})
	if got["preview/a.jpg"].Size != 70 || got["preview/d.glb"].Size != 9000 || got["preview/a.jpg"].Generated.BindingName != "Texture previews" {
		t.Fatalf("binding median: %+v", got)
	}
	built := map[string]stepListing{"a": {objects: map[string]cachedOutput{"out": {Size: 10}}}}
	got = project(built, sizeHints{last: map[string]int64{"preview/c.jpg": 500, "preview/x.jpg": 30}, binding: map[string]int64{".jpg": 70}})
	if got["preview/a.jpg"].Size != 10 || !got["preview/a.jpg"].Generated.SizeExact || got["preview/b.jpg"].Size != 30 ||
		got["preview/b.jpg"].Generated.SizeExact || got["preview/c.jpg"].Size != 500 || got["preview/d.glb"].Size != 9000 {
		t.Fatalf("item siblings: %+v", got)
	}
}
