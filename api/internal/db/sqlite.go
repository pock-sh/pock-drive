package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	pgvec "github.com/pgvector/pgvector-go"
)

// globalNotifyHub routes pg_notify(channel, payload) calls made inside SQLite
// connections to any in-process listeners on the same process.
var (
	registerOnce sync.Once
	globalHub    = newNotifyHub()
	globalLocks  = newAdvisoryLocks()
)

type sqliteScalarFunc struct {
	name          string
	nArgs         int
	deterministic bool
	fn            func([]driver.Value) (driver.Value, error)
}

// sqliteScalarFuncs returns all Postgres-compatibility scalar functions
// registered on both native modernc.org/sqlite and browser sql.js WASM.
func sqliteScalarFuncs() []sqliteScalarFunc {
	nowFn := func(_ []driver.Value) (driver.Value, error) {
		return time.Now().UTC().Format(time.RFC3339Nano), nil
	}
	noopLock := func(_ []driver.Value) (driver.Value, error) { return nil, nil }
	return []sqliteScalarFunc{
		{name: "now", nArgs: 0, fn: nowFn},
		{name: "clock_timestamp", nArgs: 0, fn: nowFn},
		{name: "gen_random_uuid", nArgs: 0, fn: func(_ []driver.Value) (driver.Value, error) {
			return uuid.Must(uuid.NewV7()).String(), nil
		}},
		{name: "pg_notify", nArgs: 2, fn: func(args []driver.Value) (driver.Value, error) {
			ch := fmt.Sprint(args[0])
			payload := ""
			if len(args) > 1 && args[1] != nil {
				payload = fmt.Sprint(args[1])
			}
			globalHub.Publish(ch, payload)
			return nil, nil
		}},
		{name: "hashtextextended", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			h := fnv.New64a()
			_, _ = h.Write([]byte(fmt.Sprint(args[0])))
			return int64(h.Sum64()) ^ toInt64(args[1]), nil
		}},
		{name: "hashtext", nArgs: 1, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(fmt.Sprint(args[0])))
			return int64(int32(h.Sum32())), nil
		}},
		{name: "pg_try_advisory_lock", nArgs: 1, fn: func(args []driver.Value) (driver.Value, error) {
			if globalLocks.TryLock(toInt64(args[0])) {
				return int64(1), nil
			}
			return int64(0), nil
		}},
		{name: "pg_advisory_unlock", nArgs: 1, fn: func(args []driver.Value) (driver.Value, error) {
			globalLocks.Unlock(toInt64(args[0]))
			return int64(1), nil
		}},
		{name: "pg_advisory_xact_lock", nArgs: -1, fn: noopLock},
		{name: "pg_advisory_xact_lock_shared", nArgs: -1, fn: noopLock},
		{name: "pg_advisory_lock", nArgs: -1, fn: noopLock},
		{name: "pg_advisory_lock_shared", nArgs: -1, fn: noopLock},
		{name: "set_config", nArgs: 3, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) >= 2 {
				return args[1], nil
			}
			return "", nil
		}},
		{name: "cos_dist", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			va, okA := parseFloatVec(args[0])
			vb, okB := parseFloatVec(args[1])
			if !okA || !okB || len(va) == 0 || len(va) != len(vb) {
				return float64(1.0), nil
			}
			var dot, na, nb float64
			for i := range va {
				a, b := float64(va[i]), float64(vb[i])
				dot += a * b
				na += a * a
				nb += b * b
			}
			if na == 0 || nb == 0 {
				return float64(1.0), nil
			}
			return 1.0 - dot/(math.Sqrt(na)*math.Sqrt(nb)), nil
		}},
		{name: "json_has_key", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return int64(0), nil
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(fmt.Sprint(args[0])), &m); err != nil {
				return int64(0), nil
			}
			if _, ok := m[fmt.Sprint(args[1])]; ok {
				return int64(1), nil
			}
			return int64(0), nil
		}},
		{name: "regexp_imatch", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return int64(0), nil
			}
			re, err := regexp.Compile("(?i)" + fmt.Sprint(args[1]))
			if err != nil {
				return int64(0), nil
			}
			if re.MatchString(fmt.Sprint(args[0])) {
				return int64(1), nil
			}
			return int64(0), nil
		}},
		{name: "regexp_match", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return int64(0), nil
			}
			re, err := regexp.Compile(fmt.Sprint(args[1]))
			if err != nil {
				return int64(0), nil
			}
			if re.MatchString(fmt.Sprint(args[0])) {
				return int64(1), nil
			}
			return int64(0), nil
		}},
		{name: "similarity", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return float64(0), nil
			}
			return trigramSimilarity(fmt.Sprint(args[0]), fmt.Sprint(args[1])), nil
		}},
		{name: "left", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil {
				return nil, nil
			}
			r := []rune(fmt.Sprint(args[0]))
			n := int(toInt64(args[1]))
			if n < 0 {
				n = len(r) + n
			}
			if n <= 0 {
				return "", nil
			}
			if n >= len(r) {
				return string(r), nil
			}
			return string(r[:n]), nil
		}},
		{name: "right", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil {
				return nil, nil
			}
			r := []rune(fmt.Sprint(args[0]))
			n := int(toInt64(args[1]))
			if n <= 0 {
				return "", nil
			}
			if n >= len(r) {
				return string(r), nil
			}
			return string(r[len(r)-n:]), nil
		}},
		{name: "split_part", nArgs: 3, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return nil, nil
			}
			parts := strings.Split(fmt.Sprint(args[0]), fmt.Sprint(args[1]))
			idx := int(toInt64(args[2])) - 1
			if idx < 0 || idx >= len(parts) {
				return "", nil
			}
			return parts[idx], nil
		}},
		{name: "btrim", nArgs: -1, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) == 0 || args[0] == nil {
				return nil, nil
			}
			chars := " "
			if len(args) >= 2 && args[1] != nil {
				chars = fmt.Sprint(args[1])
			}
			return strings.Trim(fmt.Sprint(args[0]), chars), nil
		}},
		{name: "regexp_replace", nArgs: -1, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) < 3 || args[0] == nil {
				return nil, nil
			}
			pat := fmt.Sprint(args[1])
			flags := ""
			if len(args) >= 4 && args[3] != nil {
				flags = fmt.Sprint(args[3])
			}
			if strings.Contains(flags, "i") {
				pat = "(?i)" + pat
			}
			re, err := regexp.Compile(pat)
			if err != nil {
				return fmt.Sprint(args[0]), nil
			}
			return re.ReplaceAllString(fmt.Sprint(args[0]), fmt.Sprint(args[2])), nil
		}},
		{name: "greatest", nArgs: -1, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			var best driver.Value
			for _, a := range args {
				if a == nil {
					continue
				}
				if best == nil || compareDriverVal(a, best) > 0 {
					best = a
				}
			}
			return best, nil
		}},
		{name: "least", nArgs: -1, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			var best driver.Value
			for _, a := range args {
				if a == nil {
					continue
				}
				if best == nil || compareDriverVal(a, best) < 0 {
					best = a
				}
			}
			return best, nil
		}},
		{name: "to_tsvector", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) < 2 || args[1] == nil {
				return "", nil
			}
			return strings.ToLower(fmt.Sprint(args[1])), nil
		}},
		{name: "websearch_to_tsquery", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) < 2 || args[1] == nil {
				return "", nil
			}
			return strings.ToLower(fmt.Sprint(args[1])), nil
		}},
		{name: "plainto_tsquery", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if len(args) < 2 || args[1] == nil {
				return "", nil
			}
			return strings.ToLower(fmt.Sprint(args[1])), nil
		}},
		{name: "ts_match", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return int64(0), nil
			}
			if tsMatch(fmt.Sprint(args[0]), fmt.Sprint(args[1])) {
				return int64(1), nil
			}
			return int64(0), nil
		}},
		{name: "ts_rank_cd", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return float64(0), nil
			}
			return tsRank(fmt.Sprint(args[0]), fmt.Sprint(args[1])), nil
		}},
		{name: "ts_rank", nArgs: 2, deterministic: true, fn: func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return float64(0), nil
			}
			doc := strings.ToLower(fmt.Sprint(args[0]))
			terms := strings.Fields(strings.ToLower(fmt.Sprint(args[1])))
			if len(terms) == 0 {
				return float64(0), nil
			}
			hits := 0
			for _, term := range terms {
				if strings.Contains(doc, term) {
					hits++
				}
			}
			return float64(hits) / float64(len(terms)), nil
		}},
	}
}

func toInt64(v driver.Value) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case string:
		var n int64
		_, _ = fmt.Sscan(x, &n)
		return n
	default:
		return 0
	}
}

func compareDriverVal(a, b driver.Value) int {
	af, aok := asFloat(a)
	bf, bok := asFloat(b)
	if aok && bok {
		switch {
		case af < bf:
			return -1
		case af > bf:
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}

func asFloat(v driver.Value) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	default:
		return 0, false
	}
}

func parseFloatVec(v driver.Value) ([]float32, bool) {
	if v == nil {
		return nil, false
	}
	var raw string
	switch x := v.(type) {
	case string:
		raw = strings.TrimSpace(x)
	case []byte:
		raw = strings.TrimSpace(string(x))
	default:
		return nil, false
	}
	if raw == "" {
		return nil, false
	}
	var out []float32
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, false
	}
	return out, true
}

func TrigramSimilarity(a, b string) float64 { return trigramSimilarity(a, b) }

func trigramSimilarity(a, b string) float64 {
	ta := trigrams(strings.ToLower(a))
	tb := trigrams(strings.ToLower(b))
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	shared := 0
	for k := range ta {
		if tb[k] {
			shared++
		}
	}
	return float64(shared) / float64(len(ta)+len(tb)-shared)
}

func trigrams(s string) map[string]bool {
	s = "  " + strings.TrimSpace(s) + " "
	r := []rune(s)
	out := make(map[string]bool, len(r))
	for i := 0; i+3 <= len(r); i++ {
		out[string(r[i:i+3])] = true
	}
	return out
}

// ---- Error mapping (SQLite -> pgx / PgError equivalents) ----

func mapSQLiteErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return pgx.ErrNoRows
	}
	if errors.Is(err, sql.ErrTxDone) {
		return pgx.ErrTxClosed
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "PRIMARY KEY constraint failed"):
		return &pgconn.PgError{Code: "23505", Message: msg}
	case strings.Contains(msg, "FOREIGN KEY constraint failed"):
		return &pgconn.PgError{Code: "23503", Message: msg}
	case strings.Contains(msg, "NOT NULL constraint failed"):
		return &pgconn.PgError{Code: "23502", Message: msg}
	case strings.Contains(msg, "CHECK constraint failed"):
		return &pgconn.PgError{Code: "23514", Message: msg}
	}
	return err
}

// ---- Argument encoding & row scanning between Go/pgx types and SQLite ----

func encodeArgs(args []any) []any {
	if len(args) == 0 {
		return nil
	}
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = encodeArg(a)
	}
	return out
}

func encodeArg(a any) any {
	if a == nil {
		return nil
	}
	switch v := a.(type) {
	case uuid.UUID:
		return v.String()
	case *uuid.UUID:
		if v == nil {
			return nil
		}
		return v.String()
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	case *time.Time:
		if v == nil {
			return nil
		}
		return v.UTC().Format(time.RFC3339Nano)
	case bool:
		if v {
			return int64(1)
		}
		return int64(0)
	case *bool:
		if v == nil {
			return nil
		}
		if *v {
			return int64(1)
		}
		return int64(0)
	case pgvec.Vector:
		b, _ := json.Marshal(v.Slice())
		return string(b)
	case *pgvec.Vector:
		if v == nil {
			return nil
		}
		b, _ := json.Marshal(v.Slice())
		return string(b)
	case json.RawMessage:
		if len(v) == 0 {
			return nil
		}
		return string(v)
	case []string:
		if v == nil {
			return "[]"
		}
		b, _ := json.Marshal(v)
		return string(b)
	case []uuid.UUID:
		if v == nil {
			return "[]"
		}
		ss := make([]string, len(v))
		for i, id := range v {
			ss[i] = id.String()
		}
		b, _ := json.Marshal(ss)
		return string(b)
	case []int64, []int, []int32, map[string]any:
		b, _ := json.Marshal(v)
		return string(b)
	case []byte:
		return v
	case string, int, int32, int64, float32, float64:
		return v
	case *string:
		if v == nil {
			return nil
		}
		return *v
	case *int:
		if v == nil {
			return nil
		}
		return int64(*v)
	case *int32:
		if v == nil {
			return nil
		}
		return int64(*v)
	case *int64:
		if v == nil {
			return nil
		}
		return *v
	case *float64:
		if v == nil {
			return nil
		}
		return *v
	default:
		rv := reflect.ValueOf(a)
		if rv.Kind() == reflect.Ptr && rv.IsNil() {
			return nil
		}
		if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Map || rv.Kind() == reflect.Struct {
			if _, ok := a.(driver.Valuer); !ok {
				if b, err := json.Marshal(a); err == nil {
					return string(b)
				}
			}
		}
		return a
	}
}

func scanValues(raw []any, dest []any) error {
	if len(raw) != len(dest) {
		return fmt.Errorf("scan: got %d columns, want %d", len(raw), len(dest))
	}
	for i, d := range dest {
		if err := assignDest(d, raw[i]); err != nil {
			return fmt.Errorf("col %d: %w", i, err)
		}
	}
	return nil
}

func parseTimeValue(v any) (time.Time, error) {
	switch x := v.(type) {
	case time.Time:
		return x, nil
	case []byte:
		return parseTimeString(string(x))
	case string:
		return parseTimeString(x)
	default:
		return time.Time{}, fmt.Errorf("cannot parse time from %T", v)
	}
}

func parseTimeString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999+00:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", s)
}

func toBoolValue(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case int64:
		return x != 0, nil
	case float64:
		return x != 0, nil
	case string:
		return x == "1" || strings.EqualFold(x, "true") || strings.EqualFold(x, "t"), nil
	case []byte:
		s := string(x)
		return s == "1" || strings.EqualFold(s, "true") || strings.EqualFold(s, "t"), nil
	default:
		return false, fmt.Errorf("cannot convert %T to bool", v)
	}
}

func asBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return append([]byte(nil), x...)
	case string:
		return []byte(x)
	default:
		return []byte(fmt.Sprint(v))
	}
}

func assignDest(dest any, val any) error {
	if dest == nil {
		return nil
	}
	if val == nil {
		// Zero destination (for pointers, sets to nil)
		rv := reflect.ValueOf(dest)
		if rv.Kind() == reflect.Ptr && !rv.IsNil() {
			rv.Elem().Set(reflect.Zero(rv.Elem().Type()))
		}
		return nil
	}

	switch d := dest.(type) {
	case *string:
		switch x := val.(type) {
		case string:
			*d = x
		case []byte:
			*d = string(x)
		default:
			*d = fmt.Sprint(x)
		}
		return nil
	case **string:
		var s string
		if err := assignDest(&s, val); err != nil {
			return err
		}
		*d = &s
		return nil
	case *bool:
		b, err := toBoolValue(val)
		if err != nil {
			return err
		}
		*d = b
		return nil
	case **bool:
		b, err := toBoolValue(val)
		if err != nil {
			return err
		}
		*d = &b
		return nil
	case *uuid.UUID:
		id, err := uuid.Parse(string(asBytes(val)))
		if err != nil {
			return err
		}
		*d = id
		return nil
	case **uuid.UUID:
		id, err := uuid.Parse(string(asBytes(val)))
		if err != nil {
			return err
		}
		*d = &id
		return nil
	case *time.Time:
		t, err := parseTimeValue(val)
		if err != nil {
			return err
		}
		*d = t
		return nil
	case **time.Time:
		t, err := parseTimeValue(val)
		if err != nil {
			return err
		}
		*d = &t
		return nil
	case *[]byte:
		*d = asBytes(val)
		return nil
	case *json.RawMessage:
		*d = json.RawMessage(asBytes(val))
		return nil
	case *int:
		n, err := toInt64Any(val)
		if err != nil {
			return err
		}
		*d = int(n)
		return nil
	case **int:
		n, err := toInt64Any(val)
		if err != nil {
			return err
		}
		v := int(n)
		*d = &v
		return nil
	case *int32:
		n, err := toInt64Any(val)
		if err != nil {
			return err
		}
		*d = int32(n)
		return nil
	case *int64:
		n, err := toInt64Any(val)
		if err != nil {
			return err
		}
		*d = n
		return nil
	case **int64:
		n, err := toInt64Any(val)
		if err != nil {
			return err
		}
		*d = &n
		return nil
	case *float64:
		f, err := toFloat64Any(val)
		if err != nil {
			return err
		}
		*d = f
		return nil
	case **float64:
		f, err := toFloat64Any(val)
		if err != nil {
			return err
		}
		*d = &f
		return nil
	case *[]string:
		raw := strings.TrimSpace(string(asBytes(val)))
		if raw == "" || raw == "{}" || raw == "[]" || raw == "[null]" {
			*d = []string{}
			return nil
		}
		var out []string
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return err
		}
		*d = out
		return nil
	case *[]uuid.UUID:
		raw := strings.TrimSpace(string(asBytes(val)))
		if raw == "" || raw == "{}" || raw == "[]" || raw == "[null]" {
			*d = []uuid.UUID{}
			return nil
		}
		var ss []*string
		if err := json.Unmarshal([]byte(raw), &ss); err != nil {
			return err
		}
		out := make([]uuid.UUID, 0, len(ss))
		for _, s := range ss {
			if s == nil || *s == "" {
				continue
			}
			id, err := uuid.Parse(*s)
			if err != nil {
				return err
			}
			out = append(out, id)
		}
		*d = out
		return nil
	case *pgvec.Vector:
		var fs []float32
		if err := json.Unmarshal(asBytes(val), &fs); err != nil {
			return err
		}
		*d = pgvec.NewVector(fs)
		return nil
	case *any:
		*d = val
		return nil
	}

	if sc, ok := dest.(sql.Scanner); ok {
		return sc.Scan(val)
	}
	// JSON fallback for struct/map/slice destinations (jsonb columns)
	rv := reflect.ValueOf(dest)
	if rv.Kind() == reflect.Ptr && !rv.IsNil() {
		ek := rv.Elem().Kind()
		if ek == reflect.Map || ek == reflect.Struct || ek == reflect.Slice {
			return json.Unmarshal(asBytes(val), dest)
		}
	}
	return fmt.Errorf("unsupported scan destination %T from %T", dest, val)
}

func toInt64Any(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case float64:
		return int64(x), nil
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case string:
		var n int64
		_, err := fmt.Sscan(x, &n)
		return n, err
	case []byte:
		var n int64
		_, err := fmt.Sscan(string(x), &n)
		return n, err
	default:
		return 0, fmt.Errorf("cannot convert %T to int64", v)
	}
}

func toFloat64Any(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case int64:
		return float64(x), nil
	case int:
		return float64(x), nil
	case string:
		var f float64
		_, err := fmt.Sscan(x, &f)
		return f, err
	default:
		return 0, fmt.Errorf("cannot convert %T to float64", v)
	}
}

// ---- pgx.Rows / pgx.Row / pgx.Tx adapters over *sql.Rows / *sql.Tx ----

type sqlRows struct {
	rows *sql.Rows
	cols []string
	err  error
}

func newSQLRows(r *sql.Rows) *sqlRows {
	cols, _ := r.Columns()
	return &sqlRows{rows: r, cols: cols}
}

func (r *sqlRows) Close()                        { _ = r.rows.Close() }
func (r *sqlRows) Err() error                    { return mapSQLiteErr(errors.Join(r.err, r.rows.Err())) }
func (r *sqlRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *sqlRows) FieldDescriptions() []pgconn.FieldDescription {
	out := make([]pgconn.FieldDescription, len(r.cols))
	for i, c := range r.cols {
		out[i] = pgconn.FieldDescription{Name: c}
	}
	return out
}
func (r *sqlRows) Next() bool { return r.rows.Next() }
func (r *sqlRows) Scan(dest ...any) error {
	raw := make([]any, len(dest))
	ptrs := make([]any, len(dest))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	if err := r.rows.Scan(ptrs...); err != nil {
		return mapSQLiteErr(err)
	}
	return scanValues(raw, dest)
}
func (r *sqlRows) Values() ([]any, error) {
	raw := make([]any, len(r.cols))
	ptrs := make([]any, len(r.cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	if err := r.rows.Scan(ptrs...); err != nil {
		return nil, mapSQLiteErr(err)
	}
	return raw, nil
}
func (r *sqlRows) RawValues() [][]byte { return nil }
func (r *sqlRows) Conn() *pgx.Conn     { return nil }
func (r *sqlRows) TypeMap() *pgtype.Map { return nil }

type sqlRow struct {
	rows *sqlRows
	err  error
}

func (r *sqlRow) Scan(dest ...any) error {
	if r.err != nil {
		return mapSQLiteErr(r.err)
	}
	defer r.rows.Close()
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type sqlTx struct {
	tx *sql.Tx
	db *sql.DB
}

func (t *sqlTx) Begin(ctx context.Context) (pgx.Tx, error) {
	return t, nil
}
func (t *sqlTx) Commit(_ context.Context) error   { return mapSQLiteErr(t.tx.Commit()) }
func (t *sqlTx) Rollback(_ context.Context) error { return mapSQLiteErr(t.tx.Rollback()) }
func (t *sqlTx) CopyFrom(_ context.Context, _ pgx.Identifier, _ []string, _ pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("CopyFrom not supported on sqlite")
}
func (t *sqlTx) SendBatch(_ context.Context, _ *pgx.Batch) pgx.BatchResults {
	panic("SendBatch not supported on sqlite")
}
func (t *sqlTx) LargeObjects() pgx.LargeObjects {
	panic("LargeObjects not supported on sqlite")
}
func (t *sqlTx) Prepare(_ context.Context, _, _ string) (*pgconn.StatementDescription, error) {
	return &pgconn.StatementDescription{}, nil
}
func (t *sqlTx) Exec(ctx context.Context, q string, args ...any) (pgconn.CommandTag, error) {
	tq := translateSQLite(q)
	res, err := t.tx.ExecContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return pgconn.CommandTag{}, mapSQLiteErr(err)
	}
	n, _ := res.RowsAffected()
	return pgconn.NewCommandTag(fmt.Sprintf("OK %d", n)), nil
}
func (t *sqlTx) Query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	tq := translateSQLite(q)
	rows, err := t.tx.QueryContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return nil, mapSQLiteErr(err)
	}
	return newSQLRows(rows), nil
}
func (t *sqlTx) QueryRow(ctx context.Context, q string, args ...any) pgx.Row {
	tq := translateSQLite(q)
	rows, err := t.tx.QueryContext(ctx, tq, encodeArgs(args)...)
	if err != nil {
		return &sqlRow{err: mapSQLiteErr(err)}
	}
	return &sqlRow{rows: newSQLRows(rows)}
}
func (t *sqlTx) Conn() *pgx.Conn { return nil }

// ---- In-process LISTEN/NOTIFY pubsub & advisory locks for SQLite/libSQL ----

type Notification struct {
	Channel string
	Payload string
}

type notifyHub struct {
	mu   sync.RWMutex
	subs map[string]map[chan Notification]struct{}
}

func newNotifyHub() *notifyHub {
	return &notifyHub{subs: map[string]map[chan Notification]struct{}{}}
}

func (h *notifyHub) Publish(channel, payload string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs[channel] {
		select {
		case ch <- Notification{Channel: channel, Payload: payload}:
		default:
		}
	}
}

func (h *notifyHub) Subscribe(channels ...string) (<-chan Notification, func()) {
	ch := make(chan Notification, 64)
	h.mu.Lock()
	for _, name := range channels {
		if h.subs[name] == nil {
			h.subs[name] = map[chan Notification]struct{}{}
		}
		h.subs[name][ch] = struct{}{}
	}
	h.mu.Unlock()
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			h.mu.Lock()
			for _, name := range channels {
				delete(h.subs[name], ch)
			}
			h.mu.Unlock()
			close(ch)
		})
	}
	return ch, cancel
}

type advisoryLocks struct {
	mu   sync.Mutex
	held map[int64]bool
}

func newAdvisoryLocks() *advisoryLocks {
	return &advisoryLocks{held: map[int64]bool{}}
}

func (l *advisoryLocks) TryLock(key int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[key] {
		return false
	}
	l.held[key] = true
	return true
}

func (l *advisoryLocks) Unlock(key int64) {
	l.mu.Lock()
	delete(l.held, key)
	l.mu.Unlock()
}


func tsMatch(doc, q string) bool {
	ld := strings.ToLower(doc)
	lq := strings.ToLower(strings.TrimSpace(q))
	if ld == "" || lq == "" {
		return false
	}
	// Handle Postgres OR query: 'foo' | 'bar'
	if strings.Contains(lq, "|") {
		for _, part := range strings.Split(lq, "|") {
			tok := strings.Trim(strings.TrimSpace(part), "\x27\"")
			if tok != "" && strings.Contains(ld, tok) {
				return true
			}
		}
		return false
	}
	// Handle Postgres AND query ('foo' & 'bar') or space-separated terms
	lq = strings.ReplaceAll(lq, "&", " ")
	terms := strings.Fields(lq)
	if len(terms) == 0 {
		return false
	}
	for _, t := range terms {
		tok := strings.Trim(t, "\x27\"()")
		if tok != "" && !strings.Contains(ld, tok) {
			return false
		}
	}
	return true
}

func tsRank(doc, q string) float64 {
	ld := strings.ToLower(doc)
	lq := strings.ToLower(strings.TrimSpace(q))
	if ld == "" || lq == "" {
		return 0
	}
	lq = strings.NewReplacer("|", " ", "&", " ", "\x27", " ", "\"", " ").Replace(lq)
	terms := strings.Fields(lq)
	if len(terms) == 0 {
		return 0
	}
	hits := 0
	for _, t := range terms {
		if strings.Contains(ld, t) {
			hits++
		}
	}
	return float64(hits) / float64(len(terms))
}
