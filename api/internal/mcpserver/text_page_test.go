package mcpserver

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// read_text pages by bytes; a page must never end or start inside a
// character, or the JSON carries U+FFFD in place of it.
func TestTextPageKeepsCharactersWhole(t *testing.T) {
	text := strings.Repeat("a", 9) + "é€😀" + strings.Repeat("b", 7)
	var got strings.Builder
	for _, size := range []int{1, 2, 3, 4, 10, 11, 12, 13, 100} {
		got.Reset()
		for off, n := 0, 0; off < len(text); n++ {
			start, end := textPage(text, off, size)
			if end <= start || n > len(text) {
				t.Fatalf("size %d: no progress at %d", size, off)
			}
			if p := text[start:end]; !utf8.ValidString(p) {
				t.Fatalf("size %d: page %q at %d splits a character", size, p, off)
			}
			got.WriteString(text[start:end])
			off = end
		}
		if got.String() != text {
			t.Fatalf("size %d: pages join to %q", size, got.String())
		}
	}
	// An offset inside a character (an old next_offset) starts at its next one.
	if start, _ := textPage(text, 10, 100); start != 11 {
		t.Fatalf("offset inside é: start %d", start)
	}
}
