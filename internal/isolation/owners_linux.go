//go:build linux

package isolation

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// OSOwners changes owners and modes on the real filesystem, at Root and below.
//
// The site's user may be able to rename what is in its tree while a restore
// runs, so no symlink is followed from Root down: each component is opened
// relative to its parent descriptor. The folders above Root are not the site's.
type OSOwners struct{ Root string }

// parent opens the folder holding path and returns it with path's last name.
func (o OSOwners) parent(path string) (int, string, error) {
	root := filepath.Clean(o.Root)
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if o.Root == "" || err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return -1, "", fmt.Errorf("isolation: %s is not under the tree %q", path, o.Root)
	}
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	fd, err := unix.Open(filepath.Dir(root), flags, 0)
	if err != nil {
		return -1, "", fmt.Errorf("isolation: open %s: %w", filepath.Dir(root), err)
	}
	names := []string{filepath.Base(root)}
	if rel != "." {
		names = append(names, strings.Split(rel, "/")...)
	}
	for _, name := range names[:len(names)-1] {
		next, err := unix.Openat(fd, name, flags|unix.O_NOFOLLOW, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, "", fmt.Errorf("isolation: open %s on the way to %s: %w", name, path, err)
		}
		fd = next
	}
	return fd, names[len(names)-1], nil
}

// Lchown implements Owners; it changes a symlink itself, never its target.
func (o OSOwners) Lchown(path string, uid, gid int) error {
	dir, name, err := o.parent(path)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	return unix.Fchownat(dir, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW)
}

// Chmod implements Owners; a symlink at path is an error.
func (o OSOwners) Chmod(path string, mode uint32) error {
	dir, name, err := o.parent(path)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dir) }()
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return unix.Fchmod(fd, mode&0o7777)
}
