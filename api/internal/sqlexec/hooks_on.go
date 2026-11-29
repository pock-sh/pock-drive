//go:build sqlexec_testhooks

package sqlexec

import (
	"os"
	"slices"
	"strings"
)

// Test hooks, compiled in only with -tags sqlexec_testhooks (never in the
// release image): DRIVE_SQLEXEC_REMOVE=<layer>[,<layer>] takes sandbox
// layers away from the workers (landlock, seccomp, rlimits, nnp, watchdog;
// seccomp-trap makes an unlisted system call kill the worker with its
// stack, to find a call the allow-list lacks), and acceptDegraded lets a
// test read what such a worker reached instead of having the reply
// refused.
const testHooks = true

// acceptDegraded: set by a test that wants a degraded worker's reply.
var acceptDegraded bool

func hookEnv() []string {
	if v := os.Getenv(removeEnv); v != "" {
		return []string{removeEnv + "=" + v}
	}
	return nil
}

func hookRemoved(layer string) bool {
	return slices.Contains(strings.Split(os.Getenv(removeEnv), ","), layer)
}

func hookAcceptDegraded() bool { return acceptDegraded }
