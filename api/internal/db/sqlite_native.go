//go:build !js

package db

import (
	"database/sql/driver"

	_ "github.com/tursodatabase/libsql-client-go/libsql"
	"modernc.org/sqlite"
)

func registerSQLiteFunctions() {
	registerOnce.Do(func() {
		for _, sf := range sqliteScalarFuncs() {
			fn := sf.fn
			wrapped := func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
				return fn(args)
			}
			if sf.deterministic {
				_ = sqlite.RegisterDeterministicScalarFunction(sf.name, int32(sf.nArgs), wrapped)
			} else {
				_ = sqlite.RegisterScalarFunction(sf.name, int32(sf.nArgs), wrapped)
			}
		}
	})
}
