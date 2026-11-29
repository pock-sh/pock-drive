package scriptdecl

// Schedules' cron expressions (docs/scripts-v2-spec.md S-13), with no
// dependency: five fields (minute, hour, day of the month, month, day of
// the week), each "*", a number, "a-b", "*/n", "a-b/n" or a comma list of
// these; month names jan-dec and day names sun-sat; day 0 and 7 are both
// Sunday; when both day fields are restricted a day matches either (as
// Vixie cron does); and @hourly, @daily, @weekly, @monthly, @yearly.
//
// Times are wall-clock times in the schedule's zone. A time that does not
// exist there (the hour skipped when clocks go forward) does not fire; a
// time that happens twice (the hour repeated when they go back) fires
// once, the first time.

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // zones for schedules' tz, whatever the image holds
)

// Cron is a parsed expression: one bit per allowed value of each field.
type Cron struct {
	minute, hour, dom, month, dow uint64
	// domStar, dowStar: the field was written starting with "*" (Vixie:
	// the two day fields combine with OR only when neither is).
	domStar, dowStar bool
	expr             string
}

// String is the expression as written (macros as written too).
func (c *Cron) String() string { return c.expr }

var cronMacros = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
}

var (
	monthNames = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	dayNames   = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

type cronField struct {
	name     string
	min, max int
	names    []string // names[i] is min+i
}

var cronFields = [5]cronField{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of the month", 1, 31, nil},
	{"month", 1, 12, monthNames},
	{"day of the week", 0, 7, dayNames},
}

// ParseCron reads an expression. It refuses one that never fires.
func ParseCron(expr string) (*Cron, error) {
	expr = strings.TrimSpace(expr)
	src := strings.ToLower(expr)
	if m, ok := cronMacros[src]; ok {
		src = m
	} else if strings.HasPrefix(src, "@") {
		return nil, fmt.Errorf("unknown %s (use @hourly, @daily, @weekly, @monthly or five fields)", expr)
	}
	parts := strings.Fields(src)
	if len(parts) != 5 {
		return nil, fmt.Errorf("a cron expression has five fields (minute hour day month weekday), like \"0 8 * * mon\"")
	}
	c := &Cron{expr: expr}
	var bits [5]uint64
	for i, p := range parts {
		b, err := cronFields[i].parse(p)
		if err != nil {
			return nil, err
		}
		bits[i] = b
	}
	c.minute, c.hour, c.dom, c.month, c.dow = bits[0], bits[1], bits[2], bits[3], bits[4]
	if c.dow&(1<<7) != 0 { // 7 is Sunday
		c.dow = c.dow&^(1<<7) | 1
	}
	c.domStar, c.dowStar = strings.HasPrefix(parts[2], "*"), strings.HasPrefix(parts[4], "*")
	if c.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC).IsZero() {
		return nil, fmt.Errorf("%q never fires", expr)
	}
	return c, nil
}

func (f cronField) value(s string) (int, error) {
	for i, n := range f.names {
		if s == n {
			return f.min + i, nil
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || s == "" || s[0] == '+' || s[0] == '-' {
		return 0, fmt.Errorf("%s: %q is not a number", f.name, s)
	}
	if n < f.min || n > f.max {
		return 0, fmt.Errorf("%s: %d is outside %d-%d", f.name, n, f.min, f.max)
	}
	return n, nil
}

func (f cronField) parse(s string) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		rng, stepText, hasStep := strings.Cut(part, "/")
		lo, hi := f.min, f.max
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = f.value(a); err != nil {
				return 0, err
			}
			if hi, err = f.value(b); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("%s: the range %s runs backwards", f.name, rng)
			}
		default:
			v, err := f.value(rng)
			if err != nil {
				return 0, err
			}
			if hasStep {
				return 0, fmt.Errorf("%s: a step (/n) follows * or a range, not %s", f.name, rng)
			}
			lo, hi = v, v
		}
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 || n > f.max+1 || stepText[0] == '+' {
				return 0, fmt.Errorf("%s: the step %q must be a number from 1 to %d", f.name, stepText, f.max+1)
			}
			step = n
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << uint(v)
		}
	}
	return bits, nil
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

// dayMatches is the day rule: both day fields restricted, either matches;
// otherwise both must (a "*" field matches every day).
func (c *Cron) dayMatches(y int, m time.Month, d int) bool {
	wd := int(time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Weekday())
	dm, wm := has(c.dom, d), has(c.dow, wd)
	if !c.domStar && !c.dowStar {
		return dm || wm
	}
	return dm && wm
}

func daysIn(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 12, 0, 0, 0, time.UTC).Day()
}

// cronHorizon bounds a search for the next fire (a leap day fires within
// eight years; an expression that can't is refused by ParseCron).
const cronHorizon = 8

// Next is the first fire strictly after after, in loc's wall time; the
// zero time if there is none within eight years.
func (c *Cron) Next(after time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	w := after.In(loc)
	y, mo, d := w.Date()
	h, mi := w.Hour(), w.Minute()
	// The next whole minute, as a wall-clock time.
	mi++
	endYear := y + cronHorizon
	for y <= endYear {
		if mi > 59 {
			mi, h = 0, h+1
		}
		if h > 23 {
			h, d = 0, d+1
		}
		if d > daysIn(y, mo) {
			d, mo = 1, mo+1
		}
		if mo > 12 {
			mo, y = 1, y+1
			continue
		}
		switch {
		case !has(c.month, int(mo)):
			mo, d, h, mi = mo+1, 1, 0, 0
			continue
		case !c.dayMatches(y, mo, d):
			d, h, mi = d+1, 0, 0
			continue
		case !has(c.hour, h):
			h, mi = h+1, 0
			continue
		case !has(c.minute, mi):
			mi++
			continue
		}
		if t, ok := wallTime(y, mo, d, h, mi, loc, after); ok {
			return t
		}
		mi++
	}
	return time.Time{}
}

// wallTime is the instant loc's clocks show y-mo-d h:mi, the earlier of two
// when the hour repeats, if it is after after; ok is false for a time the
// clocks skip, or one already past.
func wallTime(y int, mo time.Month, d, h, mi int, loc *time.Location, after time.Time) (time.Time, bool) {
	same := func(t time.Time) bool {
		ty, tm, td := t.Date()
		return ty == y && tm == mo && td == d && t.Hour() == h && t.Minute() == mi
	}
	t := time.Date(y, mo, d, h, mi, 0, 0, loc)
	if !same(t) {
		return time.Time{}, false // skipped when the clocks went forward
	}
	// When the clocks go back, the same wall time happens twice: take the
	// first one (the shifts in use are 30 minutes to 2 hours).
	for _, back := range []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour} {
		if e := t.Add(-back).In(loc); same(e) {
			t = e
			break
		}
	}
	if !t.After(after) {
		return time.Time{}, false
	}
	return t, true
}

// MinInterval is the shortest time between two fires: no more than the
// shortest a scan of the two years from 2026-01-01 in loc finds (at most
// 20,000 fires; it sees what zone changes do to the clock), nor than the
// minute and hour fields allow on any day that fires (review B: the scan
// misses a schedule that fires only on days those years lack, like 29
// February), nor than the gap from one day's last fire to the next day's
// first when two days in a row can fire (in any year of the calendar's
// cycle).
func MinInterval(c *Cron, loc *time.Location) time.Duration {
	best := scanGap(c, loc)
	var at []int
	for h := 0; h < 24; h++ {
		for m := 0; m < 60; m++ {
			if has(c.hour, h) && has(c.minute, m) {
				at = append(at, h*60+m)
			}
		}
	}
	if len(at) == 0 {
		return best
	}
	for i := 1; i < len(at); i++ {
		best = min(best, time.Duration(at[i]-at[i-1])*time.Minute)
	}
	if c.twoDaysInARow() {
		best = min(best, time.Duration(at[0]+24*60-at[len(at)-1])*time.Minute)
	}
	return best
}

// twoDaysInARow: some day and the next both fire, in a 28-year span (every
// pairing of weekday and leap year the calendar has before 2100).
func (c *Cron) twoDaysInARow() bool {
	d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prev := false
	for end := d.AddDate(28, 0, 0); d.Before(end); d = d.AddDate(0, 0, 1) {
		now := c.dayMatches(d.Year(), d.Month(), d.Day())
		if now && prev {
			return true
		}
		prev = now
	}
	return false
}

func scanGap(c *Cron, loc *time.Location) time.Duration {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(2, 0, 0)
	best := end.Sub(start)
	prev := c.Next(start.Add(-time.Second), loc)
	for i := 0; i < 20000 && !prev.IsZero() && prev.Before(end); i++ {
		next := c.Next(prev, loc)
		if next.IsZero() {
			break
		}
		if d := next.Sub(prev); d < best {
			best = d
		}
		prev = next
	}
	return best
}

// MinScheduleInterval is the shortest interval a schedule may fire at.
const MinScheduleInterval = 5 * time.Minute

// LoadZone is a schedule's zone: an IANA name; "" is UTC. "Local" is
// refused (it would depend on the server).
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	if name == "Local" || strings.ContainsAny(name, " \\") {
		return nil, fmt.Errorf("tz %q is not an IANA zone name like Australia/Sydney", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("tz %q is not an IANA zone name like Australia/Sydney", name)
	}
	return loc, nil
}
