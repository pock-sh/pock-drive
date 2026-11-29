package sqlitedb

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The web app's project page (web/src/viewers/project) reads a project file
// with the one statement in project.sql, through the databases API. This runs
// that same text the way the API does (read-only check, Read mode, the
// drive's limits) against the project schema 1.0 (testdata/project-schema-1.0.sql,
// a copy of pock-projects schema/create.sql) holding the fictional Avengers
// Tower, and against an empty project file.

func projectSQL(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "viewers", "project", "project.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var keep []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func projectFile(t *testing.T, scripts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "project.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range append([]string{"project-schema-1.0.sql"}, scripts...) {
		b, err := os.ReadFile(filepath.Join("testdata", s))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return path
}

func readProject(t *testing.T, path string) map[string]any {
	t.Helper()
	q := projectSQL(t)
	if err := CheckReadOnly(q); err != nil {
		t.Fatalf("project.sql is not read-only: %v", err)
	}
	ctx := context.Background()
	d, err := Open(ctx, path, Read, testLimits, false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	res, err := d.Query(ctx, q, nil, BlobsBase64)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Columns) != 1 || res.Columns[0] != "page" || len(res.Rows) != 1 {
		t.Fatalf("want one row with a page column, got %v %d rows", res.Columns, len(res.Rows))
	}
	cell, ok := res.Rows[0][0].(string)
	if !ok {
		t.Fatalf("page is %T, want text", res.Rows[0][0])
	}
	var page map[string]any
	if err := json.Unmarshal([]byte(cell), &page); err != nil {
		t.Fatalf("page is not JSON: %v", err)
	}
	return page
}

func TestProjectPageQuery(t *testing.T) {
	page := readProject(t, projectFile(t, "avengers-tower.sql"))
	get := func(v any, path ...any) any {
		for _, p := range path {
			switch k := p.(type) {
			case string:
				m, _ := v.(map[string]any)
				v = m[k]
			case int:
				a, _ := v.([]any)
				if k >= len(a) {
					return nil
				}
				v = a[k]
			}
		}
		return v
	}
	for _, c := range []struct {
		path []any
		want any
	}{
		{[]any{"manifest", "revision"}, 2.0},
		{[]any{"project", "name"}, "Avengers Tower"},
		{[]any{"project", "address", 0}, "200 Park Avenue"},
		{[]any{"project", "address", 2}, "New York"},
		{[]any{"project", "tags", 0}, "example"},
		{[]any{"folder_id"}, "01a1ee06-5500-7000-8000-000000000006"},
		{[]any{"model", "storage"}, "drive"},
		{[]any{"model", "node_id"}, "01a1ee0b-0e07-7000-8000-000000000001"},
		{[]any{"floors", 1, "name"}, "Level 41 Hangar"},
		{[]any{"floors", 1, "number"}, 41.0},
		{[]any{"bands", 0, "max_y"}, 154.2},
		{[]any{"spaces", 0, "floors", 0}, "at-l41"},
		{[]any{"references", 0, "name"}, "Level 41 plan"},
		{[]any{"references", 0, "floors", 0}, "at-l41"},
		{[]any{"changes", 0, "revision"}, 2.0},
		{[]any{"changes", 0, "type"}, "updated"},
	} {
		if got := get(page, c.path...); got != c.want {
			t.Errorf("%v = %#v, want %#v", c.path, got, c.want)
		}
	}
	// Nested values are JSON, not JSON-in-a-string.
	if _, ok := page["floors"].([]any); !ok {
		t.Errorf("floors is %T, want an array", page["floors"])
	}
}

func TestProjectPageQueryEmptyFile(t *testing.T) {
	page := readProject(t, projectFile(t))
	if page["project"] != nil || page["model"] != nil {
		t.Errorf("empty file: project %v model %v, want null", page["project"], page["model"])
	}
	for _, k := range []string{"floors", "bands", "spaces", "deliverables", "media", "reviews", "references", "changes"} {
		if a, ok := page[k].([]any); !ok || len(a) != 0 {
			t.Errorf("empty file: %s = %#v, want []", k, page[k])
		}
	}
}
