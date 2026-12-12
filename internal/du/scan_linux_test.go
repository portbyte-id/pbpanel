//go:build linux

package du

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

const mib = 1 << 20

// writeFile writes n bytes of data under dir/name, creating folders as needed.
func writeFile(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i)
	}
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scanOK(t *testing.T, root string, opt Options) Result {
	t.Helper()
	res, err := Scan(context.Background(), root, opt)
	if err != nil {
		t.Fatalf("Scan(%s): %v", root, err)
	}
	return res
}

func TestScanCountsAllocatedBlocksNotApparentSize(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real.bin"), mib)
	sparse := filepath.Join(root, "sparse.img")
	f, err := os.Create(sparse)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 * mib); err != nil { // 64 MiB of hole, no blocks
		t.Fatal(err)
	}
	_ = f.Close()

	res := scanOK(t, root, Options{})
	if res.Apparent < 65*mib {
		t.Fatalf("apparent = %d, want at least 65 MiB", res.Apparent)
	}
	if res.Bytes >= res.Apparent {
		t.Fatalf("allocated (%d) should be far below apparent (%d) for a sparse file", res.Bytes, res.Apparent)
	}
	if res.Bytes < mib {
		t.Fatalf("allocated = %d, want at least the 1 MiB real file", res.Bytes)
	}
	if res.Files != 2 {
		t.Fatalf("files = %d, want 2", res.Files)
	}
}

func TestHardLinkedInodeCountsOnce(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "data.bin"), 4*mib)
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "a", "data.bin"), filepath.Join(root, "b", "data-link.bin")); err != nil {
		t.Fatal(err)
	}
	res := scanOK(t, root, Options{})
	if res.Files != 1 {
		t.Fatalf("files = %d, want 1: the second name is the same inode", res.Files)
	}
	if res.Bytes >= 8*mib {
		t.Fatalf("allocated = %d: the hard link was counted twice", res.Bytes)
	}
}

func TestSymlinkLoopIsNotFollowed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sub", "f.txt"), 10)
	if err := os.Symlink("..", filepath.Join(root, "sub", "up")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "sub", "self")); err != nil {
		t.Fatal(err)
	}
	res := scanOK(t, root, Options{}) // would never return if links were followed
	if res.Files != 3 {
		t.Fatalf("files = %d, want 3 (one file and two link entries)", res.Files)
	}
}

func TestBindMountInsideTreeIsNotEntered(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("creating a bind mount needs root")
	}
	root := t.TempDir()
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "big.bin"), 8*mib)
	target := filepath.Join(root, "mnt")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mount", "--bind", other, target).CombinedOutput(); err != nil {
		t.Skipf("bind mount not available: %v: %s", err, out)
	}
	defer func() { _ = exec.Command("umount", target).Run() }()

	res := scanOK(t, root, Options{})
	if res.Bytes >= 8*mib {
		t.Fatalf("allocated = %d: the bind mount's contents were counted", res.Bytes)
	}
}

func TestOwnerTagsAndSkipList(t *testing.T) {
	root := t.TempDir()
	site := filepath.Join(root, "sites", "example.test")
	writeFile(t, filepath.Join(site, "index.html"), 3*mib)
	writeFile(t, filepath.Join(root, "other", "x.bin"), mib)
	rules := []Rule{{Prefix: site, Owner: "site:example.test"}}

	res := scanOK(t, root, Options{Rules: rules})
	if got := res.Owners["site:example.test"].Bytes; got < 3*mib {
		t.Fatalf("site owner bytes = %d, want at least 3 MiB", got)
	}
	if got := res.Owners[OwnerOther].Bytes; got < mib {
		t.Fatalf("other owner bytes = %d, want at least 1 MiB", got)
	}

	skipped := scanOK(t, root, Options{Rules: rules, Skip: []string{site}})
	if got := skipped.Owners["site:example.test"].Bytes; got != 0 {
		t.Fatalf("a skipped folder was counted: %d bytes", got)
	}
	if skipped.Skipped == 0 {
		t.Fatal("the skipped folder is not reported as skipped")
	}
}

func TestLargestFilesAreSortedAndCapped(t *testing.T) {
	root := t.TempDir()
	for i, n := range []int{mib, 3 * mib, 2 * mib} {
		writeFile(t, filepath.Join(root, "f", "file"+string(rune('a'+i))), n)
	}
	res := scanOK(t, root, Options{TopFiles: 2})
	if len(res.Largest) != 2 {
		t.Fatalf("largest = %d entries, want 2", len(res.Largest))
	}
	if res.Largest[0].Bytes < res.Largest[1].Bytes {
		t.Fatalf("largest not sorted: %+v", res.Largest)
	}
	if res.Largest[0].Bytes < 3*mib {
		t.Fatalf("largest file missing: %+v", res.Largest)
	}
}

func TestPruneBoundsTheStoredDepth(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "b", "c", "deep.bin"), 2*mib)
	res := scanOK(t, root, Options{MaxDepth: 1, MinBytes: 1})
	for _, c := range res.Tree.Children {
		if c.Children != nil {
			t.Fatalf("depth 1 kept grandchildren under %s", c.Path)
		}
	}
	if res.Tree.Bytes < 2*mib {
		t.Fatal("pruning lost bytes from the root total")
	}
}

func TestScanRefusesAFileAndAMissingRoot(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "f")
	writeFile(t, file, 10)
	if _, err := Scan(context.Background(), file, Options{}); err == nil {
		t.Error("a file was accepted as a scan root")
	}
	if _, err := Scan(context.Background(), filepath.Join(root, "missing"), Options{}); err == nil {
		t.Error("a missing root was accepted")
	}
}

func TestScanStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "f.bin"), 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, root, Options{}); err == nil {
		t.Fatal("a cancelled context did not stop the scan")
	}
}

// The idle class belongs to the scan's own thread. A thread set by one call
// must read back idle, and a thread that never ran a scan must not.
func TestIdleIOClassIsPerThread(t *testing.T) {
	done := make(chan [2]int, 1)
	go func() {
		// Locked and never unlocked, as the scanner does: the runtime ends
		// this thread when the goroutine exits. An unlocked thread would be
		// reused by other goroutines still carrying the idle class.
		runtime.LockOSThread()
		tid := unix.Gettid()
		if err := ioprioSet(tid); err != nil {
			done <- [2]int{-1, -1}
			return
		}
		cls, err := IoprioClass(tid)
		if err != nil {
			done <- [2]int{-1, -1}
			return
		}
		done <- [2]int{cls, tid}
	}()
	got := <-done
	if got[0] == -1 {
		t.Skip("ioprio_set is not permitted here")
	}
	if got[0] != ioprioClassIdle {
		t.Fatalf("thread class after ioprio_set = %d, want %d (idle)", got[0], ioprioClassIdle)
	}
	// This goroutine's thread was never put in the idle class.
	cls, err := IoprioClass(unix.Gettid())
	if err != nil {
		t.Fatal(err)
	}
	if cls == ioprioClassIdle {
		t.Fatal("a thread that did not scan reads as idle: the priority leaked")
	}
}

// Scan runs on its own thread. The calling goroutine's thread keeps its class.
func TestScanDoesNotLeakIdleClassToCaller(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "f.bin"), 10)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	before, err := IoprioClass(unix.Gettid())
	if err != nil {
		t.Skip("ioprio_get is not permitted here")
	}
	scanOK(t, root, Options{})
	after, err := IoprioClass(unix.Gettid())
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("calling thread class changed from %d to %d", before, after)
	}
}

func TestMountOfFindsTheHoldingMount(t *testing.T) {
	m, err := MountOf("/")
	if err != nil {
		t.Fatal(err)
	}
	if m != "/" {
		t.Fatalf("MountOf(/) = %q", m)
	}
	mounts := mountList{"/", "/www", "/www/data"}
	if got := mountOf("/www/data/x/y", mounts); got != "/www/data" {
		t.Fatalf("mountOf picked %q, want the longest holding mount", got)
	}
	if got := mountOf("/www/site", mounts); got != "/www" {
		t.Fatalf("mountOf(/www/site) = %q", got)
	}
}

func TestUnescapeMountDecodesOctalSpaces(t *testing.T) {
	if got := unescapeMount(`/mnt/with\040space`); got != "/mnt/with space" {
		t.Fatalf("unescapeMount = %q", got)
	}
	if got := unescapeMount(`/plain`); got != "/plain" {
		t.Fatalf("unescapeMount changed a plain path: %q", got)
	}
}
