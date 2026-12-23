//go:build linux

package fm

import (
	"os"
	"path/filepath"
	"testing"
)

// A site owns the folders inside its root, so it can swap one for a symlink while
// the panel is handing it a file. The change of owner and mode must land in the
// folder the owner was decided for, never in what the path now points at.
func TestAdoptIsNotRedirectedByASwappedFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, moved, victim := filepath.Join(base, "dir"), filepath.Join(base, "moved"), filepath.Join(base, "victim")
	for _, d := range []string{dir, victim} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	f := NewFS(NewPolicy(base))
	f.SetOwner(func(real string) (int, int, bool, error) {
		if real != filepath.Join(dir, "file") {
			t.Errorf("owner asked about %s", real)
		}
		if err := os.Rename(dir, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, dir); err != nil {
			t.Fatal(err)
		}
		return os.Getuid(), os.Getgid(), true, nil
	})
	if err := f.adopt(filepath.Join(dir, "file")); err != nil {
		t.Fatal(err)
	}

	for p, want := range map[string]os.FileMode{filepath.Join(victim, "file"): 0o600, filepath.Join(moved, "file"): 0o640} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s is %o, want %o", p, got, want)
		}
	}
}
