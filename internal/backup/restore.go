package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"

	"github.com/portbyte-id/server-panel/internal/store"
)

// RestoreOptions is one restore. The panel daemon must be stopped.
type RestoreOptions struct {
	Archive    string
	Keyring    string // empty finds it beside the archive
	Passphrase string
	// KeepNetwork keeps the bind address, panel domain and confirmed firewall
	// ruleset of the archived host.
	KeepNetwork bool
	Paths       Paths
	Out         func(string)
}

// Restored says what a restore did.
type Restored struct {
	Manifest Manifest
	// Aside holds everything the restore replaced, so it can be put back.
	Aside string
	// Reset lists the host-specific settings that were cleared.
	Reset []string

	swapped []swap
}

type swap struct {
	member      string
	live, aside string
	had         bool
}

// KeyringFor finds the keyring file of an archive: beside it, or in the keyring
// directory beside it.
func KeyringFor(archive string) (string, error) {
	m := objectName.FindStringSubmatch(filepath.Base(archive))
	if m == nil {
		return "", fmt.Errorf("backup: %s is not named like a backup; pass the keyring file with --keyring", filepath.Base(archive))
	}
	dir := filepath.Dir(archive)
	for _, p := range []string{keyringPath(dir, m[2]), filepath.Join(dir, m[2]+".age")} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("backup: keyring file %s.age not found beside the archive; copy it from the keyring directory", m[2])
}

// Restore replaces the panel's configuration with the archive's. The whole
// archive is checked before anything is touched, the new files are written
// beside the old ones and renamed into place, and what was there is moved aside
// rather than removed.
func Restore(ctx context.Context, o RestoreOptions) (Restored, error) {
	var res Restored
	out := o.Out
	if out == nil {
		out = func(string) {}
	}
	if o.Keyring == "" {
		p, err := KeyringFor(o.Archive)
		if err != nil {
			return res, err
		}
		o.Keyring = p
	}
	ring, err := os.ReadFile(o.Keyring)
	if err != nil {
		return res, fmt.Errorf("backup: read keyring: %w", err)
	}
	identity, err := unwrapIdentity(ring, o.Passphrase)
	if err != nil {
		return res, err
	}

	out("checking the archive")
	manifest, err := readFrom(o.Archive, identity, nil)
	if err != nil {
		return res, err
	}
	known, err := store.KnownSchema()
	if err != nil {
		return res, err
	}
	if manifest.Schema > known {
		return res, fmt.Errorf("backup: the archive is at schema %d and this binary knows %d: upgrade the panel first", manifest.Schema, known)
	}
	entries := map[string]Entry{}
	for _, e := range manifest.Entries {
		entries[e.Path] = e
	}
	for _, required := range []string{memberDB, memberSecretKey} {
		if _, ok := entries[required]; !ok {
			return res, fmt.Errorf("%w: it has no %s", ErrBadArchive, required)
		}
	}

	stamp := time.Now().UTC().Format(objectTime)
	dataDir := filepath.Dir(o.Paths.DB)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return res, fmt.Errorf("backup: %w", err)
	}
	staging := filepath.Join(dataDir, ".restore-"+stamp)
	if err := os.Mkdir(staging, 0o700); err != nil {
		return res, fmt.Errorf("backup: staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	out("unpacking")
	if _, err := readFrom(o.Archive, identity, func(name string, dir bool, body io.Reader) error {
		p := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		if dir {
			if err := os.MkdirAll(p, 0o700); err != nil {
				return fmt.Errorf("backup: %w", err)
			}
			return nil
		}
		return writeFile(p, body, 0o600)
	}); err != nil {
		return res, err
	}
	if err := applyModes(staging, manifest.Entries); err != nil {
		return res, err
	}

	dbStaged := filepath.Join(staging, filepath.FromSlash(memberDB))
	reset, err := prepareDatabase(ctx, dbStaged, o.KeepNetwork)
	if err != nil {
		return res, err
	}
	res = Restored{Manifest: manifest, Reset: reset, Aside: filepath.Join(dataDir, "pre-restore-"+stamp)}

	out("replacing the configuration")
	targets := append([]source{{member: memberDB, path: o.Paths.DB}}, o.Paths.sources()...)
	for _, t := range targets {
		if _, ok := entries[t.member]; !ok {
			continue
		}
		live := []swap{{member: t.member, live: t.path}}
		// The old write-ahead log belongs to the old database: left in place it
		// would be replayed into the restored one.
		if t.member == memberDB {
			for _, suffix := range []string{"-wal", "-shm"} {
				live = append(live, swap{member: t.member + suffix, live: t.path + suffix})
			}
		}
		for _, sw := range live {
			sw.aside = filepath.Join(res.Aside, filepath.FromSlash(sw.member))
			staged := filepath.Join(staging, filepath.FromSlash(sw.member))
			if err := move(&sw, staged); err != nil {
				return res, errors.Join(err, res.undo(nil))
			}
			res.swapped = append(res.swapped, sw)
		}
	}
	if _, ok := entries[memberSSL]; ok {
		if err := os.MkdirAll(filepath.Join(o.Paths.SSL, "acme-webroot"), 0o755); err != nil {
			return res, fmt.Errorf("backup: %w", err)
		}
	}
	return res, nil
}

// move sets the live path aside and puts the staged one, if any, in its place.
func move(sw *swap, staged string) error {
	if _, err := os.Lstat(sw.live); err == nil {
		if err := os.MkdirAll(filepath.Dir(sw.aside), 0o700); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		if err := os.Rename(sw.live, sw.aside); err != nil {
			return fmt.Errorf("backup: set %s aside: %w", sw.live, err)
		}
		sw.had = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: %w", err)
	}
	if _, err := os.Lstat(staged); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	err := os.MkdirAll(filepath.Dir(sw.live), 0o755)
	if err == nil {
		err = os.Rename(staged, sw.live)
	}
	if err != nil {
		if sw.had {
			err = errors.Join(err, os.Rename(sw.aside, sw.live))
		}
		return fmt.Errorf("backup: put %s in place: %w", sw.live, err)
	}
	return nil
}

// undo puts back what was set aside. only limits it to some members; nil is all.
func (r *Restored) undo(only func(member string) bool) error {
	var errs []error
	for i := len(r.swapped) - 1; i >= 0; i-- {
		sw := r.swapped[i]
		if only != nil && !only(sw.member) {
			continue
		}
		if err := os.RemoveAll(sw.live); err != nil {
			errs = append(errs, err)
			continue
		}
		if sw.had {
			if err := os.Rename(sw.aside, sw.live); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// RevertNginx puts the nginx files back as they were, for a restored set nginx
// refuses. The database and certificates stay restored.
func (r *Restored) RevertNginx() error {
	return r.undo(func(member string) bool {
		switch member {
		case memberNginxConf, memberNginxMain, memberNginxHTTP, memberSites, memberIncludes:
			return true
		}
		return false
	})
}

func readFrom(archive string, identity age.Identity, visit visitFunc) (Manifest, error) {
	f, err := os.Open(archive)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: %w", err)
	}
	defer func() { _ = f.Close() }()
	return readArchive(f, identity, visit)
}

// applyModes gives the unpacked files their archived owner and mode. Children
// come before parents, so a read-only directory does not block its own content.
func applyModes(staging string, entries []Entry) error {
	root := os.Geteuid() == 0
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		p := filepath.Join(staging, filepath.FromSlash(e.Path))
		// Only root can give files away; a restore always runs as root.
		if root {
			if err := os.Lchown(p, e.UID, e.GID); err != nil {
				return fmt.Errorf("backup: owner of %s: %w", e.Path, err)
			}
		}
		if err := os.Chmod(p, os.FileMode(e.Mode)&os.ModePerm); err != nil {
			return fmt.Errorf("backup: mode of %s: %w", e.Path, err)
		}
	}
	return nil
}

// prepareDatabase migrates the restored database and removes what must not come
// back: sessions that may since have been signed out, share links that may since
// have been revoked, and, unless keepNetwork,
// the settings tied to the archived host's addresses and ports.
func prepareDatabase(ctx context.Context, dbPath string, keepNetwork bool) ([]string, error) {
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("backup: the archived database does not open: %w", err)
	}
	var reset []string
	err = st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM fm_shares`); err != nil {
			return err
		}
		// The snapshot holds the row of the run that took it, still "running".
		// Dropped, so that the next listing records the file as it is on disk.
		if _, err := tx.ExecContext(ctx, `DELETE FROM backup_archives WHERE status = 'running'`); err != nil {
			return err
		}
		if keepNetwork {
			return nil
		}
		for _, name := range []string{"panel.bind", "panel.domain"} {
			r, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE name = ?`, name)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n > 0 {
				reset = append(reset, name+" (back to its default)")
			}
		}
		// The boot unit replays the confirmed ruleset with no confirm timer. One
		// written for another host's SSH port would lock the operator out.
		r, err := tx.ExecContext(ctx,
			`UPDATE fw_state SET enabled = 0, confirmed_v4 = '', confirmed_v6 = '', confirmed_at = '' WHERE enabled = 1 OR confirmed_v4 != '' OR confirmed_v6 != ''`)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n > 0 {
			reset = append(reset, "firewall (off; apply it again from the Firewall page)")
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM fw_pending`)
		return err
	})
	if cerr := st.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("backup: prepare the restored database: %w", err)
	}
	return reset, nil
}
