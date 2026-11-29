package core

import "testing"

func TestSelectorsOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"materials/*", "materials/*", true},
		{"materials/*", "*/oak", true},
		{"materials/*", "furniture/*", false},
		{"materials/*", "materials/*/*", false},
		{"library/{a,b}/*", "library/b/*", true},
		{"library/{a,b}/*", "library/c/*", false},
		{"x/*.usd", "x/*.glb", false},
		{"x/a*", "x/*b", true},
		{"x/a*", "x/b*", false},
		{"**", "a/b/c", true},
	} {
		if got := selectorsOverlap(c.a, c.b); got != c.want {
			t.Errorf("selectorsOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
