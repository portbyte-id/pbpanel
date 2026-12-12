//go:build linux

package isolation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// makeTree builds root/dir/file, root/link pointing outside the tree, and an
// outside secret that the walk must not touch.
func makeTree(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "site")
	outside = filepath.Join(base, "outside", "secret")
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func modeOf(t *testing.T, path string) uint32 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint32(st.Mode) & 0o7777
}

func TestChownTreeSetsModesJournalsEveryChangeAndNeverFollowsALink(t *testing.T) {
	root, outside := makeTree(t)
	uid, gid := os.Getuid(), os.Getgid()
	journal := filepath.Join(t.TempDir(), "j")
	j, err := OpenJournal(journal)
	if err != nil {
		t.Fatal(err)
	}
	n, err := ChownTree(context.Background(), root, uid, gid, 0o750, 0o640, j, nil)
	if cerr := j.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatalf("ChownTree: %v", err)
	}
	// root, dir, file and the link: four inodes changed.
	if n != 4 {
		t.Fatalf("ChownTree changed %d inodes, want 4", n)
	}
	if got := modeOf(t, filepath.Join(root, "dir")); got != 0o750 {
		t.Errorf("dir mode = %o, want 750", got)
	}
	if got := modeOf(t, filepath.Join(root, "dir", "file")); got != 0o640 {
		t.Errorf("file mode = %o, want 640", got)
	}
	if got := modeOf(t, outside); got != 0o600 {
		t.Errorf("the link's target was changed: mode %o, want 600", got)
	}
	entries, err := ReadJournal(journal)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != n {
		t.Fatalf("journal has %d entries for %d changes", len(entries), n)
	}
}

func TestRestoreBringsTheOriginalModesBack(t *testing.T) {
	root, _ := makeTree(t)
	journal := filepath.Join(t.TempDir(), "j")
	j, err := OpenJournal(journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ChownTree(context.Background(), root, os.Getuid(), os.Getgid(), 0o700, 0o600, j, nil); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()
	entries, err := ReadJournal(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := Restore(context.Background(), entries, OSOwners{Root: root}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := modeOf(t, filepath.Join(root, "dir")); got != 0o755 {
		t.Errorf("dir mode after restore = %o, want 755", got)
	}
	if got := modeOf(t, filepath.Join(root, "dir", "file")); got != 0o644 {
		t.Errorf("file mode after restore = %o, want 644", got)
	}
}

func TestChownTreeAcceptsARegularFileAsItsRoot(t *testing.T) {
	root, _ := makeTree(t)
	file := filepath.Join(root, "dir", "file")
	n, err := ChownTree(context.Background(), file, os.Getuid(), os.Getgid(), 0o750, 0o640, nil, nil)
	if err != nil || n != 1 {
		t.Fatalf("ChownTree(file) = %d, %v; want 1 change", n, err)
	}
	if got := modeOf(t, file); got != 0o640 {
		t.Fatalf("file mode = %o, want 640", got)
	}
}

func TestChownTreeRefusesARelativeRoot(t *testing.T) {
	if _, err := ChownTree(context.Background(), "relative/dir", 1, 1, 0o750, 0o640, nil, nil); err == nil {
		t.Fatal("a relative root was accepted")
	}
}

func TestChownTreeStopsWhenTheContextIsCancelled(t *testing.T) {
	root, _ := makeTree(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ChownTree(ctx, root, os.Getuid(), os.Getgid(), 0o750, 0o640, nil, nil); err == nil {
		t.Fatal("a cancelled walk reported success")
	}
}

func ownerOf(t *testing.T, path string) int {
	t.Helper()
	uid, _, err := Owner(path)
	if err != nil {
		t.Fatal(err)
	}
	return uid
}

// A hard link is a second name for the same file, so changing the owner through
// the name inside the tree would take the file from whoever holds the other one.
func TestChownTreeRefusesAFileAlsoNamedOutsideTheTree(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("changing owners needs root")
	}
	root, outside := makeTree(t)
	planted := filepath.Join(root, "dir", "planted")
	if err := os.Link(outside, planted); err != nil {
		t.Fatal(err)
	}
	_, err := ChownTree(context.Background(), root, 23456, 23456, 0o750, 0o640, nil, nil)
	if !errors.Is(err, ErrHardLink) || !strings.Contains(err.Error(), planted) {
		t.Fatalf("ChownTree error = %v, want ErrHardLink naming %s", err, planted)
	}
	if got := ownerOf(t, outside); got != 0 {
		t.Errorf("the other name's owner is %d, want it still 0", got)
	}
	if got := modeOf(t, outside); got != 0o600 {
		t.Errorf("the other name's mode is %o, want it still 600", got)
	}
}

// Un-isolating must still work: the site's user may link its own files, and a
// link to a file that already has the shared owner needs no change.
func TestReturnTreeTakesBackTheSitesOwnHardLinks(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("changing owners needs root")
	}
	root, outside := makeTree(t)
	ctx := context.Background()
	const site, shared = 23456, 34567
	if _, err := ChownTree(ctx, root, site, site, 0o750, 0o640, nil, nil); err != nil {
		t.Fatal(err)
	}
	file, again := filepath.Join(root, "dir", "file"), filepath.Join(root, "again")
	if err := os.Link(file, again); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(outside, shared, shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(root, "shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReturnTree(ctx, root, site, shared, shared, 0o755, 0o644, nil, nil); err != nil {
		t.Fatalf("ReturnTree: %v", err)
	}
	if got := ownerOf(t, again); got != shared {
		t.Errorf("the site's own link is owned by %d, want %d", got, shared)
	}
	if got := modeOf(t, outside); got != 0o600 {
		t.Errorf("a file that already had the shared owner was changed: mode %o, want 600", got)
	}
}
