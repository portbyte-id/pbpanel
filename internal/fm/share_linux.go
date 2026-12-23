//go:build linux

package fm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Public share links. A link names a random token and nothing else; the file it
// serves is found in the database. The panel is root, so what a link may serve
// is checked twice: when it is made and again on every download.

const shareTokenBytes = 32

func shareAAD(id string) string { return "fm_share:" + id }

func hashShareToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// openShareable opens a regular file and returns the path the descriptor really
// names, so a symbolic link anywhere in the way is judged by where it leads. The
// panel's own tree (secret key, database, bin) is never shared.
func (s *Service) openShareable(raw string) (*os.File, os.FileInfo, string, error) {
	f, info, err := s.OpenDownload(raw)
	if err != nil {
		return nil, nil, "", err
	}
	real, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err == nil {
		err = s.checkShareable(real)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, "", err
	}
	return f, info, real, nil
}

func (s *Service) checkShareable(real string) error {
	if err := s.pol.CheckWrite(real); err != nil {
		return err
	}
	panel := s.panel
	if resolved, err := filepath.EvalSymlinks(panel); err == nil {
		panel = resolved
	}
	if Within(panel, real) || Within(s.panel, real) {
		return fmt.Errorf("%w: files in the panel's own directory cannot be shared", ErrProtected)
	}
	return nil
}

// CreateShare makes a public link to one file. A ttl of zero never expires.
func (s *Service) CreateShare(ctx context.Context, raw string, ttl time.Duration) (Share, error) {
	if s.box == nil {
		return Share{}, ErrShareUnavailable
	}
	if ttl < 0 || ttl > MaxShareTTL {
		return Share{}, fmt.Errorf("%w: a link lasts at most %d days", ErrInvalidPath, int(MaxShareTTL.Hours()/24))
	}
	f, _, real, err := s.openShareable(raw)
	if err != nil {
		return Share{}, err
	}
	_ = f.Close()

	var secret [shareTokenBytes]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Share{}, fmt.Errorf("fm: share token: %w", err)
	}
	now := s.now().UTC()
	sh := Share{
		ID:        newID(),
		Path:      real,
		Token:     base64.RawURLEncoding.EncodeToString(secret[:]),
		CreatedAt: now.Format(timeLayout),
	}
	if ttl > 0 {
		sh.ExpiresAt = now.Add(ttl).Format(timeLayout)
	}
	sealed, err := s.box.Seal([]byte(sh.Token), shareAAD(sh.ID))
	if err != nil {
		return Share{}, err
	}
	_, err = s.st.DB().ExecContext(ctx,
		`INSERT INTO fm_shares (id, token_hash, token_sealed, path, created_at, expires_at) VALUES (?,?,?,?,?,?)`,
		sh.ID, hashShareToken(sh.Token), sealed, sh.Path, sh.CreatedAt, sh.ExpiresAt)
	if err != nil {
		return Share{}, err
	}
	return sh, nil
}

// ListShares returns the live links, newest first, after dropping the expired
// ones. A link sealed with a replaced secret.key still works but has no Token.
func (s *Service) ListShares(ctx context.Context) ([]Share, error) {
	_, err := s.st.DB().ExecContext(ctx,
		`DELETE FROM fm_shares WHERE expires_at != '' AND expires_at <= ?`, s.now().UTC().Format(timeLayout))
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB().QueryContext(ctx,
		`SELECT id, token_sealed, path, created_at, expires_at, downloads, last_download_at
		   FROM fm_shares ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Share{}
	for rows.Next() {
		var sh Share
		var sealed string
		if err := rows.Scan(&sh.ID, &sealed, &sh.Path, &sh.CreatedAt, &sh.ExpiresAt, &sh.Downloads, &sh.LastDownloadAt); err != nil {
			return nil, err
		}
		if s.box != nil {
			if token, err := s.box.Open(sealed, shareAAD(sh.ID)); err == nil {
				sh.Token = string(token)
			}
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// RevokeShare deletes a link, which stops working at once. It returns the path
// the link served.
func (s *Service) RevokeShare(ctx context.Context, id string) (string, error) {
	var path string
	err := s.st.DB().QueryRowContext(ctx, `DELETE FROM fm_shares WHERE id = ? RETURNING path`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return path, err
}

// OpenShare opens the file behind a public link. An unknown or expired token, a
// file that is gone, and a path that now leads somewhere else are all
// ErrNotFound: the caller is anonymous and learns nothing more.
func (s *Service) OpenShare(ctx context.Context, token string) (*os.File, os.FileInfo, Share, error) {
	var sh Share
	err := s.st.DB().QueryRowContext(ctx,
		`SELECT id, path, expires_at FROM fm_shares WHERE token_hash = ?`, hashShareToken(token)).
		Scan(&sh.ID, &sh.Path, &sh.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, Share{}, ErrNotFound
	}
	if err != nil {
		return nil, nil, Share{}, err
	}
	if sh.ExpiresAt != "" && sh.ExpiresAt <= s.now().UTC().Format(timeLayout) {
		return nil, nil, Share{}, ErrNotFound
	}
	f, info, real, err := s.openShareable(sh.Path)
	if err != nil {
		return nil, nil, Share{}, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if real != sh.Path {
		_ = f.Close()
		return nil, nil, Share{}, fmt.Errorf("%w: %s now leads to %s", ErrNotFound, sh.Path, real)
	}
	return f, info, sh, nil
}

// RecordShareDownload counts one download of a link.
func (s *Service) RecordShareDownload(ctx context.Context, id string) error {
	_, err := s.st.DB().ExecContext(ctx,
		`UPDATE fm_shares SET downloads = downloads + 1, last_download_at = ? WHERE id = ?`,
		s.now().UTC().Format(timeLayout), id)
	return err
}
