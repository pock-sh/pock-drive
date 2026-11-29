package transform

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

type Selector struct{ Pattern string }

// ParseSelector accepts *, whole-segment **, and non-nested, segment-local
// {a,b} alternatives. Other glob syntax is deliberately rejected.
func ParseSelector(p string) (Selector, error) {
	if _, err := selectorSegments(p, false); err != nil {
		return Selector{}, err
	}
	return Selector{Pattern: p}, nil
}

func safeRelative(p string) bool {
	if p == "" {
		return false
	}
	if strings.ContainsAny(p, "\\") || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return true
}

func selectorSegments(p string, ignoreCase bool) ([]*regexp.Regexp, error) {
	if !safeRelative(p) {
		return nil, fmt.Errorf("selector must be a safe relative path")
	}
	var segments []*regexp.Regexp
	for _, segment := range strings.Split(p, "/") {
		if segment == "**" {
			segments = append(segments, nil)
			continue
		}
		if strings.Contains(segment, "**") || strings.ContainsAny(segment, "?[]") {
			return nil, fmt.Errorf("unsupported selector segment %q", segment)
		}
		var b strings.Builder
		b.WriteString("^(?:")
		inBrace, alternatives, start := false, 0, 0
		for i, c := range segment {
			switch c {
			case '*':
				b.WriteString("[^/]*")
			case '{':
				if inBrace {
					return nil, fmt.Errorf("nested selector alternatives")
				}
				inBrace, alternatives, start = true, 0, i+1
				b.WriteString("(?:")
			case ',', '}':
				if !inBrace {
					if c == '}' {
						return nil, fmt.Errorf("unmatched selector brace")
					}
					b.WriteRune(c)
					continue
				}
				part := segment[start:i]
				if part == "" || part == "." || part == ".." {
					return nil, fmt.Errorf("invalid selector alternative")
				}
				if c == ',' {
					alternatives++
					start = i + 1
					b.WriteByte('|')
				} else {
					if alternatives == 0 {
						return nil, fmt.Errorf("selector alternatives need a comma")
					}
					inBrace = false
					b.WriteByte(')')
				}
			default:
				// Explicit folds give Go and the archive query identical
				// Unicode matching, independent of database collation.
				if next := unicode.SimpleFold(c); ignoreCase && next != c {
					b.WriteByte('[')
					b.WriteRune(c)
					for r := next; r != c; r = unicode.SimpleFold(r) {
						b.WriteRune(r)
					}
					b.WriteByte(']')
				} else {
					b.WriteString(regexp.QuoteMeta(string(c)))
				}
			}
		}
		if inBrace {
			return nil, fmt.Errorf("unmatched selector brace")
		}
		b.WriteString(")$")
		re, err := regexp.Compile(b.String())
		if err != nil {
			return nil, err
		}
		segments = append(segments, re)
	}
	return segments, nil
}

// PathRegex compiles a glob for a set-based query over relative paths.
// The SQL caller appends a slash so ** can consume zero or more whole segments.
func PathRegex(pattern string, ignoreCase bool) (string, error) {
	segments, err := selectorSegments(pattern, ignoreCase)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteByte('^')
	for _, segment := range segments {
		if segment == nil {
			b.WriteString("(?:[^/]+/)*")
		} else {
			s := segment.String()
			b.WriteString(s[1 : len(s)-1]) // drop the individual segment anchors
			b.WriteByte('/')
		}
	}
	b.WriteByte('$')
	return b.String(), nil
}

// Match is case-sensitive and selects only descendants of the anchor folder.
func (s Selector) Match(rel string) bool {
	segments, err := selectorSegments(s.Pattern, false)
	return err == nil && matchSegments(segments, rel)
}

// Matcher compiles the selector once, for matching many paths.
func (s Selector) Matcher() (func(rel string) bool, error) {
	segments, err := selectorSegments(s.Pattern, false)
	if err != nil {
		return nil, err
	}
	return func(rel string) bool { return matchSegments(segments, rel) }, nil
}

func matchSegments(segments []*regexp.Regexp, rel string) bool {
	if !safeRelative(rel) {
		return false
	}
	parts := strings.Split(rel, "/")
	// Dynamic programming avoids exponential backtracking for repeated **.
	matched := make([]bool, len(parts)+1)
	matched[0] = true
	for _, segment := range segments {
		next := make([]bool, len(matched))
		for j := range matched {
			if segment == nil {
				next[j] = matched[j] || (j > 0 && next[j-1])
			} else if j > 0 {
				next[j] = matched[j-1] && segment.MatchString(parts[j-1])
			}
		}
		matched = next
	}
	return matched[len(parts)]
}

// Depth counts required segments; ** contributes zero and makes depth inexact.
func (s Selector) Depth() (min int, exact bool) {
	exact = true
	for _, part := range strings.Split(s.Pattern, "/") {
		if part == "**" {
			exact = false
		} else {
			min++
		}
	}
	return
}

// Literals counts wholly literal segments, not literal characters.
func (s Selector) Literals() int {
	n := 0
	for _, part := range strings.Split(s.Pattern, "/") {
		if part != "" && !strings.ContainsAny(part, "*{") {
			n++
		}
	}
	return n
}
