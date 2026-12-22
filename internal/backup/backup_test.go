//go:build linux

package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/secretbox"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

const passphrase = "correct horse battery"

type notes struct {
	emitted []notify.Event
	synced  []string
}

func (n *notes) Emit(_ context.Context, e notify.Event) { n.emitted = append(n.emitted, e) }
func (n *notes) Sync(_ context.Context, _ string, kinds []string, _ []notify.Event) {
	n.synced = append(n.synced, kinds...)
}

type rig struct {
	svc    *Service
	st     *store.Store
	reg    *settings.Registry
	notes  *notes
	paths  Paths
	dir    string // the backup directory
	secret []byte
	now    time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	paths := Paths{
		DB:            filepath.Join(root, "data", "panel.db"),
		SecretKey:     filepath.Join(root, "data", "secret.key"),
		NginxConf:     filepath.Join(root, "nginx", "nginx.conf"),
		NginxMain:     filepath.Join(root, "nginx", "panel-main.conf"),
		NginxHTTP:     filepath.Join(root, "nginx", "panel-http.conf"),
		NginxSites:    filepath.Join(root, "nginx", "sites"),
		NginxIncludes: filepath.Join(root, "nginx", "includes"),
		SSL:           filepath.Join(root, "ssl"),
	}
	secret := make([]byte, secretbox.MasterKeySize)
	_, _ = rand.Read(secret)
	r := &rig{paths: paths, dir: filepath.Join(root, "backups"), secret: secret, notes: &notes{},
		now: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)}
	write(t, paths.SecretKey, string(secret), 0o600)
	write(t, paths.NginxConf, "user www;\n", 0o644)
	write(t, filepath.Join(paths.NginxSites, "example.com.conf"), "server { listen 80; }\n", 0o644)
	write(t, filepath.Join(paths.NginxIncludes, "example.com", "extra.conf"), "gzip on;\n", 0o640)
	write(t, filepath.Join(paths.SSL, "panel.key"), "PRIVATE-KEY-OF-THE-PANEL", 0o600)
	write(t, filepath.Join(paths.SSL, "sites", "example.com", "fullchain.pem"), "CERT", 0o644)
	write(t, filepath.Join(paths.SSL, "acme-webroot", "token"), "challenge", 0o644)

	st, err := store.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg, err := settings.New(st)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{keyLocalDir: r.dir, keyMinFree: "1"} {
		if err := reg.Set(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	box, err := secretbox.New(secret)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Options{Store: st, Settings: reg, Box: box, Paths: paths, Notify: r.notes,
		Now: func() time.Time { return r.now }, ScryptLogN: 10})
	if err != nil {
		t.Fatal(err)
	}
	r.svc, r.st, r.reg = svc, st, reg
	return r
}

func write(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r *rig) backup(t *testing.T) Archive {
	t.Helper()
	if _, err := r.svc.CurrentKey(context.Background()); errors.Is(err, ErrNoKey) {
		if _, err := r.svc.SetPassphrase(context.Background(), passphrase); err != nil {
			t.Fatal(err)
		}
	}
	a, err := r.svc.Run(context.Background(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRunWritesAnEncryptedArchiveThatVerifies(t *testing.T) {
	r := newRig(t)
	a := r.backup(t)
	if a.Status != StatusOK || a.Size == 0 || a.SHA256 == "" {
		t.Fatalf("archive = %+v", a)
	}
	raw := read(t, filepath.Join(r.dir, a.Name))
	for _, plain := range []string{string(r.secret), "PRIVATE-KEY-OF-THE-PANEL", "server { listen 80; }"} {
		if strings.Contains(raw, plain) {
			t.Fatalf("the archive holds %q in the clear", plain)
		}
	}
	if _, err := os.Stat(keyringPath(r.dir, a.KeyID)); err != nil {
		t.Fatalf("keyring file: %v", err)
	}
	if info, _ := os.Stat(filepath.Join(r.dir, a.Name)); info.Mode().Perm() != 0o600 {
		t.Fatalf("archive mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(r.svc.stagingDir(), "panel.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the plaintext database copy was left in staging")
	}
	if err := r.svc.Verify(context.Background(), a.ID, nil); err != nil {
		t.Fatalf("verify: %v", err)
	}
	got, _ := r.svc.Get(context.Background(), a.ID)
	if got.VerifyResult != "ok" || got.VerifiedAt == nil {
		t.Fatalf("verify not recorded: %+v", got)
	}
}

func TestRunWithoutAPassphraseIsRefused(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.Run(context.Background(), "", nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
	if _, err := r.svc.SetPassphrase(context.Background(), "short"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short passphrase: %v", err)
	}
}

func TestPassphraseCheckAndChange(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	first := r.backup(t)
	if err := r.svc.CheckPassphrase(ctx, passphrase); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.CheckPassphrase(ctx, "not the passphrase"); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("err = %v", err)
	}
	if _, err := r.svc.SetPassphrase(ctx, "a different passphrase"); err != nil {
		t.Fatal(err)
	}
	// An archive made under the old identity still verifies.
	if err := r.svc.Verify(ctx, first.ID, nil); err != nil {
		t.Fatalf("old archive: %v", err)
	}
}

func TestDamagedArchiveFailsVerification(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{
		"flipped byte": func(b []byte) []byte { b[len(b)/2] ^= 1; return b },
		"truncated":    func(b []byte) []byte { return b[:len(b)-10] },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			a := r.backup(t)
			p := filepath.Join(r.dir, a.Name)
			write(t, p, string(damage([]byte(read(t, p)))), 0o600)
			// Without the recorded hash the encryption layer alone must notice.
			if _, err := r.st.DB().Exec(`UPDATE backup_archives SET sha256 = ''`); err != nil {
				t.Fatal(err)
			}
			if err := r.svc.Verify(context.Background(), a.ID, nil); !errors.Is(err, ErrBadArchive) {
				t.Fatalf("err = %v", err)
			}
			last := r.notes.emitted[len(r.notes.emitted)-1]
			if last.Kind != notify.KindBackupVerifyFailed {
				t.Fatalf("notified %+v", last)
			}
		})
	}
}

func TestRestorePutsTheConfigurationBack(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := r.st.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO settings (name, value, updated_at) VALUES ('panel.bind', '10.0.0.5', '2027-01-01T00:00:00Z')`)
	exec(`INSERT INTO sessions (id_hash, created_at, last_seen_at, ip, user_agent, csrf_token) VALUES (x'01', 'x', 'x', 'x', 'x', 'x')`)
	exec(`UPDATE fw_state SET enabled = 1, confirmed_v4 = '*filter' WHERE id = 1`)
	a := r.backup(t)
	include := filepath.Join(r.paths.NginxIncludes, "example.com", "extra.conf")
	cert := filepath.Join(r.paths.SSL, "sites", "example.com", "fullchain.pem")

	write(t, include, "gzip off;\n", 0o640)
	write(t, filepath.Join(r.paths.NginxSites, "added-later.conf"), "server {}\n", 0o644)
	if err := os.Remove(cert); err != nil {
		t.Fatal(err)
	}
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}

	res, err := Restore(ctx, RestoreOptions{Archive: filepath.Join(r.dir, a.Name), Passphrase: passphrase, Paths: r.paths})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, include); got != "gzip on;\n" {
		t.Fatalf("include = %q", got)
	}
	if info, _ := os.Stat(include); info.Mode().Perm() != 0o640 {
		t.Fatalf("include mode %v", info.Mode())
	}
	if read(t, cert) != "CERT" || read(t, r.paths.SecretKey) != string(r.secret) {
		t.Fatal("certificate or secret.key not restored")
	}
	if _, err := os.Stat(filepath.Join(r.paths.NginxSites, "added-later.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a site file the backup does not have is still being served")
	}
	if read(t, filepath.Join(res.Aside, "nginx", "sites", "added-later.conf")) != "server {}\n" {
		t.Fatal("what was replaced was not kept")
	}
	if info, err := os.Stat(filepath.Join(r.paths.SSL, "acme-webroot")); err != nil || !info.IsDir() {
		t.Fatalf("acme webroot: %v", err)
	}
	st, err := store.Open(r.paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var binds, sessions, fw int
	if err := st.DB().QueryRow(`SELECT (SELECT count(*) FROM settings WHERE name='panel.bind'),
		(SELECT count(*) FROM sessions), (SELECT count(*) FROM fw_state WHERE enabled=1 OR confirmed_v4!='')`).
		Scan(&binds, &sessions, &fw); err != nil {
		t.Fatal(err)
	}
	if binds != 0 || sessions != 0 || fw != 0 {
		t.Fatalf("host-specific state survived: bind=%d sessions=%d firewall=%d", binds, sessions, fw)
	}
	if len(res.Reset) != 2 {
		t.Fatalf("reset = %v", res.Reset)
	}

	// The snapshot inside the archive was taken while its own run was "running".
	// The archive it was restored from must still be listed as a good one.
	reg, err := settings.New(st)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(r.secret)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Options{Store: st, Settings: reg, Box: box, Paths: r.paths})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != a.Name || list[0].Status != StatusOK {
		t.Fatalf("archives after restore = %+v", list)
	}

	// Reverting nginx brings back what was there just before the restore.
	if err := res.RevertNginx(); err != nil {
		t.Fatal(err)
	}
	if read(t, include) != "gzip off;\n" || read(t, cert) != "CERT" {
		t.Fatal("revert should undo the nginx files and nothing else")
	}
}

func TestRestoreKeepsNetworkSettingsWhenAsked(t *testing.T) {
	r := newRig(t)
	if err := r.reg.Set(context.Background(), "panel.bind", "10.0.0.5"); err != nil {
		t.Fatal(err)
	}
	a := r.backup(t)
	_ = r.st.Close()
	res, err := Restore(context.Background(), RestoreOptions{Archive: filepath.Join(r.dir, a.Name),
		Passphrase: passphrase, Paths: r.paths, KeepNetwork: true})
	if err != nil || len(res.Reset) != 0 {
		t.Fatalf("res = %+v, err = %v", res.Reset, err)
	}
}

func TestRestoreWithAWrongPassphraseChangesNothing(t *testing.T) {
	r := newRig(t)
	a := r.backup(t)
	write(t, r.paths.NginxConf, "changed\n", 0o644)
	_, err := Restore(context.Background(), RestoreOptions{Archive: filepath.Join(r.dir, a.Name),
		Passphrase: "wrong wrong wrong", Paths: r.paths})
	if !errors.Is(err, ErrPassphrase) || read(t, r.paths.NginxConf) != "changed\n" {
		t.Fatalf("err = %v", err)
	}
}

// Anyone holding the public recipient can write an archive, so what is inside is
// not trusted.
func TestHostileMembersAreRefused(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	for _, hdr := range []tar.Header{
		{Typeflag: tar.TypeReg, Name: "../escape"},
		{Typeflag: tar.TypeReg, Name: "ssl/../../etc/passwd"},
		{Typeflag: tar.TypeReg, Name: "/etc/passwd"},
		{Typeflag: tar.TypeReg, Name: "etc/passwd"},
		{Typeflag: tar.TypeSymlink, Name: "ssl/link", Linkname: "/etc"},
		{Typeflag: tar.TypeLink, Name: "ssl/hard", Linkname: "secret.key"},
		{Typeflag: tar.TypeReg, Name: "ssl"},
	} {
		var buf bytes.Buffer
		enc, err := age.Encrypt(&buf, id.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		zw, err := zstd.NewWriter(enc)
		if err != nil {
			t.Fatal(err)
		}
		tw := tar.NewWriter(zw)
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		for _, c := range []io.Closer{tw, zw, enc} {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}
		visited := false
		_, err = readArchive(&buf, id, func(string, bool, io.Reader) error { visited = true; return nil })
		if !errors.Is(err, ErrBadArchive) || visited {
			t.Errorf("%q type %c: err = %v, visited = %v", hdr.Name, hdr.Typeflag, err, visited)
		}
	}
}

func TestRetentionKeepsTheNewestOfEachPeriod(t *testing.T) {
	var all []Archive
	day := func(id int64, s string) {
		at, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, Archive{ID: id, CreatedAt: at})
	}
	day(1, "2026-11-30 02:00")
	day(2, "2026-12-31 02:00")
	day(3, "2027-01-30 02:00")
	day(4, "2027-01-31 02:00") // same ISO week as 3
	day(5, "2027-02-27 02:00")
	day(6, "2027-02-28 02:00")
	day(7, "2027-02-28 23:00") // same day as 6

	for _, tc := range []struct {
		r    Retention
		want []int64
	}{
		{Retention{Daily: 2}, []int64{5, 7}},
		{Retention{Weekly: 2}, []int64{4, 7}},
		{Retention{Monthly: 3}, []int64{2, 4, 7}},
		{Retention{}, []int64{7}},
	} {
		var got []int64
		for id := range keepSet(all, tc.r) {
			got = append(got, id)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%+v kept %v, want %v", tc.r, got, tc.want)
		}
	}
}

func TestRetentionPrunesFilesAfterARun(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.svc.SetPlan(ctx, Plan{Schedule: "0 2 * * *", Retention: Retention{Daily: 2}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for range 3 {
		names = append(names, r.backup(t).Name)
		r.now = r.now.Add(24 * time.Hour)
	}
	list, err := r.svc.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, names[0])); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the pruned file is still there")
	}
}

func TestRescanFollowsTheDirectory(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	a := r.backup(t)
	p := filepath.Join(r.dir, a.Name)
	body := read(t, p)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	list, err := r.svc.List(ctx)
	if err != nil || list[0].Status != StatusMissing {
		t.Fatalf("list = %+v, %v", list, err)
	}
	write(t, p, body, 0o600)
	// A file the table has never seen, as on a freshly restored panel.
	write(t, filepath.Join(r.dir, "panel-20270101T000000Z-"+a.KeyID+"-beef.pbk"), "x", 0o600)
	list, err = r.svc.List(ctx)
	if err != nil || len(list) != 2 || list[0].Status != StatusOK || list[1].KeyID != a.KeyID {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestDeleteRemovesTheFile(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	a := r.backup(t)
	if err := r.svc.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Get(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, a.Name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file left behind")
	}
}

func TestScheduledRunOnlyWhenDue(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	quiet := func(string) {}
	r.now = time.Now().Add(72 * time.Hour)
	// No passphrase: due, but not a failure.
	if err := r.svc.RunScheduled(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.SetPassphrase(ctx, passphrase); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.svc.RunScheduled(ctx, quiet); err != nil {
			t.Fatal(err)
		}
	}
	list, err := r.svc.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("%d archives after two passes of one due slot, %v", len(list), err)
	}
}

func TestBackupDirectoryInsideABackedUpTreeIsRefused(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.svc.SetPassphrase(ctx, passphrase); err != nil {
		t.Fatal(err)
	}
	if err := r.reg.Set(ctx, keyLocalDir, filepath.Join(r.paths.SSL, "backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Run(ctx, "", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	last := r.notes.emitted[len(r.notes.emitted)-1]
	if last.Kind != notify.KindBackupFailed {
		t.Fatalf("notified %+v", last)
	}
}

func TestRunDuringWritesStillVerifies(t *testing.T) {
	r := newRig(t)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				_ = r.reg.Set(context.Background(), keyZstdLevel, []string{"3", "4"}[i%2])
			}
		}
	}()
	a := r.backup(t)
	close(stop)
	<-done
	if err := r.svc.Verify(context.Background(), a.ID, nil); err != nil {
		t.Fatal(err)
	}
}
