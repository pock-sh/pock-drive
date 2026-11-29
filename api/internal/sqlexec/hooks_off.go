//go:build !sqlexec_testhooks

package sqlexec

// A release build has no test hooks: no environment variable can take a
// sandbox layer away from a worker, and the drive refuses every reply from
// a worker that does not report every layer (docs/databases.md, "The
// worker sandbox"). Tests that take layers away build with
// -tags sqlexec_testhooks (hooks_on.go).
const testHooks = false

// hookEnv is what Run forwards to a worker for the hooks: nothing.
func hookEnv() []string { return nil }

// hookRemoved reports whether a test took layer away: never.
func hookRemoved(string) bool { return false }

// hookAcceptDegraded reports whether a test accepts a reply from a worker
// missing a layer: never.
func hookAcceptDegraded() bool { return false }
