package migrations

import "embed"

//go:embed *.sql sqlite/schema.sql
var FS embed.FS
