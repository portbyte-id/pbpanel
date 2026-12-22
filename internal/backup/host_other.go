//go:build !linux && !darwin

package backup

import (
	"io/fs"
	"math"
)

// The panel runs on Linux. These stand-ins only keep other platforms building.

func ownerOf(fs.FileInfo) (uid, gid int) { return 0, 0 }

func diskSpace(string) (free, total uint64, err error) { return math.MaxInt64, math.MaxInt64, nil }

func lockFile(string) (release func(), ok bool, err error) { return func() {}, true, nil }

const noFollow = 0
