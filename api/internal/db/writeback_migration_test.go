package db

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pock-sh/pock-drive/api/migrations"
)

// 0032 on a database where 0031 already ran and the write-back tables hold
// rows: existing seqs stay, new ones continue after them from the sequence,
// and held rows take the new kind and column.
func TestWriteBackMigration0032OverRows(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	upTo := func(last string) fs.FS {
		m := fstest.MapFS{}
		entries, err := fs.ReadDir(migrations.FS, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sql") && e.Name() <= last {
				b, err := fs.ReadFile(migrations.FS, e.Name())
				if err != nil {
					t.Fatal(err)
				}
				m[e.Name()] = &fstest.MapFile{Data: b}
			}
		}
		return m
	}
	if err := Migrate(ctx, pool, upTo("0031_transform_writeback.sql")); err != nil {
		t.Fatal(err)
	}
	// Rows as 0031's code wrote them: seq from the identity.
	if _, err := pool.Exec(ctx, `
		INSERT INTO transform_writebacks (id, item_id, folder_name, path, op, surface, mode, expires_at)
		SELECT gen_random_uuid(), gen_random_uuid(), 'preview', 'p'||i, 'put', 'webdav', 'capture', now() + interval '1 day'
		FROM generate_series(1, 5) i;
		DELETE FROM transform_writebacks WHERE path = 'p5';
		INSERT INTO transform_writeback_held (id, actor_id, item_id, folder_name, path, kind, surface, object_key, size, expires_at)
		VALUES (gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'preview', 'a.txt', 'upload', 'upload', 'writebacks/x', 3, now() + interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatalf("0032 over rows: %v", err)
	}
	var seqs string
	if err := pool.QueryRow(ctx, `SELECT string_agg(seq::text, ',' ORDER BY seq) FROM transform_writebacks`).Scan(&seqs); err != nil || seqs != "1,2,3,4" {
		t.Fatalf("existing seqs: %q %v", seqs, err)
	}
	var next int64
	if err := pool.QueryRow(ctx, `SELECT nextval('transform_writeback_seq')`).Scan(&next); err != nil || next != 6 {
		t.Fatalf("next seq %d (past every one 0031 handed out): %v", next, err)
	}
	// seq is now the code's to give: a row without one is refused.
	if _, err := pool.Exec(ctx, `INSERT INTO transform_writebacks (id, item_id, folder_name, path, op, surface, mode, expires_at)
		VALUES (gen_random_uuid(), gen_random_uuid(), 'preview', 'x', 'put', 'webdav', 'capture', now())`); err == nil {
		t.Fatal("a row without seq was taken")
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO transform_writeback_held (id, actor_id, item_id, folder_name, path, kind, surface, upload_id, expires_at)
		VALUES (gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'preview', 'a.txt', 'gone', 'webdav', 'u1', now());
		UPDATE transform_writeback_held SET upload_id = 'u2' WHERE kind = 'upload'`); err != nil {
		t.Fatalf("held rows after 0032: %v", err)
	}
}
