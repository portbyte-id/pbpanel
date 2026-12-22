package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"filippo.io/age"
)

const (
	// scryptLogN is the passphrase work factor: 128 MiB and about 0.4 s per try.
	scryptLogN = 17

	// MinPassphrase is the shortest passphrase accepted, in characters.
	MinPassphrase = 12

	keyringDir = "keyring"
)

var (
	// ErrNoKey means no passphrase has been set, so nothing can be encrypted.
	ErrNoKey = errors.New("backup: set a backup passphrase first")
	// ErrPassphrase is a passphrase that does not open the keyring.
	ErrPassphrase = errors.New("backup: that passphrase does not open the key")
)

// Key is one backup identity, without its secret.
type Key struct {
	ID        string    `json:"id"`
	Recipient string    `json:"recipient"`
	CreatedAt time.Time `json:"created_at"`
}

func keyID(recipient string) string {
	sum := sha256.Sum256([]byte(recipient))
	return hex.EncodeToString(sum[:4])
}

func identityAAD(id string) string { return "backup_keys.identity:" + id }

func wrapIdentity(identity, passphrase string, logN int) ([]byte, error) {
	rcpt, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, fmt.Errorf("backup: keyring: %w", err)
	}
	rcpt.SetWorkFactor(logN)
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rcpt)
	if err != nil {
		return nil, fmt.Errorf("backup: keyring: %w", err)
	}
	if _, err := io.WriteString(w, identity); err != nil {
		return nil, fmt.Errorf("backup: keyring: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("backup: keyring: %w", err)
	}
	return buf.Bytes(), nil
}

func unwrapIdentity(data []byte, passphrase string) (*age.X25519Identity, error) {
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, ErrPassphrase
	}
	r, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, ErrPassphrase
	}
	secret, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil {
		return nil, ErrPassphrase
	}
	return age.ParseX25519Identity(strings.TrimSpace(string(secret)))
}

// CurrentKey is the identity new archives are encrypted to, or ErrNoKey.
func (s *Service) CurrentKey(ctx context.Context) (Key, error) {
	var k Key
	var created string
	err := s.store.DB().QueryRowContext(ctx,
		`SELECT id, recipient, created_at FROM backup_keys WHERE current = 1`).Scan(&k.ID, &k.Recipient, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Key{}, ErrNoKey
	}
	if err != nil {
		return Key{}, fmt.Errorf("backup: read key: %w", err)
	}
	k.CreatedAt, _ = time.Parse(time.RFC3339, created)
	return k, nil
}

// SetPassphrase makes a new identity, protected by passphrase, and makes it
// current. Older identities are kept, so older archives still open.
func (s *Service) SetPassphrase(ctx context.Context, passphrase string) (Key, error) {
	if utf8.RuneCountInString(passphrase) < MinPassphrase {
		return Key{}, fmt.Errorf("%w: the passphrase needs at least %d characters", ErrInvalid, MinPassphrase)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return Key{}, fmt.Errorf("backup: new key: %w", err)
	}
	recipient := identity.Recipient().String()
	id := keyID(recipient)
	sealed, err := s.box.Seal([]byte(identity.String()), identityAAD(id))
	if err != nil {
		return Key{}, fmt.Errorf("backup: seal key: %w", err)
	}
	s.kdf.Lock()
	ring, err := wrapIdentity(identity.String(), passphrase, s.logN)
	s.kdf.Unlock()
	if err != nil {
		return Key{}, err
	}
	// The keyring file goes down first: a key that cannot be written beside the
	// archives would make archives a fresh host cannot open.
	dir, err := s.ensureDir(ctx)
	if err != nil {
		return Key{}, err
	}
	if err := writeKeyring(dir, id, ring); err != nil {
		return Key{}, err
	}
	now := s.now().UTC().Truncate(time.Second)
	err = s.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE backup_keys SET current = 0`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO backup_keys (id, recipient, identity_sealed, keyring, current, created_at)
			VALUES (?, ?, ?, ?, 1, ?)`, id, recipient, sealed, ring, now.Format(time.RFC3339))
		return err
	})
	if err != nil {
		return Key{}, fmt.Errorf("backup: store key: %w", err)
	}
	return Key{ID: id, Recipient: recipient, CreatedAt: now}, nil
}

// CheckPassphrase lets the operator confirm they still know the passphrase.
func (s *Service) CheckPassphrase(ctx context.Context, passphrase string) error {
	var ring []byte
	err := s.store.DB().QueryRowContext(ctx, `SELECT keyring FROM backup_keys WHERE current = 1`).Scan(&ring)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoKey
	}
	if err != nil {
		return fmt.Errorf("backup: read key: %w", err)
	}
	s.kdf.Lock()
	defer s.kdf.Unlock()
	_, err = unwrapIdentity(ring, passphrase)
	return err
}

// identity opens the sealed secret of one key.
func (s *Service) identity(ctx context.Context, id string) (*age.X25519Identity, error) {
	var sealed string
	err := s.store.DB().QueryRowContext(ctx, `SELECT identity_sealed FROM backup_keys WHERE id = ?`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("backup: this panel does not hold key %s; restore it with its passphrase", id)
	}
	if err != nil {
		return nil, fmt.Errorf("backup: read key: %w", err)
	}
	plain, err := s.box.Open(sealed, identityAAD(id))
	if err != nil {
		return nil, fmt.Errorf("backup: open key %s: %w", id, err)
	}
	return age.ParseX25519Identity(string(plain))
}

func keyringPath(dir, id string) string { return filepath.Join(dir, keyringDir, id+".age") }

func writeKeyring(dir, id string, ring []byte) error {
	if err := os.MkdirAll(filepath.Join(dir, keyringDir), 0o700); err != nil {
		return fmt.Errorf("backup: keyring directory: %w", err)
	}
	p := keyringPath(dir, id)
	tmp := p + ".partial"
	if err := os.WriteFile(tmp, ring, 0o600); err != nil {
		return fmt.Errorf("backup: write keyring: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: write keyring: %w", err)
	}
	return nil
}

// syncKeyrings writes any keyring file the directory is missing, so moving the
// directory or deleting a file cannot leave archives that only this host opens.
func (s *Service) syncKeyrings(ctx context.Context, dir string) error {
	rows, err := s.store.DB().QueryContext(ctx, `SELECT id, keyring FROM backup_keys`)
	if err != nil {
		return fmt.Errorf("backup: read keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var ring []byte
		if err := rows.Scan(&id, &ring); err != nil {
			return fmt.Errorf("backup: read keys: %w", err)
		}
		if _, err := os.Stat(keyringPath(dir, id)); err == nil {
			continue
		}
		if err := writeKeyring(dir, id, ring); err != nil {
			return err
		}
	}
	return rows.Err()
}
