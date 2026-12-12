//go:build linux

package isolation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The site's user owns its tree while a rollback runs, so it can put a symlink
// where a journaled file or folder was. The restore must not reach through it.
func TestRestoreNeverReachesThroughASymlink(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	for name, swapped := range map[string]string{"the file itself": "dir/file", "a folder above it": "dir"} {
		t.Run(name, func(t *testing.T) {
			root, outside := makeTree(t)
			// A victim of the same name, for the case where the folder is swapped.
			victim := filepath.Join(filepath.Dir(outside), "file")
			if err := os.WriteFile(victim, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Dir(outside)
			if swapped == "dir/file" {
				target = victim
			}
			at := filepath.Join(root, swapped)
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, at); err != nil {
				t.Fatal(err)
			}
			entries := []Entry{{Path: filepath.Join(root, "dir", "file"), UID: uid, GID: gid, Mode: 0o100666}}
			if err := Restore(context.Background(), entries, OSOwners{Root: root}); err == nil {
				t.Error("Restore reported success for a path that is no longer what was journaled")
			}
			if got := modeOf(t, victim); got != 0o600 {
				t.Errorf("a file outside the tree was changed: mode %o, want 600", got)
			}
		})
	}
}
