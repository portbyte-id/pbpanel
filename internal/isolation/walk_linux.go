//go:build linux

package isolation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ChownTree gives a site's tree to the site's user, uid. See walk for the rules.
func ChownTree(ctx context.Context, root string, uid, gid int, dirMode, fileMode uint32, j *Journal, progress func(int)) (int, error) {
	if !filepath.IsAbs(root) {
		return 0, fmt.Errorf("isolation: tree root %q is not absolute", root)
	}
	return walk(ctx, unix.AT_FDCWD, root, root, uid, uid, gid, dirMode, fileMode, j, progress)
}

// ChownTreeAt is ChownTree for the tree called name in the open directory dirfd,
// for a caller that has decided on that directory and must not look its path up
// again: a folder on the way may have been swapped for a symlink since. root is
// the tree's path, for the journal and errors only.
func ChownTreeAt(ctx context.Context, dirfd int, name, root string, uid, gid int, dirMode, fileMode uint32, j *Journal, progress func(int)) (int, error) {
	return walk(ctx, dirfd, name, root, uid, uid, gid, dirMode, fileMode, j, progress)
}

// ReturnTree takes a tree back from the site's user, siteUID, and gives it to
// uid. See walk for the rules.
func ReturnTree(ctx context.Context, root string, siteUID, uid, gid int, dirMode, fileMode uint32, j *Journal, progress func(int)) (int, error) {
	if !filepath.IsAbs(root) {
		return 0, fmt.Errorf("isolation: tree root %q is not absolute", root)
	}
	return walk(ctx, unix.AT_FDCWD, root, root, siteUID, uid, gid, dirMode, fileMode, j, progress)
}

// walk changes the owner of root, which is name in dirfd, and everything under it
// to uid and gid:
// directories get dirMode, regular files get fileMode, symlinks keep their mode.
//
// The walk is descriptor-based. Every name is opened relative to its parent
// descriptor with O_NOFOLLOW, so a symlink swapped in during the walk is never
// followed. It does not cross a filesystem boundary: a mount point below root is
// another filesystem and belongs to nothing here. Each inode is written to the
// journal, when one is given, before it is changed. It returns how many inodes
// it changed.
//
// siteUID is the user that belongs to this site alone. A regular file with
// several names may be named from outside the tree too, by another site sharing
// the same user, so it is changed only when siteUID already owns it. One that
// already has the target owner is left as it is, and any other is ErrHardLink.
func walk(ctx context.Context, dirfd int, name, root string, siteUID, uid, gid int, dirMode, fileMode uint32, j *Journal, progress func(int)) (int, error) {
	// The root may be a folder, a regular file or a symlink; a symlink is
	// changed itself, never followed.
	var lst unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &lst, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, fmt.Errorf("isolation: stat %s: %w", root, err)
	}
	w := &walker{ctx: ctx, siteUID: siteUID, uid: uid, gid: gid, dirMode: dirMode, fileMode: fileMode, j: j, progress: progress, dev: lst.Dev}
	if lst.Mode&unix.S_IFMT == unix.S_IFLNK {
		if err := w.j.Record(Entry{Path: root, UID: int(lst.Uid), GID: int(lst.Gid), Mode: uint32(lst.Mode)}); err != nil {
			return 0, err
		}
		if err := unix.Fchownat(dirfd, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return 0, fmt.Errorf("isolation: chown link %s: %w", root, err)
		}
		return 1, nil
	}
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if lst.Mode&unix.S_IFMT == unix.S_IFDIR {
		flags |= unix.O_DIRECTORY
	} else {
		flags |= unix.O_NONBLOCK
	}
	fd, err := unix.Openat(dirfd, name, flags, 0)
	if err != nil {
		return 0, fmt.Errorf("isolation: open %s: %w", root, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, fmt.Errorf("isolation: stat %s: %w", root, err)
	}
	if err := w.change(fd, root, st); err != nil {
		return w.n, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return w.n, nil
	}
	return w.n, w.dir(fd, root)
}

type walker struct {
	ctx               context.Context
	siteUID           int
	uid, gid          int
	dirMode, fileMode uint32
	j                 *Journal
	progress          func(int)
	dev               uint64
	n                 int
}

// change records one open inode and then changes it. fd is an open descriptor of
// the inode itself; st is what the walk saw for it.
func (w *walker) change(fd int, p string, st unix.Stat_t) error {
	var cur unix.Stat_t
	if err := unix.Fstat(fd, &cur); err != nil {
		return fmt.Errorf("isolation: stat %s: %w", p, err)
	}
	if cur.Ino != st.Ino || cur.Dev != st.Dev {
		return fmt.Errorf("isolation: %s changed while it was being walked", p)
	}
	if cur.Mode&unix.S_IFMT == unix.S_IFREG && cur.Nlink > 1 && int(cur.Uid) != w.siteUID {
		if int(cur.Uid) == w.uid && int(cur.Gid) == w.gid {
			return nil
		}
		return fmt.Errorf("%w: %s has %d names and belongs to uid %d; replace it with a copy and retry", ErrHardLink, p, cur.Nlink, cur.Uid)
	}
	if err := w.j.Record(Entry{Path: p, UID: int(cur.Uid), GID: int(cur.Gid), Mode: uint32(cur.Mode)}); err != nil {
		return err
	}
	if err := unix.Fchown(fd, w.uid, w.gid); err != nil {
		return fmt.Errorf("isolation: chown %s: %w", p, err)
	}
	mode := w.fileMode
	if cur.Mode&unix.S_IFMT == unix.S_IFDIR {
		mode = w.dirMode
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		return fmt.Errorf("isolation: chmod %s: %w", p, err)
	}
	w.n++
	if w.progress != nil && w.n%500 == 0 {
		w.progress(w.n)
	}
	return nil
}

func (w *walker) dir(fd int, dirPath string) error {
	dup, err := unix.Dup(fd)
	if err != nil {
		return fmt.Errorf("isolation: dup %s: %w", dirPath, err)
	}
	f := os.NewFile(uintptr(dup), dirPath)
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("isolation: read %s: %w", dirPath, err)
	}
	for _, name := range names {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if err := w.entry(fd, dirPath, name); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) entry(dirfd int, dirPath, name string) error {
	p := filepath.Join(dirPath, name)
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("isolation: stat %s: %w", p, err)
	}
	if st.Dev != w.dev {
		return nil
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		if err := w.j.Record(Entry{Path: p, UID: int(st.Uid), GID: int(st.Gid), Mode: uint32(st.Mode)}); err != nil {
			return err
		}
		if err := unix.Fchownat(dirfd, name, w.uid, w.gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("isolation: chown link %s: %w", p, err)
		}
		w.n++
		return nil
	case unix.S_IFDIR:
		cfd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("isolation: open %s: %w", p, err)
		}
		defer func() { _ = unix.Close(cfd) }()
		var cst unix.Stat_t
		if err := unix.Fstat(cfd, &cst); err != nil {
			return fmt.Errorf("isolation: stat %s: %w", p, err)
		}
		if err := w.change(cfd, p, cst); err != nil {
			return err
		}
		return w.dir(cfd, p)
	case unix.S_IFREG:
		ffd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("isolation: open %s: %w", p, err)
		}
		defer func() { _ = unix.Close(ffd) }()
		var fst unix.Stat_t
		if err := unix.Fstat(ffd, &fst); err != nil {
			return fmt.Errorf("isolation: stat %s: %w", p, err)
		}
		return w.change(ffd, p, fst)
	default:
		// Sockets, FIFOs and device nodes belong to the host, not to a site's files.
		return nil
	}
}

// Owner returns the owner of a path, not following a final symlink. The site
// checks read it to see whether a root belongs to its site.
func Owner(path string) (uid, gid int, err error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, 0, fmt.Errorf("isolation: stat %s: %w", path, err)
	}
	return int(st.Uid), int(st.Gid), nil
}
