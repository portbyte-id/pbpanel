package php

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// readMountInfo is the mount table of a process, as its own sandbox sees it.
func readMountInfo(pid int) ([]byte, error) {
	return os.ReadFile("/proc/" + strconv.Itoa(pid) + "/mountinfo")
}

// writableIn reports whether file is writable under the mount table: the
// deepest mount at or above it decides, and a later entry covers an earlier one.
func writableIn(mountInfo []byte, file string) bool {
	depth, rw := -1, false
	for line := range strings.SplitSeq(string(mountInfo), "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		at := f[4]
		if at != file && !strings.HasPrefix(file, strings.TrimSuffix(at, "/")+"/") {
			continue
		}
		if len(at) >= depth {
			depth, rw = len(at), slices.Contains(strings.Split(f[5], ","), "rw")
		}
	}
	return rw
}

// sandboxStale reports whether the running master's sandbox lacks write access to
// a path its unit lists. A master keeps the mounts it started with: a path added
// to the unit since is read-only to it, and a single-file mount is lost when the
// file is renamed or removed outside. A reload would then fail, so only a restart
// will do. A mount table that cannot be read is not treated as stale.
func (s *Service) sandboxStale(pid int) bool {
	table, err := s.mounts(pid)
	if err != nil {
		return false
	}
	for _, p := range writablePaths(s.p, s.ver) {
		// systemd mounts what a symlink points at.
		if target, err := filepath.EvalSymlinks(p); err == nil {
			p = filepath.ToSlash(target)
		}
		if !writableIn(table, p) {
			return true
		}
	}
	return false
}
