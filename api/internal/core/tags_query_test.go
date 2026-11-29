package core

import (
	"strings"
	"testing"
)

// A crafted cursor can't push an offset below zero (the browse path pages by
// it, and a negative OFFSET is an SQL error).
func TestDecodeOffsetNeverNegative(t *testing.T) {
	for _, c := range []string{*encodeOffset(-5), *encodeOffset(-1), "", "!!", *encodeOffset(0)} {
		if got := decodeOffset(c); got != 0 {
			t.Fatalf("decodeOffset(%q) = %d", c, got)
		}
	}
	if got := decodeOffset(*encodeOffset(40)); got != 40 {
		t.Fatalf("round trip: %d", got)
	}
}

func TestTagFilterGroup(t *testing.T) {
	for in, want := range map[string]string{
		"model.category.furniture": "model.category", // sibling labels OR
		"model":                    "model",          // top-level label: its own
		"model.constructor:vitra":  "model.constructor",
		"model.width:>100":         "model.width",
		"-model.category.chair":    "model.category",
	} {
		f, err := ParseTagFilter(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := TagFilterGroup(f); got != want {
			t.Errorf("%s: group %q, want %q", in, got, want)
		}
	}
}

func TestTagConds(t *testing.T) {
	fs, err := parseTagFilters([]string{"cat.chair", "cat.table", "maker:vitra", "-a_b"})
	if err != nil {
		t.Fatal(err)
	}
	var b sqlArgs
	conds := tagConds(&b, fs)
	// One NOT for the negative, one EXISTS per positive group.
	if len(conds) != 3 || !strings.HasPrefix(conds[0], "NOT EXISTS") {
		t.Fatalf("conds: %d %v", len(conds), conds)
	}
	if !strings.Contains(conds[1], ") OR (") || strings.Contains(conds[2], ") OR (") {
		t.Fatalf("grouping: %v", conds[1:])
	}
	// A name is matched literally under LIKE.
	found := false
	for _, a := range b {
		if a == `a\_b.%` {
			found = true
		}
	}
	if !found {
		t.Fatalf("escaped prefix missing: %v", b)
	}
}
