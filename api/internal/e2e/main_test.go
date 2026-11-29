package e2e

import (
	"os"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
)

// TestMain: this test binary is also the database worker the drive starts
// for every SQL job (internal/sqlexec).
func TestMain(m *testing.M) {
	sqlexec.Main()
	scriptexec.Main() // and the script worker (internal/scriptexec)
	os.Exit(m.Run())
}
