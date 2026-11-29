package core

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// A write's log names each distinct statement and operation once, with a
// count; past the caps it is refused (at planning, by the callers), and
// names logged from elsewhere are cut to the caps.
func TestDatabaseLogNames(t *testing.T) {
	long := "s" + strings.Repeat("x", 63)
	var names []string
	for range 100 * 100 { // 100 calls of a 100-step operation
		names = append(names, long)
	}
	names = append(names, "bump", long, "bump")
	got := dbLogNames(names)
	if want := []string{long + " ×10001", "bump ×2"}; !slices.Equal(got, want) {
		t.Fatalf("folded: %v", got)
	}
	if err := dbLogCheck(got, dbLogNames([]string{"op", "op"})); err != nil {
		t.Fatal(err)
	}
	if got := dbLogNames(nil); got == nil || len(got) != 0 {
		t.Fatalf("no names: %#v", got)
	}

	// Over the name cap, and over the byte cap.
	many := make([]string, dbLogMaxNames+1)
	for i := range many {
		many[i] = "n" + strings.Repeat("0", 3) + string(rune('a'+i%26)) + strings.Repeat("z", i/26)
	}
	var e *Error
	if err := dbLogCheck(dbLogNames(many), nil); !errors.As(err, &e) || e.Code != ErrInvalid || e.Extra["limit"] != "max_log_names" {
		t.Fatalf("over max_log_names: %v", err)
	}
	wide := []string{}
	for i := range 40 {
		wide = append(wide, "direct:insert:"+strings.Repeat(string(rune('a'+i%26)), 1000)+strings.Repeat("q", i))
	}
	if err := dbLogCheck(dbLogNames(wide), nil); !errors.As(err, &e) || e.Extra["limit"] != "max_log_bytes" ||
		!strings.Contains(e.Msg, "limits.max_log_bytes") {
		t.Fatalf("over max_log_bytes: %v", err)
	}

	// Cut: within both caps, and says how many it left out.
	for _, in := range [][]string{many, wide} {
		out := dbClipNames(in)
		n, b := dbLogBytes(out)
		if n > dbLogMaxNames || b > dbLogMaxBytes || !strings.HasSuffix(out[len(out)-1], " more") {
			t.Fatalf("clipped to %d names, %d bytes, last %q", n, b, out[len(out)-1])
		}
	}
}

// Log text is cut on a character boundary (Postgres refuses text split
// inside a UTF-8 sequence).
func TestDatabaseLogCut(t *testing.T) {
	for _, ch := range []string{"é", "€", "😀"} {
		for pad := range 4 {
			s := strings.Repeat("x", pad) + strings.Repeat(ch, 400)
			for _, n := range []int{dbSQLExcerpt, 300, 1} {
				got := dbCut(s, n)
				if !utf8.ValidString(got) || len(got) > n || len(got) < n-3 {
					t.Fatalf("cut %q×400 (pad %d) at %d: %d bytes, valid %v", ch, pad, n, len(got), utf8.ValidString(got))
				}
			}
		}
	}
	if dbCut("short", 500) != "short" {
		t.Fatal("short text changed")
	}
}

// A page stops at its byte cap (and its row cap), and always holds its
// first row.
func TestDatabaseListPage(t *testing.T) {
	p := dbPage{rows: 1000, bytes: 1000}
	n := 0
	for p.fits(strings.Repeat("x", 98)) { // 100 bytes encoded, plus a separator
		n++
	}
	if n != 9 || !p.full || p.used > 1000 {
		t.Fatalf("byte cap: %d rows, %d bytes, full %v", n, p.used, p.full)
	}
	p = dbPage{rows: 2, bytes: 1 << 20}
	if !p.fits(1) || !p.fits(2) || p.fits(3) || !p.full {
		t.Fatal("row cap")
	}
	p = dbPage{rows: 10, bytes: 10}
	if !p.fits(strings.Repeat("x", 100)) || p.fits("y") {
		t.Fatal("first row, then full")
	}
}
