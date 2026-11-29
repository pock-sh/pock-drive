package transform

import "testing"

func TestSelector(t *testing.T) {
	for _, tt := range []struct {
		pattern, rel string
		match        bool
		depth        int
		exact        bool
		literals     int
	}{
		{"library/*/*", "library/wood/oak", true, 3, true, 1},
		{"library/*/*", "library/wood", false, 3, true, 1},
		{"library/*/*", "library/wood/oak/deep", false, 3, true, 1},
		{"*.png", "A.PNG", false, 1, true, 0},
		{"**", "", false, 0, false, 0},
		{"**", "a/b/c", true, 0, false, 0},
		{"source/**/*.png", "source/a.png", true, 2, false, 1},
		{"source/**/*.png", "source/a/b.png", true, 2, false, 1},
		{"{a,b}/*.png", "b/x.png", true, 2, true, 0},
		{"{a,b}/*.png", "c/x.png", false, 2, true, 0},
		{"source/*.{png,jpg}", "source/a.jpg", true, 2, true, 1},
		{"a/**/b/**", "a/b", true, 2, false, 2},
		{"*", "../x", false, 1, true, 0},
		{"**", "/x", false, 0, false, 0},
	} {
		t.Run(tt.pattern+":"+tt.rel, func(t *testing.T) {
			s, err := ParseSelector(tt.pattern)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.Match(tt.rel); got != tt.match {
				t.Errorf("Match = %v", got)
			}
			if d, e := s.Depth(); d != tt.depth || e != tt.exact {
				t.Errorf("Depth = %d, %v", d, e)
			}
			if got := s.Literals(); got != tt.literals {
				t.Errorf("Literals = %d", got)
			}
		})
	}
}

func TestSelectorRejects(t *testing.T) {
	for _, p := range []string{"", "/a", "../a", "a/../b", "a//b", "a/", "./a", `a\b`, "a/{b,../c}", "a/{b,}", "a/{b", "a/b}", "a/**b", "a/[bc]", "a/?", "a/\x00"} {
		t.Run(p, func(t *testing.T) {
			if _, err := ParseSelector(p); err == nil {
				t.Errorf("accepted %q", p)
			}
		})
	}
	if (Selector{Pattern: "["}).Match("x") {
		t.Fatal("invalid literal selector matched")
	}
}
