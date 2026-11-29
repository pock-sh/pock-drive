package sqlexec

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// TestMeasureWorstCase (DRIVE_SQLEXEC_MEASURE=N, N workers at once) runs
// the worst jobs the limits allow, all at once, and reports memory: each
// worker's peak resident set, the drive side's (this test process) peak,
// and, on Linux, the container's cgroup peak. docs/databases.md, "Memory
// and time", is built from its output on linux/arm64.
func TestMeasureWorstCase(t *testing.T) {
	n := 0
	fmt.Sscan(os.Getenv("DRIVE_SQLEXEC_MEASURE"), &n)
	if n <= 0 {
		t.Skip("DRIVE_SQLEXEC_MEASURE not set")
	}
	// A 48 MiB file: rows of 4 KiB random text, sorted on a key SQLite has
	// to hold (its heap limit refuses or spills it), and a wide result at
	// the 4 MiB result limit.
	l := sqlitedb.Limits{MaxBytes: 64 << 20, Statement: 5 * time.Second, MaxRows: 1000, MaxResultBytes: 4 << 20}
	r, err := New(Config{Dir: t.TempDir(), MaxReply: int64(l.MaxResultBytes) + 4<<20})
	if err != nil {
		t.Fatal(err)
	}
	// The file is made by a worker too, so none of SQLite's memory for it
	// is in this process.
	path := t.TempDir() + "/big.sqlite"
	if _, err := r.Run(context.Background(), &Job{Kind: "write", Path: path, Create: true, Mode: sqlitedb.Manage, Limits: l, Timeout: 60 * time.Second,
		Steps: []Step{{SQL: "CREATE TABLE t (id INTEGER PRIMARY KEY, x)"},
			{SQL: "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 12000) INSERT INTO t (x) SELECT hex(randomblob(2048)) FROM n"}}}); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	cg := func(f string) int64 {
		b, err := os.ReadFile("/sys/fs/cgroup/" + f)
		if err != nil {
			return -1
		}
		var v int64
		fmt.Sscan(string(b), &v)
		return v
	}
	before := cg("memory.current")
	var cols []string
	for i := 0; i < 1000; i++ {
		cols = append(cols, fmt.Sprintf("NULL AS c%d", i))
	}
	jobs := map[string]*Job{
		"sort (SQLite heap)":  {Kind: "query", SQL: "SELECT x FROM t ORDER BY substr(x, 7) || x DESC", Limits: l},
		"wide result":         {Kind: "query", SQL: "SELECT " + strings.Join(cols, ",") + " FROM t", Limits: l},
		"group (SQLite heap)": {Kind: "query", SQL: "SELECT x, count(*) FROM t GROUP BY x ORDER BY 2", Limits: l},
	}
	var mu sync.Mutex
	var peakDrive uint64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			mu.Lock()
			peakDrive = max(peakDrive, m.HeapInuse+m.StackInuse)
			mu.Unlock()
		}
	}()
	for name, job := range jobs {
		var wg sync.WaitGroup
		peaks := make([]int64, n)
		outcomes := make([]string, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				j := *job
				j.Path, j.Timeout = path, 5*time.Second
				rep, err := r.Run(context.Background(), &j)
				if rep != nil {
					peaks[i] = rep.PeakRSS
				}
				if err != nil {
					outcomes[i] = code(err)
					return
				}
				// what the drive then does with it: write the bytes out
				_, _ = io.Discard.Write(rep.Rows)
				outcomes[i] = fmt.Sprintf("ok %d KiB", len(rep.Rows)>>10)
			}(i)
		}
		wg.Wait()
		top := int64(0)
		for _, p := range peaks {
			top = max(top, p)
		}
		t.Logf("%-20s x%d: worker peak RSS %d MiB; %v", name, n, top>>20, outcomes)
	}
	close(stop)
	t.Logf("drive side: peak heap+stacks %d MiB over a %d MiB base (RSS high-water %d MiB)", (peakDrive-(base.HeapInuse+base.StackInuse))>>20, (base.HeapInuse+base.StackInuse)>>20, selfPeak()>>20)
	if p := cg("memory.peak"); p > 0 {
		t.Logf("container cgroup: %d MiB before the jobs, peak %d MiB (both include the page cache of the 48 MiB file)", before>>20, p>>20)
	}
}

func selfPeak() int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return peakRSS()
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "VmHWM:"); ok {
			var kb int64
			fmt.Sscan(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), &kb)
			return kb << 10
		}
	}
	return 0
}
