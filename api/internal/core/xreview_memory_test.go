package core

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// External review (2026-11), finding K: docs/scripts.md's "hard worst
// case" counted the SQL workers at their soft budget (64 MiB) while their
// hard cap is 256 MiB. The table is computed here from the code's caps at
// the defaults (config: DRIVE_SCRIPTS_WORKER_MB 32, DRIVE_DATABASES_WORKER_MB
// 64, DRIVE_DATABASES_COPIES 2 + DRIVE_DATABASES_READS 3) and must be what
// the document says.
func TestXReviewMemoryTableIsTheCodes(t *testing.T) {
	const mib = 1 << 20
	scriptHard := scriptexec.DataLimit(scriptexec.DefaultWorkerBytes) / mib
	scriptSoft := int64(scriptexec.DefaultWorkerBytes / mib)
	sqlBudget := int64(64)
	sqlHard := sqlexec.DataLimit(sqlBudget*mib) / mib
	sqlWorkers := int64(2 + 3)
	const api = 128 // the API process's own soft target; not capped
	b, err := os.ReadFile("../../../docs/scripts.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(b), " ", " ")
	num := func(n int64) string {
		if n >= 1000 {
			return fmt.Sprintf("%d %03d", n/1000, n%1000)
		}
		return fmt.Sprint(n)
	}
	for _, c := range []struct {
		name string
		live int64 // script workers alive at once: S + A
	}{{"clicks only (S=2)", 2}, {"automation on (S=2, A=1)", 3}, {"hooks may call (S=3, A=2)", 5}} {
		hard := c.live*scriptHard + sqlWorkers*sqlHard
		soft := c.live*scriptSoft + sqlWorkers*sqlBudget
		row := fmt.Sprintf("| %d | %s | %s | %s | **%s MiB** | %s MiB |", c.live, num(c.live*scriptHard), num(sqlWorkers*sqlHard),
			num(hard), num(hard+api), num(soft+api))
		if !strings.Contains(doc, row) {
			t.Errorf("%s: docs/scripts.md has no row %q", c.name, row)
		}
	}
	if strings.Contains(doc, "+ SQL (5 × 64)") {
		t.Error("docs/scripts.md still counts the SQL workers' hard case at their 64 MiB budget")
	}
}
