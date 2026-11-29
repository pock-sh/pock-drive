package core

import (
	"strings"
	"testing"
)

// Without a never_archive binding the archive chore's statement must not
// mention the transforms view at all: even unexecuted, it lifts the plan's
// estimated cost into JIT optimisation (~700 ms a pass on 100k versions).
func TestArchiveDueSQLWithoutProtection(t *testing.T) {
	for _, protect := range []bool{false, true} {
		sql := archiveDueSQL("f.n", "", protect)
		if got := strings.Contains(sql, "transform_archive_inputs"); got != protect {
			t.Fatalf("protect=%v: view referenced=%v\n%s", protect, got, sql)
		}
		if !strings.Contains(sql, "WITH ") || !strings.Contains(sql, "f AS MATERIALIZED (") || !strings.Contains(sql, "LIMIT $2") {
			t.Fatalf("protect=%v: malformed\n%s", protect, sql)
		}
	}
}
