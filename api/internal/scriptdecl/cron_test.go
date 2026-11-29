package scriptdecl

import (
	"testing"
	"time"
)

// cronVectorExprs are the crontab(5) manual's examples and the usual
// shapes around them: each is checked against a minute-by-minute matcher
// (bruteNext) from two starting points.
var cronVectorExprs = []string{
	"5 0 * * *", "15 14 1 * *", "0 22 * * 1-5", "23 0-23/2 * * *", "5 4 * * sun",
	"0 0,12 1 */2 *", "0 4 8-14 * *", "0 0 1,15 * 3", "30 4 1,15 * 5", "0 */2 * * *",
	"@hourly", "@daily", "@weekly", "@monthly", "@midnight",
	"*/5 * * * *", "*/15 * * * *", "0 9-17 * * mon-fri", "0 8 * * mon", "30 18 * * 0",
	"0 0 * * 7", "0 12 * jan,jul mon", "45 23 * * sat,sun", "0 6 1 * *", "0 6 L * *",
	"0 0 28-31 * *", "10,20,30 * * * *", "0 1-5/2 * * *", "59 23 * * *", "0 0 * * 1-5/2",
	"0 0 1 1-12/3 *", "0 12 15 * mon", "*/7 * * * *", "0 0-23/6 * * *", "1 2 3 4 5",
	"0 9 * * MON", "0 9 * * Tue-Thu", "0 0 2-30/7 * *", "0 0 * feb *", "0 0 29 2 *",
	"0 0 31 * *", "30 3 * * 0,6", "0 0 1 * sun", "*/10 9-17 * * 1-5", "0 0 13 * fri",
	"0 7,19 * * *", "15 */3 * * *", "0 0 * * */2", "0 20 * nov-dec *", "5-55/10 * * * *",
	"0 0 1,10,20 * *", "0 23 * * 5", "0 0 * * 0-6", "0 2 * mar *", "0 12 1-7 * mon",
	"30 12 * * wed", "0 0 15 6 *", "0 6-8 * * sat", "0 0 1 jan *", "0 0 25 dec *",
}

// "0 6 L * *" is not valid (no L): it stays out of the brute-force check.
var cronNotValid = map[string]bool{"0 6 L * *": true}

// bruteNext is the first minute after after (UTC) whose fields match.
func bruteNext(c *Cron, after time.Time, limit time.Duration) time.Time {
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	for end := after.Add(limit); t.Before(end); t = t.Add(time.Minute) {
		y, mo, d := t.Date()
		if has(c.minute, t.Minute()) && has(c.hour, t.Hour()) && has(c.month, int(mo)) && c.dayMatches(y, mo, d) {
			return t
		}
	}
	return time.Time{}
}

func TestCronVectors(t *testing.T) {
	if n := len(cronVectorExprs); n < 60 {
		t.Fatalf("%d vectors: the spec asks for 60", n)
	}
	starts := []time.Time{
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 2, 27, 23, 58, 30, 0, time.UTC),
	}
	for _, expr := range cronVectorExprs {
		c, err := ParseCron(expr)
		if cronNotValid[expr] {
			if err == nil {
				t.Errorf("%q: parsed", expr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", expr, err)
			continue
		}
		for _, s := range starts {
			want := bruteNext(c, s, 70*24*time.Hour)
			got := c.Next(s, time.UTC)
			if want.IsZero() {
				if got.IsZero() || got.Before(s.Add(70*24*time.Hour)) {
					t.Errorf("%q after %s: got %s, nothing within 70 days", expr, s, got)
				}
				continue
			}
			if !got.Equal(want) {
				t.Errorf("%q after %s: got %s, want %s", expr, s, got, want)
			}
		}
	}

	// Exact answers, worked by hand (2026-01-01 is a Thursday).
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, v := range []struct{ expr, after, want string }{
		{"5 0 * * *", "2026-01-01T00:00:00Z", "2026-01-01T00:05:00Z"},
		{"5 0 * * *", "2026-01-01T00:05:00Z", "2026-01-02T00:05:00Z"}, // strictly after
		{"15 14 1 * *", "2026-01-01T14:15:00Z", "2026-02-01T14:15:00Z"},
		{"0 22 * * 1-5", "2026-01-02T22:00:00Z", "2026-01-05T22:00:00Z"}, // Friday to Monday
		{"23 0-23/2 * * *", "2026-01-01T00:23:00Z", "2026-01-01T02:23:00Z"},
		{"5 4 * * sun", "2026-01-01T00:00:00Z", "2026-01-04T04:05:00Z"},
		{"0 0 1,15 * 3", "2026-01-01T00:00:00Z", "2026-01-07T00:00:00Z"}, // either day field
		{"0 4 8-14 * *", "2026-01-01T00:00:00Z", "2026-01-08T04:00:00Z"},
		{"0 0 31 * *", "2026-02-01T00:00:00Z", "2026-03-31T00:00:00Z"},
		{"0 0 29 2 *", "2026-01-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"@weekly", "2026-01-01T00:00:00Z", "2026-01-04T00:00:00Z"},
		{"@monthly", "2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z"},
		{"0 0 * * 7", "2026-01-01T00:00:00Z", "2026-01-04T00:00:00Z"}, // 7 is Sunday
		{"0 12 * jan,jul mon", "2026-06-30T00:00:00Z", "2026-07-06T12:00:00Z"},
		{"*/15 * * * *", "2026-01-01T00:14:59Z", "2026-01-01T00:15:00Z"},
		{"0 9-17/4 * * *", "2026-01-01T09:00:00Z", "2026-01-01T13:00:00Z"},
		{"59 23 31 12 *", "2026-01-01T00:00:00Z", "2026-12-31T23:59:00Z"},
	} {
		c, err := ParseCron(v.expr)
		if err != nil {
			t.Fatalf("%q: %v", v.expr, err)
		}
		if got := c.Next(at(v.after), time.UTC); !got.Equal(at(v.want)) {
			t.Errorf("%q after %s: got %s, want %s", v.expr, v.after, got.Format(time.RFC3339), v.want)
		}
	}

	for _, bad := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *",
		"* * * * 8", "5/2 * * * *", "*/0 * * * *", "1-0 * * * *", "@reboot", "0 0 31 2 *", "0 0 30 2 *", "a * * * *", "-1 * * * *", "+1 * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("%q: parsed", bad)
		}
	}
}

func TestCronMinimumInterval(t *testing.T) {
	for _, v := range []struct {
		expr string
		want time.Duration
	}{
		{"*/5 * * * *", 5 * time.Minute},
		{"*/4 * * * *", 4 * time.Minute},
		{"0,3 * * * *", 3 * time.Minute},
		{"0,59 * * * *", time.Minute},
		{"@hourly", time.Hour},
		{"0 8 * * mon", 7 * 24 * time.Hour},
		{"0 0 1,15 * 3", 24 * time.Hour}, // a 15th that is a Thursday after a Wednesday
	} {
		c, err := ParseCron(v.expr)
		if err != nil {
			t.Fatal(err)
		}
		if got := MinInterval(c, time.UTC); got != v.want {
			t.Errorf("%q: %s, want %s", v.expr, got, v.want)
		}
	}
	// A declaration refuses a schedule more often than every 5 minutes.
	for expr, ok := range map[string]bool{"*/5 * * * *": true, "*/4 * * * *": false, "0,3 * * * *": false, "@hourly": true} {
		_, err := Parse([]byte(`{"api":1,"title":"T","actions":{},"every":{"tick":{"cron":"` + expr + `","run":{"$fn":true}}}}`))
		if (err == nil) != ok {
			t.Errorf("%q: %v", expr, err)
		}
	}
}

// Next across daylight-saving changes, in the zone's wall time: a skipped
// time does not fire, a repeated one fires once (the first time).
func TestCronDST(t *testing.T) {
	ny, err := LoadZone("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	syd, err := LoadZone("Australia/Sydney")
	if err != nil {
		t.Fatal(err)
	}
	in := func(loc *time.Location, s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	next := func(expr string, after time.Time, loc *time.Location) time.Time {
		c, err := ParseCron(expr)
		if err != nil {
			t.Fatal(err)
		}
		return c.Next(after, loc)
	}
	// New York: 2026-03-08 02:00 → 03:00 (02:30 does not exist).
	if got, want := next("30 2 * * *", in(ny, "2026-03-07 12:00"), ny), in(ny, "2026-03-09 02:30"); !got.Equal(want) {
		t.Errorf("spring forward: got %s, want %s", got, want)
	}
	// 2026-11-01 02:00 → 01:00 (01:30 happens twice): fires the first time only.
	first := next("30 1 * * *", in(ny, "2026-10-31 12:00"), ny)
	if want := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC); !first.Equal(want) {
		t.Errorf("fall back: got %s, want %s (EDT)", first.UTC(), want)
	}
	if got, want := next("30 1 * * *", first, ny), time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("after the repeated 01:30: got %s, want %s (the next day)", got.UTC(), want)
	}
	// Every half hour through the repeated hour: 01:00 and 01:30 once, then 02:00 EST.
	if got, want := next("*/30 * * * *", time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), ny), time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("repeated hour: got %s, want %s", got.UTC(), want)
	}
	// From inside the second pass of the repeated hour: the next fire is after it.
	if got, want := next("*/30 * * * *", time.Date(2026, 11, 1, 6, 10, 0, 0, time.UTC), ny), time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("second pass: got %s, want %s", got.UTC(), want)
	}
	// Sydney: 2026-10-04 02:00 → 03:00; 2026-04-05 03:00 → 02:00.
	if got, want := next("30 2 * * *", in(syd, "2026-10-03 12:00"), syd), in(syd, "2026-10-05 02:30"); !got.Equal(want) {
		t.Errorf("Sydney spring forward: got %s, want %s", got, want)
	}
	f := next("30 2 * * *", in(syd, "2026-04-04 12:00"), syd)
	if got := next("30 2 * * *", f, syd); got.Sub(f) < 24*time.Hour {
		t.Errorf("Sydney fall back fired twice: %s then %s", f, got)
	}
	c, _ := ParseCron("0 * * * *")
	if got := MinInterval(c, syd); got != time.Hour {
		t.Errorf("hourly in Sydney across both changes: %s", got)
	}
	// UTC has no changes; an unknown or server-local zone is refused.
	for _, z := range []string{"Local", "Mars/Olympus", "UTC+1", "Australia/ Sydney"} {
		if _, err := LoadZone(z); err == nil {
			t.Errorf("zone %q accepted", z)
		}
	}
}
