//go:build linux && sqlexec_testhooks

package sqlexec

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Each layer of the sandbox against a probe only it stops: the full
// sandbox refuses the probe, and the same probe with only that layer taken
// away (DRIVE_SQLEXEC_REMOVE, this build's hook) reaches it, which shows
// the other layers don't cover for it. Run with -tags sqlexec_testhooks.

// degraded takes layers away and accepts the degraded worker's reply.
func degraded(t *testing.T, layers string) {
	t.Setenv(removeEnv, layers)
	acceptDegraded = true
	t.Cleanup(func() { acceptDegraded = false })
}

func run(t *testing.T, r *Runner, job *Job) map[string]string {
	t.Helper()
	rep, err := r.Run(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("layers %v (ABI %d)", rep.Sandbox, rep.LandlockABI)
	return findings(rep)
}

func refused(t *testing.T, f map[string]string, names ...string) {
	t.Helper()
	for _, n := range names {
		if f[n] != "ok" {
			t.Errorf("%s: %q", n, f[n])
		}
	}
}

func reached(t *testing.T, f map[string]string, names ...string) {
	t.Helper()
	for _, n := range names {
		if !strings.HasPrefix(f[n], "OPEN") {
			t.Errorf("without the layer the probe should reach %s, got %q", n, f[n])
		}
	}
}

// Landlock alone keeps a worker from the other databases' cached files in
// the private directory and from files elsewhere (a token): seccomp lets
// openat through, dumpable is about the drive's /proc.
func TestLandlockLayer(t *testing.T) {
	harden(t)
	r, own, beside, token := layout(t)
	refused(t, run(t, r, probeJob(own, beside, token)), "read-beside", "write-beside", "list-private-dir", "read-token", "read-etc-passwd", "list-root")
	if b, _ := os.ReadFile(beside); strings.Contains(string(b), "TAMPERED") {
		t.Fatal("overwrote another database's file")
	}
	degraded(t, LayerLandlock)
	reached(t, run(t, r, probeJob(own, beside, token)), "read-beside", "write-beside", "list-private-dir", "read-token")
	if b, _ := os.ReadFile(beside); !strings.Contains(string(b), "TAMPERED") {
		t.Fatal("the probe's write did not land without Landlock")
	}
}

// seccomp alone keeps a worker from making sockets (Landlock restricts
// TCP ports from ABI 4, never socket(2)), and from signalling the drive
// on kernels before Landlock ABI 6.
func TestSeccompLayer(t *testing.T) {
	harden(t)
	r, own, beside, token := layout(t)
	all := []string{"socket-tcp", "socket-udp", "socket-unix", "socket-netlink", "io_uring", "unshare-user", "clone-process",
		"setsid", "memfd_create", "keyctl", "bpf", "prlimit-parent", "exec", "execveat", "ptrace-parent", "process_vm_readv-parent",
		"kill-parent", "tgkill-parent", "tkill-parent", "rt_sigqueueinfo-parent", "rt_tgsigqueueinfo-parent", "pidfd_open-parent"}
	refused(t, run(t, r, probeJob(own, beside, token)), all...)
	degraded(t, LayerSeccomp)
	rep, err := r.Run(context.Background(), probeJob(own, beside, token))
	if err != nil {
		t.Fatal(err)
	}
	f := findings(rep)
	t.Logf("without seccomp: %v", rep.Checks)
	reached(t, f, "socket-tcp", "socket-udp", "socket-unix", "clone-process", "memfd_create", "prlimit-parent", "pidfd_open-parent")
	if rep.LandlockABI < 6 {
		reached(t, f, "rt_sigqueueinfo-parent", "kill-parent")
	} else {
		t.Logf("Landlock ABI %d also scopes signals: rt_sigqueueinfo %s", rep.LandlockABI, f["rt_sigqueueinfo-parent"])
	}
}

// The drive's own non-dumpable state alone keeps a worker out of its
// /proc entries (environment, memory map, memory) once Landlock is gone;
// with Landlock both stop it (TestWorkerSandbox).
func TestNonDumpableParent(t *testing.T) {
	harden(t)
	t.Cleanup(func() { harden(t) })
	r, own, beside, token := layout(t)
	degraded(t, LayerLandlock)
	refused(t, run(t, r, probeJob(own, beside, token)), "parent-environ", "parent-maps", "parent-mem")
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	reached(t, run(t, r, probeJob(own, beside, token)), "parent-environ", "parent-maps")
}

// A worker's own non-dumpable state (set with the rlimits layer) keeps
// another worker out of its /proc links once Landlock is gone (Landlock
// also scopes ptrace-mode access to /proc between domains, so with it both
// stop the probe); without either, the probe reads the sibling's directory
// and open files.
func TestNonDumpableWorker(t *testing.T) {
	harden(t)
	r, own, beside, token := layout(t)
	wait := sibling(t, r, beside)
	refused(t, run(t, r, probeJob(own, beside, token)), "readlink-other-process", "dumpable")
	wait()
	degraded(t, LayerLandlock)
	wait = sibling(t, r, beside)
	refused(t, run(t, r, probeJob(own, beside, token)), "readlink-other-process", "dumpable")
	wait()
	degraded(t, LayerLandlock+","+LayerRlimits)
	wait = sibling(t, r, beside)
	reached(t, run(t, r, probeJob(own, beside, token)), "readlink-other-process", "dumpable")
	wait()
}

// The descriptor limit alone stops a worker holding many files.
func TestRlimitsLayer(t *testing.T) {
	harden(t)
	r, own, beside, token := layout(t)
	refused(t, run(t, r, probeJob(own, beside, token)), "nofile-64")
	degraded(t, LayerRlimits)
	reached(t, run(t, r, probeJob(own, beside, token)), "nofile-64")
}

// no_new_privs is not a layer that can go alone: without it an
// unprivileged process can install neither Landlock nor seccomp, so the
// worker refuses to run; where the runtime already set it (the pod's
// allowPrivilegeEscalation: false), the drive refuses a worker that does
// not report it. The start-up check reads NoNewPrivs from inside.
func TestNoNewPrivsLayer(t *testing.T) {
	harden(t)
	r, _, _, _ := layout(t)
	if st, err := r.CheckSandbox(context.Background()); err != nil || !slices.Contains(st.Layers, LayerNoNewPrivs) {
		t.Fatalf("check: %v %v", st, err)
	}
	inherited, _ := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	t.Setenv(removeEnv, "nnp")
	_, err := r.Run(context.Background(), &Job{Kind: kindProbe, Timeout: 5e9})
	var se *SandboxError
	if !errors.As(err, &se) {
		t.Fatalf("a worker without no_new_privs ran: %v", err)
	}
	t.Logf("refused (no_new_privs inherited from the runtime: %v): %v", inherited == 1, err)
}

// The drive refuses the reply of a worker missing any layer.
func TestDegradedReplyRefused(t *testing.T) {
	harden(t)
	r, own, beside, token := layout(t)
	for _, l := range []string{LayerLandlock, LayerSeccomp, LayerRlimits} {
		t.Setenv(removeEnv, l)
		rep, err := r.Run(context.Background(), probeJob(own, beside, token))
		var se *SandboxError
		if !errors.As(err, &se) || !slices.Equal(se.Layers, []string{l}) || rep != nil {
			t.Errorf("without %s: reply %v, error %v", l, rep, err)
		}
	}
}

// The start-up check fails, naming the layer, when any is missing: the
// feature then stays off (cmd/drive-api, TestDatabasesOffWithoutSandbox).
func TestStartupCheckRefusesMissingLayer(t *testing.T) {
	harden(t)
	r, _, _, _ := layout(t)
	for _, c := range []struct {
		remove string
		want   []string
	}{
		{LayerLandlock, []string{LayerLandlock}}, {LayerSeccomp, []string{LayerSeccomp}}, {LayerRlimits, []string{LayerRlimits}},
		// Landlock can't be put in place without it, or (inherited from
		// the runtime) the worker doesn't report it.
		{"nnp", []string{LayerLandlock, LayerNoNewPrivs}},
	} {
		t.Setenv(removeEnv, c.remove)
		_, err := r.CheckSandbox(context.Background())
		var se *SandboxError
		if !errors.As(err, &se) || !slices.ContainsFunc(se.Layers, func(l string) bool { return slices.Contains(c.want, l) }) {
			t.Errorf("without %s: %v", c.remove, err)
		}
	}
	t.Setenv(removeEnv, "")
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	defer harden(t)
	_, err := r.CheckSandbox(context.Background())
	var se *SandboxError
	if !errors.As(err, &se) || !slices.Equal(se.Layers, []string{LayerDumpable}) {
		t.Errorf("dumpable drive: %v", err)
	}
}
