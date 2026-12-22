package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"filippo.io/age"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/secretbox"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/version"
)

// Settings keys, defined in internal/settings.
const (
	keyLocalDir  = "backup.local_dir"
	keyMinFree   = "backup.min_free_percent"
	keyZstdLevel = "backup.zstd_level"
)

// Archive statuses.
const (
	StatusRunning  = "running"
	StatusOK       = "ok"
	StatusWarnings = "warnings"
	StatusFailed   = "failed"
	StatusPruned   = "pruned"
	StatusMissing  = "missing"
)

// maxFailedRows is how many failed runs stay listed.
const maxFailedRows = 20

var (
	// ErrBusy means a backup or a check is already running.
	ErrBusy = errors.New("backup: another backup or check is running")
	// ErrNotFound is an archive that does not exist.
	ErrNotFound = errors.New("backup: no such archive")
	// ErrInvalid is a request the panel refuses.
	ErrInvalid = errors.New("backup: invalid")
)

var objectName = regexp.MustCompile(`^panel-(\d{8}T\d{6}Z)-([0-9a-f]{8})-[0-9a-f]{4}\.pbk$`)

const objectTime = "20060102T150405Z"

// Paths is what a backup reads and a restore writes.
type Paths struct {
	DB            string
	SecretKey     string
	NginxConf     string
	NginxMain     string
	NginxHTTP     string
	NginxSites    string
	NginxIncludes string
	SSL           string
}

// source is one archive member and where it lives on the host.
type source struct {
	member string
	path   string
	dir    bool
	skip   string // a child of a directory source that is not backed up
}

// sources lists everything but the database, which is copied with VACUUM INTO.
func (p Paths) sources() []source {
	return []source{
		{member: memberSecretKey, path: p.SecretKey},
		{member: memberNginxConf, path: p.NginxConf},
		{member: memberNginxMain, path: p.NginxMain},
		{member: memberNginxHTTP, path: p.NginxHTTP},
		{member: memberSites, path: p.NginxSites, dir: true},
		{member: memberIncludes, path: p.NginxIncludes, dir: true},
		// The ACME webroot holds only challenges that expire in minutes.
		{member: memberSSL, path: p.SSL, dir: true, skip: "acme-webroot"},
	}
}

// Settings is the part of the settings registry a backup reads.
type Settings interface {
	Str(ctx context.Context, name string) (string, error)
	Int(ctx context.Context, name string) (int, error)
}

// Notifier reports failures and resolves them. *notify.Service implements it.
type Notifier interface {
	Emit(ctx context.Context, e notify.Event)
	Sync(ctx context.Context, source string, kinds []string, current []notify.Event)
}

// Options configures a Service.
type Options struct {
	Store    *store.Store
	Settings Settings
	Box      *secretbox.Box
	Paths    Paths
	Notify   Notifier // nil discards
	Now      func() time.Time
	// ScryptLogN lowers the passphrase work factor in tests. Zero means 17.
	ScryptLogN int
}

// Service takes, lists, checks and deletes backups.
type Service struct {
	store    *store.Store
	settings Settings
	box      *secretbox.Box
	paths    Paths
	notify   Notifier
	now      func() time.Time
	logN     int

	run sync.Mutex // one backup or check at a time in this process
	kdf sync.Mutex // one passphrase derivation at a time: each takes 128 MiB
}

// New builds the service.
func New(o Options) (*Service, error) {
	if o.Store == nil || o.Settings == nil || o.Box == nil {
		return nil, errors.New("backup: Store, Settings and Box are required")
	}
	s := &Service{store: o.Store, settings: o.Settings, box: o.Box, paths: o.Paths, notify: o.Notify, now: o.Now, logN: o.ScryptLogN}
	if s.notify == nil {
		s.notify = notify.Nop{}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.logN == 0 {
		s.logN = scryptLogN
	}
	return s, nil
}

// Dir is where archives are written.
func (s *Service) Dir(ctx context.Context) (string, error) {
	v, err := s.settings.Str(ctx, keyLocalDir)
	if err != nil {
		return "", fmt.Errorf("backup: %s: %w", keyLocalDir, err)
	}
	return filepath.Clean(filepath.FromSlash(v)), nil
}

// ensureDir creates the backup directory, refusing one inside what is backed up.
func (s *Service) ensureDir(ctx context.Context) (string, error) {
	dir, err := s.Dir(ctx)
	if err != nil {
		return "", err
	}
	if dir == filepath.Dir(dir) {
		return "", fmt.Errorf("%w: the backup directory cannot be the filesystem root", ErrInvalid)
	}
	for _, src := range s.paths.sources() {
		if src.dir && within(src.path, dir) {
			return "", fmt.Errorf("%w: the backup directory cannot be inside %s, which is itself backed up", ErrInvalid, src.path)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("backup: create %s: %w", dir, err)
	}
	return dir, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// stagingDir holds the plaintext database copy. It is beside the database, not
// in the backup directory, because that directory is copied off the host.
func (s *Service) stagingDir() string {
	return filepath.Join(filepath.Dir(s.paths.DB), ".backup-staging")
}

// lock takes the run lock of this process and of the host.
func (s *Service) lock() (func(), error) {
	if !s.run.TryLock() {
		return nil, ErrBusy
	}
	if err := os.MkdirAll(s.stagingDir(), 0o700); err != nil {
		s.run.Unlock()
		return nil, fmt.Errorf("backup: staging directory: %w", err)
	}
	release, ok, err := lockFile(filepath.Join(s.stagingDir(), "lock"))
	if err != nil || !ok {
		s.run.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, ErrBusy
	}
	return func() { release(); s.run.Unlock() }, nil
}

// Run takes one backup and applies retention. out receives progress lines.
func (s *Service) Run(ctx context.Context, jobID string, out func(string)) (Archive, error) {
	if out == nil {
		out = func(string) {}
	}
	key, err := s.CurrentKey(ctx)
	if err != nil {
		return Archive{}, err
	}
	unlock, err := s.lock()
	if err != nil {
		return Archive{}, err
	}
	defer unlock()

	a, err := s.take(ctx, key, jobID, out)
	if err != nil {
		s.notify.Emit(ctx, notify.Event{
			Kind: notify.KindBackupFailed, Key: "backup:panel", Source: "backup",
			Subject: "Panel backup failed", Body: err.Error(), Link: "/backups",
		})
		return a, err
	}
	s.notify.Sync(ctx, "backup", []string{notify.KindBackupFailed}, nil)
	s.notify.Emit(ctx, notify.Event{
		Kind: notify.KindBackupSucceeded, Key: "backup:panel:succeeded", Source: "backup",
		Subject: "Panel backup succeeded: " + a.Name, Link: "/backups",
	})
	if err := s.prune(ctx, out); err != nil {
		return a, fmt.Errorf("backup: the archive was written, but retention failed: %w", err)
	}
	return a, nil
}

func (s *Service) take(ctx context.Context, key Key, jobID string, out func(string)) (Archive, error) {
	now := s.now().UTC().Truncate(time.Second)
	suffix := make([]byte, 2)
	if _, err := rand.Read(suffix); err != nil {
		return Archive{}, fmt.Errorf("backup: random: %w", err)
	}
	name := fmt.Sprintf("panel-%s-%s-%s.pbk", now.Format(objectTime), key.ID, hex.EncodeToString(suffix))
	res, err := s.store.DB().ExecContext(ctx,
		`INSERT INTO backup_archives (object_name, key_id, status, job_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, key.ID, StatusRunning, jobID, now.Format(time.RFC3339))
	if err != nil {
		return Archive{}, fmt.Errorf("backup: record run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Archive{}, fmt.Errorf("backup: record run: %w", err)
	}

	written, werr := s.writeArchive(ctx, key, name, now, out)
	// The outcome is recorded even when the run was cancelled.
	rec := context.WithoutCancel(ctx)
	status, msg := StatusOK, ""
	switch {
	case werr != nil:
		status, msg = StatusFailed, werr.Error()
	case len(written.changed) > 0:
		status, msg = StatusWarnings, "changed while being read: "+strings.Join(written.changed, ", ")
		out(msg)
	}
	if _, err := s.store.DB().ExecContext(rec,
		`UPDATE backup_archives SET status = ?, error = ?, size = ?, sha256 = ?, entries = ? WHERE id = ?`,
		status, msg, written.size, written.sum, written.entries, id); err != nil {
		return Archive{}, errors.Join(werr, fmt.Errorf("backup: record run: %w", err))
	}
	if _, err := s.store.DB().ExecContext(rec,
		`UPDATE backup_plans SET last_run_at = ? WHERE id = 1`, now.Format(time.RFC3339)); err != nil {
		return Archive{}, errors.Join(werr, fmt.Errorf("backup: record run: %w", err))
	}
	a, gerr := s.Get(rec, id)
	if werr != nil {
		return a, werr
	}
	return a, gerr
}

type written struct {
	size    int64
	sum     string
	entries int
	changed []string
}

func (s *Service) writeArchive(ctx context.Context, key Key, name string, now time.Time, out func(string)) (written, error) {
	var w written
	dir, err := s.ensureDir(ctx)
	if err != nil {
		return w, err
	}
	if err := s.syncKeyrings(ctx, dir); err != nil {
		return w, err
	}
	if err := s.preflight(ctx, dir); err != nil {
		return w, err
	}
	level, err := s.settings.Int(ctx, keyZstdLevel)
	if err != nil {
		return w, fmt.Errorf("backup: %s: %w", keyZstdLevel, err)
	}
	recipient, err := age.ParseX25519Recipient(key.Recipient)
	if err != nil {
		return w, fmt.Errorf("backup: key %s: %w", key.ID, err)
	}

	dbCopy := filepath.Join(s.stagingDir(), "panel.db")
	if err := os.Remove(dbCopy); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return w, fmt.Errorf("backup: staging: %w", err)
	}
	defer func() { _ = os.Remove(dbCopy) }()
	out("copying the database")
	if _, err := s.store.DB().ExecContext(ctx, `VACUUM INTO ?`, dbCopy); err != nil {
		return w, fmt.Errorf("backup: copy the database: %w", err)
	}
	schema, err := store.AppliedSchema(dbCopy)
	if err != nil {
		return w, fmt.Errorf("backup: read the database copy: %w", err)
	}

	partial := filepath.Join(dir, name+".partial")
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return w, fmt.Errorf("backup: create archive: %w", err)
	}
	// After the rename there is nothing to remove; on every other path there is.
	defer func() { _ = f.Close(); _ = os.Remove(partial) }()

	sum := sha256.New()
	count := &counter{}
	aw, err := newArchiveWriter(io.MultiWriter(f, sum, count), level, recipient)
	if err != nil {
		return w, err
	}
	dbEntry, err := addPath(aw, memberDB, dbCopy)
	if err != nil {
		return w, err
	}
	if dbEntry.Changed {
		return w, errors.New("backup: the database copy changed while it was read")
	}
	for _, src := range s.paths.sources() {
		if err := ctx.Err(); err != nil {
			return w, err
		}
		out("adding " + src.member)
		if err := addSource(aw, src, &w, out); err != nil {
			return w, err
		}
	}
	host, _ := os.Hostname()
	if err := aw.finish(Manifest{Created: now, PanelVersion: version.Version, Schema: schema, Host: host}); err != nil {
		return w, err
	}
	if err := f.Sync(); err != nil {
		return w, fmt.Errorf("backup: write archive: %w", err)
	}
	if err := f.Close(); err != nil {
		return w, fmt.Errorf("backup: write archive: %w", err)
	}
	if err := os.Rename(partial, filepath.Join(dir, name)); err != nil {
		return w, fmt.Errorf("backup: publish archive: %w", err)
	}
	w.size, w.sum, w.entries = count.n, hex.EncodeToString(sum.Sum(nil)), len(aw.entries)
	out(fmt.Sprintf("wrote %s (%d entries, %d bytes)", name, w.entries, w.size))
	return w, nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// addSource adds one file or tree. A source that does not exist is skipped: a
// host without nginx has no nginx files. secret.key is the exception, because
// an archive without it cannot open its own sealed values.
func addSource(aw *archiveWriter, src source, w *written, out func(string)) error {
	info, err := os.Lstat(src.path)
	if errors.Is(err, fs.ErrNotExist) && src.member != memberSecretKey {
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: %s: %w", src.path, err)
	}
	if !src.dir {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("backup: %s is not a regular file", src.path)
		}
		e, err := addPath(aw, src.member, src.path)
		if e.Changed {
			w.changed = append(w.changed, src.member)
		}
		return err
	}
	return filepath.WalkDir(src.path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// A file removed during the walk is not part of the configuration.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("backup: %s: %w", p, err)
		}
		rel, err := filepath.Rel(src.path, p)
		if err != nil {
			return err
		}
		member := src.member
		if rel != "." {
			member += "/" + filepath.ToSlash(rel)
		}
		if d.IsDir() && rel == src.skip {
			return fs.SkipDir
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			out("skipped " + p + ": not a regular file")
			return nil
		}
		if checkMember(member, d.IsDir()) != nil {
			return fmt.Errorf("backup: %s has a name a backup cannot hold", p)
		}
		if d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return fmt.Errorf("backup: %s: %w", p, err)
			}
			uid, gid := ownerOf(info)
			return aw.addDir(Entry{Path: member, Mode: uint32(info.Mode().Perm()), UID: uid, GID: gid})
		}
		e, err := addPath(aw, member, p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if e.Changed {
			w.changed = append(w.changed, member)
		}
		return err
	})
}

func addPath(aw *archiveWriter, member, p string) (Entry, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return Entry{}, fmt.Errorf("backup: %w", err)
	}
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil {
		return Entry{}, fmt.Errorf("backup: %w", err)
	}
	uid, gid := ownerOf(before)
	e, err := aw.addFile(Entry{Path: member, Mode: uint32(before.Mode().Perm()), UID: uid, GID: gid, Size: before.Size()}, f)
	if err != nil {
		return e, err
	}
	if after, err := f.Stat(); err == nil && (after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime())) {
		e.Changed = true
		aw.entries[len(aw.entries)-1].Changed = true
	}
	return e, nil
}

// preflight refuses a run that would leave the filesystem below the free floor.
func (s *Service) preflight(ctx context.Context, dir string) error {
	floor, err := s.settings.Int(ctx, keyMinFree)
	if err != nil {
		return fmt.Errorf("backup: %s: %w", keyMinFree, err)
	}
	var dbSize int64
	if info, err := os.Stat(s.paths.DB); err == nil {
		dbSize = info.Size()
	}
	total := dbSize
	for _, src := range s.paths.sources() {
		_ = filepath.WalkDir(src.path, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					total += info.Size()
				}
			}
			return nil
		})
	}
	// The archive is at most about the size of its inputs; the database copy
	// needs its own room, on the database's filesystem.
	for _, need := range []struct {
		dir   string
		bytes int64
	}{{dir, total + total/10}, {s.stagingDir(), dbSize + dbSize/10}} {
		free, size, err := diskSpace(need.dir)
		if err != nil {
			return err
		}
		if reserve := size / 100 * uint64(floor); free < uint64(need.bytes)+reserve {
			return fmt.Errorf("backup: not enough space in %s: %d bytes free, %d needed while keeping %d%% free",
				need.dir, free, need.bytes, floor)
		}
	}
	return nil
}
