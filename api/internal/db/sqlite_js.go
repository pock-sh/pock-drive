//go:build js && wasm

package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"syscall/js"
)

var (
	jsSQLiteMu    sync.Mutex
	jsSQLiteFuncs []js.Func
)

func registerSQLiteFunctions() {
	registerOnce.Do(func() {
		sql.Register("sqlite", &jsSQLiteDriver{})
	})
}

func attachJSSQLiteFunctions(dbObj js.Value) {
	jsSQLiteMu.Lock()
	defer jsSQLiteMu.Unlock()
	if len(jsSQLiteFuncs) > 0 {
		return
	}
	for _, sf := range sqliteScalarFuncs() {
		fn := sf.fn
		cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
			dvals := make([]driver.Value, len(args))
			for i, a := range args {
				dvals[i] = jsToDriverValue(a)
			}
			res, err := fn(dvals)
			if err != nil {
				return nil
			}
			return driverToJSValue(res)
		})
		jsSQLiteFuncs = append(jsSQLiteFuncs, cb)
		js.Global().Call("__pockRegisterSqlFunc", sf.name, sf.nArgs, cb)
	}
}

type jsSQLiteDriver struct{}

func (d *jsSQLiteDriver) Open(_ string) (driver.Conn, error) {
	dbObj := js.Global().Get("__pockSqlDb")
	if dbObj.IsUndefined() || dbObj.IsNull() {
		return nil, errors.New("browser sql.js instance (__pockSqlDb) is not initialized")
	}
	attachJSSQLiteFunctions(dbObj)
	return &jsSQLiteConn{db: dbObj}, nil
}

type jsSQLiteConn struct {
	db   js.Value
	inTx bool
}

func (c *jsSQLiteConn) Prepare(query string) (driver.Stmt, error) {
	return &jsSQLiteStmt{conn: c, query: query}, nil
}

func (c *jsSQLiteConn) Close() error { return nil }

func (c *jsSQLiteConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *jsSQLiteConn) BeginTx(_ context.Context, _ driver.TxOptions) (driver.Tx, error) {
	if err := c.runExec("BEGIN IMMEDIATE", nil); err != nil {
		return nil, err
	}
	c.inTx = true
	return &jsSQLiteTx{conn: c}, nil
}

func (c *jsSQLiteConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.runExec(query, args); err != nil {
		return nil, err
	}
	rows := int64(c.db.Call("getRowsModified").Int())
	if !c.inTx {
		markJSSQLiteDirty(query)
	}
	return driver.RowsAffected(rows), nil
}

func (c *jsSQLiteConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.runQuery(query, args)
}

func (c *jsSQLiteConn) runExec(query string, args []driver.NamedValue) error {
	helper := js.Global().Get("__pockSqlExec")
	if helper.IsUndefined() || helper.IsNull() {
		return errors.New("__pockSqlExec bridge missing")
	}
	jsArgs := namedValuesToJSArray(args)
	res := helper.Invoke(query, jsArgs)
	if !res.IsUndefined() && !res.IsNull() {
		if errMsg := res.Get("error"); !errMsg.IsUndefined() && !errMsg.IsNull() && errMsg.String() != "" {
			return errors.New(errMsg.String())
		}
	}
	return nil
}

func (c *jsSQLiteConn) runQuery(query string, args []driver.NamedValue) (*jsSQLiteRows, error) {
	helper := js.Global().Get("__pockSqlQuery")
	if helper.IsUndefined() || helper.IsNull() {
		return nil, errors.New("__pockSqlQuery bridge missing")
	}
	jsArgs := namedValuesToJSArray(args)
	res := helper.Invoke(query, jsArgs)
	if errMsg := res.Get("error"); !errMsg.IsUndefined() && !errMsg.IsNull() && errMsg.String() != "" {
		return nil, errors.New(errMsg.String())
	}
	colsVal := res.Get("columns")
	cols := make([]string, colsVal.Length())
	for i := range cols {
		cols[i] = colsVal.Index(i).String()
	}
	rowsVal := res.Get("rows")
	data := make([][]driver.Value, rowsVal.Length())
	for r := range data {
		rowJS := rowsVal.Index(r)
		row := make([]driver.Value, len(cols))
		for col := range cols {
			row[col] = jsToDriverValue(rowJS.Index(col))
		}
		data[r] = row
	}
	if !c.inTx && res.Get("modified").Bool() {
		markJSSQLiteDirty(query)
	}
	return &jsSQLiteRows{cols: cols, data: data}, nil
}

type jsSQLiteTx struct {
	conn *jsSQLiteConn
}

func (t *jsSQLiteTx) Commit() error {
	t.conn.inTx = false
	err := t.conn.runExec("COMMIT", nil)
	if err == nil {
		markJSSQLiteDirty("COMMIT")
	}
	return err
}

func (t *jsSQLiteTx) Rollback() error {
	t.conn.inTx = false
	return t.conn.runExec("ROLLBACK", nil)
}

type jsSQLiteStmt struct {
	conn  *jsSQLiteConn
	query string
}

func (s *jsSQLiteStmt) Close() error  { return nil }
func (s *jsSQLiteStmt) NumInput() int { return -1 }

func (s *jsSQLiteStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.conn.ExecContext(context.Background(), s.query, valuesToNamed(args))
}

func (s *jsSQLiteStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.conn.QueryContext(context.Background(), s.query, valuesToNamed(args))
}

type jsSQLiteRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *jsSQLiteRows) Columns() []string { return r.cols }
func (r *jsSQLiteRows) Close() error      { return nil }
func (r *jsSQLiteRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func valuesToNamed(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, v := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out
}

func namedValuesToJSArray(args []driver.NamedValue) js.Value {
	arr := js.Global().Get("Array").New(len(args))
	for i, a := range args {
		arr.SetIndex(i, driverToJSValue(a.Value))
	}
	return arr
}

func driverToJSValue(v driver.Value) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		return x
	case []byte:
		ua := js.Global().Get("Uint8Array").New(len(x))
		js.CopyBytesToJS(ua, x)
		return ua
	default:
		return fmt.Sprint(x)
	}
}

func jsToDriverValue(v js.Value) driver.Value {
	if v.IsUndefined() || v.IsNull() {
		return nil
	}
	switch v.Type() {
	case js.TypeString:
		return v.String()
	case js.TypeBoolean:
		if v.Bool() {
			return int64(1)
		}
		return int64(0)
	case js.TypeNumber:
		f := v.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f && f >= -9007199254740991 && f <= 9007199254740991 {
			return int64(f)
		}
		return f
	case js.TypeObject:
		if v.InstanceOf(js.Global().Get("Uint8Array")) {
			buf := make([]byte, v.Get("byteLength").Int())
			js.CopyBytesToGo(buf, v)
			return buf
		}
		return v.String()
	default:
		return v.String()
	}
}

func markJSSQLiteDirty(query string) {
	u := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(u, "SELECT") || strings.HasPrefix(u, "PRAGMA") {
		return
	}
	cb := js.Global().Get("__pockSqlDirty")
	if !cb.IsUndefined() && !cb.IsNull() {
		cb.Invoke()
	}
}
