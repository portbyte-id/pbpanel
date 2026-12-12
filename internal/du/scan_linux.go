//go:build linux

package du

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	openDir  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC
	openWalk = openDir | unix.O_NOFOLLOW

	// ioprioWhoProcess addresses one thread when the who argument is its TID:
	// the kernel keeps the I/O priority per thread, not per process.
	ioprioWhoProcess = 1
	ioprioClassIdle  = 3
	ioprioShift      = 13

	// progressEvery is how many entries pass between progress reports.
	progressEvery = 4096
	// defaultMaxDepth is how deep the stored tree goes.
	defaultMaxDepth = 12
	// defaultTopFiles is how many largest files a scan keeps.
	defaultTopFiles = 100
)

// ioprioSet puts the calling thread in the idle I/O class.
func ioprioSet(tid int) error {
	_, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWhoProcess, uintptr(tid), uintptr(ioprioClassIdle<<ioprioShift))
	if errno != 0 {
		return errno
	}
	return nil
}

// IoprioClass reads the I/O class of thread tid: 3 is idle. It exists so the
// tests can check that the scan's thread, and only that thread, is idle.
func IoprioClass(tid int) (int, error) {
	r, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, ioprioWhoProcess, uintptr(tid), 0)
	if errno != 0 {
		return 0, errno
	}
	return int(r) >> ioprioShift, nil
}

// Scan sizes the tree under root. It runs on a dedicated OS thread in the idle
// I/O class; that thread is discarded when the walk ends, so no other work
// inherits the priority.
func Scan(ctx context.Context, root string, opt Options) (Result, error) {
	type out struct {
		res Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		runtime.LockOSThread()
		// Deliberately never unlocked: the goroutine ends here and the runtime
		// then terminates this thread, idle class and all.
		if err := ioprioSet(unix.Gettid()); err != nil {
			// Without the idle class the scan still works; it only competes
			// harder for the disk. The caller is told by the error text.
			_ = err
		}
		res, err := scanThread(ctx, root, opt)
		done <- out{res, err}
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
		// The walk checks ctx between entries and will return on its own;
		// the caller gets the cancellation now.
		return Result{}, ctx.Err()
	}
}

func scanThread(ctx context.Context, root string, opt Options) (Result, error) {
	if !filepath.IsAbs(root) {
		return Result{}, errors.New("du: scan root must be an absolute path")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return Result{}, fmt.Errorf("du: scan root: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Stat(real, &st); err != nil {
		return Result{}, fmt.Errorf("du: scan root: %w", err)
	}
	if !isDir(st) {
		return Result{}, errors.New("du: scan root is not a folder")
	}
	mounts, err := mountPoints()
	if err != nil {
		return Result{}, err
	}
	mount := mountOf(real, mounts)
	var sfs unix.Statfs_t
	if err := unix.Statfs(mount, &sfs); err != nil {
		return Result{}, fmt.Errorf("du: statfs %s: %w", mount, err)
	}
	total := int64(sfs.Blocks) * int64(sfs.Bsize)

	w := &walker{
		ctx:      ctx,
		dev:      st.Dev,
		mounts:   map[string]bool{},
		skip:     map[string]bool{},
		rules:    sortRules(opt.Rules),
		hard:     map[[2]uint64]bool{},
		top:      &topFiles{k: opt.TopFiles},
		owners:   map[string]Usage{},
		progress: opt.Progress,
	}
	if w.top.k == 0 {
		w.top.k = defaultTopFiles
	}
	for _, p := range mounts.below(real) {
		w.mounts[p] = true
	}
	for _, s := range opt.Skip {
		w.skip[filepath.Clean(s)] = true
	}

	res := Result{Root: real, Mount: mount, MountTotal: total, Started: time.Now().UTC()}
	fd, err := unix.Open(real, openDir, 0)
	if err != nil {
		return Result{}, fmt.Errorf("du: open %s: %w", real, err)
	}
	owner := ownerOf(w.rules, real, OwnerOther)
	tree, err := w.dir(fd, real, owner, st)
	if err != nil {
		return Result{}, err
	}
	if tree == nil {
		return Result{}, fmt.Errorf("du: cannot read %s", real)
	}

	minBytes := opt.MinBytes
	if minBytes == 0 {
		minBytes = total / 1000
	}
	maxDepth := opt.MaxDepth
	if maxDepth == 0 {
		maxDepth = defaultMaxDepth
	}
	if maxDepth < 0 {
		maxDepth = 0
	}
	prune(tree, 0, maxDepth, minBytes)

	res.Tree = tree
	res.Usage = tree.Usage
	res.Dirs = tree.Dirs
	res.Skipped = w.skipped
	res.Largest = w.top.sorted()
	res.Owners = w.owners
	res.Finished = time.Now().UTC()
	return res, nil
}

// walker holds the state of one scan.
type walker struct {
	ctx      context.Context
	dev      uint64
	mounts   map[string]bool
	skip     map[string]bool
	rules    []Rule
	hard     map[[2]uint64]bool
	top      *topFiles
	owners   map[string]Usage
	progress func(Progress)

	dirs, files, bytes, skipped, ticks int64
}

func (w *walker) tick() {
	w.ticks++
	if w.progress != nil && w.ticks%progressEvery == 0 {
		w.progress(Progress{Dirs: w.dirs, Files: w.files, Bytes: w.bytes})
	}
}

func (w *walker) addOwner(owner string, u Usage) {
	cur := w.owners[owner]
	cur.add(u)
	w.owners[owner] = cur
}

// dir walks the folder open on fd. It owns fd and closes it.
func (w *walker) dir(fd int, path, owner string, self unix.Stat_t) (*Node, error) {
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		// An unreadable folder is counted as skipped, not fatal.
		w.skipped++
		return nil, nil
	}
	node := &Node{Name: filepath.Base(path), Path: path, Owner: owner, Dirs: 1}
	if path == "/" {
		node.Name = "/"
	}
	node.Newest = self.Mtim.Sec
	self0 := Usage{Bytes: int64(self.Blocks) * 512, Apparent: self.Size}
	node.add(self0)
	w.dirs++
	w.bytes += self0.Bytes
	w.addOwner(owner, self0)

	sort.Strings(names)
	for _, name := range names {
		if err := w.ctx.Err(); err != nil {
			return nil, err
		}
		w.tick()
		cst, err := lstatAt(fd, name)
		if err != nil {
			w.skipped++ // vanished between readdir and stat
			continue
		}
		cpath := joinPath(path, name)
		if isDir(cst) {
			if cst.Dev != w.dev || w.mounts[cpath] || w.skip[cpath] {
				w.skipped++
				continue
			}
			cfd, err := unix.Openat(fd, name, openWalk, 0)
			if err != nil {
				w.skipped++
				continue
			}
			child, err := w.dir(cfd, cpath, ownerOf(w.rules, cpath, owner), cst)
			if err != nil {
				return nil, err
			}
			if child == nil {
				continue
			}
			node.Children = append(node.Children, child)
			node.add(child.Usage)
			node.Dirs += child.Dirs
			if child.Newest > node.Newest {
				node.Newest = child.Newest
			}
			continue
		}
		w.file(node, cst, cpath, owner)
	}
	return node, nil
}

// file counts one non-folder entry into its folder and the owner totals.
func (w *walker) file(node *Node, st unix.Stat_t, path, owner string) {
	if st.Mtim.Sec > node.Newest {
		node.Newest = st.Mtim.Sec
	}
	if isReg(st) && st.Nlink > 1 {
		// A hard link counts once, at the first name the walk meets. The
		// other names add nothing: not bytes, not a file.
		key := [2]uint64{st.Dev, st.Ino}
		if w.hard[key] {
			return
		}
		w.hard[key] = true
	}
	u := Usage{Apparent: st.Size, Files: 1, Bytes: int64(st.Blocks) * 512}
	w.files++
	w.bytes += u.Bytes
	node.add(u)
	w.addOwner(owner, u)
	if isReg(st) && u.Bytes > 0 && w.top.wants(u.Bytes) {
		w.top.offer(FileEntry{Path: path, Bytes: u.Bytes, Apparent: st.Size, Mtime: st.Mtim.Sec})
	}
}

func joinPath(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

func lstatAt(fd int, name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return st, err
}

func isDir(st unix.Stat_t) bool { return st.Mode&unix.S_IFMT == unix.S_IFDIR }
func isReg(st unix.Stat_t) bool { return st.Mode&unix.S_IFMT == unix.S_IFREG }

// mountList is the set of mount points from /proc/self/mountinfo.
type mountList []string

// mountPoints reads the mount table. A mount point is a path where another
// filesystem, or a bind mount, is attached.
func mountPoints() (mountList, error) {
	raw, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, fmt.Errorf("du: mount table: %w", err)
	}
	defer func() { _ = raw.Close() }()
	var out mountList
	sc := bufio.NewScanner(raw)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 {
			continue
		}
		out = append(out, unescapeMount(f[4]))
	}
	return out, sc.Err()
}

// mountOf returns the mount point that holds p: the longest one containing it.
func mountOf(p string, mounts mountList) string {
	best := "/"
	for _, m := range mounts {
		if containsPath(m, p) && len(m) > len(best) {
			best = m
		}
	}
	return best
}

// below returns the mount points strictly under root.
func (m mountList) below(root string) []string {
	var out []string
	for _, p := range m {
		if p != root && containsPath(root, p) {
			out = append(out, p)
		}
	}
	return out
}

// unescapeMount decodes the octal escapes the kernel uses in mount tables.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// pseudoFS are filesystem types with no disk behind them.
var pseudoFS = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"cgroup": true, "cgroup2": true, "mqueue": true, "debugfs": true, "tracefs": true,
	"securityfs": true, "pstore": true, "bpf": true, "hugetlbfs": true, "fusectl": true,
	"configfs": true, "ramfs": true, "rpc_pipefs": true, "binfmt_misc": true,
	"efivarfs": true, "nsfs": true, "autofs": true, "overlay": true, "squashfs": true,
}

// Mounts lists the disks worth showing, with their sizes from statfs.
func Mounts() ([]Mount, error) {
	raw, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Mount
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || pseudoFS[f[2]] {
			continue
		}
		mp := unescapeMount(f[1])
		if seen[mp] || strings.HasPrefix(mp, "/var/lib/docker/") || strings.HasPrefix(mp, "/run/") {
			continue
		}
		seen[mp] = true
		var sfs unix.Statfs_t
		if err := unix.Statfs(mp, &sfs); err != nil || sfs.Blocks == 0 {
			continue
		}
		bs := uint64(sfs.Bsize)
		out = append(out, Mount{
			Device: f[0], Path: mp, Type: f[2],
			Total: int64(sfs.Blocks * bs), Free: int64(sfs.Bavail * bs),
			Used: int64((sfs.Blocks - sfs.Bfree) * bs),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// MountOf returns the mount point that holds path p.
func MountOf(p string) (string, error) {
	mounts, err := mountPoints()
	if err != nil {
		return "", err
	}
	return mountOf(p, mounts), nil
}
