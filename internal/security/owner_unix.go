//go:build unix

package security

import (
	"io/fs"
	"syscall"
)

// ownerOf is the file's uid and gid; ok is false where the host has neither.
func ownerOf(info fs.FileInfo) (uid, gid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}
