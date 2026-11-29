//go:build linux && amd64

package sqlexec

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_X86_64

// archAllowed: amd64's own calls on the seccomp allow-list. arch_prctl:
// the Go runtime sets each new thread's TLS with it; epoll_wait: the
// poller; open, access, readlink, unlink, stat, lstat: the old path calls
// modernc's libc (musl) makes on amd64 for SQLite where arm64 has only
// the *at forms (Landlock checks them the same). x32 calls (nr |
// 0x40000000) match nothing here and are ENOSYS; fork and vfork are not
// listed.
var archAllowed = []uintptr{
	unix.SYS_ARCH_PRCTL, unix.SYS_EPOLL_WAIT,
	unix.SYS_OPEN, unix.SYS_ACCESS, unix.SYS_READLINK, unix.SYS_UNLINK, unix.SYS_STAT, unix.SYS_LSTAT,
}
