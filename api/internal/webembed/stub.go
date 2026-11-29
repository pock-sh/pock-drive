//go:build !embedweb

package webembed

import "io/fs"

// FS is nil unless built with `-tags embedweb` (after staging dist-app into api/internal/webembed/dist).
var FS fs.FS = nil
