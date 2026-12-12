//go:build !linux

package du

import "io/fs"

// allocated falls back to the logical size where block counts are not read.
func allocated(info fs.FileInfo) int64 { return info.Size() }
