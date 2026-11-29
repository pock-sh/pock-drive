package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

func bomb(prefix, suffix string, n int) []byte {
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

func dbTools(t *testing.T) (*tools, []string) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tl := &tools{s: &core.Service{Databases: &core.Databases{}}}
	tl.register(srv)
	var names []string
	for name := range tl.direct {
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) < 7 {
		t.Fatalf("%d database tools", len(names))
	}
	return tl, names
}

// Every database tool (each one directDB dispatches; TestDatabaseToolsDirect
// holds that every listed one is) reads its arguments only through
// core.DecodeDatabaseRequest: arguments over the cap, and a list bomb
// under it, are refused before they are decoded, the heap all but
// unmoved. A tool that decoded its arguments any other way fails here.
func TestDatabaseToolsBodyCap(t *testing.T) {
	tl, names := dbTools(t)
	over := bomb(`{"id":"00000000-0000-0000-0000-000000000001","sql":"select 1","params":{"p":[`, `]}}`, 8<<20)
	lists := bomb(`{"id":"00000000-0000-0000-0000-000000000001","operation_id":"o","statements":[`, `]}`, 900<<10)
	for _, name := range names {
		var err error
		total, live := allocs(func() { _, err = tl.direct[name](context.Background(), core.Actor{}, over) })
		t.Logf("%s, %d MiB of arguments: allocated %d KiB, live %+d KiB: %v", name, len(over)>>20, total>>10, live>>10, err)
		if !errors.Is(err, core.ErrRequestTooLarge) {
			t.Errorf("%s: %v, want request_too_large", name, err)
		}
		if total > 4<<20 || live > 1<<20 {
			t.Errorf("%s: allocated %d KiB, %+d KiB live after", name, total>>10, live>>10)
		}
		if name == "database_run" || name == "database_create" || name == "database_set_statements" {
			total, live = allocs(func() { _, err = tl.direct[name](context.Background(), core.Actor{}, lists) })
			t.Logf("%s, %d KiB list of {}: allocated %d KiB, live %+d KiB: %v", name, len(lists)>>10, total>>10, live>>10, err)
			if !errors.Is(err, core.ErrRequestTooLarge) || total > 4<<20 || live > 1<<20 {
				t.Errorf("%s (list): %v, allocated %d KiB, %+d KiB live", name, err, total>>10, live>>10)
			}
		}
	}
}

// The MCP endpoint itself: a tools/call body over the cap that names a
// database tool is refused (413) after reading at most the cap, whichever
// database tool it names; one that names it only past the cap is refused
// by directDB too once it has read on (up to the SDK's 4 MiB limit, which
// refuses what is larger). None is decoded; none reaches the SDK's parse.
func TestDatabaseMCPBodyCap(t *testing.T) {
	_, names := dbTools(t)
	svc := &core.Service{Databases: &core.Databases{}}
	h := Handler(svc, func(context.Context, string, *http.Request) (core.Actor, error) {
		return core.Actor{User: &core.User{ID: uuid.New()}}, nil
	})
	post := func(body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer t")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	args := `{"id":"00000000-0000-0000-0000-000000000001","sql":"select 1","params":{"p":[`
	for _, name := range names {
		body := bomb(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args, `]}}}}`, 8<<20)
		var rec *httptest.ResponseRecorder
		total, live := allocs(func() { rec = post(body) })
		t.Logf("%s, %d MiB body: %d, allocated %d KiB, live %+d KiB", name, len(body)>>20, rec.Code, total>>10, live>>10)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d %.200s, want 413", name, rec.Code, rec.Body.String())
		}
		if total > 4<<20 || live > 1<<20 {
			t.Errorf("%s: allocated %d KiB, %+d KiB live after", name, total>>10, live>>10)
		}
	}
	// The name after the arguments, past what directDB reads.
	for _, size := range []int{8 << 20, 2 << 20} {
		body := bomb(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"arguments":`+args, `]}},"name":"database_query"}}`, size)
		var rec *httptest.ResponseRecorder
		total, live := allocs(func() { rec = post(body) })
		t.Logf("name last, %d MiB body: %d %.160s, allocated %d KiB, live %+d KiB", size>>20, rec.Code, rec.Body.String(), total>>10, live>>10)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("name last, %d MiB: %d %.300s, want 413", size>>20, rec.Code, rec.Body.String())
		}
		// At most the SDK's limit read, about twice over (the SDK's own
		// read of an 8 MiB body, refused at 4 MiB, included).
		if read := min(int64(size), 4<<20); total > 3*read+1<<20 || live > 1<<20 {
			t.Errorf("name last, %d MiB: allocated %d KiB, %+d KiB live after", size>>20, total>>10, live>>10)
		}
	}
}

// A database tool call under the cap that directDB does not answer (here:
// an id longer than it takes) reaches the SDK, and is answered by dbSwitch
// before the SDK's own handler decodes its arguments against the schema
// (the typed handler would expand a list into maps first). The arguments
// here are also mistyped (operation_id a number): had the SDK decoded them
// it would refuse them against the schema, not answer with dbSwitch's
// refusal (which alone names the size limit).
func TestDatabaseMCPSDKPath(t *testing.T) {
	svc := &core.Service{Databases: &core.Databases{}}
	h := Handler(svc, func(context.Context, string, *http.Request) (core.Actor, error) {
		return core.Actor{User: &core.User{ID: uuid.New()}}, nil
	})
	id := `"` + strings.Repeat("i", 300) + `"`
	for _, args := range []string{`"operation_id":"o"`, `"operation_id":5`} {
		body := bomb(`{"jsonrpc":"2.0","id":`+id+`,"method":"tools/call","params":{"name":"database_run","arguments":{"id":"x",`+args+`,"statements":[{"name":"a","param_sets":[`, `]}]}}}`, 600<<10)
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer t")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := fmt.Sprintf("in a POST of its own (one tools/call request) of at most %d bytes", svc.Databases.Limits.BodyBytes()+rpcEnvelope)
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: %d %.300s, want dbSwitch's refusal", args, rec.Code, rec.Body.String())
		}
	}
}

// A body that names no database tool may be larger than the database cap:
// it goes on to the SDK whole.
func TestDatabaseMCPOtherToolsPass(t *testing.T) {
	var got int
	tl := &tools{s: &core.Service{Databases: &core.Databases{}}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		got = b.Len()
	})
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write_text_file","arguments":{"name":"a.txt","content":"` +
		strings.Repeat(`x \"database_y\" `, 200_000) + `"}}}`)
	tl.directDB(next).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body)))
	if got != len(body) {
		t.Fatalf("the SDK got %d of %d bytes", got, len(body))
	}
}

func TestNamesDBTool(t *testing.T) {
	for body, want := range map[string]bool{
		`{"params":{"name":"database_query"}}`:   true,
		`{"params":{"name": "database_run"`:      true,
		`{"content":"see \"database_query\""}`:   false,
		`{"content":"a database_query"}`:         false,
		`{"content":"\\"}, "database_x":1}`:      true,
		`{"params":{"name":"search","x":"db_"}}`: false,
	} {
		if got := namesDBTool([]byte(body)); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

// The decoded argument types (params as raw JSON) take exactly the fields
// the listed schemas describe.
func TestDatabaseToolWireTypes(t *testing.T) {
	fields := func(v any) []string {
		var out []string
		rt := reflect.TypeOf(v)
		for i := range rt.NumField() {
			name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
			out = append(out, name)
		}
		slices.Sort(out)
		return out
	}
	for _, pair := range [][2]any{{dbQueryIn{}, dbQueryWire{}}, {dbRunIn{}, dbRunWire{}}, {dbCallIn{}, dbCallWire{}}} {
		if a, b := fields(pair[0]), fields(pair[1]); !slices.Equal(a, b) {
			t.Errorf("%T %v, %T %v", pair[0], a, pair[1], b)
		}
	}
	var w dbRunWire
	if err := json.Unmarshal([]byte(`{"statements":[{"name":"a","params":{"x":1},"param_sets":[{"y":2}]}]}`), &w); err != nil ||
		string(w.Statements[0].Params) != `{"x":1}` || string(w.Statements[0].ParamSets[0]) != `{"y":2}` {
		t.Fatalf("%+v %v", w, err)
	}
}
