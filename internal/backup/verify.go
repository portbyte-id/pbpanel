package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/secretbox"
	"github.com/portbyte-id/server-panel/internal/store"
)

// Verify is a test restore that touches nothing live: the archive is decrypted
// and hashed, its database is opened and migrated in the staging directory, and
// its secret.key must open a sealed value from that database.
func (s *Service) Verify(ctx context.Context, id int64, out func(string)) error {
	if out == nil {
		out = func(string) {}
	}
	a, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	verr := s.check(ctx, a, out)
	result, msg := "ok", ""
	if verr != nil {
		result, msg = "failed", verr.Error()
	}
	if _, err := s.store.DB().ExecContext(context.WithoutCancel(ctx),
		`UPDATE backup_archives SET verified_at = ?, verify_result = ?, verify_error = ? WHERE id = ?`,
		s.now().UTC().Format(time.RFC3339), result, msg, id); err != nil {
		return errors.Join(verr, fmt.Errorf("backup: record check: %w", err))
	}
	if verr != nil {
		s.notify.Emit(ctx, notify.Event{
			Kind: notify.KindBackupVerifyFailed, Key: "backup-verify:panel", Source: "backup",
			Subject: "Backup verification failed: " + a.Name, Body: msg, Link: "/backups",
		})
		return verr
	}
	s.notify.Sync(ctx, "backup", []string{notify.KindBackupVerifyFailed}, nil)
	out(a.Name + " verified")
	return nil
}

func (s *Service) check(ctx context.Context, a Archive, out func(string)) error {
	identity, err := s.identity(ctx, a.KeyID)
	if err != nil {
		return err
	}
	p, err := s.path(ctx, a)
	if err != nil {
		return err
	}
	if a.SHA256 != "" {
		sum, err := hashFile(p)
		if err != nil {
			return err
		}
		if sum != a.SHA256 {
			return fmt.Errorf("%w: the file has changed since it was written", ErrBadArchive)
		}
	}
	f, err := os.Open(p)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	defer func() { _ = f.Close() }()

	tmp, err := os.MkdirTemp(s.stagingDir(), "verify-")
	if err != nil {
		return fmt.Errorf("backup: staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	out("decrypting and hashing")
	dbPath := filepath.Join(tmp, "panel.db")
	var secret []byte
	m, err := readArchive(f, identity, func(name string, _ bool, body io.Reader) error {
		switch name {
		case memberDB:
			return writeFile(dbPath, body, 0o600)
		case memberSecretKey:
			secret, err = io.ReadAll(io.LimitReader(body, 4096))
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	out(fmt.Sprintf("%d entries match the manifest", len(m.Entries)))
	return checkDatabase(ctx, dbPath, secret, a.KeyID)
}

// checkDatabase opens a database copy as a restore would and proves that the
// archived secret.key opens what the database has sealed.
func checkDatabase(ctx context.Context, dbPath string, secret []byte, keyID string) error {
	st, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("backup: the archived database does not open: %w", err)
	}
	defer func() { _ = st.Close() }()

	var integrity string
	if err := st.DB().QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return fmt.Errorf("backup: the archived database fails its integrity check: %s %v", integrity, err)
	}
	box, err := secretbox.New(secret)
	if err != nil {
		return fmt.Errorf("backup: the archived secret.key is unusable: %w", err)
	}
	// The copy was taken after its own key was stored, so this row is in it.
	var sealed string
	err = st.DB().QueryRowContext(ctx, `SELECT identity_sealed FROM backup_keys WHERE id = ?`, keyID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("backup: the archived database does not hold the key that encrypted it")
	}
	if err != nil {
		return fmt.Errorf("backup: read the archived database: %w", err)
	}
	if _, err := box.Open(sealed, identityAAD(keyID)); err != nil {
		return fmt.Errorf("backup: the archived secret.key does not open the archived database: %w", err)
	}
	return nil
}

func writeFile(p string, r io.Reader, mode os.FileMode) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return fmt.Errorf("backup: write %s: %w", p, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("backup: write %s: %w", p, err)
	}
	return f.Close()
}

// RunScheduled takes a backup when the plan says one is due. It is the cron
// built-in backup.scheduler.
func (s *Service) RunScheduled(ctx context.Context, out func(string)) error {
	plan, err := s.Plan(ctx)
	if err != nil {
		return err
	}
	if !plan.Enabled || plan.NextRunAt == nil || plan.NextRunAt.After(s.now()) {
		out("no backup is due")
		return nil
	}
	_, err = s.Run(ctx, "", out)
	switch {
	case errors.Is(err, ErrNoKey):
		// Not a failure to alert on: backups start once a passphrase is set.
		out("no passphrase is set, so no backup was taken")
		return nil
	case errors.Is(err, ErrBusy):
		out("a backup is already running")
		return nil
	}
	return err
}

// VerifyNewest checks the newest good archive. It is the cron built-in
// backup.verify.
func (s *Service) VerifyNewest(ctx context.Context, out func(string)) error {
	if err := s.Rescan(ctx); err != nil {
		return err
	}
	good, err := s.query(ctx, `status IN ('ok','warnings')`)
	if err != nil {
		return err
	}
	if len(good) == 0 {
		out("there is no archive to verify")
		return nil
	}
	return s.Verify(ctx, good[0].ID, out)
}
