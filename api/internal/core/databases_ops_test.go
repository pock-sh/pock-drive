package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// planTest is a registry and a caller for planning tests: no Postgres
// (operations name no principals).
func planTest() (*Service, Actor, *Node) {
	s := &Service{Databases: &Databases{Limits: DefaultDatabaseLimits()}}
	return s, Actor{User: &User{ID: uuid.New()}}, &Node{Can: Can{Read: true, Write: true}}
}

// plan decodes and plans calls as DatabaseTransaction does.
func plan(s *Service, a Actor, n *Node, in []DBCallIn, sts []DBStatement, ops []DBOperation) (*dbPlan, error) {
	calls, _, err := s.decodeCalls(in)
	if err != nil {
		return nil, err
	}
	return s.planCalls(context.Background(), a, n, calls, sts, ops)
}

func emptySets(n int) json.RawMessage {
	return json.RawMessage(`{"x":1,"s":[` + strings.TrimSuffix(strings.Repeat(`{},`, n), ",") + `]}`)
}

func wantBulkRefusal(t *testing.T, err error) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != ErrInvalid || !strings.Contains(e.Msg, "runs at most 5000 statements") || e.Extra["statement_index"] != 0 {
		t.Fatalf("got %v, want the max_bulk refusal of statement 1", err)
	}
}

// An operation's each steps count against max_bulk: 2 steps over 2500
// sets is the limit; one set more is refused, naming the call. A list far
// past it (as many empty sets as 256 KiB of params holds) is refused before
// its sets are decoded: the heap all but unmoved.
func TestPlanCallsOperationBulk(t *testing.T) {
	s, a, n := planTest()
	sts := []DBStatement{{Name: "put", SQL: "INSERT INTO t VALUES (:x)", Params: []string{"x"}}}
	ops := []DBOperation{{Name: "fill", Params: []string{"s", "x"}, Steps: []DBOpStep{{Statement: "put", Each: "s"}, {Statement: "put", Each: "s"}}}}
	call := func(sets int) []DBCallIn {
		raw := `{"x":1,"s":[` + strings.TrimSuffix(strings.Repeat(`{"x":2},`, sets), ",") + `]}`
		return []DBCallIn{{Operation: "fill", Params: json.RawMessage(raw)}}
	}
	p, err := plan(s, a, n, call(2500), sts, ops)
	if err != nil || p.runs != 5000 || len(p.steps) != 5000 {
		t.Fatalf("at the limit: %v", err)
	}
	_, err = plan(s, a, n, call(2501), sts, ops)
	wantBulkRefusal(t, err)

	big := []DBCallIn{{Operation: "fill", Params: emptySets((256<<10 - 20) / 3)}}
	calls, _, err := s.decodeCalls(big)
	if err != nil {
		t.Fatal(err)
	}
	total, _ := allocs(func() { _, err = s.planCalls(context.Background(), a, n, calls, sts, ops) })
	t.Logf("%d bytes of empty sets: allocated %d KiB planning: %v", len(big[0].Params), total>>10, err)
	wantBulkRefusal(t, err)
	if total > 2<<20 {
		t.Fatalf("planning allocated %d KiB before refusing", total>>10)
	}
}

// The review's shape: a statement of 999 params, an operation of 100 each
// steps over one param, and as many empty sets as 256 KiB holds (8.7M
// executions). It is refused at once, not after counting every one.
func TestPlanCallsOperationBulkRefusedFast(t *testing.T) {
	s, a, n := planTest()
	params := make([]string, 999)
	for i := range params {
		params[i] = fmt.Sprintf("p%d", i)
	}
	sts := []DBStatement{{Name: "wide", SQL: "INSERT INTO t VALUES (:p0)", Params: params}}
	op := DBOperation{Name: "burn", Params: append([]string{"s"}, params...)}
	for range 100 {
		op.Steps = append(op.Steps, DBOpStep{Statement: "wide", Each: "s"})
	}
	raw := `{"s":[` + strings.TrimSuffix(strings.Repeat(`{},`, 84_000), ",") + `]`
	for _, k := range params {
		raw += `,"` + k + `":1`
	}
	in := []DBCallIn{{Operation: "burn", Params: json.RawMessage(raw + `}`)}}
	if len(in[0].Params) > s.Databases.Limits.MaxParamsBytes {
		t.Fatalf("params are %d bytes", len(in[0].Params))
	}
	start := time.Now()
	_, err := plan(s, a, n, in, sts, []DBOperation{op})
	took := time.Since(start)
	t.Logf("refused after %s: %v", took, err)
	wantBulkRefusal(t, err)
	if took > 2*time.Second {
		t.Fatalf("refused after %s", took)
	}
}

// A statement's param sets are counted before their bytes are.
func TestPlanCallsStatementBulk(t *testing.T) {
	s, a, n := planTest()
	sts := []DBStatement{{Name: "put", SQL: "INSERT INTO t VALUES (:x)", Params: []string{"x"}}}
	sets := func(k int) []json.RawMessage {
		out := make([]json.RawMessage, k)
		for i := range out {
			out[i] = json.RawMessage(`{"x":1}`)
		}
		return out
	}
	if _, err := plan(s, a, n, []DBCallIn{{Name: "put", ParamSets: sets(5000)}}, sts, nil); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	_, err := plan(s, a, n, []DBCallIn{{Name: "put", ParamSets: sets(5001)}}, sts, nil)
	wantBulkRefusal(t, err)
}

// The write's log entry is checked at planning: one call each of more
// distinct statements than a log entry names is refused before it runs.
func TestPlanCallsLogCheck(t *testing.T) {
	s, a, n := planTest()
	var sts []DBStatement
	var in []DBCallIn
	for i := range dbLogMaxNames + 1 {
		name := fmt.Sprintf("s%d", i)
		sts = append(sts, DBStatement{Name: name, SQL: "INSERT INTO t VALUES (1)"})
		in = append(in, DBCallIn{Name: name})
	}
	if _, err := plan(s, a, n, in[:dbLogMaxNames], sts, nil); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	_, err := plan(s, a, n, in, sts, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != ErrInvalid || e.Extra["limit"] != "max_log_names" {
		t.Fatalf("over the log's name cap: %v, want refused at planning", err)
	}
}

// The review's shape: one item whose first, overwritten key holds a number
// no float64 holds ({"x":1e400,"x":2}). The item decodes (numbers stay
// text, the last key wins), so the count before decoding must count it and
// every item after it: 20,001 sets over 2 each steps is refused, not
// planned as 40,002 executions.
func TestPlanCallsOperationBulkHugeNumber(t *testing.T) {
	s, a, n := planTest()
	sts := []DBStatement{{Name: "put", SQL: "INSERT INTO t VALUES (:x)", Params: []string{"x"}}}
	ops := []DBOperation{{Name: "fill", Params: []string{"s", "x"}, Steps: []DBOpStep{{Statement: "put", Each: "s"}, {Statement: "put", Each: "s"}}}}
	raw := `{"x":1,"s":[{"x":1e400,"x":2},` + strings.TrimSuffix(strings.Repeat(`{"x":2},`, 20000), ",") + `]}`
	if len(raw) > s.Databases.Limits.MaxParamsBytes {
		t.Fatalf("params %d bytes", len(raw))
	}
	p, err := plan(s, a, n, []DBCallIn{{Operation: "fill", Params: json.RawMessage(raw)}}, sts, ops)
	if p != nil {
		t.Fatalf("planned %d executions (max_bulk %d)", len(p.steps), s.Databases.Limits.MaxBulk)
	}
	wantBulkRefusal(t, err)
}

// The count before decoding (dbArrayLen) agrees with the decoding
// (opParams) on every array the decoding accepts, and refuses what it
// cannot count rather than counting it low.
func TestDBArrayLenAgreesWithDecoding(t *testing.T) {
	op := DBOperation{Name: "fill", Params: []string{"s"}, Steps: []DBOpStep{{Statement: "put", Each: "s"}}}
	for _, tc := range []struct {
		raw     string
		n       int
		countOK bool // the count succeeds
	}{
		{`[{"x":1e400,"x":2},{"x":2}]`, 2, true},
		{`[{"x":1e400},{}]`, 2, true}, // counted; the decoding refuses the number
		{`[1e400,{}]`, 2, true},
		{`[{"x":-1e-400,"x":1},{"y":123456789012345678901234567890}]`, 2, true},
		{`[{"a":1,"a":2},{"b":3,"b":"x"}]`, 2, true},
		{`[{"a":{"$blob":"AA=="}},{"a":[1,[2,{"b":"]"}]]},{}]`, 3, true},
		{`[{"s":"]},{[\"\\"},{"t":"\u005d,{"},{"u":"\\\""}]`, 3, true},
		{`[{},{},{}]`, 3, true},
		{`[null,{}]`, 2, true},
		{` [ ] `, 0, true},
		{`[]`, 0, true},
		{`null`, 0, true},
		{`{}`, 0, true},
		{`{"s":[{},{}]}`, 0, true},
		{`"[{},{}]"`, 0, true},
		{`5`, 0, true},
		{``, 0, true},
		{`[{}] [{}]`, 0, false},
		{`[{},{}] x`, 0, false},
		{`[{},{}`, 0, false},
		{`[{},]`, 0, false},
		{`[{"x":}]`, 0, false},
		{`[{"x":1e400 2}]`, 0, false},
	} {
		n, err := dbArrayLen(json.RawMessage(tc.raw))
		if (err == nil) != tc.countOK || (tc.countOK && n != tc.n) {
			t.Errorf("%s: counted %d (%v), want %d (ok %v)", tc.raw, n, err, tc.n, tc.countOK)
		}
		_, sets, derr := opParams(op, map[string]json.RawMessage{"s": json.RawMessage(tc.raw)})
		if tc.raw == `` {
			continue // a missing param: refused by opParams as missing
		}
		if derr == nil && (err != nil || n != len(sets["s"])) {
			t.Errorf("%s: decoded %d items, counted %d (%v)", tc.raw, len(sets["s"]), n, err)
		}
	}
}

// A count that fails refuses the call, and the executions an operation
// decodes to are checked against max_bulk again after decoding: with the
// count before it made to say 0, a call past max_bulk is still refused.
func TestPlanCallsOperationBulkRecheckedAfterDecoding(t *testing.T) {
	s, a, n := planTest()
	sts := []DBStatement{{Name: "put", SQL: "INSERT INTO t VALUES (:x)", Params: []string{"x"}}}
	ops := []DBOperation{{Name: "fill", Params: []string{"s", "x"}, Steps: []DBOpStep{{Statement: "put", Each: "s"}, {Statement: "put", Each: "s"}}}}
	call := func(sets int) []DBCallIn {
		raw := `{"x":1,"s":[` + strings.TrimSuffix(strings.Repeat(`{"x":2},`, sets), ",") + `]}`
		return []DBCallIn{{Operation: "fill", Params: json.RawMessage(raw)}}
	}
	saved := dbOpRuns
	t.Cleanup(func() { dbOpRuns = saved })
	dbOpRuns = func(DBOperation, map[string]json.RawMessage) (int, error) { return 0, nil }
	p, err := plan(s, a, n, call(2500), sts, ops)
	if err != nil || p.runs != 5000 || len(p.steps) != 5000 {
		t.Fatalf("at the limit, counted 0: %v", err)
	}
	p, err = plan(s, a, n, call(2501), sts, ops)
	if p != nil {
		t.Fatalf("counted 0: planned %d executions (max_bulk %d)", len(p.steps), s.Databases.Limits.MaxBulk)
	}
	wantBulkRefusal(t, err)

	// A count that fails is a refusal, not a low count.
	dbOpRuns = func(DBOperation, map[string]json.RawMessage) (int, error) {
		return 0, errf(ErrInvalid, "cannot count")
	}
	if p, err = plan(s, a, n, call(1), sts, ops); p != nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("a failed count: %v, want refused", err)
	}
}
