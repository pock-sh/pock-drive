package db

import (
	"context"
	"testing"

	"github.com/pock-sh/pock-drive/api/migrations"
)

// Purging a node from the trash deletes (or clears) every row that refers to
// it through ON DELETE CASCADE / SET NULL. A referencing column without an
// index that leads with it makes each purge scan that whole table.
func TestMigrationsIndexNodeForeignKeys(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `
		SELECT c.conrelid::regclass::text, a.attname
		FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND c.confrelid = 'nodes'::regclass AND array_length(c.conkey, 1) = 1
		  AND c.confdeltype IN ('c', 'n')
		  AND NOT EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = c.conrelid AND i.indkey[0] = c.conkey[1])
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	// Columns already on main when this check came (their migrations have run
	// and can't be edited; a later migration may index them). New ones must
	// not join this list.
	known := map[string]bool{
		"database_creates.node_id": true, "database_inflight.node_id": true, "pins.node_id": true,
		"saved_searches.folder_id": true, "transform_eager_items.item_id": true,
	}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		if !known[table+"."+col] {
			t.Errorf("%s.%s refers to nodes with ON DELETE CASCADE/SET NULL but no index leads with it", table, col)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
