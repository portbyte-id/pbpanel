//go:build unix

package security

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	write(t, outside, "top secret", 0o600)
	write(t, filepath.Join(root, "index.php"), "<?php echo 1;", 0o644)
	write(t, filepath.Join(root, "style.css"), "a{}", 0o644)
	write(t, filepath.Join(root, "wp-content/cache/x.php"), "cached", 0o644)

	var infected string
	x := &integrityScanner{
		st: testStore(t), set: fakeSettings{}, now: time.Now,
		sites: func(context.Context) ([]SiteRoot, error) {
			return []SiteRoot{{Domain: "a.test", Root: root, UID: os.Getuid(), GID: os.Getgid()}}, nil
		},
		virus: func(_ context.Context, p string) (string, error) {
			if p == infected {
				return "Eicar-Test", nil
			}
			return "", nil
		},
	}
	scan := func() Result {
		t.Helper()
		res, err := x.Scan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	wantFindings(t, scan().Findings, "integrity.no_baseline a.test info")
	if err := x.Baseline(ctx, "a.test", func(string) {}); err != nil {
		t.Fatal(err)
	}
	if b, err := x.Sites(ctx); err != nil || len(b) != 1 || b[0].Files != 2 || b[0].BaselinedAt == nil {
		t.Fatalf("sites = %+v, %v", b, err)
	}
	wantFindings(t, scan().Findings)

	write(t, filepath.Join(root, "index.php"), "<?php evil();", 0o644)
	write(t, filepath.Join(root, "style.css"), "b{}", 0o666)
	write(t, filepath.Join(root, "wp-content/uploads/x.php"), "<?php shell();", 0o644)
	write(t, filepath.Join(root, "wp-content/cache/y.php"), "cached", 0o644)
	if err := os.Symlink(outside, filepath.Join(root, "evil.php")); err != nil {
		t.Fatal(err)
	}
	infected = filepath.Join(root, "wp-content/uploads/x.php")
	res := scan()
	wantFindings(t, res.Findings,
		"integrity.php_changed a.test:index.php high",
		"integrity.php_new a.test:wp-content/uploads/x.php high",
		"integrity.php_in_uploads a.test:wp-content/uploads/x.php high",
		"integrity.malware a.test:wp-content/uploads/x.php critical",
		"integrity.world_writable a.test:style.css medium")

	if err := x.FixFile(ctx, FixChmod, "a.test:style.css"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "style.css")); err != nil || info.Mode().Perm() != 0o664 {
		t.Fatalf("mode after fix = %v, %v", info.Mode(), err)
	}
	if err := x.FixFile(ctx, FixAcceptFile, "a.test:index.php"); err != nil {
		t.Fatal(err)
	}
	for _, f := range scan().Findings {
		if f.Target == "a.test:index.php" || f.Check == "integrity.world_writable" {
			t.Errorf("still reported after the fix: %+v", f)
		}
	}

	// A fix never leaves the root, by path or by symlink.
	if err := x.FixFile(ctx, FixChmod, "a.test:../secret"); !errors.Is(err, ErrInvalid) {
		t.Errorf("dot-dot: %v", err)
	}
	if err := x.FixFile(ctx, FixChmod, "a.test:evil.php"); err == nil {
		t.Error("fixed through a symlink")
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file outside changed: %v, %v", info.Mode(), err)
	}
}

func TestIntegrityUnreadableSiteKeepsItsFindings(t *testing.T) {
	x := &integrityScanner{
		st: testStore(t), set: fakeSettings{}, now: time.Now,
		sites: func(context.Context) ([]SiteRoot, error) {
			return []SiteRoot{{Domain: "gone.test", Root: filepath.Join(t.TempDir(), "missing")}}, nil
		},
	}
	res, err := x.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings, "integrity.unreadable gone.test low")
	if !res.Keep(Finding{Check: "integrity.php_new", Target: "gone.test:a.php"}) || res.Keep(Finding{Check: "integrity.unreadable", Target: "gone.test"}) {
		t.Error("keep is wrong for an unreadable site")
	}
}

func TestExcluded(t *testing.T) {
	list := []string{"wp-content/cache", "node_modules"}
	for rel, want := range map[string]bool{
		"wp-content/cache": true, "wp-content/cache/a.php": true, "a/node_modules/x": true,
		"wp-content/cached.php": false, "index.php": false,
	} {
		if excluded(rel, list) != want {
			t.Errorf("excluded(%q) = %v", rel, !want)
		}
	}
}
