package sqlexec

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Sandboxed: on Linux every worker runs under all of requiredLayers, and
// the drive refuses the reply of one that doesn't.
const Sandboxed = true

// requiredLayers are the layers every worker's reply must report.
var requiredLayers = []string{LayerRlimits, LayerNoNewPrivs, LayerLandlock, LayerSeccomp}

// minLandlockABI is the oldest Landlock the feature runs on: 1 (Linux
// 5.13; Ubuntu 22.04's 5.15). ABI 1 restricts every file access the
// worker needs restricted (read, write, create, remove, rename, link,
// directory listing, execute) to the job's directory and file. What later
// ABIs add is covered by the seccomp allow-list on every kernel, so it is
// used when there but not required: truncate (ABI 3; truncate(2) by path is
// not on the allow-list, ftruncate needs an fd Landlock let the worker
// open for writing), TCP bind/connect (ABI 4; socket(2) is not on the
// list), device ioctls (ABI 5; ioctl is not on the list), signals and
// abstract unix sockets outside the worker (ABI 6; kill and tgkill reach
// only the worker itself, the other signal calls are not on the list).
// Ubuntu 24.04's 6.8 is ABI 4.
const minLandlockABI = 1

// childAttr: the worker gets its own session (and process group, so a kill
// reaches anything it started), and dies with SIGKILL if the drive dies.
// Pdeathsig follows the thread that started the worker; Go keeps that
// thread for the process's life unless it is locked and exits, which the
// drive's code never does.
func childAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL}
}

// HardenParent makes the drive's process non-dumpable: another process of
// the same user (a worker) can then no longer read its /proc entries
// (environ, mem, maps) or ptrace it. Call it once at start.
func HardenParent() error {
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}

// parentHardened checks HardenParent held.
func parentHardened() error {
	d, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil {
		return fmt.Errorf("PR_GET_DUMPABLE: %w", err)
	}
	if d != 0 {
		return errors.New("the drive process is dumpable: its /proc entries are open to workers")
	}
	return nil
}

// PreferOOMKill makes the calling worker the kernel's first choice when
// the pod's memory runs out (oom_score_adj 1000: any process may raise its
// own). The budgets keep workers inside the pod's memory; the watchdog
// polls, so between two polls a worker can briefly hold more, and if that
// ever fills the pod, a worker dies rather than the drive. Call it before
// Narrow (Landlock closes /proc).
func PreferOOMKill() error {
	return os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
}

// limitData caps the worker's data segment (RLIMIT_DATA: since Linux 4.7
// every private writable mapping, so the Go heap and SQLite's allocator).
// An allocation past it fails; the watchdog stops the worker well before.
func limitData(n int64) (int64, error) {
	if err := setrlimit(unix.RLIMIT_DATA, uint64(n)); err != nil {
		return 0, err
	}
	return n, nil
}

func setrlimit(res int, n uint64) error {
	return unix.Setrlimit(res, &unix.Rlimit{Cur: n, Max: n})
}

// dumpableAtStart is PR_GET_DUMPABLE just before seccomp (the probe reports it).
var dumpableAtStart = -1

// rssFile is /proc/self/statm, opened before the sandbox closes /proc.
var rssFile *os.File

// rss is the worker's resident set now, in bytes (0 if unknown).
func rss() int64 {
	if rssFile == nil {
		f, err := os.Open("/proc/self/statm")
		if err != nil {
			return 0
		}
		rssFile = f
	}
	var b [128]byte
	if _, err := rssFile.Seek(0, 0); err != nil {
		return 0
	}
	n, _ := rssFile.Read(b[:])
	if n <= 0 {
		return 0
	}
	f := strings.Fields(string(b[:n]))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

// layerError is a layer the worker could not put in place.
type layerError struct {
	layer string
	err   error
}

func (e *layerError) Error() string { return e.layer + ": " + e.err.Error() }
func (e *layerError) Unwrap() error { return e.err }

// sandbox narrows a worker once it has its job, without any privilege, in
// this order: resource limits (and not dumpable), no_new_privs, Landlock (files: the job's
// directory read-write, its file read-only, nothing else), and a seccomp
// allow-list of system calls. Every layer is required: one that can't be
// put in place is an error, and the worker does no work. It returns the
// layers in force and the Landlock ABI used.
func sandbox(job *Job) (on []string, abi int, err error) {
	rss() // open /proc/self/statm and status while they can be
	if hwmFile == nil {
		hwmFile, _ = os.Open("/proc/self/status")
	}
	if !hookRemoved(LayerRlimits) {
		if err := rlimits(job); err != nil {
			return on, 0, &layerError{LayerRlimits, err}
		}
		on = append(on, LayerRlimits)
	}
	if !hookRemoved("nnp") {
		if err := noNewPrivs(); err != nil {
			return on, 0, &layerError{LayerNoNewPrivs, err}
		}
		on = append(on, LayerNoNewPrivs)
	}
	if !hookRemoved(LayerLandlock) {
		if abi, err = landlock(job); err != nil {
			return on, abi, &layerError{LayerLandlock, err}
		}
		on = append(on, LayerLandlock)
	}
	// For the probe: prctl is not on seccomp's allow-list.
	dumpableAtStart, _ = unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if !hookRemoved(LayerSeccomp) {
		if err := seccomp(); err != nil {
			return on, abi, &layerError{LayerSeccomp, err}
		}
		on = append(on, LayerSeccomp)
	}
	return on, abi, nil
}

// defaultFileBytes caps files of a job with no size limit (tests, checks).
const defaultFileBytes = 64 << 20

func rlimits(job *Job) error {
	// Files: stdin, stdout, stderr, the status pipe, statm, status, the
	// database, its journal, a directory for fsync, SQLite's few extras.
	if err := setrlimit(unix.RLIMIT_NOFILE, 32); err != nil {
		return fmt.Errorf("RLIMIT_NOFILE: %w", err)
	}
	// The database is capped by max_page_count; its rollback journal is at
	// most the pages it had plus a header per page.
	b := job.Limits.MaxBytes
	if b <= 0 {
		b = defaultFileBytes
	}
	if err := setrlimit(unix.RLIMIT_FSIZE, uint64(b+b/8+1<<20)); err != nil {
		return fmt.Errorf("RLIMIT_FSIZE: %w", err)
	}
	cpu := uint64(math.Ceil(job.Timeout.Seconds()))*2 + 2 // two threads busy
	if err := setrlimit(unix.RLIMIT_CPU, cpu); err != nil {
		return fmt.Errorf("RLIMIT_CPU: %w", err)
	}
	if err := setrlimit(unix.RLIMIT_CORE, 0); err != nil {
		return fmt.Errorf("RLIMIT_CORE: %w", err)
	}
	// Not dumpable: the worker's /proc entries (cwd, fd links, which name
	// its database's version) belong to root, so another worker can't read
	// them; Landlock doesn't cover readlink or stat.
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("PR_SET_DUMPABLE: %w", err)
	}
	if d, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || d != 0 {
		return fmt.Errorf("PR_GET_DUMPABLE is %d (%v)", d, err)
	}
	return nil
}

// allThreads explains AllThreadsSyscall's ENOTSUP: Go can apply a call to
// every thread only in a binary built without cgo, as the drive's image is
// (CGO_ENABLED=0). Built with cgo, the sandbox can't be put in place and
// the feature stays off.
func allThreads(e syscall.Errno) error {
	if e == syscall.ENOTSUP {
		return fmt.Errorf("%w: this binary was built with cgo, where Go can't apply it to every thread; build with CGO_ENABLED=0", e)
	}
	return e
}

func noNewPrivs() error {
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0); e != 0 {
		return allThreads(e)
	}
	if v, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0); err != nil || v != 1 {
		return fmt.Errorf("PR_GET_NO_NEW_PRIVS is %d (%v)", v, err)
	}
	return nil
}

// landlockMaxABI is the newest ABI whose rights this code knows.
const landlockMaxABI = 6

// landlock confines the worker's files to job.Dir (every right but
// execute) and, when the job's file is outside it (a read), that one file
// (read only). The handled rights follow the kernel's ABI (asking for one
// it doesn't know is an error); each later ABI only narrows further.
func landlock(job *Job) (int, error) {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		// ENOSYS: not in this kernel; EOPNOTSUPP: built but not enabled
		// (lsm=); EPERM or another: the container runtime's own filter.
		return 0, fmt.Errorf("not available (%w)", e)
	}
	abi := int(v)
	if abi < minLandlockABI {
		return abi, fmt.Errorf("ABI %d, below %d", abi, minLandlockABI)
	}
	if job.Dir == "" {
		return abi, errors.New("the job has no directory")
	}
	var fs uint64 = 1<<13 - 1 // ABI 1: execute … make_sym
	if abi >= 2 {
		fs |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		fs |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		fs |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	attr := struct{ fs, net, scoped uint64 }{fs: fs}
	size := uintptr(8)
	if abi >= 4 {
		// No rule allows a port: no TCP bind or connect at all.
		attr.net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		size = 16
	}
	if abi >= 6 {
		// No signals or abstract unix sockets outside the worker.
		attr.scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
		size = 24
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if e != 0 {
		return abi, fmt.Errorf("create_ruleset: %w", e)
	}
	defer unix.Close(int(fd))
	add := func(path string, allowed uint64, wantDir bool) error {
		pfd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer unix.Close(pfd)
		var st unix.Stat_t
		if err := unix.Fstat(pfd, &st); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR; isDir != wantDir || (!wantDir && st.Mode&unix.S_IFMT != unix.S_IFREG) {
			return fmt.Errorf("%s: not a %s", path, map[bool]string{true: "directory", false: "regular file"}[wantDir])
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: allowed, Parent_fd: int32(pfd)}
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); e != 0 {
			return fmt.Errorf("add_rule %s: %w", path, e)
		}
		return nil
	}
	if err := add(job.Dir, fs&^unix.LANDLOCK_ACCESS_FS_EXECUTE, true); err != nil {
		return abi, err
	}
	if job.Path != "" && !inDir(job.Dir, job.Path) {
		// The job's file, outside its directory: a read (Run refuses any
		// other), opened read-only and immutable, so SQLite looks for no
		// journal or WAL beside it.
		if err := add(filepath.Clean(job.Path), unix.LANDLOCK_ACCESS_FS_READ_FILE, false); err != nil {
			return abi, err
		}
	}
	// landlock_restrict_self acts on the calling thread only: every thread
	// of the process takes it through AllThreadsSyscall.
	if _, _, e := syscall.AllThreadsSyscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e == syscall.ENOTSUP {
		return 0, allThreads(e)
	} else if e != 0 {
		return abi, fmt.Errorf("restrict_self: %w", e)
	}
	return min(abi, landlockMaxABI), nil
}

// allowedSyscalls is the seccomp allow-list shared by amd64 and arm64
// (each architecture adds its own: archAllowed). Anything else fails with
// ENOSYS, as on a kernel without it: the Go runtime and libraries treat
// that as "not here" and fall back to a call on this list (clone3 to
// clone, faccessat2 to faccessat, statx to newfstatat, epoll_pwait2 to
// epoll_pwait, pidfd_* to nothing). A few calls are allowed only with
// some arguments; see seccomp.
var allowedSyscalls = []uintptr{
	// Go runtime: memory, threads (clone itself is filtered), signals,
	// scheduling, time, the poller, randomness, exit.
	unix.SYS_MMAP, unix.SYS_MUNMAP, unix.SYS_MADVISE, unix.SYS_MREMAP, // mremap: SQLite's allocator (modernc libc)
	unix.SYS_FUTEX, unix.SYS_SCHED_YIELD, unix.SYS_SCHED_GETAFFINITY,
	unix.SYS_RT_SIGACTION, unix.SYS_RT_SIGPROCMASK, unix.SYS_RT_SIGRETURN, unix.SYS_SIGALTSTACK,
	unix.SYS_GETTID, unix.SYS_GETPID, unix.SYS_GETPPID,
	unix.SYS_NANOSLEEP, unix.SYS_CLOCK_NANOSLEEP, unix.SYS_CLOCK_GETTIME, unix.SYS_GETTIMEOFDAY,
	unix.SYS_EPOLL_CREATE1, unix.SYS_EPOLL_CTL, unix.SYS_EPOLL_PWAIT, unix.SYS_EVENTFD2,
	unix.SYS_GETRANDOM, unix.SYS_RESTART_SYSCALL, unix.SYS_EXIT, unix.SYS_EXIT_GROUP,
	// Descriptors already open (the pipes, statm/status) and files
	// Landlock lets the worker open: SQLite's VFS and os.File.
	unix.SYS_READ, unix.SYS_WRITE, unix.SYS_READV, unix.SYS_WRITEV, unix.SYS_PREAD64, unix.SYS_PWRITE64,
	unix.SYS_OPENAT, unix.SYS_CLOSE, unix.SYS_LSEEK, unix.SYS_FCNTL, unix.SYS_FSTAT, unix.SYS_NEWFSTATAT, unix.SYS_STATX,
	unix.SYS_FSYNC, unix.SYS_FDATASYNC, unix.SYS_FTRUNCATE, unix.SYS_FALLOCATE, unix.SYS_FSTATFS,
	unix.SYS_UNLINKAT, unix.SYS_GETDENTS64, unix.SYS_FACCESSAT, unix.SYS_READLINKAT, unix.SYS_GETCWD,
	unix.SYS_FCHMOD, // SQLite sets a new journal's mode on its fd
	// SQLite asks who it runs as (it only chowns when root).
	unix.SYS_GETUID, unix.SYS_GETEUID, unix.SYS_GETGID, unix.SYS_GETEGID,
}

// seccomp installs the allow-list on every thread (TSYNC). Another
// architecture's calls (a 32-bit entry) kill the worker. kill and tgkill
// may only signal the worker itself (Go preempts its threads with tgkill);
// clone may only make a thread (CLONE_THREAD and CLONE_VM, no namespace);
// clone3 hides its flags in memory, so it is "not implemented" and Go
// falls back to clone. Everything not listed — sockets, exec, ptrace,
// process_vm_*, other signal calls (tkill, rt_sigqueueinfo,
// rt_tgsigqueueinfo, pidfd_*), io_uring, unshare/setns, mount, keyctl,
// bpf, perf_event_open, userfaultfd, prctl, prlimit64, chmod/chown/
// truncate/xattr/utimes by path, memfd_create, ioctl — is ENOSYS.
func seccomp() error {
	const (
		ld    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeq   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jset  = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret   = unix.BPF_RET | unix.BPF_K
		arg0  = 16 // seccomp_data.args[0], low word (little-endian)
		nsAll = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC |
			unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET
	)
	allow := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW}
	eperm := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)}
	enosys := unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)}
	other := enosys
	if hookRemoved("seccomp-trap") {
		other = unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_TRAP} // tests: crash with the call's stack
	}
	pid := uint32(os.Getpid())
	prog := []unix.SockFilter{
		{Code: ld, K: 4}, // seccomp_data.arch
		{Code: jeq, K: auditArch, Jt: 1, Jf: 0},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: ld, K: 0}, // seccomp_data.nr
		// kill / tgkill: on to the pid check, else past it.
		{Code: jeq, K: uint32(unix.SYS_KILL), Jt: 1, Jf: 0},
		{Code: jeq, K: uint32(unix.SYS_TGKILL), Jt: 0, Jf: 4},
		{Code: ld, K: arg0},
		{Code: jeq, K: pid, Jt: 0, Jf: 1},
		allow, eperm,
		// clone3: not implemented; clone: a thread only.
		{Code: jeq, K: uint32(unix.SYS_CLONE3), Jt: 0, Jf: 1},
		enosys,
		{Code: jeq, K: uint32(unix.SYS_CLONE), Jt: 0, Jf: 5},
		{Code: ld, K: arg0},
		{Code: jset, K: nsAll, Jt: 2, Jf: 0},
		{Code: jset, K: unix.CLONE_THREAD, Jt: 0, Jf: 1},
		allow, eperm,
	}
	// The rest: one test and one allow per call.
	for _, nr := range append(allowedSyscalls[:len(allowedSyscalls):len(allowedSyscalls)], archAllowed...) {
		prog = append(prog, unix.SockFilter{Code: jeq, K: uint32(nr), Jt: 0, Jf: 1}, allow)
	}
	prog = append(prog, other)
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	_, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&fprog)))
	runtime.KeepAlive(prog)
	if e != 0 {
		return e
	}
	return nil
}

// peakRSS is the worker's largest resident set, in bytes: VmHWM of its own
// memory map. (getrusage's maxrss would not do: across the exec it keeps
// the drive's own high-water mark, the vfork having shared its memory.)
var hwmFile *os.File

func peakRSS() int64 {
	v, _ := strconv.ParseInt(strings.TrimSuffix(procStatus("VmHWM"), " kB"), 10, 64)
	return v << 10
}

// procStatus is one field of /proc/self/status, read through the file
// opened before the sandbox.
func procStatus(field string) string {
	if hwmFile == nil {
		f, err := os.Open("/proc/self/status")
		if err != nil {
			return ""
		}
		hwmFile = f
	}
	if _, err := hwmFile.Seek(0, 0); err != nil {
		return ""
	}
	b := make([]byte, 4096)
	n, _ := hwmFile.Read(b)
	b = b[:max(n, 0)]
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, field+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// sandboxChecks is the start-up check's worker side (CheckSandbox): from
// inside the sandbox, each "layer:what=ok" is something that layer must
// refuse, and refused. job.SQL is a file beside the job's directory.
func sandboxChecks(job *Job) []string {
	var out []string
	note := func(name string, refused bool, detail string) {
		if refused {
			out = append(out, name+"=ok")
		} else {
			out = append(out, name+"=OPEN: "+detail)
		}
	}
	_, err := os.ReadFile(job.SQL)
	note(LayerLandlock+":read-beside", err != nil, "read "+job.SQL)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.Close(fd)
	}
	note(LayerSeccomp+":socket", err != nil, "made a socket")
	// siginfo with si_code SI_QUEUE; signal 0: the permission check only.
	var info [128]byte
	*(*int32)(unsafe.Pointer(&info[8])) = -1
	_, _, e := unix.RawSyscall(unix.SYS_RT_SIGQUEUEINFO, uintptr(os.Getppid()), 0, uintptr(unsafe.Pointer(&info[0])))
	note(LayerSeccomp+":signal-drive", e != 0, "may signal the drive")
	note(LayerSeccomp+":status", procStatus("Seccomp") == "2", "Seccomp: "+procStatus("Seccomp"))
	note(LayerNoNewPrivs+":status", procStatus("NoNewPrivs") == "1", "NoNewPrivs: "+procStatus("NoNewPrivs"))
	var held []int
	err = nil
	for len(held) < 64 && err == nil {
		var f int
		if f, err = unix.Open(job.Dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err == nil {
			held = append(held, f)
		}
	}
	for _, f := range held {
		unix.Close(f)
	}
	note(LayerRlimits+":nofile", err == unix.EMFILE, fmt.Sprintf("held %d descriptors (%v)", len(held), err))
	return out
}

func killChild(p *os.Process) error { return syscall.Kill(-p.Pid, syscall.SIGKILL) }
