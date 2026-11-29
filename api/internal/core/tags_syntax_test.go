package core

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseTag(t *testing.T) {
	ok := []struct {
		in, name, value, key string
		num                  *float64
	}{
		{" Model.Category.Chair ", "model.category.chair", "", "", nil},
		{"model.constructor:Vitra", "model.constructor", "Vitra", "vitra", nil},
		{"ref:a:b", "ref", "a:b", "a:b", nil},
		{"model.size:1.5", "model.size", "1.5", "1.5", fptr(1.5)},
		{"maker:Herman Miller", "maker", "Herman Miller", "herman miller", nil},
		{"x:NaN", "x", "NaN", "nan", nil},
		{"x:inf", "x", "inf", "inf", nil},
		{"x:-3", "x", "-3", "-3", fptr(-3)},
		{"x:1e5", "x", "1e5", "1e5", nil},
	}
	for _, c := range ok {
		got, err := ParseTag(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got.Name != c.name || got.Value != c.value || got.Key() != c.key {
			t.Errorf("%q: got %+v key %q", c.in, got, got.Key())
		}
		n := got.Num()
		if (n == nil) != (c.num == nil) || (n != nil && *n != *c.num) {
			t.Errorf("%q: num %v want %v", c.in, n, c.num)
		}
		if again, err := ParseTag(got.String()); err != nil || again != got {
			t.Errorf("%q: String round trip %q", c.in, got.String())
		}
	}
	bad := []string{"", ".a", "a..b", "a.-b", "A B", "a.b.c.d.e.f.g.h.i",
		strings.Repeat("a", 41), strings.Repeat("a.", 59) + "aaaa", "a:", "a:   ",
		"a:" + strings.Repeat("v", 201), "a:x\ny"}
	for _, in := range bad {
		if _, err := ParseTag(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: want ErrInvalid, got %v", in, err)
		}
	}
}

func TestParseTagFilter(t *testing.T) {
	ok := []struct {
		in string
		f  TagFilter
	}{
		{"model.category.furniture", TagFilter{Name: "model.category.furniture", Op: "under"}},
		{"model.constructor:vitra", TagFilter{Name: "model.constructor", Op: "eq", Value: "vitra"}},
		{"model.constructor:*", TagFilter{Name: "model.constructor", Op: "any"}},
		{"model.width:>100", TagFilter{Name: "model.width", Op: "gt", A: 100}},
		{"model.width:>=100", TagFilter{Name: "model.width", Op: "ge", A: 100}},
		{"model.width:<2.5", TagFilter{Name: "model.width", Op: "lt", A: 2.5}},
		{"model.width:<=-1", TagFilter{Name: "model.width", Op: "le", A: -1}},
		{"model.width:50..120", TagFilter{Name: "model.width", Op: "range", A: 50, B: 120}},
		{"model.width:1.5..2.5", TagFilter{Name: "model.width", Op: "range", A: 1.5, B: 2.5}},
		{"-status:draft", TagFilter{Neg: true, Name: "status", Op: "eq", Value: "draft"}},
		{"-model.category", TagFilter{Neg: true, Name: "model.category", Op: "under"}},
		{"-w:>5", TagFilter{Neg: true, Name: "w", Op: "gt", A: 5}},
		{"-w:5..7", TagFilter{Neg: true, Name: "w", Op: "range", A: 5, B: 7}},
		{"maker:Herman Miller", TagFilter{Name: "maker", Op: "eq", Value: "Herman Miller"}},
		{"ref:a:b", TagFilter{Name: "ref", Op: "eq", Value: "a:b"}},
		{"model.size:1.5", TagFilter{Name: "model.size", Op: "eq", Value: "1.5"}},
		{"a_b:50%", TagFilter{Name: "a_b", Op: "eq", Value: "50%"}},
		// = matches the rest exactly, whatever it looks like.
		{"model.width:=>100", TagFilter{Name: "model.width", Op: "eq", Value: ">100"}},
		{"x:=1..2", TagFilter{Name: "x", Op: "eq", Value: "1..2"}},
		{"x:==a", TagFilter{Name: "x", Op: "eq", Value: "=a"}},
		{"x:=*", TagFilter{Name: "x", Op: "eq", Value: "*"}},
		{"x:=<5", TagFilter{Name: "x", Op: "eq", Value: "<5"}},
		{"x:=1..y", TagFilter{Name: "x", Op: "eq", Value: "1..y"}},
		{"x:=plain", TagFilter{Name: "x", Op: "eq", Value: "plain"}},
		{"-x:=>5", TagFilter{Neg: true, Name: "x", Op: "eq", Value: ">5"}},
	}
	for _, c := range ok {
		got, err := ParseTagFilter(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got != c.f {
			t.Errorf("%q: got %+v want %+v", c.in, got, c.f)
		}
		if again, err := ParseTagFilter(got.String()); err != nil || again != got {
			t.Errorf("%q: String %q does not round-trip (%+v, %v)", c.in, got.String(), again, err)
		}
	}
	for _, in := range []string{"", "-", "a:>x", "a:>", "a:5..1", "a:", "a:<=", "A B", "a:>1e5", "a:1..x", "x:=", "x:=  "} {
		if _, err := ParseTagFilter(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: want ErrInvalid, got %v", in, err)
		}
	}
}

func TestTagFilterStringEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"x:=plain": "x:plain", "x:=a.b": "x:a.b", "x:=1.5": "x:1.5", "ref:=a:b": "ref:a:b",
		"x:=>5": "x:=>5", "x:=1..2": "x:=1..2", "x:=*": "x:=*", "x:==a": "x:==a",
	} {
		f, err := ParseTagFilter(in)
		if err != nil || f.String() != want {
			t.Errorf("%q: String %q, want %q (%v)", in, f.String(), want, err)
		}
	}
}

func TestSplitQueryTags(t *testing.T) {
	rest, f := SplitQueryTags("oak chair tag:model.category.furniture -tag:status:draft")
	if rest != "oak chair" || !reflect.DeepEqual(f, []string{"model.category.furniture", "-status:draft"}) {
		t.Errorf("got %q %v", rest, f)
	}
	rest, f = SplitQueryTags("  plain   words ")
	if rest != "plain words" || len(f) != 0 {
		t.Errorf("got %q %v", rest, f)
	}
	rest, f = SplitQueryTags("tag: x")
	if rest != "tag: x" || len(f) != 0 {
		t.Errorf("empty tag token kept in rest: %q %v", rest, f)
	}
}

func fptr(f float64) *float64 { return &f }
