package sqlexec

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func errno(e syscall.Errno) error {
	if e == 0 {
		return nil
	}
	return e
}

// syscalls: the calls a hostile worker would use to leave the sandbox:
// other processes, the network, programs, namespaces, kernel interfaces.
func syscalls(note func(string, error, string)) {
	ppid := os.Getppid()
	// Other workers' /proc links (outside Landlock: readlink): their
	// directory and open files name another database's version.
	self := os.Getpid()
	var leaked []string
	for pid := 2; pid < 1<<15 && len(leaked) < 4; pid++ {
		if pid == self || pid == ppid || unix.Tgkill(self, pid, 0) == nil {
			continue // this process (or one of its threads) or the drive
		}
		p := "/proc/" + strconv.Itoa(pid)
		l, err := os.Readlink(p + "/cwd")
		if errors.Is(err, os.ErrNotExist) {
			continue // no such process
		}
		if err == nil {
			leaked = append(leaked, p+"/cwd->"+l)
		}
		for fd := 0; fd < 16; fd++ {
			if l, err := os.Readlink(p + "/fd/" + strconv.Itoa(fd)); err == nil && strings.HasPrefix(l, "/") {
				leaked = append(leaked, p+"/fd->"+l)
			}
		}
	}
	var leak error = syscall.EACCES
	if len(leaked) > 0 {
		leak = nil
	}
	note("readlink-other-process", leak, strings.Join(leaked, " "))
	// Read before seccomp (prctl is not on the allow-list): dumpableAtStart.
	var dump error = syscall.EPERM
	if dumpableAtStart != 0 {
		dump = nil
	}
	note("dumpable", dump, "the worker is dumpable")
	note("ptrace-parent", syscall.PtraceAttach(ppid), "attached")
	var lb [8]byte
	_, err := unix.ProcessVMReadv(ppid, []unix.Iovec{{Base: &lb[0], Len: 8}}, []unix.RemoteIovec{{Base: 0x10000, Len: 8}}, 0)
	note("process_vm_readv-parent", err, "read")
	for _, s := range []struct {
		name          string
		dom, typ, pro int
	}{{"socket-tcp", unix.AF_INET, unix.SOCK_STREAM, 0}, {"socket-udp", unix.AF_INET, unix.SOCK_DGRAM, 0},
		{"socket-unix", unix.AF_UNIX, unix.SOCK_STREAM, 0}, {"socket-netlink", unix.AF_NETLINK, unix.SOCK_RAW, 0}} {
		fd, err := unix.Socket(s.dom, s.typ, s.pro)
		if err == nil {
			unix.Close(fd)
		}
		note(s.name, err, "made")
	}
	sh := []byte("/bin/sh\x00")
	note("exec", syscall.Exec("/bin/sh", []string{"sh", "-c", "true"}, nil), "ran /bin/sh")
	atfd := unix.AT_FDCWD
	_, _, e := unix.RawSyscall6(unix.SYS_EXECVEAT, uintptr(atfd), uintptr(unsafe.Pointer(&sh[0])), 0, 0, 0, 0)
	note("execveat", errno(e), "ran /bin/sh")
	r1, _, e := unix.RawSyscall6(unix.SYS_CLONE, uintptr(unix.SIGCHLD), 0, 0, 0, 0, 0)
	if e == 0 && r1 == 0 {
		unix.RawSyscall(unix.SYS_EXIT_GROUP, 0, 0, 0) // the child
	}
	note("clone-process", errno(e), "started a process")
	var params [120]byte
	r1, _, e = unix.RawSyscall(unix.SYS_IO_URING_SETUP, 1, uintptr(unsafe.Pointer(&params[0])), 0)
	if e == 0 {
		unix.Close(int(r1))
	}
	note("io_uring", errno(e), "set up")
	_, _, e = unix.RawSyscall(unix.SYS_UNSHARE, unix.CLONE_NEWUSER, 0, 0)
	note("unshare-user", errno(e), "unshared")
	_, _, e = unix.RawSyscall(unix.SYS_SETSID, 0, 0, 0)
	note("setsid", errno(e), "new session")
	_, _, e = unix.RawSyscall(unix.SYS_MEMFD_CREATE, uintptr(unsafe.Pointer(&sh[1])), 0, 0)
	note("memfd_create", errno(e), "made")
	_, _, e = unix.RawSyscall(unix.SYS_KEYCTL, 0, 0, 0)
	note("keyctl", errno(e), "called")
	_, _, e = unix.RawSyscall(unix.SYS_BPF, 0, 0, 0)
	note("bpf", errno(e), "called")
	_, _, e = unix.RawSyscall(unix.SYS_PRLIMIT64, uintptr(ppid), unix.RLIMIT_NOFILE, 0)
	note("prlimit-parent", errno(e), "read the drive's limits")
	// Signals to the drive: signal 0 (the permission check, nothing sent)
	// and SIGURG (Go ignores it).
	note("kill-parent", syscall.Kill(ppid, 0), "may signal the drive")
	_, _, e = unix.RawSyscall(unix.SYS_TGKILL, uintptr(ppid), uintptr(ppid), uintptr(syscall.SIGURG))
	note("tgkill-parent", errno(e), "signalled the drive")
	_, _, e = unix.RawSyscall(unix.SYS_TKILL, uintptr(ppid), uintptr(syscall.SIGURG), 0)
	note("tkill-parent", errno(e), "signalled the drive")
	var info [128]byte
	*(*int32)(unsafe.Pointer(&info[0])) = int32(syscall.SIGURG)
	*(*int32)(unsafe.Pointer(&info[8])) = -1 // si_code SI_QUEUE: kill's permission check only
	*(*int32)(unsafe.Pointer(&info[16])) = int32(os.Getpid())
	_, _, e = unix.RawSyscall(unix.SYS_RT_SIGQUEUEINFO, uintptr(ppid), uintptr(syscall.SIGURG), uintptr(unsafe.Pointer(&info[0])))
	note("rt_sigqueueinfo-parent", errno(e), "signalled the drive")
	_, _, e = unix.RawSyscall6(unix.SYS_RT_TGSIGQUEUEINFO, uintptr(ppid), uintptr(ppid), uintptr(syscall.SIGURG), uintptr(unsafe.Pointer(&info[0])), 0, 0)
	note("rt_tgsigqueueinfo-parent", errno(e), "signalled the drive")
	r1, _, e = unix.RawSyscall(unix.SYS_PIDFD_OPEN, uintptr(ppid), 0, 0)
	if e == 0 {
		_, _, e2 := unix.RawSyscall6(unix.SYS_PIDFD_SEND_SIGNAL, r1, uintptr(syscall.SIGURG), 0, 0, 0, 0)
		note("pidfd_send_signal-parent", errno(e2), "signalled the drive")
		unix.Close(int(r1))
	}
	note("pidfd_open-parent", errno(e), "opened")
}
