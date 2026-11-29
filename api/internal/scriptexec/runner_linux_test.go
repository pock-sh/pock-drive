//go:build linux

package scriptexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// heldHost holds a worker inside its first host call until released: the
// worker is then alive, past its limits and its sandbox (it sent its hello
// first), and waiting on the drive, for as long as the test needs.
type heldHost struct {
	entered chan struct{}
	release chan struct{}
}

func (h *heldHost) Call(ctx context.Context, method string, args json.RawMessage) (json.RawMessage, *HostError) {
	close(h.entered)
	select {
	case <-h.release:
	case <-ctx.Done():
		return nil, &HostError{Code: CodeUnavailable, Message: "timed out"}
	}
	return json.RawMessage(`[{"id":"n1","name":"A"}, true]`), nil
}

// A running worker is the kernel's first choice when the pod runs out of
// memory, and its hard cap is DataLimit (review L5): read from outside,
// in /proc, while it is held in a host call.
//
// The declaration is read first, on its own: that is a worker too, a
// short-lived one, and finding it instead of the run's worker is what made
// this test read the /proc of a process that had already gone.
func TestWorkerPrefersOOMKill(t *testing.T) {
	r := testRunner(t)
	j := shaped(r, RunJob{Source: wrap(`local n = drive.folders.ensure("p", "A") return n.id`), Chunk: "@t.lua", Entry: "go",
		Ctx: json.RawMessage(`{}`), Limits: Limits{Timeout: 60 * time.Second, CallTimeout: 60 * time.Second}})
	if j.Shape == "" {
		t.Fatal("the declaration could not be read")
	}
	if kids := childrenOf(os.Getpid()); len(kids) != 0 {
		t.Fatalf("workers left over before the run: %v", kids)
	}
	h := &heldHost{entered: make(chan struct{}), release: make(chan struct{})}
	type out struct {
		res *Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := r.Run(context.Background(), j, h)
		done <- out{res, err}
	}()
	released := false
	release := func() {
		if !released {
			released = true
			close(h.release)
		}
	}
	defer func() { release(); <-done }()
	select {
	case <-h.entered:
	case o := <-done:
		done <- o
		t.Fatalf("the run ended before its host call: %+v %v", o.res, o.err)
	case <-time.After(30 * time.Second):
		t.Fatal("the worker never made its host call")
	}
	kids := childrenOf(os.Getpid())
	if len(kids) != 1 {
		t.Fatalf("want exactly the run's worker as a child, got %v", kids)
	}
	pid := kids[0]
	adj, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "oom_score_adj"))
	if err != nil || strings.TrimSpace(string(adj)) != "1000" {
		t.Fatalf("oom_score_adj %q %v", adj, err)
	}
	limits, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "limits"))
	if err != nil {
		t.Fatal(err)
	}
	want := strconv.FormatInt(DataLimit(DefaultWorkerBytes), 10)
	seen := false
	for _, line := range strings.Split(string(limits), "\n") {
		if strings.HasPrefix(line, "Max data size") {
			if f := strings.Fields(line); len(f) < 5 || f[3] != want {
				t.Fatalf("data limit %q, want %s", line, want)
			}
			seen = true
			t.Logf("worker %d: oom_score_adj 1000, %s", pid, line)
		}
	}
	if !seen {
		t.Fatalf("no data limit in %s", limits)
	}
	release()
	o := <-done
	done <- o
	if o.err != nil || o.res.Err != nil || string(o.res.Value) != `"n1"` {
		t.Fatalf("run: %+v %v", o.res, o.err)
	}
	if o.res.pid != pid {
		t.Fatalf("read worker %d, the run's was %d", pid, o.res.pid)
	}
}

// childrenOf lists the live (not zombie) processes whose parent is ppid.
func childrenOf(ppid int) []int {
	ents, _ := os.ReadDir("/proc")
	var kids []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid …: comm may hold spaces, so after the last ')'.
		i := strings.LastIndexByte(string(stat), ')')
		if f := strings.Fields(string(stat[i+1:])); i > 0 && len(f) > 1 && f[0] != "Z" && f[1] == strconv.Itoa(ppid) {
			kids = append(kids, pid)
		}
	}
	return kids
}
