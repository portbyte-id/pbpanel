package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/portbyte-id/server-panel/internal/cron"
)

// Archive is one backup, or one attempt at one.
type Archive struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	KeyID        string     `json:"key_id"`
	Size         int64      `json:"size"`
	SHA256       string     `json:"sha256"`
	Entries      int        `json:"entries"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	JobID        string     `json:"job_id"`
	VerifiedAt   *time.Time `json:"verified_at"`
	VerifyResult string     `json:"verify_result"`
	VerifyError  string     `json:"verify_error"`
	CreatedAt    time.Time  `json:"created_at"`
}

const archiveColumns = `id, object_name, key_id, size, sha256, entries, status, error, job_id,
	verified_at, verify_result, verify_error, created_at`

type scanner interface{ Scan(dest ...any) error }

func scanArchive(row scanner) (Archive, error) {
	var a Archive
	var verified sql.NullString
	var created string
	err := row.Scan(&a.ID, &a.Name, &a.KeyID, &a.Size, &a.SHA256, &a.Entries, &a.Status, &a.Error, &a.JobID,
		&verified, &a.VerifyResult, &a.VerifyError, &created)
	if err != nil {
		return Archive{}, err
	}
	a.CreatedAt, _ = time.Parse(time.RFC3339, created)
	if t, err := time.Parse(time.RFC3339, verified.String); err == nil {
		a.VerifiedAt = &t
	}
	return a, nil
}

// Get returns one archive.
func (s *Service) Get(ctx context.Context, id int64) (Archive, error) {
	a, err := scanArchive(s.store.DB().QueryRowContext(ctx,
		`SELECT `+archiveColumns+` FROM backup_archives WHERE id = ? AND status != 'pruned'`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Archive{}, ErrNotFound
	}
	if err != nil {
		return Archive{}, fmt.Errorf("backup: read archive: %w", err)
	}
	return a, nil
}

func (s *Service) query(ctx context.Context, where string) ([]Archive, error) {
	rows, err := s.store.DB().QueryContext(ctx,
		`SELECT `+archiveColumns+` FROM backup_archives WHERE `+where+` ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("backup: list archives: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Archive{}
	for rows.Next() {
		a, err := scanArchive(rows)
		if err != nil {
			return nil, fmt.Errorf("backup: list archives: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// List returns the archives, newest first, after matching them to the directory.
func (s *Service) List(ctx context.Context) ([]Archive, error) {
	if err := s.Rescan(ctx); err != nil {
		return nil, err
	}
	return s.query(ctx, `status != 'pruned'`)
}

// Rescan makes the table agree with the directory: a file without a row gets
// one, and a row whose file is gone is marked missing.
func (s *Service) Rescan(ctx context.Context) error {
	dir, err := s.Dir(ctx)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: read %s: %w", dir, err)
	}
	present := map[string]int64{}
	for _, e := range entries {
		if !e.Type().IsRegular() || !objectName.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil {
			present[e.Name()] = info.Size()
		}
	}
	if err := s.failInterrupted(ctx); err != nil {
		return err
	}
	known, err := s.query(ctx, `1 = 1`)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, a := range known {
		seen[a.Name] = true
		_, there := present[a.Name]
		var status string
		switch {
		case !there && (a.Status == StatusOK || a.Status == StatusWarnings):
			status = StatusMissing
		case there && (a.Status == StatusMissing || a.Status == StatusPruned):
			status = StatusOK
		default:
			continue
		}
		if _, err := s.store.DB().ExecContext(ctx,
			`UPDATE backup_archives SET status = ? WHERE id = ?`, status, a.ID); err != nil {
			return fmt.Errorf("backup: rescan: %w", err)
		}
	}
	for name, size := range present {
		if seen[name] {
			continue
		}
		m := objectName.FindStringSubmatch(name)
		created, err := time.Parse(objectTime, m[1])
		if err != nil {
			continue
		}
		sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if _, err := s.store.DB().ExecContext(ctx,
			`INSERT OR IGNORE INTO backup_archives (object_name, key_id, size, sha256, status, created_at) VALUES (?, ?, ?, ?, 'ok', ?)`,
			name, m[2], size, sum, created.Format(time.RFC3339)); err != nil {
			return fmt.Errorf("backup: rescan: %w", err)
		}
	}
	return nil
}

// failInterrupted ends rows still "running" while nothing holds the lock. The
// lock is only tried when there is such a row, so listing does not get in the way
// of a run that is about to start.
func (s *Service) failInterrupted(ctx context.Context) error {
	var running int
	if err := s.store.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM backup_archives WHERE status = 'running'`).Scan(&running); err != nil {
		return fmt.Errorf("backup: rescan: %w", err)
	}
	if running == 0 {
		return nil
	}
	unlock, err := s.lock()
	if errors.Is(err, ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.store.DB().ExecContext(ctx,
		`UPDATE backup_archives SET status = 'failed', error = 'interrupted before it finished' WHERE status = 'running'`); err != nil {
		return fmt.Errorf("backup: rescan: %w", err)
	}
	return nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("backup: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("backup: read %s: %w", p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// path is the file of an archive. The name comes from the table, which only
// holds names matching objectName; it is checked again before it reaches disk.
func (s *Service) path(ctx context.Context, a Archive) (string, error) {
	if !objectName.MatchString(a.Name) {
		return "", ErrNotFound
	}
	dir, err := s.Dir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, a.Name), nil
}

// Open returns the encrypted file of an archive, for download.
func (s *Service) Open(ctx context.Context, id int64) (*os.File, Archive, error) {
	a, err := s.Get(ctx, id)
	if err != nil {
		return nil, Archive{}, err
	}
	p, err := s.path(ctx, a)
	if err != nil {
		return nil, Archive{}, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Archive{}, ErrNotFound
	}
	if err != nil {
		return nil, Archive{}, fmt.Errorf("backup: %w", err)
	}
	return f, a, nil
}

// Delete removes an archive's file and its row.
func (s *Service) Delete(ctx context.Context, id int64) error {
	a, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if a.Status == StatusRunning {
		return ErrBusy
	}
	p, err := s.path(ctx, a)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("backup: delete %s: %w", a.Name, err)
	}
	if _, err := s.store.DB().ExecContext(ctx, `DELETE FROM backup_archives WHERE id = ?`, id); err != nil {
		return fmt.Errorf("backup: delete %s: %w", a.Name, err)
	}
	return nil
}

// prune applies the retention of the plan to the good archives and keeps the
// list of failed runs short.
func (s *Service) prune(ctx context.Context, out func(string)) error {
	plan, err := s.Plan(ctx)
	if err != nil {
		return err
	}
	good, err := s.query(ctx, `status IN ('ok','warnings')`)
	if err != nil {
		return err
	}
	keep := keepSet(good, plan.Retention)
	for _, a := range good {
		if keep[a.ID] {
			continue
		}
		p, err := s.path(ctx, a)
		if err != nil {
			return err
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("backup: prune %s: %w", a.Name, err)
		}
		if _, err := s.store.DB().ExecContext(ctx,
			`UPDATE backup_archives SET status = 'pruned' WHERE id = ?`, a.ID); err != nil {
			return fmt.Errorf("backup: prune %s: %w", a.Name, err)
		}
		out("removed " + a.Name + " (retention)")
	}
	_, err = s.store.DB().ExecContext(ctx, `DELETE FROM backup_archives WHERE status IN ('failed','pruned') AND id NOT IN (
		SELECT id FROM backup_archives WHERE status IN ('failed','pruned') ORDER BY id DESC LIMIT ?)`, maxFailedRows)
	if err != nil {
		return fmt.Errorf("backup: prune: %w", err)
	}
	return nil
}

// Plan is the schedule and retention of the one backup plan.
type Plan struct {
	Schedule string `json:"schedule"`
	Retention
	Enabled   bool       `json:"enabled"`
	LastRunAt *time.Time `json:"last_run_at"`
	NextRunAt *time.Time `json:"next_run_at"`

	updatedAt time.Time
}

// Plan reads the plan.
func (s *Service) Plan(ctx context.Context) (Plan, error) {
	var p Plan
	var last sql.NullString
	var updated string
	err := s.store.DB().QueryRowContext(ctx,
		`SELECT schedule, keep_daily, keep_weekly, keep_monthly, enabled, last_run_at, updated_at FROM backup_plans WHERE id = 1`).
		Scan(&p.Schedule, &p.Daily, &p.Weekly, &p.Monthly, &p.Enabled, &last, &updated)
	if err != nil {
		return Plan{}, fmt.Errorf("backup: read plan: %w", err)
	}
	p.updatedAt, _ = time.Parse(time.RFC3339, updated)
	if t, err := time.Parse(time.RFC3339, last.String); err == nil {
		p.LastRunAt = &t
	}
	if p.Enabled {
		sched, err := cron.ParseSchedule(p.Schedule)
		if err != nil {
			return Plan{}, fmt.Errorf("backup: plan schedule: %w", err)
		}
		// The next run is the first slot after the last run, so one slot missed
		// while the panel was down is caught up, and only one.
		base := p.updatedAt
		if p.LastRunAt != nil && p.LastRunAt.After(base) {
			base = *p.LastRunAt
		}
		if next, ok := sched.Next(base.In(time.Local)); ok {
			p.NextRunAt = &next
		}
	}
	return p, nil
}

// SetPlan stores the schedule, retention and enabled state.
func (s *Service) SetPlan(ctx context.Context, p Plan) (Plan, error) {
	if _, err := cron.ParseSchedule(p.Schedule); err != nil {
		return Plan{}, fmt.Errorf("%w: schedule: %v", ErrInvalid, err)
	}
	for _, n := range []int{p.Daily, p.Weekly, p.Monthly} {
		if n < 0 || n > 366 {
			return Plan{}, fmt.Errorf("%w: each retention count must be between 0 and 366", ErrInvalid)
		}
	}
	if p.Daily+p.Weekly+p.Monthly == 0 {
		return Plan{}, fmt.Errorf("%w: keep at least one daily, weekly or monthly archive", ErrInvalid)
	}
	if _, err := s.store.DB().ExecContext(ctx,
		`UPDATE backup_plans SET schedule = ?, keep_daily = ?, keep_weekly = ?, keep_monthly = ?, enabled = ?, updated_at = ? WHERE id = 1`,
		p.Schedule, p.Daily, p.Weekly, p.Monthly, p.Enabled, s.now().UTC().Format(time.RFC3339)); err != nil {
		return Plan{}, fmt.Errorf("backup: store plan: %w", err)
	}
	return s.Plan(ctx)
}
