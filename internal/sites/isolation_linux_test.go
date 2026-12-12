//go:build linux

package sites

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/php"
	"github.com/portbyte-id/server-panel/internal/store"
)

// fakeAccounts records the users, groups and memberships an isolate job makes,
// without touching /etc/passwd.
type fakeAccounts struct {
	users   map[string]int
	members map[string]bool
}

func newFakeAccounts() *fakeAccounts {
	return &fakeAccounts{users: map[string]int{}, members: map[string]bool{}}
}

func (f *fakeAccounts) EnsureSystemUser(_ context.Context, name string, uid, _ int) error {
	f.users[name] = uid
	return nil
}

func (f *fakeAccounts) AddToGroup(_ context.Context, user, group string) error {
	f.members[user+"@"+group] = true
	return nil
}

func (f *fakeAccounts) RemoveFromGroup(_ context.Context, user, group string) error {
	delete(f.members, user+"@"+group)
	return nil
}

func (f *fakeAccounts) IsMember(_ context.Context, user, group string) (bool, error) {
	return f.members[user+"@"+group], nil
}

func (f *fakeAccounts) RemoveSiteUser(_ context.Context, name string) error {
	delete(f.users, name)
	return nil
}

func (f *fakeAccounts) IDFree(_ context.Context, id int) (bool, error) {
	for _, uid := range f.users {
		if uid == id {
			return false, nil
		}
	}
	return true, nil
}

// realPHP is the PHP fake with its paths on a real temp directory, so the job
// can change the owners of real files.
type realPHP struct {
	*fakePHP
	root string
}

func (r *realPHP) Paths() php.Paths { return php.Paths{Root: r.root} }

// isoRig is a manager whose site tree is on disk, with the fakes for everything
// the host would otherwise provide.
type isoRig struct {
	m    *Manager
	acc  *fakeAccounts
	root string
}

func newIsoRig(t *testing.T, probe func(context.Context, string) (int, error)) *isoRig {
	t.Helper()
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := os.MkdirAll(filepath.Join(root, "panel", "logs", "sites"), 0o755); err != nil {
		t.Fatal(err)
	}
	mfs := newMemFS()
	acc := newFakeAccounts()
	fp := &realPHP{fakePHP: &fakePHP{fs: mfs, usable: map[string]bool{"8.3": true}}, root: root}
	m, err := New(Options{
		Store: st, Applier: &memApplier{fs: mfs}, Service: &fakeSvc{}, Paths: nginx.Paths{Root: root},
		FS: OSFS{}, PHP: fp,
		Isolation: &IsolationOptions{Accounts: acc, JournalDir: filepath.Join(root, "panel", "isolation"), Probe: probe},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &isoRig{m: m, acc: acc, root: root}
}

// createPHPSite makes a PHP site whose web root is on disk.
func (r *isoRig) createPHPSite(t *testing.T, domain string) Site {
	t.Helper()
	root := filepath.Join(r.root, "services", "sites", domain)
	res, err := r.m.Create(ctx, CreateInput{Domain: domain, Kind: KindPHP, PHPVersion: "8.3", Root: root})
	if err != nil {
		t.Fatalf("create %s: %v", domain, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "uploads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.php"), []byte("<?php echo 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "uploads", "a.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return res.Site
}

func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("the isolate jobs change owners, which needs root; run the package as root in WSL")
	}
}

func constProbe(status int) func(context.Context, string) (int, error) {
	return func(context.Context, string) (int, error) { return status, nil }
}

// ownerAndMode reads a path's owner uid and permission bits without following a link.
func ownerAndMode(t *testing.T, path string) (uint32, uint32) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st.Uid, uint32(st.Mode) & 0o7777
}

func TestIsolateAndRemoveMoveTheTreeToTheSiteUserAndBack(t *testing.T) {
	requireRoot(t)
	r := newIsoRig(t, constProbe(200))
	site := r.createPHPSite(t, "a.test")
	index := filepath.Join(site.Root, "index.php")
	upload := filepath.Join(site.Root, "uploads", "a.jpg")

	if err := r.m.Isolate(ctx, "a.test", func(string) {}); err != nil {
		t.Fatalf("Isolate: %v", err)
	}
	state, err := r.m.IsolationOf(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Isolated || state.State != isoIsolated || state.User != "s_a_test" {
		t.Fatalf("after isolate: %+v", state)
	}
	uid := uint32(state.UID)
	if got, mode := ownerAndMode(t, index); got != uid || mode != 0o640 {
		t.Errorf("index.php: owner %d mode %o, want %d 640", got, mode, uid)
	}
	if got, mode := ownerAndMode(t, upload); got != uid || mode != 0o640 {
		t.Errorf("the upload: owner %d mode %o, want %d 640", got, mode, uid)
	}
	if _, mode := ownerAndMode(t, filepath.Dir(upload)); mode != 0o750 {
		t.Errorf("uploads dir mode %o, want 750", mode)
	}
	if !r.acc.members["www@s_a_test"] {
		t.Error("www was not added to the site group")
	}
	if _, err := os.Stat(filepath.Join(r.root, "services", "site-data", "a.test", "sessions")); err != nil {
		t.Errorf("the site's session directory was not created: %v", err)
	}
	if _, err := os.Stat(r.m.journalPath("a.test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a finished isolation left its journal behind: %v", err)
	}

	if err := r.m.RemoveIsolation(ctx, "a.test", func(string) {}); err != nil {
		t.Fatalf("RemoveIsolation: %v", err)
	}
	after, err := r.m.IsolationOf(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	if after.State != "" || after.Isolated {
		t.Fatalf("after remove: %+v", after)
	}
	if got, mode := ownerAndMode(t, index); got != nginx.WWWUID || mode != 0o644 {
		t.Errorf("index.php after remove: owner %d mode %o, want %d 644", got, mode, nginx.WWWUID)
	}
	if _, ok := r.acc.users["s_a_test"]; ok {
		t.Error("the site user was not deleted")
	}
	if _, err := os.Stat(filepath.Join(r.root, "services", "site-data", "a.test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the data directory was not removed: %v", err)
	}
}

func TestIsolateRollsBackWhenTheHealthCheckFails(t *testing.T) {
	requireRoot(t)
	calls := 0
	probe := func(context.Context, string) (int, error) {
		calls++
		if calls == 1 {
			return 200, nil
		}
		return 500, nil
	}
	r := newIsoRig(t, probe)
	site := r.createPHPSite(t, "a.test")
	index := filepath.Join(site.Root, "index.php")
	_, modeBefore := ownerAndMode(t, index)
	uidBefore, _ := ownerAndMode(t, index)

	err := r.m.Isolate(ctx, "a.test", func(string) {})
	if err == nil {
		t.Fatal("a failed health check was reported as success")
	}
	after, err2 := r.m.IsolationOf(ctx, "a.test")
	if err2 != nil {
		t.Fatal(err2)
	}
	if after.State != "" || after.Isolated {
		t.Fatalf("a rolled-back isolation left state behind: %+v", after)
	}
	if got, mode := ownerAndMode(t, index); got != uidBefore || mode != modeBefore {
		t.Errorf("index.php after rollback: owner %d mode %o, want %d %o", got, mode, uidBefore, modeBefore)
	}
	if len(r.acc.users) != 0 {
		t.Errorf("the rollback left users behind: %v", r.acc.users)
	}
	if _, err := os.Stat(filepath.Join(r.root, "services", "site-data", "a.test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the rollback left the data directory: %v", err)
	}
	if _, err := os.Stat(r.m.journalPath("a.test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the rollback left its journal: %v", err)
	}
}

func TestIsolateRefusesASiteThatAlreadyFailsItsHealthCheck(t *testing.T) {
	requireRoot(t)
	probe := func(context.Context, string) (int, error) { return 0, errors.New("connection refused") }
	r := newIsoRig(t, probe)
	r.createPHPSite(t, "a.test")
	if err := r.m.Isolate(ctx, "a.test", func(string) {}); err == nil {
		t.Fatal("a site that does not answer before the change was isolated")
	}
	if len(r.acc.users) != 0 {
		t.Fatalf("a refused isolation created users: %v", r.acc.users)
	}
}

// TestOwnerOfPicksTheSiteWhoseRootContainsThePath needs no root: it uses the
// in-memory rig and only inserts the isolated-site rows.
func TestOwnerOfPicksTheSiteWhoseRootContainsThePath(t *testing.T) {
	r := newPHPRig(t)
	r.create(t, "a.test", "8.3")
	r.create(t, "ab.test", "8.3")
	owners := map[string]int{"a.test": 20000, "ab.test": 20001}
	for _, domain := range []string{"a.test", "ab.test"} {
		if _, err := r.st.DB().ExecContext(ctx,
			`INSERT INTO site_users (domain, name, uid, gid, state, hardened, created_at) VALUES (?, ?, ?, ?, 'isolated', 0, 'x')`,
			domain, "s_"+strings.ReplaceAll(domain, ".", "_"), owners[domain], owners[domain],
		); err != nil {
			t.Fatal(err)
		}
	}
	root := "/www/services/sites"
	uid, _, ok, err := r.m.OwnerOf(ctx, root+"/a.test/index.php")
	if err != nil || !ok || uid != 20000 {
		t.Fatalf("OwnerOf(a.test/index.php) = %d, %v, %v; want 20000", uid, ok, err)
	}
	// "ab.test" starts with "a.test" as text but is a different site.
	uid, _, ok, err = r.m.OwnerOf(ctx, root+"/ab.test/x")
	if err != nil || !ok || uid != 20001 {
		t.Fatalf("OwnerOf(ab.test/x) = %d, %v, %v; want 20001", uid, ok, err)
	}
	if _, _, ok, _ := r.m.OwnerOf(ctx, root+"/other.test/x"); ok {
		t.Fatal("a path outside every isolated root was given an owner")
	}
}
