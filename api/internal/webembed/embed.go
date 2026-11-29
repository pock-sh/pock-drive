//go:build embedweb

package webembed

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var raw embed.FS

// FS serves the embedded GPUI WebGPU bundle directly from the single drive-api binary.
var FS fs.FS

func init() {
	sub, err := fs.Sub(raw, "dist")
	if err == nil {
		FS = sub
	}
}
