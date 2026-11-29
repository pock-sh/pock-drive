package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestMergeChange: two or three entries about the same thing on one page
// become one, by mergeChange's rule. The sequences are what real event runs
// produce: each entry is built from the node's state at the end of the page.
func TestMergeChange(t *testing.T) {
	fid, xid := uuid.New(), uuid.New()
	now := time.Now()
	folder := &Node{ID: fid, Kind: "folder", Name: "Deck"}
	trashedFolder := &Node{ID: fid, Kind: "folder", Name: "Deck", TrashedAt: &now}
	file := &Node{ID: fid, Kind: "file", Name: "plan.pdf"}
	up := func(seq int64, resync string) Change {
		return Change{Seq: seq, Op: "upsert", Node: folder, Resync: resync}
	}
	upFile := func(seq int64) Change { return Change{Seq: seq, Op: "upsert", Node: file} }
	tr := func(seq int64) Change { return Change{Seq: seq, Op: "trashed", Node: trashedFolder} }
	rm := func(seq int64) Change { return Change{Seq: seq, Op: "removed", ID: &fid} }
	rs := func(seq int64) Change { return Change{Seq: seq, Op: "resync", FolderID: &xid} }

	cases := []struct {
		name string
		in   []Change
		want Change
	}{
		// pairs
		{"shared, then renamed (the review's case)", []Change{up(1, "subtree"), up(2, "")}, up(2, "subtree")},
		{"renamed, then shared", []Change{up(1, ""), up(2, "subtree")}, up(2, "subtree")},
		{"moved out, then moved back in from out of view", []Change{up(1, ""), up(2, "subtree")}, up(2, "subtree")},
		{"trashed, then restored", []Change{up(1, ""), up(2, "subtree")}, up(2, "subtree")},
		{"restored, then trashed again", []Change{tr(1), tr(2)}, tr(2)},
		{"shared, then trashed: nothing to list", []Change{up(1, "subtree"), tr(2)}, tr(2)},
		{"trashed (as seen then), then restored", []Change{tr(1), up(2, "subtree")}, up(2, "subtree")},
		{"removed, then back under the same id", []Change{rm(1), up(2, "")}, up(2, "")},
		{"readable now beats removed", []Change{up(1, "subtree"), rm(2)}, up(2, "subtree")},
		{"trashed now beats removed", []Change{tr(1), rm(2)}, tr(2)},
		{"removed twice", []Change{rm(1), rm(2)}, rm(2)},
		{"a folder re-listed twice", []Change{rs(1), rs(2)}, rs(2)},
		{"a file never carries resync", []Change{{Seq: 1, Op: "upsert", Node: file, Resync: "subtree"}, upFile(2)}, upFile(2)},
		// triples
		{"shared, renamed, renamed", []Change{up(1, "subtree"), up(2, ""), up(3, "")}, up(3, "subtree")},
		{"renamed, trashed, restored", []Change{up(1, ""), up(2, ""), up(3, "subtree")}, up(3, "subtree")},
		{"shared, trashed, restored", []Change{up(1, "subtree"), up(2, ""), up(3, "subtree")}, up(3, "subtree")},
		{"shared, removed, back", []Change{up(1, "subtree"), rm(2), up(3, "")}, up(3, "subtree")},
		{"removed, back, removed (readable now)", []Change{rm(1), up(2, ""), rm(3)}, up(3, "")},
		{"shared, renamed, trashed", []Change{up(1, "subtree"), up(2, ""), tr(3)}, tr(3)},
		{"moved out, moved in, renamed", []Change{up(1, ""), up(2, "subtree"), up(3, "")}, up(3, "subtree")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.in[0]
			for _, n := range c.in[1:] {
				got = mergeChange(got, n)
			}
			if !sameChange(got, c.want) {
				t.Fatalf("got %s, want %s", showChange(got), showChange(c.want))
			}
			// The page's set does the same, with one entry for the node.
			var set changeSet
			for _, n := range c.in {
				set.put(n)
			}
			if l := set.list(); len(l) != 1 || !sameChange(l[0], c.want) {
				t.Fatalf("set: %v", l)
			}
		})
	}

	// Entries about different things stay apart, in seq order: a folder's
	// own entry and a re-list of it are two things.
	var set changeSet
	set.put(Change{Seq: 3, Op: "resync", FolderID: &fid})
	set.put(up(1, "subtree"))
	set.put(up(4, ""))
	set.put(rs(2))
	l := set.list()
	if len(l) != 3 || l[0].Seq != 2 || l[1].Seq != 3 || l[2].Seq != 4 || l[2].Resync != "subtree" {
		t.Fatalf("mixed set: %v", l)
	}
}

func sameChange(a, b Change) bool {
	return showChange(a) == showChange(b)
}

func showChange(c Change) string {
	s := fmt.Sprintf("{seq %d %s resync=%q", c.Seq, c.Op, c.Resync)
	if c.Node != nil {
		s += fmt.Sprintf(" node %s/%s trashed=%v", c.Node.ID, c.Node.Kind, c.Node.TrashedAt != nil)
	}
	if c.ID != nil {
		s += " id " + c.ID.String()
	}
	if c.FolderID != nil {
		s += " folder " + c.FolderID.String()
	}
	return s + "}"
}
