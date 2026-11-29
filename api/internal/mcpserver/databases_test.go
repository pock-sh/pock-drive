package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// Every database tool the server lists is answered by directDB (which
// streams its answer once, escaped, inside the request's slot hold): list
// the registry and fail on a database tool it does not dispatch.
func TestDatabaseToolsDirect(t *testing.T) {
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tl := &tools{s: &core.Service{Databases: &core.Databases{}}}
	tl.register(srv)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	list, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tool := range list.Tools {
		if !strings.HasPrefix(tool.Name, dbToolPrefix) {
			continue
		}
		n++
		if tl.direct[tool.Name] == nil {
			t.Errorf("%s is listed but not answered directly", tool.Name)
		}
	}
	if n < 7 || n != len(tl.direct) {
		t.Fatalf("%d database tools listed, %d dispatched", n, len(tl.direct))
	}
}

// Every database tool whose arguments take a slot checks the caller's right
// on its node first (addDBTool, core.DatabaseAccess), the right its work
// starts with, on the node its arguments name (dbTarget).
func TestDatabaseToolsCheckAccess(t *testing.T) {
	tl, _ := dbTools(t)
	want := map[string]core.DBRight{
		"database_describe": core.DBRightNone, "database_changes": core.DBRightNone,
		"database_query": core.DBRightRead, "database_run": core.DBRightWrite, "database_create": core.DBRightUpload,
		"database_set_statements": core.DBRightManage, "database_migrate": core.DBRightManage,
	}
	if len(tl.dbRights) != len(tl.direct) {
		t.Fatalf("%d rights for %d tools", len(tl.dbRights), len(tl.direct))
	}
	for name, right := range tl.dbRights {
		if r, ok := want[name]; !ok || r != right {
			t.Errorf("%s checks right %d, want %d", name, right, r)
		}
	}
	ctx := context.Background()
	id := uuid.New()
	root := uuid.New()
	a := core.Actor{Scope: &core.TokenScope{Root: &root}}
	for _, tc := range []struct {
		right core.DBRight
		args  string
		want  uuid.UUID
		ok    bool
	}{
		{core.DBRightWrite, `{"id":"` + id.String() + `","statements":[{"name":"a","param_sets":[{},{}]}]}`, id, true},
		{core.DBRightRead, `{"ID":"https://drive.example/n/` + id.String() + `","sql":"select 1"}`, id, true},
		{core.DBRightUpload, `{"folder_id":"` + id.String() + `","name":"a.sqlite"}`, id, true},
		{core.DBRightUpload, `{"name":"a.sqlite"}`, root, true},
		{core.DBRightManage, `{"id":"nope"}`, uuid.Nil, false},
		{core.DBRightManage, `{"id":`, uuid.Nil, false},
	} {
		got, ok, err := tl.dbTarget(ctx, a, tc.right, json.RawMessage(tc.args))
		if got != tc.want || ok != tc.ok || ok == (err != nil) {
			t.Errorf("%s: %s %v %v, want %s %v", tc.args, got, ok, err, tc.want, tc.ok)
		}
	}
}

// Arguments the check before the slot cannot read (here folder_id a
// number) are refused by it as invalid, so database_query's caller never
// takes a slot: DecodeDatabaseRequest returns the access check's error
// before it takes one. Skipping the check instead let the caller queue for
// a slot first.
func TestDatabaseToolMalformedTargetRefused(t *testing.T) {
	tl, _ := dbTools(t)
	right := tl.dbRights["database_query"]
	if right != core.DBRightRead {
		t.Fatalf("database_query checks right %d", right)
	}
	root := uuid.New()
	a := core.Actor{Scope: &core.TokenScope{Root: &root}}
	for _, args := range []string{
		`{"id":"` + uuid.New().String() + `","folder_id":0}`,
		`{"id":5,"sql":"select 1"}`,
		`["x"]`,
		`{"id":`,
	} {
		_, ok, err := tl.dbTarget(context.Background(), a, right, json.RawMessage(args))
		if ok || !errors.Is(err, core.ErrInvalid) {
			t.Errorf("%s: ok %v, %v, want refused as invalid before the slot", args, ok, err)
		}
	}
}

// The escaping writer: valid JSON string content, at most two bytes a byte
// for what JSON text holds (no raw control characters but newlines).
func TestJSONStringWriter(t *testing.T) {
	in := `{"a":"<b> & \"q\" \\ é"}` + "\n\t"
	var b bytes.Buffer
	bw := bufio.NewWriter(&b)
	_, _ = (&jsonString{w: bw}).Write([]byte(in))
	_ = bw.Flush()
	var back string
	if err := json.Unmarshal([]byte(`"`+b.String()+`"`), &back); err != nil || back != in {
		t.Fatalf("%q -> %q (%v)", in, back, err)
	}
	if b.Len() > 2*len(in) || strings.Contains(b.String(), "\\u003c") {
		t.Fatalf("escaped %d bytes to %d: %s", len(in), b.Len(), b.String())
	}
}
