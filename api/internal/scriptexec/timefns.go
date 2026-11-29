package scriptexec

import (
	"fmt"
	"math"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// The time module (spec S-23). Its clock is fixed: time.now() is the
// run's start, the same value for the whole run, so a script can't time
// its own host calls (whose duration can depend on items hidden from the
// person running it) and write the result where others see it. The rest
// is pure arithmetic and formatting on RFC 3339 times, in UTC unless a
// zone is named.

const timeLayout = "2006-01-02T15:04:05Z"

func (v *vm) timeFns() map[string]lua.LGFunction {
	return map[string]lua.LGFunction{
		"now":    v.timeNow,
		"add":    v.timeAdd,
		"format": v.timeFormat,
		"parse":  v.timeParse,
	}
}

func (v *vm) timeNow(L *lua.LState) int {
	if !v.inEntry || v.started.IsZero() {
		L.RaiseError("time.now is only available while an entry runs")
	}
	L.Push(lua.LString(v.started.Format(timeLayout)))
	return 1
}

// timeArg reads argument n as an RFC 3339 time.
func (v *vm) timeArg(L *lua.LState, n int, fn string) time.Time {
	s, ok := L.Get(n).(lua.LString)
	if !ok {
		v.raise(L, &HostError{Code: CodeInvalid, Message: fn + ": a time is RFC 3339 text, like 2026-11-24T08:00:00Z"})
	}
	t, err := time.Parse(time.RFC3339, string(s))
	if err != nil {
		v.raise(L, &HostError{Code: CodeInvalid, Message: fn + ": " + cut(string(s), 60) + " is not an RFC 3339 time"})
	}
	return t
}

func (v *vm) timeParse(L *lua.LState) int {
	t := v.timeArg(L, 1, "time.parse")
	L.Push(lua.LString(t.UTC().Truncate(time.Second).Format(timeLayout)))
	return 1
}

func (v *vm) timeAdd(L *lua.LState) int {
	t := v.timeArg(L, 1, "time.add")
	by, ok := L.Get(2).(*lua.LTable)
	if !ok {
		v.raise(L, &HostError{Code: CodeInvalid, Message: "time.add: the second argument is { days = …, hours = …, minutes = …, seconds = … }"})
	}
	var d time.Duration
	var bad string
	by.ForEach(func(k, val lua.LValue) {
		key, _ := k.(lua.LString)
		n, isNum := val.(lua.LNumber)
		unit, known := map[string]time.Duration{"days": 24 * time.Hour, "hours": time.Hour, "minutes": time.Minute, "seconds": time.Second}[string(key)]
		x := float64(n)
		switch {
		case !known:
			bad = "unknown unit " + cut(k.String(), 20)
		case !isNum || math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) || math.Abs(x)*float64(unit) > float64(100*365*24*time.Hour):
			bad = string(key) + " must be a whole number within a hundred years"
		default:
			d += time.Duration(x) * unit
		}
	})
	if bad != "" {
		v.raise(L, &HostError{Code: CodeInvalid, Message: "time.add: " + bad})
	}
	L.Push(lua.LString(t.Add(d).UTC().Truncate(time.Second).Format(timeLayout)))
	return 1
}

// timeFormat is a strftime subset: %Y %m %d %H %M %S %a %b %j %%.
func (v *vm) timeFormat(L *lua.LState) int {
	t := v.timeArg(L, 1, "time.format")
	layout, ok := L.Get(2).(lua.LString)
	if !ok || len(layout) > 200 {
		v.raise(L, &HostError{Code: CodeInvalid, Message: "time.format: the layout is text of up to 200 characters, like %Y-%m-%d"})
	}
	loc := time.UTC
	if L.GetTop() >= 3 && L.Get(3) != lua.LNil {
		name, ok := L.Get(3).(lua.LString)
		if !ok || len(name) > 64 {
			v.raise(L, &HostError{Code: CodeInvalid, Message: "time.format: the zone is an IANA name, like Australia/Sydney"})
		}
		l, err := time.LoadLocation(string(name))
		if err != nil || name == "Local" {
			v.raise(L, &HostError{Code: CodeInvalid, Message: "time.format: unknown time zone " + cut(string(name), 64)})
		}
		loc = l
	}
	t = t.In(loc)
	var b strings.Builder
	s := string(layout)
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'Y':
			fmt.Fprintf(&b, "%04d", t.Year())
		case 'm':
			fmt.Fprintf(&b, "%02d", int(t.Month()))
		case 'd':
			fmt.Fprintf(&b, "%02d", t.Day())
		case 'H':
			fmt.Fprintf(&b, "%02d", t.Hour())
		case 'M':
			fmt.Fprintf(&b, "%02d", t.Minute())
		case 'S':
			fmt.Fprintf(&b, "%02d", t.Second())
		case 'a':
			b.WriteString(t.Weekday().String()[:3])
		case 'b':
			b.WriteString(t.Month().String()[:3])
		case 'j':
			fmt.Fprintf(&b, "%03d", t.YearDay())
		case '%':
			b.WriteByte('%')
		default:
			v.raise(L, &HostError{Code: CodeInvalid, Message: "time.format: %" + string(s[i]) + " is not supported (%Y %m %d %H %M %S %a %b %j %%)"})
		}
	}
	L.Push(lua.LString(b.String()))
	return 1
}
