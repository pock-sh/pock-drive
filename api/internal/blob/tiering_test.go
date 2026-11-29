package blob

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestParseRestore(t *testing.T) {
	r, e := parseRestore(`ongoing-request="true"`)
	if !r || e != nil {
		t.Fatalf("ongoing: %v %v", r, e)
	}
	r, e = parseRestore(`ongoing-request="false", expiry-date="Fri, 21 Dec 2012 00:00:00 GMT"`)
	want := time.Date(2012, 12, 21, 0, 0, 0, 0, time.UTC)
	if r || e == nil || !e.Equal(want) {
		t.Fatalf("done: %v %v", r, e)
	}
	for _, h := range []string{"", "garbage", `ongoing-request="false"`, `ongoing-request="false", expiry-date="nope"`} {
		if r, e := parseRestore(h); r || e != nil {
			t.Fatalf("%q: %v %v", h, r, e)
		}
	}
}

func TestCopyRanges(t *testing.T) {
	cases := []struct {
		size, part int64
		want       []string
	}{
		{10, 4, []string{"bytes=0-3", "bytes=4-7", "bytes=8-9"}},
		{8, 4, []string{"bytes=0-3", "bytes=4-7"}},
		{1, 4, []string{"bytes=0-0"}},
	}
	for _, c := range cases {
		if got := copyRanges(c.size, c.part); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%d/%d: %v", c.size, c.part, got)
		}
	}
}

func TestClassFor(t *testing.T) {
	if ClassFor("archive") != ClassArchive || ClassFor("deep") != ClassDeep || ClassFor("") != "" {
		t.Fatal("ClassFor")
	}
	if ClassArchive != "GLACIER_IR" || ClassDeep != "DEEP_ARCHIVE" || ClassStandard != "STANDARD" {
		t.Fatal("constants")
	}
}

func TestEmulated(t *testing.T) {
	ctx := context.Background()
	e := Emulated{TransitionAfter: time.Hour, RestoreAfter: time.Minute}
	st, _ := e.State(ctx, "k", Mark{Tier: "deep", SetAt: time.Now()})
	if st.Class != ClassStandard {
		t.Fatalf("fresh: %v", st)
	}
	st, _ = e.State(ctx, "k", Mark{Tier: "deep", SetAt: time.Now().Add(-2 * time.Hour)})
	if st.Class != ClassDeep || st.Restoring || st.RestoreExpires != nil {
		t.Fatalf("old: %v", st)
	}
	now := time.Now()
	st, _ = e.State(ctx, "k", Mark{Tier: "deep", SetAt: now.Add(-2 * time.Hour), RestoreRequestedAt: &now, RestoreDays: 7})
	if !st.Restoring || st.RestoreExpires != nil {
		t.Fatalf("restoring: %v", st)
	}
	req := time.Now().Add(-2 * time.Minute)
	st, _ = e.State(ctx, "k", Mark{Tier: "deep", SetAt: req, RestoreRequestedAt: &req, RestoreDays: 7})
	want := req.Add(time.Minute + 7*24*time.Hour)
	if st.Restoring || st.RestoreExpires == nil || !st.RestoreExpires.Equal(want) {
		t.Fatalf("restored: %v", st)
	}
	for _, err := range []error{e.Mark(ctx, "k", "deep"), e.Unmark(ctx, "k"), e.Restore(ctx, "k", 1, "standard"), e.ToStandard(ctx, "k")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	var _ Tiering = Emulated{}
	var _ Tiering = (*S3Store)(nil).Tiering()
}

func TestCopySource(t *testing.T) {
	if got := copySource("b", "a b+c/d"); got != "b/a%20b%2Bc/d" {
		t.Fatal(got)
	}
}

func TestNeedsCopy(t *testing.T) {
	if needsCopy("") || needsCopy(ClassStandard) || !needsCopy(ClassArchive) || !needsCopy(ClassDeep) {
		t.Fatal("needsCopy")
	}
}
