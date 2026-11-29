//go:build sqlexec_testhooks

package sqlitedb

import "os"

// removeLayer: DRIVE_SQLITEDB_REMOVE=<layer> removes one layer for a whole
// test run, the proof that the layer's own test fails without it
// (docs/databases.md, "Safety"). Only in test binaries built with
// -tags sqlexec_testhooks; no build of the drive reads this variable.
func removeLayer() {
	switch os.Getenv("DRIVE_SQLITEDB_REMOVE") {
	case "authorizer":
		layers.noAuthorizer = true
	case "readonly":
		layers.noReadOnly = true
	case "queryonly":
		layers.noQueryOnly = true
	case "defensive":
		layers.noDefensive = true
	case "memtemp":
		layers.fileTemp = true
	case "attach":
		layers.attach = true
	case "trustedschema":
		layers.trustedSchema = true
	case "virtualdeny":
		layers.noVirtualDeny = true
	case "virtuallist":
		layers.noListVirtual = true
	case "virtualtext":
		layers.noTextVirtual = true
	case "altermode":
		layers.alterAnyMode = true
	case "modules":
		layers.keepModules = true
	}
}
