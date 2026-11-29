package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func bodyBomb(prefix, suffix string, n int) []byte {
	var b bytes.Buffer
	b.WriteString(prefix)
	for b.Len() < n-len(suffix)-3 {
		b.WriteString(`{},`)
	}
	b.WriteString(`{}`)
	b.WriteString(suffix)
	return b.Bytes()
}

func allocs(f func()) (total, live int64) {
	var m0, m1, m2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	f()
	runtime.ReadMemStats(&m1)
	runtime.GC()
	runtime.ReadMemStats(&m2)
	return int64(m1.TotalAlloc - m0.TotalAlloc), int64(m2.HeapAlloc) - int64(m0.HeapAlloc)
}

func TestDatabaseBodyBytes(t *testing.T) {
	for _, tc := range []struct {
		params int
		want   int64
	}{{0, 1 << 20}, {256 << 10, 1 << 20}, {64 << 10, 832 << 10}, {4 << 20, 1 << 20}} {
		if got := (DatabaseLimits{MaxParamsBytes: tc.params}).BodyBytes(); got != tc.want {
			t.Errorf("params %d: cap %d, want %d", tc.params, got, tc.want)
		}
	}
}

// The shared reader of database bodies (DecodeDatabaseRequest), for every
// request type that has a list: a body over the cap, and one under it that
// is a list of a few hundred thousand empty objects, are both refused
// before they are decoded, with the heap all but unmoved; a large value
// inside params (raw JSON, checked by its size later) is not expanded.
func TestDecodeDatabaseRequestBounded(t *testing.T) {
	s := &Service{Databases: &Databases{}}
	ctx := context.Background()
	type stmts struct {
		Statements []DBStatementIn  `json:"statements"`
		Operations *[]DBOperationIn `json:"operations"`
	}
	cases := []struct {
		name           string
		v              func() any
		prefix, suffix string
	}{
		{"transaction calls", func() any { return &DBTransactionIn{} }, `{"operation_id":"o","statements":[`, `]}`},
		{"transaction param sets", func() any { return &DBTransactionIn{} }, `{"operation_id":"o","statements":[{"name":"a","param_sets":[`, `]}]}`},
		{"edits", func() any { return &DBEditsIn{} }, `{"operation_id":"o","edits":[`, `]}`},
		{"create statements", func() any { return &DBCreateIn{} }, `{"name":"a.sqlite","statements":[`, `]}`},
		{"set statements", func() any { return &stmts{} }, `{"statements":[`, `]}`},
		{"operation steps", func() any { return &stmts{} }, `{"statements":[],"operations":[{"name":"o","steps":[`, `]}]}`},
	}
	for _, tc := range cases {
		for _, size := range []int{8 << 20, 900 << 10} {
			body := bodyBomb(tc.prefix, tc.suffix, size)
			var err error
			total, live := allocs(func() { err = s.DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, bytes.NewReader(body), tc.v()) })
			t.Logf("%s, %d KiB: allocated %d KiB, live %+d KiB: %v", tc.name, len(body)>>10, total>>10, live>>10, err)
			if !errors.Is(err, ErrRequestTooLarge) {
				t.Errorf("%s, %d KiB: %v, want request_too_large", tc.name, len(body)>>10, err)
			}
			if total > 4<<20 || live > 1<<20 {
				t.Errorf("%s, %d KiB: allocated %d KiB, %+d KiB live after", tc.name, len(body)>>10, total>>10, live>>10)
			}
		}
	}
	// Inside params, a list is raw JSON: copied, not expanded, and left to
	// the params size check.
	body := bodyBomb(`{"operation_id":"o","statements":[{"name":"a","params":{"p":[`, `]}}]}`, 900<<10)
	var in DBTransactionIn
	total, _ := allocs(func() {
		if err := s.DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, bytes.NewReader(body), &in); err != nil {
			t.Fatal(err)
		}
	})
	if len(in.Statements) != 1 || len(in.Statements[0].Params) < 800<<10 || total > 6<<20 {
		t.Fatalf("params: %d calls, %d bytes of params, allocated %d KiB", len(in.Statements), len(in.Statements[0].Params), total>>10)
	}
	// What the limits allow decodes: max_statements calls with max_bulk
	// param sets between them.
	var b strings.Builder
	b.WriteString(`{"operation_id":"o","statements":[`)
	for i := range 100 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"a","param_sets":[` + strings.Repeat(`{"x":1},`, 49) + `{"x":1}]}`)
	}
	b.WriteString(`]}`)
	in = DBTransactionIn{}
	if err := s.DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, strings.NewReader(b.String()), &in); err != nil || len(in.Statements) != 100 {
		t.Fatalf("a request at the limits: %v (%d calls)", err, len(in.Statements))
	}
	// Unknown fields and malformed bodies are the decoder's to refuse.
	for _, bad := range []string{`{"nope":[{},{}]}`, `{"statements":[`, `[1,2]`} {
		if err := s.DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, strings.NewReader(bad), &DBTransactionIn{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want invalid", bad, err)
		}
	}
	// No body is the zero value; off, nothing is read.
	if err := s.DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, strings.NewReader("  "), &DBTransactionIn{}); err != nil {
		t.Fatal(err)
	}
	if err := (&Service{}).DecodeDatabaseRequest(ctx, Actor{}, DBSlotWrite, nil, strings.NewReader("{}"), &DBTransactionIn{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("switched off: %v", err)
	}
}

// The body is decoded holding its slot: with the caller's share of the
// gate taken, a write body waits (here: is refused, the queue being
// empty), and a body with no slot does not.
func TestDecodeDatabaseRequestTakesSlot(t *testing.T) {
	d := &Databases{copies: newDBGate(1, 0, 50*time.Millisecond), reads: newDBGate(1, 0, 50*time.Millisecond)}
	s := &Service{Databases: d}
	a := Actor{User: &User{ID: uuid.New()}}
	ctx := context.Background()
	release, err := d.copies.acquire(ctx, dbActorKey(a))
	if err != nil {
		t.Fatal(err)
	}
	var retry *RunRetry
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, nil, strings.NewReader(`{"statements":[]}`), &DBTransactionIn{}); !errors.As(err, &retry) {
		t.Fatalf("a write body decoded with its slot taken: %v", err)
	}
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotRead, nil, strings.NewReader(`{"sql":"select 1"}`), &DBQueryIn{}); err != nil {
		t.Fatalf("a read body (its own gate): %v", err)
	}
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotNone, nil, strings.NewReader(`{"protected":true}`), &DBSettingsIn{}); err != nil {
		t.Fatalf("a body with no slot: %v", err)
	}
	release()
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, nil, strings.NewReader(`{"statements":[]}`), &DBTransactionIn{}); err != nil {
		t.Fatalf("the slot free again: %v", err)
	}
	// It is released after decoding: the next one takes it again.
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, nil, strings.NewReader(`{"statements":[]}`), &DBTransactionIn{}); err != nil {
		t.Fatalf("a second decode: %v", err)
	}
}

// The caller's right is checked before the body takes a slot: a caller
// without access is refused as such (not queued, not busy) and never holds
// one, even with every slot taken; with access the body is decoded under
// its slot as before. A body with no slot to take needs no check here (the
// work checks).
func TestDecodeDatabaseRequestAccessFirst(t *testing.T) {
	d := &Databases{copies: newDBGate(1, 0, 50*time.Millisecond)}
	s := &Service{Databases: d}
	a := Actor{User: &User{ID: uuid.New()}}
	ctx := context.Background()
	body := `{"statements":[]}`
	var slotsAtCheck []int
	deny := func(context.Context) error {
		slotsAtCheck = append(slotsAtCheck, len(d.copies.slots))
		return Forbidden(a)
	}
	allow := func(context.Context) error { slotsAtCheck = append(slotsAtCheck, len(d.copies.slots)); return nil }
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, deny, strings.NewReader(body), &DBTransactionIn{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("no access: %v, want forbidden", err)
	}
	other, err := d.copies.acquire(ctx, "someone-else")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, deny, strings.NewReader(body), &DBTransactionIn{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("no access, every slot taken: %v, want forbidden", err)
	}
	other()
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, allow, strings.NewReader(body), &DBTransactionIn{}); err != nil {
		t.Fatal(err)
	}
	if want := []int{0, 1, 0}; !slices.Equal(slotsAtCheck, want) {
		t.Fatalf("slots taken when access was checked: %v, want %v (none of the caller's own)", slotsAtCheck, want)
	}
	if len(d.copies.slots) != 0 {
		t.Fatal("a slot leaked")
	}
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotNone, deny, strings.NewReader(`{"protected":true}`), &DBSettingsIn{}); err != nil {
		t.Fatalf("no slot: %v", err)
	}
}

// The queue time a commit records (Admin › Databases) is the request's
// wait for its slot, though that wait was at decoding, before the commit
// reused the slot at once.
func TestDBQueueTimeFromDecode(t *testing.T) {
	d := &Databases{copies: newDBGate(1, 4, 2*time.Second)}
	s := &Service{Databases: d}
	a := Actor{User: &User{ID: uuid.New()}}
	other, err := d.copies.acquire(context.Background(), "someone-else")
	if err != nil {
		t.Fatal(err)
	}
	ctx, done := HoldDatabaseSlots(context.Background())
	time.AfterFunc(150*time.Millisecond, other)
	if err := s.DecodeDatabaseRequest(ctx, a, DBSlotWrite, nil, strings.NewReader(`{"statements":[]}`), &DBTransactionIn{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	release, queued, err := d.copies.takeQueued(ctx, dbActorKey(a))
	if err != nil || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("the commit's take: %v after %s, want the decode's slot at once", err, time.Since(start))
	}
	release()
	if queued < 140*time.Millisecond || queued > 2*time.Second {
		t.Fatalf("queued %s, want the ~150ms the request waited at decoding", queued)
	}
	done()
	// No holder: the wait is the call's own.
	release, queued, err = d.copies.takeQueued(context.Background(), dbActorKey(Actor{User: &User{ID: uuid.New()}}))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if queued > 50*time.Millisecond {
		t.Fatalf("a free slot queued %s", queued)
	}
}

// The list count follows what decoding would build: raw JSON, unknown
// fields and mistyped values are skipped; maps and interfaces count.
func TestDBListItemsOver(t *testing.T) {
	type in struct {
		List  []int           `json:"list"`
		Raw   json.RawMessage `json:"raw"`
		Map   map[string]int  `json:"map"`
		Any   any             `json:"any"`
		Inner *struct {
			L []string `json:"l"`
		} `json:"inner"`
	}
	for _, tc := range []struct {
		body string
		over bool
	}{
		{`{"list":[1,2,3]}`, false},
		{`{"list":[1,2,3,4]}`, true},
		{`{"LIST":[1,2,3,4]}`, true}, // matched as encoding/json does
		{`{"raw":[1,2,3,4,5,6]}`, false},
		{`{"nope":[1,2,3,4,5,6]}`, false},
		{`{"list":{"a":[1,2,3,4,5]}}`, false},
		{`{"map":{"a":1,"b":2,"c":3,"d":4}}`, true},
		{`{"any":[[1],[2]]}`, true},
		{`{"inner":{"l":["a","b","c","d"]}}`, true},
		{`{"inner":null,"list":[1]}`, false},
	} {
		if got := dbListItemsOver([]byte(tc.body), reflect.TypeOf(&in{}), 3); got != tc.over {
			t.Errorf("%s: over %v, want %v", tc.body, got, tc.over)
		}
	}
}

// The edits route's check before its slot (DBRightEditRows) is exactly what
// DatabaseEdits needs before it reads the settings: read, and edit rows
// under some setting (write, or the manage right). It admits no viewer to
// the slot and refuses no one the real check would let edit.
func TestDBEditRowsRightExact(t *testing.T) {
	actors := []Actor{
		{User: &User{ID: uuid.New(), Kind: "person"}},
		{User: &User{ID: uuid.New(), Kind: "service"}},
		{User: &User{ID: uuid.New(), Kind: "service", Capabilities: Capabilities{ManageDatabases: true}}},
	}
	s := &Service{}
	for _, a := range actors {
		for bits := range 8 {
			c := Can{Read: bits&1 != 0, Write: bits&2 != 0, Manage: bits&4 != 0}
			real := false
			for _, st := range []dbSettings{{}, {protected: true}, {protected: true, editorsEditRows: true}, {editorsEditRows: true}} {
				real = real || (c.Read && s.dbCan(a, &Node{Can: c}, st).EditRows)
			}
			if got := dbEditRowsRight(a, c); got != real {
				t.Errorf("%s %+v: checked %v before the slot, the edit allows %v", a.User.Kind, c, got, real)
			}
		}
	}
}
