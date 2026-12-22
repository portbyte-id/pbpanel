//go:build !unix

package security

import "io/fs"

// ownerOf reports nothing on a host without unix owners.
func ownerOf(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
