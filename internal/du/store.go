package du

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/portbyte-id/server-panel/internal/store"
)

// Status values of a scan row.
const (
	StatusRunning  = "running"
	StatusDone     = "done"
	StatusFailed   = "failed"
	StatusCanceled = "canceled"
)

// ErrNotFound is returned for a scan that does not exist or has no stored tree.
var ErrNotFound = errors.New("du: scan not found")

// ScanInfo is one row of the scan history, without the stored tree.
type ScanInfo struct {
	ID         int64     `json:"id"`
	Mount      string    `json:"mount"`
	Root       string    `json:"root"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Bytes      int64     `json:"bytes"`
	Files      int64     `json:"files"`
	Error      string    `json:"error,omitempty"`
}

// Payload is the stored content of a finished scan.
type Payload struct {
	Usage   Usage            `json:"usage"`
	Dirs    int64            `json:"dirs"`
	Skipped int64            `json:"skipped"`
	Owners  map[string]Usage `json:"owners"`
	Tree    *Node            `json:"tree"`
	Largest []FileEntry      `json:"largest"`
}

// Repo persists scans in the panel database.
type Repo struct {
	st  *store.Store
	now func() time.Time
}

// NewRepo returns the scan repository over the panel store.
func NewRepo(st *store.Store) *Repo { return &Repo{st: st, now: time.Now} }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Begin records a scan that has started and returns its ID.
func (r *Repo) Begin(ctx context.Context, mount, root string) (int64, error) {
	res, err := r.st.DB().ExecContext(ctx,
		`INSERT INTO du_scans (mount, root, started_at, status) VALUES (?, ?, ?, ?)`,
		mount, root, ts(r.now()), StatusRunning)
	if err != nil {
		return 0, fmt.Errorf("du: record scan: %w", err)
	}
	return res.LastInsertId()
}

// Finish stores a completed scan.
func (r *Repo) Finish(ctx context.Context, id int64, res Result) error {
	blob, err := gzipJSON(Payload{
		Usage: res.Usage, Dirs: res.Dirs, Skipped: res.Skipped,
		Owners: res.Owners, Tree: res.Tree, Largest: res.Largest,
	})
	if err != nil {
		return err
	}
	_, err = r.st.DB().ExecContext(ctx,
		`UPDATE du_scans SET status = ?, finished_at = ?, bytes = ?, files = ?, tree = ? WHERE id = ?`,
		StatusDone, ts(r.now()), res.Bytes, res.Files, blob, id)
	if err != nil {
		return fmt.Errorf("du: store scan: %w", err)
	}
	return nil
}

// Fail marks a scan that did not finish. status is StatusFailed or StatusCanceled.
func (r *Repo) Fail(ctx context.Context, id int64, status string, cause error) error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	_, err := r.st.DB().ExecContext(ctx,
		`UPDATE du_scans SET status = ?, finished_at = ?, error = ? WHERE id = ?`,
		status, ts(r.now()), msg, id)
	return err
}

// Keep removes all but the newest keep finished scans of mount. Running scans
// are never removed.
func (r *Repo) Keep(ctx context.Context, mount string, keep int) error {
	if keep < 1 {
		keep = 1
	}
	_, err := r.st.DB().ExecContext(ctx, `
		DELETE FROM du_scans WHERE mount = ? AND status <> ? AND id NOT IN (
		  SELECT id FROM du_scans WHERE mount = ? AND status = ? ORDER BY started_at DESC, id DESC LIMIT ?
		)`, mount, StatusRunning, mount, StatusDone, keep)
	return err
}

// List returns scans, newest first. A non-empty root limits the list to that root.
func (r *Repo) List(ctx context.Context, root string, limit int) ([]ScanInfo, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, mount, root, status, started_at, COALESCE(finished_at, ''), COALESCE(bytes, 0), COALESCE(files, 0), error FROM du_scans`
	var args []any
	if root != "" {
		q += ` WHERE root = ?`
		args = append(args, root)
	}
	q += ` ORDER BY started_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.st.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ScanInfo{}
	for rows.Next() {
		s, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRow(r rowScanner) (ScanInfo, error) {
	var s ScanInfo
	var started, finished string
	if err := r.Scan(&s.ID, &s.Mount, &s.Root, &s.Status, &started, &finished, &s.Bytes, &s.Files, &s.Error); err != nil {
		return s, err
	}
	s.StartedAt = parseTS(started)
	s.FinishedAt = parseTS(finished)
	return s, nil
}

// Info returns one scan row.
func (r *Repo) Info(ctx context.Context, id int64) (ScanInfo, error) {
	s, err := scanRow(r.st.DB().QueryRowContext(ctx,
		`SELECT id, mount, root, status, started_at, COALESCE(finished_at, ''), COALESCE(bytes, 0), COALESCE(files, 0), error
		 FROM du_scans WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// Load returns the stored content of a finished scan.
func (r *Repo) Load(ctx context.Context, id int64) (Payload, ScanInfo, error) {
	info, err := r.Info(ctx, id)
	if err != nil {
		return Payload{}, info, err
	}
	var blob []byte
	if err := r.st.DB().QueryRowContext(ctx, `SELECT tree FROM du_scans WHERE id = ?`, id).Scan(&blob); err != nil {
		return Payload{}, info, err
	}
	if len(blob) == 0 {
		return Payload{}, info, ErrNotFound
	}
	var p Payload
	if err := gunzipJSON(blob, &p); err != nil {
		return Payload{}, info, err
	}
	return p, info, nil
}

// LatestDone returns the IDs of the newest finished scans of root, newest first.
func (r *Repo) LatestDone(ctx context.Context, root string, n int) ([]int64, error) {
	rows, err := r.st.DB().QueryContext(ctx,
		`SELECT id FROM du_scans WHERE root = ? AND status = ? ORDER BY started_at DESC, id DESC LIMIT ?`,
		root, StatusDone, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func gzipJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipJSON(blob []byte, v any) error {
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return fmt.Errorf("du: stored scan: %w", err)
	}
	defer func() { _ = zr.Close() }()
	raw, err := io.ReadAll(zr)
	if err != nil {
		return fmt.Errorf("du: stored scan: %w", err)
	}
	return json.Unmarshal(raw, v)
}
