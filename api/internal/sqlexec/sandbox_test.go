package sqlexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/sqlitedb"
)

// harden makes this test process (the drive's side) non-dumpable, as
// NewDatabases does.
func harden(t *testing.T) {
	t.Helper()
	if err := HardenParent(); err != nil {
		t.Fatal(err)
	}
}

// layout is what core lays out: a private directory whose versions/ holds
// every database's cached copy (here this job's own file and another
// one's), and a service-account-like token elsewhere. The runner's Dir is
// the private directory.
func layout(t *testing.T) (r *Runner, own, beside, token string) {
	t.Helper()
	priv := t.TempDir()
	vers := filepath.Join(priv, "versions")
	if err := os.Mkdir(vers, 0o700); err != nil {
		t.Fatal(err)
	}
	own = filepath.Join(vers, "22222222-mine.sqlite")
	beside = filepath.Join(vers, "11111111-other.sqlite")
	token = filepath.Join(t.TempDir(), "token")
	for _, f := range []string{own, beside, token} {
		if err := os.WriteFile(f, []byte("SQLite format 3\x00 "+filepath.Base(f)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := New(Config{Dir: priv, Grace: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return r, own, beside, token
}

func probeJob(own, beside, token string) *Job {
	return &Job{Kind: kindProbe, Path: own, SQL: beside + "|" + token, Timeout: 5 * time.Second}
}

// findings is a probe's reply by name: "ok" or "OPEN: …".
func findings(rep *Reply) map[string]string {
	m := map[string]string{}
	for _, f := range rep.Checks {
		k, v, _ := strings.Cut(f, "=")
		m[k] = v
	}
	return m
}

// What a worker can reach: on Linux, with every layer (and a reply that
// lacks one is refused, so this fails if any layer is gone), nothing of
// the probe — not the drive's environment, memory or limits, not another
// database's file in the private directory, not a token elsewhere, no
// socket, program, process, namespace or signal to the drive — and only
// its own descriptors, everywhere.
func TestWorkerSandbox(t *testing.T) {
	t.Setenv("DRIVE_CANARY", "drive-canary-value")
	harden(t)
	r, own, beside, token := layout(t)
	defer sibling(t, r, beside)()
	rep, err := r.Run(context.Background(), probeJob(own, beside, token))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sandbox %v (Landlock ABI %d): %v", rep.Sandbox, rep.LandlockABI, rep.Checks)
	f := findings(rep)
	if _, ok := f["fds"]; !ok || runtime.GOOS == "linux" && len(f) < 30 {
		t.Fatalf("the probe reported too little: %v", rep.Checks)
	}
	for k, v := range f {
		if k == "fds" {
			// stdin, stdout, stderr, status, then only the worker's own:
			// /proc/self/statm and status, the Go runtime's poller and cgroup CPU file.
			for _, d := range strings.Split(v, ",") {
				n, what, _ := strings.Cut(d, ":")
				if i, _ := strconv.Atoi(n); i > 3 && !strings.HasPrefix(what, "/proc/") && !strings.HasPrefix(what, "/sys/fs/cgroup/") && !strings.Contains(what, "eventpoll") && !strings.Contains(what, "eventfd") && !strings.HasPrefix(what, "pipe:") && what != "" {
					t.Errorf("worker has descriptor %s it was not given", d)
				}
			}
			continue
		}
		if runtime.GOOS == "linux" && v != "ok" || strings.Contains(v, "drive-canary-value") {
			t.Errorf("worker reached %s: %s", k, v)
		}
	}
	if runtime.GOOS == "linux" {
		for _, l := range []string{LayerRlimits, LayerNoNewPrivs, LayerLandlock, LayerSeccomp} {
			if !slices.Contains(rep.Sandbox, l) {
				t.Errorf("no %s: %v", l, rep.Sandbox)
			}
		}
		if rep.LandlockABI < 1 {
			t.Errorf("Landlock ABI %d", rep.LandlockABI)
		}
		if b, _ := os.ReadFile(beside); strings.Contains(string(b), "TAMPERED") {
			t.Error("the worker overwrote another database's file")
		}
	}
}

// A worker may write all of its job's directory, so the runner gives a
// job that writes only a directory holding its own file: never the cache
// beside other versions (the old validation did that), never the private
// directory itself, never a file elsewhere.
func TestJobDirectoryOwnFileOnly(t *testing.T) {
	r, own, beside, _ := layout(t)
	priv := filepath.Dir(filepath.Dir(own))
	for _, j := range []*Job{
		{Kind: "validate", Path: own},                          // versions/ holds another database
		{Kind: "write", Path: own, Dir: filepath.Dir(own)},     // the same, given explicitly
		{Kind: "check", Path: own, Dir: t.TempDir()},           // its file outside its directory
		{Kind: "info", Path: own, Dir: priv},                   // the private directory itself
		{Kind: "write", Path: filepath.Join(priv, "x.sqlite")}, // likewise, derived
	} {
		j.Timeout = 5 * time.Second
		if _, err := r.Run(context.Background(), j); err == nil || !strings.Contains(err.Error(), "sqlexec: ") {
			t.Errorf("%s %s in %q: %v", j.Kind, j.Path, j.Dir, err)
		}
	}
	if b, _ := os.ReadFile(beside); strings.Contains(string(b), "TAMPERED") {
		t.Fatal("touched")
	}
	// Its own directory, alone: fine.
	dir := t.TempDir()
	path := filepath.Join(dir, "db.sqlite")
	if _, err := r.Run(context.Background(), &Job{Kind: "write", Path: path, Create: true, Mode: sqlitedb.Manage, Limits: lim, Timeout: 5 * time.Second,
		Steps: []Step{{SQL: "CREATE TABLE t (x)"}}}); err != nil {
		t.Fatal(err)
	}
}

// The start-up check passes where every layer is there (the CI container
// and the pod). DRIVE_SQLEXEC_EXPECT_OFF=<layer> is for runs under a
// runtime that withholds one (a seccomp profile refusing Landlock or
// seccomp): the check must then fail naming it, so the feature stays off.
// (It only states what this test expects; nothing reads it outside tests.)
func TestStartupCheck(t *testing.T) {
	want := os.Getenv("DRIVE_SQLEXEC_EXPECT_OFF")
	if err := HardenParent(); err != nil && want == "" {
		t.Fatal(err)
	}
	r, err := New(Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	st, err := r.CheckSandbox(context.Background())
	var se *SandboxError
	switch {
	case want == "" && err != nil:
		t.Fatalf("start-up check: %v", err)
	case want == "":
		t.Logf("sandbox %v, Landlock ABI %d", st.Layers, st.LandlockABI)
	case !errors.As(err, &se) || !slices.Contains(se.Layers, want):
		t.Fatalf("want the check to refuse for %s, got %v", want, err)
	default:
		t.Logf("refused as it should be: %v", err)
	}
}

// sibling runs another worker (on another database's file) while the
// caller's probe runs: its /proc links (its directory, its open files,
// which name that database's version) must stay closed to the probe.
// The returned func stops it and waits for it.
//
// On Linux the probe starts only once the sibling has its whole sandbox
// (seccomp is its last layer: the sibling holds more seccomp filters than
// this process, which may itself run under a container's filter) and the
// sibling lives until it is stopped: a fixed pause raced both ways under
// load (the probe ran before the sibling existed or had narrowed itself,
// or after its short timeout had ended it).
func sibling(t *testing.T, r *Runner, path string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.Run(ctx, &Job{Kind: kindSleep, Path: path, Timeout: 2 * time.Minute})
	}()
	stop := func() { cancel(); <-done }
	if runtime.GOOS != "linux" {
		time.Sleep(300 * time.Millisecond)
		return stop
	}
	self := procStatusOf("self")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if pid := narrowedChild(os.Getpid(), self); pid != 0 {
			t.Logf("sibling worker %d is narrowed", pid)
			return stop
		}
		select {
		case <-done:
			t.Fatal("the sibling worker ended before it was narrowed")
		default:
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatal("the sibling worker never finished its sandbox")
		}
	}
}

// procStatusOf reads /proc/<pid>/status into its fields (nil: gone).
func procStatusOf(pid string) map[string]string {
	b, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(l, ":")
		m[k] = strings.TrimSpace(v)
	}
	return m
}

// narrowedChild: a live child of ppid that has installed its own seccomp
// filter (more filters than self; before Linux 5.9, which does not count
// them, a filter where self has none), or 0.
func narrowedChild(ppid int, self map[string]string) int {
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		st := procStatusOf(e.Name())
		if st == nil || st["PPid"] != strconv.Itoa(ppid) || strings.HasPrefix(st["State"], "Z") {
			continue
		}
		mine, own := st["Seccomp_filters"], self["Seccomp_filters"]
		if mine != "" && own != "" {
			n, _ := strconv.Atoi(mine)
			o, _ := strconv.Atoi(own)
			if n > o {
				return pid
			}
			continue
		}
		if self["Seccomp"] == "0" && st["Seccomp"] == "2" {
			return pid
		}
	}
	return 0
}
