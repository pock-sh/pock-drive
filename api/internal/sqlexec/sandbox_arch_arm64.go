//go:build linux && arm64

package sqlexec

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_AARCH64

// archAllowed: arm64 has only the *at file calls (in allowedSyscalls) and
// no fork, vfork or other old-style calls to add.
var archAllowed []uintptr
