package scriptdecl

import (
	"testing"
	"time"
)

// Review B (the reviewer's proof): a schedule that fires every minute only
// on 29 February passed the 5-minute floor, because the scan of 2026-2027
// never met that day. The floor now comes from the minute and hour fields
// (and the night between two firing days, which "29,1 2,3" makes a minute
// long only in leap years).
func TestCronFloorLeapDay(t *testing.T) {
	for _, expr := range []string{"* * 29 2 *", "*/2 * 29 2 *", "0,1 3 29 2 *", "0,59 0,23 29,1 2,3 *"} {
		c, err := ParseCron(expr)
		if err != nil {
			t.Fatal(err)
		}
		if mi := MinInterval(c, time.UTC); mi >= MinScheduleInterval {
			t.Errorf("%s: accepted as every %v", expr, mi)
		}
	}
	for expr, want := range map[string]time.Duration{"*/5 * * * *": 5 * time.Minute,
		"0 9,17 * * 1-5": 8 * time.Hour, "@hourly": time.Hour, "0 8 * * mon": 7 * 24 * time.Hour} {
		c, err := ParseCron(expr)
		if err != nil {
			t.Fatal(err)
		}
		if mi := MinInterval(c, time.UTC); mi != want {
			t.Errorf("%s: every %v, want %v", expr, mi, want)
		}
	}
}
