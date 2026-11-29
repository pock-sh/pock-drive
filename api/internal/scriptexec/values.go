package scriptexec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"

	lua "github.com/yuin/gopher-lua"
)

// Values crossing the pipe are JSON (overview §4.7, "Value rules"):
//   - an integral Lua number within ±2^53 is a JSON integer; any other
//     finite number a JSON number; NaN and ±Inf are refused;
//   - a table whose keys are exactly 1..n is an array, one whose keys are
//     all strings an object (an empty table is an object); anything else
//     (mixed keys, other key types) is refused;
//   - nesting deeper than MaxValueDepth is refused (this also stops a
//     table that contains itself);
//   - drive.null is JSON null (a nil can't stand in a table: it drops the
//     key, or makes a hole in a list);
//   - functions, coroutines and other userdata are refused (in a
//     declaration a function becomes {"$fn": true}).
//
// Tables are read raw: no metamethod of the script's runs while a value is
// converted.

const maxSafeInt = 1 << 53

var errValue = errors.New("invalid value")

func valuef(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errValue}, args...)...)
}

// toGo converts a Lua value to a JSON-ready Go value.
func toGo(v lua.LValue, depth int, fns bool) (any, error) {
	if depth > MaxValueDepth {
		return nil, valuef("nested deeper than %d", MaxValueDepth)
	}
	switch x := v.(type) {
	case *lua.LNilType:
		return nil, nil
	case lua.LBool:
		return bool(x), nil
	case lua.LNumber:
		return number(float64(x))
	case lua.LString:
		return string(x), nil
	case *lua.LFunction:
		if fns {
			return map[string]any{"$fn": true}, nil
		}
		return nil, valuef("a function can't be passed here")
	case *lua.LTable:
		return tableToGo(x, depth, fns)
	case *lua.LUserData:
		if _, ok := x.Value.(jsonNull); ok {
			return nil, nil
		}
	}
	return nil, valuef("a %s can't be passed here", v.Type().String())
}

// jsonNull marks drive.null, the one userdata a script holds.
type jsonNull struct{}

func number(f float64) (any, error) {
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		return nil, valuef("not a finite number")
	case f == math.Trunc(f):
		if math.Abs(f) > maxSafeInt {
			return nil, valuef("integer beyond 2^53; pass large integers as text")
		}
		return json.Number(strconv.FormatInt(int64(f), 10)), nil
	}
	return json.Number(strconv.FormatFloat(f, 'g', -1, 64)), nil
}

func tableToGo(t *lua.LTable, depth int, fns bool) (any, error) {
	var strKeys []string
	count, n, other := 0, 0, false
	t.ForEach(func(k, _ lua.LValue) {
		count++
		switch kk := k.(type) {
		case lua.LString:
			strKeys = append(strKeys, string(kk))
		case lua.LNumber:
			f := float64(kk)
			if f != math.Trunc(f) || f < 1 || f > maxSafeInt {
				other = true
			} else if int(f) > n {
				n = int(f)
			}
		default:
			other = true
		}
	})
	switch {
	case other:
		return nil, valuef("a table must be a list (keys 1..n) or have string keys only")
	case len(strKeys) > 0 && len(strKeys) != count:
		return nil, valuef("a table can't mix list items and string keys")
	case count > 0 && len(strKeys) == 0:
		if count != n {
			return nil, valuef("a list can't have holes")
		}
		out := make([]any, 0, n)
		for i := 1; i <= n; i++ {
			e, err := toGo(t.RawGetInt(i), depth+1, fns)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, nil
	}
	sort.Strings(strKeys)
	out := make(map[string]any, len(strKeys))
	for _, k := range strKeys {
		e, err := toGo(t.RawGetString(k), depth+1, fns)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = e
	}
	return out, nil
}

// encode converts v to JSON of at most max bytes.
func encode(v lua.LValue, fns bool, max int) (json.RawMessage, error) {
	g, err := toGo(v, 0, fns)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(g)
	if err != nil {
		return nil, valuef("%v", err)
	}
	if len(b) > max {
		return nil, valuef("%d bytes, over the %d-byte limit", len(b), max)
	}
	return b, nil
}

// decode converts JSON from the drive to a Lua value.
func decode(L *lua.LState, raw json.RawMessage) (lua.LValue, error) {
	if len(raw) == 0 {
		return lua.LNil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var g any
	if err := dec.Decode(&g); err != nil {
		return nil, valuef("%v", err)
	}
	return fromGo(L, g, 0)
}

func fromGo(L *lua.LState, g any, depth int) (lua.LValue, error) {
	if depth > MaxValueDepth {
		return nil, valuef("nested deeper than %d", MaxValueDepth)
	}
	switch x := g.(type) {
	case nil:
		return lua.LNil, nil
	case bool:
		return lua.LBool(x), nil
	case string:
		return lua.LString(x), nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			if i > maxSafeInt || i < -maxSafeInt {
				return nil, valuef("integer beyond 2^53; read large integers as text")
			}
			return lua.LNumber(i), nil
		}
		f, err := x.Float64()
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, valuef("not a finite number")
		}
		if f == math.Trunc(f) && math.Abs(f) > maxSafeInt {
			return nil, valuef("integer beyond 2^53; read large integers as text")
		}
		return lua.LNumber(f), nil
	case []any:
		t := L.CreateTable(len(x), 0)
		for i, e := range x {
			v, err := fromGo(L, e, depth+1)
			if err != nil {
				return nil, err
			}
			t.RawSetInt(i+1, v)
		}
		return t, nil
	case map[string]any:
		t := L.CreateTable(0, len(x))
		for k, e := range x {
			v, err := fromGo(L, e, depth+1)
			if err != nil {
				return nil, err
			}
			t.RawSetString(k, v)
		}
		return t, nil
	}
	return nil, valuef("unsupported value %T", g)
}
