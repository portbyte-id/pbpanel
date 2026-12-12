//go:build linux

package du

import (
	"io/fs"
	"syscall"
)

// allocated is the bytes a file holds on disk: its allocated 512-byte blocks.
func allocated(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return info.Size()
}
