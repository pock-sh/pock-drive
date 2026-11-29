package core

import "testing"

// Video shot stills ("frame-S") and posters are fetchable derivatives; odd
// spellings of a frame kind are not, so a key can't be smuggled through.
func TestDerivativeKinds(t *testing.T) {
	for kind, want := range map[string]bool{
		"thumbnail": true, "preview": true, "poster": true, "metadata": true, "model": true,
		"page-1": true, "frame-0": true, "frame-125": true,
		"frame-": false, "frame--1": false, "frame-007": false, "frame-1.5": false, "frame-x": false,
		"frames": false, "original": false,
	} {
		if got := derivativeKind(kind); got != want {
			t.Errorf("derivativeKind(%q) = %v, want %v", kind, got, want)
		}
	}
	if s, ok := frameSecond("frame-42"); !ok || s != 42 {
		t.Errorf("frameSecond(frame-42) = %d, %v", s, ok)
	}
}
