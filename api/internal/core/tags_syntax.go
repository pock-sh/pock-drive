package core

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Tag syntax: `name` (a label) or `name:value` (a property). Pure functions,
// no database; storage and rules live elsewhere.

const (
	maxTagSegments = 8
	maxTagSegment  = 40
	maxTagName     = 120
	maxTagValue    = 200
)

var (
	tagSegmentRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	tagNumberRe  = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

type TagRef struct{ Name, Value string } // Value "" = label

// parseTagName lower-cases and validates a dotted name.
func parseTagName(s string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	if name == "" {
		return "", errf(ErrInvalid, "tag name is empty")
	}
	if len(name) > maxTagName {
		return "", errf(ErrInvalid, "tag name is longer than 120 characters")
	}
	segs := strings.Split(name, ".")
	if len(segs) > maxTagSegments {
		return "", errf(ErrInvalid, "tag name has more than 8 segments")
	}
	for _, seg := range segs {
		if len(seg) > maxTagSegment {
			return "", errf(ErrInvalid, "tag name segment is longer than 40 characters")
		}
		if !tagSegmentRe.MatchString(seg) {
			return "", errf(ErrInvalid, "tag name segments use a-z, 0-9, _ and - and start with a letter or digit")
		}
	}
	return name, nil
}

// parseTagValue trims and validates a value; it is kept as typed.
func parseTagValue(s string) (string, error) {
	v := strings.TrimSpace(s)
	if v == "" {
		return "", errf(ErrInvalid, "tag value is empty")
	}
	if len([]rune(v)) > maxTagValue {
		return "", errf(ErrInvalid, "tag value is longer than 200 characters")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", errf(ErrInvalid, "tag value has a control character")
		}
	}
	return v, nil
}

// ParseTag normalises `name` or `name:value`. Only the first colon splits, so
// values may hold colons, dots and spaces.
func ParseTag(s string) (TagRef, error) {
	namePart, valPart, hasVal := strings.Cut(s, ":")
	name, err := parseTagName(namePart)
	if err != nil {
		return TagRef{}, err
	}
	if !hasVal {
		return TagRef{Name: name}, nil
	}
	v, err := parseTagValue(valPart)
	if err != nil {
		return TagRef{}, err
	}
	return TagRef{Name: name, Value: v}, nil
}

func (t TagRef) String() string {
	if t.Value == "" {
		return t.Name
	}
	return t.Name + ":" + t.Value
}

// Key is the comparison form of the value.
func (t TagRef) Key() string { return strings.ToLower(t.Value) }

// Num is the value as a number when it is a finite decimal, else nil.
func (t TagRef) Num() *float64 { return parseTagNumber(t.Value) }

func parseTagNumber(s string) *float64 {
	if !tagNumberRe.MatchString(s) {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil
	}
	return &f
}

type TagFilter struct {
	Neg   bool
	Name  string
	Op    string // "under" | "eq" | "any" | "gt" | "ge" | "lt" | "le" | "range"
	Value string // eq
	A, B  float64
}

// ParseTagFilter parses one filter string (see the spec's filter table).
func ParseTagFilter(s string) (TagFilter, error) {
	s = strings.TrimSpace(s)
	var f TagFilter
	if strings.HasPrefix(s, "-") {
		f.Neg = true
		s = s[1:]
	}
	namePart, val, hasVal := strings.Cut(s, ":")
	name, err := parseTagName(namePart)
	if err != nil {
		return TagFilter{}, err
	}
	f.Name = name
	if !hasVal {
		f.Op = "under"
		return f, nil
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return TagFilter{}, errf(ErrInvalid, "tag filter value is empty")
	}
	// `=` escapes: the rest is a value matched exactly, whatever it looks
	// like (`=>100`, `=1..2`, `=*`).
	if rest, ok := strings.CutPrefix(val, "="); ok {
		v, err := parseTagValue(rest)
		if err != nil {
			return TagFilter{}, err
		}
		f.Op, f.Value = "eq", v
		return f, nil
	}
	if val == "*" {
		f.Op = "any"
		return f, nil
	}
	num := func(x string) (float64, error) {
		p := parseTagNumber(strings.TrimSpace(x))
		if p == nil {
			return 0, errf(ErrInvalid, "tag filter needs a number: "+val)
		}
		return *p, nil
	}
	for _, c := range []struct{ prefix, op string }{{">=", "ge"}, {"<=", "le"}, {">", "gt"}, {"<", "lt"}} {
		if rest, ok := strings.CutPrefix(val, c.prefix); ok {
			a, err := num(rest)
			if err != nil {
				return TagFilter{}, err
			}
			f.Op, f.A = c.op, a
			return f, nil
		}
	}
	if lo, hi, ok := strings.Cut(val, ".."); ok && tagNumberRe.MatchString(strings.TrimSpace(lo)) {
		a, err := num(lo)
		if err != nil {
			return TagFilter{}, err
		}
		b, err := num(hi)
		if err != nil {
			return TagFilter{}, err
		}
		if a > b {
			return TagFilter{}, errf(ErrInvalid, "tag filter range is backwards: "+val)
		}
		f.Op, f.A, f.B = "range", a, b
		return f, nil
	}
	v, err := parseTagValue(val)
	if err != nil {
		return TagFilter{}, err
	}
	f.Op, f.Value = "eq", v
	return f, nil
}

func fmtTagNum(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

// String is the canonical filter text; ParseTagFilter(f.String()) == f.
func (f TagFilter) String() string {
	out := f.Name
	switch f.Op {
	case "eq":
		if eqNeedsEscape(f.Value) {
			out += ":="
		} else {
			out += ":"
		}
		out += f.Value
	case "any":
		out += ":*"
	case "gt":
		out += ":>" + fmtTagNum(f.A)
	case "ge":
		out += ":>=" + fmtTagNum(f.A)
	case "lt":
		out += ":<" + fmtTagNum(f.A)
	case "le":
		out += ":<=" + fmtTagNum(f.A)
	case "range":
		out += ":" + fmtTagNum(f.A) + ".." + fmtTagNum(f.B)
	}
	if f.Neg {
		return "-" + out
	}
	return out
}

// eqNeedsEscape: written plainly, the value would parse as another filter
// (any, a comparison, a range) or as the escape itself.
func eqNeedsEscape(v string) bool {
	if v == "*" || strings.HasPrefix(v, ">") || strings.HasPrefix(v, "<") || strings.HasPrefix(v, "=") {
		return true
	}
	lo, _, ok := strings.Cut(v, "..")
	return ok && tagNumberRe.MatchString(strings.TrimSpace(lo))
}

// SplitQueryTags pulls `tag:<filter>` and `-tag:<filter>` tokens out of a
// search box string. Tokens are whitespace-separated, so a filter value with
// spaces needs ?tag= instead.
func SplitQueryTags(q string) (rest string, filters []string) {
	var keep []string
	for _, tok := range strings.Fields(q) {
		if v, ok := strings.CutPrefix(tok, "tag:"); ok && v != "" {
			filters = append(filters, v)
		} else if v, ok := strings.CutPrefix(tok, "-tag:"); ok && v != "" {
			filters = append(filters, "-"+v)
		} else {
			keep = append(keep, tok)
		}
	}
	return strings.Join(keep, " "), filters
}
