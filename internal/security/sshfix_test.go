package security

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// fakeSSHD answers `sshd -T` from a base config overlaid with the panel's
// drop-in, as the real one does with first-value-wins.
type fakeSSHD struct {
	dir    string
	base   string
	forced string // a line that sorts before the drop-in and wins
	badT   bool
	calls  []string
}

func (f *fakeSSHD) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch call {
	case "sshd -t":
		if f.badT {
			return nil, errors.New("bad configuration option")
		}
	case "sshd -T":
		drop, err := os.ReadFile(filepath.Join(f.dir, sshDropIn))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		set := map[string]bool{}
		var out []string
		for _, l := range strings.Split(f.forced+"\n"+string(drop)+"\n"+f.base, "\n") {
			k, v, ok := strings.Cut(l, " ")
			if !ok || strings.HasPrefix(l, "#") || set[strings.ToLower(k)] {
				continue
			}
			set[strings.ToLower(k)] = true
			if v == "prohibit-password" {
				v = "without-password"
			}
			out = append(out, strings.ToLower(k)+" "+v)
		}
		return []byte(strings.Join(out, "\n")), nil
	}
	return nil, nil
}

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGl0aXNhdGVzdGtleW9ubHkxMjM0NTY3ODkw me@host"

// cloudRootKey is what cloud images put in root's authorized_keys.
const cloudRootKey = `no-port-forwarding,command="echo 'log in as ubuntu'" ` + testKey

type sshHarness struct {
	x      *sshFixer
	sshd   *fakeSSHD
	host   fstest.MapFS
	now    time.Time
	expire func()
}

func newSSHHarness(t *testing.T) *sshHarness {
	t.Helper()
	dir := t.TempDir()
	h := &sshHarness{
		sshd: &fakeSSHD{dir: dir, base: "port 22\nusepam yes\npermitrootlogin yes\npasswordauthentication yes\nkbdinteractiveauthentication no\npubkeyauthentication yes\nauthorizedkeysfile .ssh/authorized_keys\nmaxauthtries 6"},
		now:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		host: fstest.MapFS{
			"etc/passwd": {Data: []byte("root:x:0:0:r:/root:/bin/bash\nubuntu:x:1000:1000::/home/ubuntu:/bin/bash\ndeploy:x:1001:1001::/home/deploy:/bin/bash\nwww:x:1500:1500::/www:/usr/sbin/nologin\n")},
			"etc/group":  {Data: []byte("root:x:0:\nsudo:x:27:ubuntu\nubuntu:x:1000:\ndeploy:x:1001:\n")},
		},
	}
	h.x = &sshFixer{
		st: testStore(t), cmd: h.sshd, dir: dir, host: h.host, logger: slog.Default(),
		window: func() time.Duration { return 2 * time.Minute },
		now:    func() time.Time { return h.now },
		after:  func(_ time.Duration, f func()) func() { h.expire = f; return func() {} },
	}
	return h
}

func (h *sshHarness) key(path, line string) {
	h.host[path] = &fstest.MapFile{Data: []byte(line + "\n")}
}

func (h *sshHarness) dropIn(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.sshd.dir, sshDropIn))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSSHGuard(t *testing.T) {
	ctx := context.Background()
	refused := func(t *testing.T, h *sshHarness, check, value string) {
		t.Helper()
		if _, _, err := h.x.Apply(ctx, check, value); !errors.Is(err, ErrLockout) {
			t.Fatalf("%s %s = %v, want a lockout refusal", check, value, err)
		}
		if h.dropIn(t) != "" || slices.ContainsFunc(h.sshd.calls, func(c string) bool { return strings.HasPrefix(c, "systemctl") }) {
			t.Fatal("a refused change touched sshd")
		}
	}
	t.Run("no key anywhere", func(t *testing.T) {
		refused(t, newSSHHarness(t), "ssh.password_auth", "")
	})
	t.Run("only a forced command and an empty file", func(t *testing.T) {
		h := newSSHHarness(t)
		h.key("root/.ssh/authorized_keys", cloudRootKey)
		h.key("home/ubuntu/.ssh/authorized_keys", "# nothing")
		refused(t, h, "ssh.password_auth", "")
	})
	t.Run("root key only", func(t *testing.T) {
		h := newSSHHarness(t)
		h.key("root/.ssh/authorized_keys", testKey)
		h.key("home/deploy/.ssh/authorized_keys", testKey) // not in sudo
		refused(t, h, "ssh.root_login", "no")
	})
	t.Run("a key on an account sshd does not admit", func(t *testing.T) {
		h := newSSHHarness(t)
		h.key("home/ubuntu/.ssh/authorized_keys", testKey)
		h.sshd.base += "\nallowusers admin"
		refused(t, h, "ssh.password_auth", "")
	})
	t.Run("public keys off", func(t *testing.T) {
		h := newSSHHarness(t)
		h.key("root/.ssh/authorized_keys", testKey)
		h.sshd.forced = "pubkeyauthentication no"
		refused(t, h, "ssh.password_auth", "")
	})
}

func TestSSHApplyConfirm(t *testing.T) {
	ctx := context.Background()
	h := newSSHHarness(t)
	h.key("home/ubuntu/.ssh/authorized_keys", testKey)
	h.x.keyUsers = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }

	p, warnings, err := h.x.Apply(ctx, "ssh.password_auth", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "ubuntu") {
		t.Fatalf("warnings = %q", warnings)
	}
	if _, _, err := h.x.Apply(ctx, "ssh.max_auth_tries", ""); !errors.Is(err, ErrSSHPending) {
		t.Fatalf("second change: %v", err)
	}
	if err := h.x.Confirm(ctx, "nope"); !errors.Is(err, ErrSSHToken) {
		t.Fatalf("bad token: %v", err)
	}
	if err := h.x.Confirm(ctx, p.Token); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.x.Apply(ctx, "ssh.root_login", ""); err != nil {
		t.Fatal(err)
	}
	// The second change keeps what the first one set.
	for _, want := range []string{"passwordauthentication no", "kbdinteractiveauthentication no", "permitrootlogin prohibit-password"} {
		if !strings.Contains(h.dropIn(t), want) {
			t.Errorf("drop-in lacks %q:\n%s", want, h.dropIn(t))
		}
	}
}

func TestSSHExpiryRevertsAndRestoresExactly(t *testing.T) {
	ctx := context.Background()
	h := newSSHHarness(t)
	reverted := 0
	h.x.reverted = func() { reverted++ }

	p, _, err := h.x.Apply(ctx, "ssh.max_auth_tries", "")
	if err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(3 * time.Minute)
	if err := h.x.Confirm(ctx, p.Token); !errors.Is(err, ErrSSHExpired) {
		t.Fatalf("late confirm: %v", err)
	}
	h.expire()
	if h.dropIn(t) != "" || reverted != 1 {
		t.Fatalf("drop-in %q, reverted %d", h.dropIn(t), reverted)
	}
	if _, err := h.x.pending(ctx); !errors.Is(err, ErrNoSSHPending) {
		t.Fatalf("pending after expiry: %v", err)
	}

	before := "# mine\nmaxauthtries 3\n"
	if err := os.WriteFile(filepath.Join(h.sshd.dir, sshDropIn), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.x.Apply(ctx, "ssh.empty_passwords", ""); err != nil {
		t.Fatal(err)
	}
	// A restart before the confirmation reverts.
	if err := h.x.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if h.dropIn(t) != before {
		t.Fatalf("restored %q, want %q", h.dropIn(t), before)
	}
	if err := h.x.Recover(ctx); err != nil {
		t.Fatalf("recover with nothing pending: %v", err)
	}
}

func TestSSHApplyUndoesAFailure(t *testing.T) {
	ctx := context.Background()
	for name, breakIt := range map[string]func(*fakeSSHD){
		"sshd -t rejects":   func(f *fakeSSHD) { f.badT = true },
		"another file wins": func(f *fakeSSHD) { f.forced = "maxauthtries 9" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newSSHHarness(t)
			breakIt(h.sshd)
			if _, _, err := h.x.Apply(ctx, "ssh.max_auth_tries", ""); err == nil {
				t.Fatal("no error")
			}
			if h.dropIn(t) != "" {
				t.Fatalf("drop-in left behind: %q", h.dropIn(t))
			}
			if _, err := h.x.pending(ctx); !errors.Is(err, ErrNoSSHPending) {
				t.Fatalf("pending left behind: %v", err)
			}
		})
	}
}
