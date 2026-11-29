//go:build !sqlexec_testhooks

package sqlitedb

// removeLayer removes nothing: every layer is on (the removal proof needs
// -tags sqlexec_testhooks, hooks_testhooks_test.go).
func removeLayer() {}
