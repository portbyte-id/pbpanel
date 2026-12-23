//go:build unix

package apps

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s is %o, want %o", filepath.Base(path), got, want)
	}
}

// A program file holds the app's environment, so no other account may read it.
func TestProgramFilesAreOwnerOnly(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	in := goApp("web")
	in.Env = map[string]string{"DB_PASSWORD": "hunter2"}
	if _, _, err := r.m.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.conf, "web.conf")
	wantMode(t, file, 0o600)

	// A file an earlier build wrote is tightened, and stays so when edited.
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.conf, "link.conf")); err != nil {
		t.Fatal(err)
	}
	if err := r.m.SecureConfigs(); err != nil {
		t.Fatal(err)
	}
	wantMode(t, file, 0o600)
	wantMode(t, outside, 0o644)
	in.Env["DB_PASSWORD"] = "changed"
	if _, _, err := r.m.Update(ctx, "web", in); err != nil {
		t.Fatal(err)
	}
	wantMode(t, file, 0o600)
}

func TestSecureConfigsWithoutADirectory(t *testing.T) {
	r := newRig(t)
	if err := os.RemoveAll(r.conf); err != nil {
		t.Fatal(err)
	}
	if err := r.m.SecureConfigs(); err != nil {
		t.Fatal(err)
	}
}
