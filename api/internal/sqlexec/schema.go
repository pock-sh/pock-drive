package sqlexec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

type Column struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	NotNull   bool    `json:"not_null"`
	Default   *string `json:"default"`
	PK        int     `json:"pk"`
	Generated bool    `json:"generated,omitempty"`
}

type ForeignKey struct {
	From  string `json:"from"`
	Table string `json:"table"`
	To    string `json:"to"`
}

// Table is a table or view of the file. A virtual table is listed (with
// its CREATE statement) but never read: no columns, no count, no preview.
type Table struct {
	Name         string       `json:"name"`
	Type         string       `json:"type"` // table | view
	SQL          string       `json:"sql"`
	Virtual      bool         `json:"virtual,omitempty"`
	Rows         *int64       `json:"rows"`
	Counted      bool         `json:"-"` // Rows is set (gob drops a pointer to 0)
	Columns      []Column     `json:"columns"`
	KeyColumns   []string     `json:"key_columns"`
	WithoutRowID bool         `json:"without_rowid,omitempty"`
	Strict       bool         `json:"strict,omitempty"`
	ForeignKeys  []ForeignKey `json:"foreign_keys"`
}

// FindTable finds a table or view by name.
func FindTable(tables []Table, name string) *Table {
	for i := range tables {
		if tables[i].Name == name {
			return &tables[i]
		}
	}
	return nil
}

func (t *Table) column(name string) *Column {
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// introspect reads tables and views from the file, under the authorizer
// like any other statement.
func introspect(ctx context.Context, db *sqlitedb.DB, counts bool) ([]Table, error) {
	res, err := db.Select(ctx, `SELECT name, type, coalesce(sql, '') FROM sqlite_schema
		WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY type, name`)
	if err != nil {
		return nil, err
	}
	tables := []Table{}
	for _, r := range res.Rows {
		t := Table{Name: r[0].(string), Type: r[1].(string), SQL: r[2].(string), Columns: []Column{}, ForeignKeys: []ForeignKey{}, KeyColumns: []string{}}
		if db.Virtual(t.Name) {
			// Asking for a virtual table's columns would load its module
			// (which the connection doesn't have: they come from nowhere).
			// A "view" row whose text creates a virtual table is one too.
			t.Virtual = true
			tables = append(tables, t)
			continue
		}
		if t.Type == "table" {
			l, err := db.Select(ctx, `SELECT wr, strict FROM pragma_table_list(:t) WHERE schema = 'main'`, sql.Named("t", t.Name))
			if err != nil {
				return nil, err
			}
			if len(l.Rows) == 1 {
				t.WithoutRowID, t.Strict = l.Rows[0][0] == int64(1), l.Rows[0][1] == int64(1)
			}
		}
		cols, err := db.Select(ctx, `SELECT name, coalesce(type, ''), "notnull", dflt_value, pk, hidden FROM pragma_table_xinfo(:t)`, sql.Named("t", t.Name))
		var se *sqlitedb.SQLError
		if err != nil && t.Type == "view" && errors.As(err, &se) {
			// A view over a virtual table has no columns without its
			// module ("no such module"); it is listed without them.
			tables = append(tables, t)
			continue
		}
		if err != nil {
			return nil, err
		}
		var pks []Column
		for _, c := range cols.Rows {
			hidden, _ := c[5].(int64)
			if hidden == 1 {
				continue
			}
			col := Column{Name: c[0].(string), Type: c[1].(string), NotNull: c[2] == int64(1), Generated: hidden >= 2}
			if d, ok := c[3].(string); ok {
				col.Default = &d
			}
			pk, _ := c[4].(int64)
			col.PK = int(pk)
			t.Columns = append(t.Columns, col)
			if col.PK > 0 {
				pks = append(pks, col)
			}
		}
		if t.Type == "table" {
			sort.Slice(pks, func(i, j int) bool { return pks[i].PK < pks[j].PK })
			for _, c := range pks {
				t.KeyColumns = append(t.KeyColumns, c.Name)
			}
			if len(t.KeyColumns) == 0 && !t.WithoutRowID {
				for _, alias := range []string{"rowid", "_rowid_", "oid"} {
					if !slices.ContainsFunc(t.Columns, func(c Column) bool { return strings.EqualFold(c.Name, alias) }) {
						t.KeyColumns = []string{alias}
						break
					}
				}
			}
			fks, err := db.Select(ctx, `SELECT "from", "table", coalesce("to", '') FROM pragma_foreign_key_list(:t)`, sql.Named("t", t.Name))
			if err == nil {
				for _, f := range fks.Rows {
					t.ForeignKeys = append(t.ForeignKeys, ForeignKey{From: f[0].(string), Table: f[1].(string), To: f[2].(string)})
				}
			}
			if counts {
				c, err := db.Select(ctx, "SELECT count(*) FROM "+sqlitedb.QuoteIdent(t.Name))
				if err != nil {
					return nil, err
				}
				if len(c.Rows) == 1 {
					v, _ := c.Rows[0][0].(int64)
					t.Rows, t.Counted = &v, true
				}
			}
		}
		tables = append(tables, t)
	}
	return tables, nil
}

// TextCut is how much of a long text value the grid shows (bytes).
const TextCut = 1000

// grid reads a page of a table or view. Long text is cut and BLOBs are
// replaced by their size in SQL, so neither is copied out whole.
func grid(ctx context.Context, db *sqlitedb.DB, in GridIn) (*Grid, error) {
	tables, err := introspect(ctx, db, false)
	if err != nil {
		return nil, err
	}
	t := FindTable(tables, in.Table)
	if t == nil {
		return nil, &Error{CodeNotFound, fmt.Sprintf("no table or view %q", in.Table), -1}
	}
	if t.Virtual {
		return nil, &Error{CodeInvalid, fmt.Sprintf("%q is a virtual table: it isn't previewable", t.Name), -1}
	}
	out := &Grid{Table: t.Name, Type: t.Type, KeyColumns: t.KeyColumns}
	var vals, meta []string
	for i, k := range t.KeyColumns {
		vals = append(vals, fmt.Sprintf("%s AS \"__key%d\"", sqlitedb.QuoteIdent(k), i))
	}
	for _, c := range t.Columns {
		q := sqlitedb.QuoteIdent(c.Name)
		out.Columns = append(out.Columns, c.Name)
		vals = append(vals, fmt.Sprintf("CASE typeof(%[1]s) WHEN 'blob' THEN NULL WHEN 'text' THEN substr(%[1]s, 1, %[2]d) ELSE %[1]s END", q, TextCut))
		meta = append(meta, fmt.Sprintf("CASE typeof(%[1]s) WHEN 'blob' THEN -1 - length(%[1]s) WHEN 'text' THEN iif(octet_length(%[1]s) > %[2]d, octet_length(%[1]s), NULL) END", q, TextCut))
	}
	var by []string
	if in.OrderBy != "" {
		if t.column(in.OrderBy) == nil && !slices.Contains(t.KeyColumns, in.OrderBy) {
			return nil, &Error{CodeInvalid, fmt.Sprintf("no column %q", in.OrderBy), -1}
		}
		dir := ""
		if in.Desc {
			dir = " DESC"
		}
		by = append(by, sqlitedb.QuoteIdent(in.OrderBy)+dir)
	}
	for _, k := range t.KeyColumns {
		if k != in.OrderBy {
			by = append(by, sqlitedb.QuoteIdent(k))
		}
	}
	order := ""
	if len(by) > 0 {
		order = " ORDER BY " + strings.Join(by, ", ")
	}
	from := " FROM " + sqlitedb.QuoteIdent(t.Name)
	// A page holds at most gridCells values (a wide table gets fewer rows,
	// Truncated, and the next page starts after them).
	db.SetMaxRows(max(1, gridCells/max(1, len(vals))))
	page := order + " LIMIT :lim OFFSET :off"
	args := []any{sql.Named("lim", in.Limit), sql.Named("off", in.Offset)}
	res, err := db.Select(ctx, "SELECT "+strings.Join(vals, ", ")+from+page, args...)
	if err != nil {
		return nil, err
	}
	nk := len(t.KeyColumns)
	var sizes *sqlitedb.Result
	if len(meta) > 0 && len(res.Rows) > 0 {
		if sizes, err = db.Select(ctx, "SELECT "+strings.Join(meta, ", ")+from+page, args...); err != nil {
			return nil, err
		}
	}
	keys, rows := make([][]any, 0, len(res.Rows)), make([][]any, 0, len(res.Rows))
	for i, r := range res.Rows {
		row := make([]any, 0, len(r)-nk)
		for j, v := range r[nk:] {
			var size any
			if sizes != nil && i < len(sizes.Rows) {
				size = sizes.Rows[i][j]
			}
			row = append(row, cell(v, size).JSON())
		}
		key := make([]any, nk)
		for j, v := range r[:nk] {
			key[j] = ValueOf(v).JSON()
		}
		keys, rows = append(keys, key), append(rows, row)
	}
	if out.Keys, err = sqlitedb.EncodeJSON(keys); err != nil {
		return nil, err
	}
	if out.Rows, err = sqlitedb.EncodeJSON(rows); err != nil {
		return nil, err
	}
	out.Truncated = res.Truncated
	c, err := db.Select(ctx, "SELECT count(*)"+from)
	if err != nil {
		return nil, err
	}
	if len(c.Rows) == 1 {
		out.Total, _ = c.Rows[0][0].(int64)
	}
	return out, nil
}

// gridCells is the most values one grid page holds.
const gridCells = 50000

// cell is a grid value: size < 0 marks a BLOB of -1-size bytes, size > 0
// a text of that many bytes, cut.
func cell(v, size any) Value {
	n, _ := size.(int64)
	switch {
	case n < 0:
		return Value{T: 'z', I: -1 - n}
	case n > 0:
		s, _ := v.(string)
		cut := min(TextCut, len(s))
		for cut > 0 && cut < len(s) && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return Value{T: 'c', S: s[:cut], I: n}
	}
	return ValueOf(v)
}

// EditSQL writes one row edit's statement; every identifier is one of the
// table's own columns, quoted, and every value a bound parameter.
func EditSQL(tables []Table, op, table string, key, values map[string]any) (string, map[string]any, error) {
	t := FindTable(tables, table)
	if t == nil || t.Type != "table" {
		return "", nil, fmt.Errorf("no table %q (views can't be edited)", table)
	}
	if t.Virtual {
		return "", nil, fmt.Errorf("%q is a virtual table: its rows can't be edited", table)
	}
	if len(t.KeyColumns) == 0 && op != "insert" {
		return "", nil, fmt.Errorf("table %q has no key, so its rows can't be edited one by one", table)
	}
	args := map[string]any{}
	n := 0
	bind := func(v any) string {
		n++
		p := fmt.Sprintf("p%d", n)
		args[p] = v
		return ":" + p
	}
	cols := make([]string, 0, len(values))
	for c := range values {
		cols = append(cols, c)
	}
	sort.Strings(cols)
	for _, c := range cols {
		col := t.column(c)
		if col == nil {
			return "", nil, fmt.Errorf("no column %q in %q", c, table)
		}
		if col.Generated {
			return "", nil, fmt.Errorf("column %q is generated", c)
		}
	}
	where := func() (string, error) {
		if len(key) != len(t.KeyColumns) {
			return "", fmt.Errorf("the key is %s", strings.Join(t.KeyColumns, ", "))
		}
		var conds []string
		for _, k := range t.KeyColumns {
			v, ok := key[k]
			if !ok {
				return "", fmt.Errorf("the key is %s", strings.Join(t.KeyColumns, ", "))
			}
			conds = append(conds, sqlitedb.QuoteIdent(k)+" = "+bind(v))
		}
		return " WHERE " + strings.Join(conds, " AND "), nil
	}
	ret := " RETURNING " + strings.Join(quoteAll(t.KeyColumns), ", ")
	if len(t.KeyColumns) == 0 {
		ret = ""
	}
	q := sqlitedb.QuoteIdent(t.Name)
	switch op {
	case "insert":
		if len(cols) == 0 {
			return "INSERT INTO " + q + " DEFAULT VALUES" + ret, args, nil
		}
		var ps []string
		for _, c := range cols {
			ps = append(ps, bind(values[c]))
		}
		return "INSERT INTO " + q + " (" + strings.Join(quoteAll(cols), ", ") + ") VALUES (" + strings.Join(ps, ", ") + ")" + ret, args, nil
	case "update":
		var sets []string
		for _, c := range cols {
			sets = append(sets, sqlitedb.QuoteIdent(c)+" = "+bind(values[c]))
		}
		w, err := where()
		if err != nil {
			return "", nil, err
		}
		return "UPDATE " + q + " SET " + strings.Join(sets, ", ") + w + ret, args, nil
	case "delete":
		w, err := where()
		if err != nil {
			return "", nil, err
		}
		return "DELETE FROM " + q + w + ret, args, nil
	}
	return "", nil, fmt.Errorf("unknown op %q", op)
}

func quoteAll(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = sqlitedb.QuoteIdent(x)
	}
	return out
}
