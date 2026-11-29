//go:build !linux && !js

package sqlexec

// syscalls: nothing to report outside Linux (no seccomp there).
func syscalls(func(string, error, string)) {}
