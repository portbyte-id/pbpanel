// Package backup takes, checks and restores encrypted copies of the panel's own
// configuration: the database, secret.key, the nginx files the database does not
// regenerate and the certificates. Site data is out of scope
// (docs/design/backups-plan.md).
package backup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"
)

// An archive is age(zstd(tar)). The manifest is the last tar member, because it
// records each file's hash as that file was actually read into the archive: the
// writer never has to stage a plaintext copy of secret.key to hash it first.

const (
	manifestName = "manifest.json"
	manifestKind = "panel"

	// maxManifest bounds the only member that is read into memory.
	maxManifest = 32 << 20

	memberDB        = "db/panel.db"
	memberSecretKey = "secret.key"
	memberNginxConf = "nginx/nginx.conf"
	memberNginxMain = "nginx/panel-main.conf"
	memberNginxHTTP = "nginx/panel-http.conf"
	memberSites     = "nginx/sites"
	memberIncludes  = "nginx/includes"
	memberSSL       = "ssl"
)

// ErrBadArchive is an archive that does not decrypt, is cut short, or holds
// something a backup never writes.
var ErrBadArchive = errors.New("backup: the archive is damaged or was not written by this panel")

// Manifest describes an archive's content.
type Manifest struct {
	Kind         string    `json:"kind"`
	Created      time.Time `json:"created"`
	PanelVersion string    `json:"panel_version"`
	Schema       int       `json:"schema"`
	Host         string    `json:"host"`
	Entries      []Entry   `json:"entries"`
}

// Entry is one file or directory of the archive.
type Entry struct {
	Path   string `json:"path"`
	Dir    bool   `json:"dir,omitempty"`
	Mode   uint32 `json:"mode"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	// Changed marks a file that was written while it was being read.
	Changed bool `json:"changed,omitempty"`
}

type archiveWriter struct {
	enc     io.WriteCloser
	zw      *zstd.Encoder
	tw      *tar.Writer
	entries []Entry
}

func newArchiveWriter(dst io.Writer, level int, to age.Recipient) (*archiveWriter, error) {
	enc, err := age.Encrypt(dst, to)
	if err != nil {
		return nil, fmt.Errorf("backup: encrypt: %w", err)
	}
	zw, err := zstd.NewWriter(enc, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(level)))
	if err != nil {
		return nil, fmt.Errorf("backup: compress: %w", err)
	}
	return &archiveWriter{enc: enc, zw: zw, tw: tar.NewWriter(zw)}, nil
}

func (w *archiveWriter) addDir(e Entry) error {
	e.Dir, e.Size = true, 0
	err := w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: e.Path + "/", Mode: int64(e.Mode), Uid: e.UID, Gid: e.GID})
	if err != nil {
		return fmt.Errorf("backup: write %s: %w", e.Path, err)
	}
	w.entries = append(w.entries, e)
	return nil
}

// addFile copies exactly e.Size bytes from r. A file that turned out shorter or
// longer than that was changing: it is padded or cut, and marked.
func (w *archiveWriter) addFile(e Entry, r io.Reader) (Entry, error) {
	err := w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.Path, Mode: int64(e.Mode), Uid: e.UID, Gid: e.GID, Size: e.Size})
	if err != nil {
		return e, fmt.Errorf("backup: write %s: %w", e.Path, err)
	}
	h := sha256.New()
	out := io.MultiWriter(w.tw, h)
	n, err := io.CopyN(out, r, e.Size)
	switch {
	case errors.Is(err, io.EOF):
		e.Changed = true
		if _, err := io.CopyN(out, zeros{}, e.Size-n); err != nil {
			return e, fmt.Errorf("backup: write %s: %w", e.Path, err)
		}
	case err != nil:
		return e, fmt.Errorf("backup: read %s: %w", e.Path, err)
	default:
		if extra, _ := r.Read(make([]byte, 1)); extra > 0 {
			e.Changed = true
		}
	}
	e.SHA256 = hex.EncodeToString(h.Sum(nil))
	w.entries = append(w.entries, e)
	return e, nil
}

// finish writes the manifest and closes every layer.
func (w *archiveWriter) finish(m Manifest) error {
	m.Kind, m.Entries = manifestKind, w.entries
	body, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("backup: manifest: %w", err)
	}
	if err := w.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: manifestName, Mode: 0o600, Size: int64(len(body))}); err != nil {
		return fmt.Errorf("backup: manifest: %w", err)
	}
	if _, err := w.tw.Write(body); err != nil {
		return fmt.Errorf("backup: manifest: %w", err)
	}
	for _, c := range []io.Closer{w.tw, w.zw, w.enc} {
		if err := c.Close(); err != nil {
			return fmt.Errorf("backup: finish archive: %w", err)
		}
	}
	return nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// visitFunc is given each member in turn. A file's body must be read by the
// visitor or left alone; either way the whole of it is hashed.
type visitFunc func(name string, dir bool, body io.Reader) error

// readArchive decrypts r, hands every member to visit and then checks that the
// manifest lists exactly those members with those hashes. It reads to the very
// end, so a cut or altered archive fails. visit may be nil.
func readArchive(r io.Reader, id age.Identity, visit visitFunc) (Manifest, error) {
	var none Manifest
	dec, err := age.Decrypt(r, id)
	if err != nil {
		return none, fmt.Errorf("%w: %v", ErrBadArchive, err)
	}
	zr, err := zstd.NewReader(dec, zstd.WithDecoderMaxWindow(64<<20))
	if err != nil {
		return none, fmt.Errorf("%w: %v", ErrBadArchive, err)
	}
	defer zr.Close()

	tr := tar.NewReader(zr)
	seen := map[string]Entry{}
	var manifest []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return none, fmt.Errorf("%w: %v", ErrBadArchive, err)
		}
		if manifest != nil {
			return none, fmt.Errorf("%w: content after the manifest", ErrBadArchive)
		}
		if hdr.Name == manifestName && hdr.Typeflag == tar.TypeReg {
			manifest, err = io.ReadAll(io.LimitReader(tr, maxManifest+1))
			if err != nil || len(manifest) > maxManifest {
				return none, fmt.Errorf("%w: unreadable manifest", ErrBadArchive)
			}
			continue
		}
		dir := hdr.Typeflag == tar.TypeDir
		if !dir && hdr.Typeflag != tar.TypeReg {
			return none, fmt.Errorf("%w: %q is not a file or a directory", ErrBadArchive, hdr.Name)
		}
		name := hdr.Name
		if dir {
			name = strings.TrimSuffix(name, "/")
		}
		if err := checkMember(name, dir); err != nil {
			return none, err
		}
		if _, dup := seen[name]; dup {
			return none, fmt.Errorf("%w: %q appears twice", ErrBadArchive, name)
		}
		var h hash.Hash
		var body io.Reader = bytes.NewReader(nil)
		if !dir {
			h = sha256.New()
			body = io.TeeReader(tr, h)
		}
		if visit != nil {
			if err := visit(name, dir, body); err != nil {
				return none, err
			}
		}
		e := Entry{Path: name, Dir: dir}
		if !dir {
			if _, err := io.Copy(io.Discard, body); err != nil {
				return none, fmt.Errorf("%w: %v", ErrBadArchive, err)
			}
			e.SHA256 = hex.EncodeToString(h.Sum(nil))
		}
		seen[name] = e
	}
	// The tar reader stops at its end marker; the last age chunk is only
	// authenticated once the stream is drained.
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return none, fmt.Errorf("%w: %v", ErrBadArchive, err)
	}
	if manifest == nil {
		return none, fmt.Errorf("%w: no manifest", ErrBadArchive)
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil || m.Kind != manifestKind {
		return none, fmt.Errorf("%w: unreadable manifest", ErrBadArchive)
	}
	if len(m.Entries) != len(seen) {
		return none, fmt.Errorf("%w: the manifest lists %d entries, the archive holds %d", ErrBadArchive, len(m.Entries), len(seen))
	}
	for _, e := range m.Entries {
		got, ok := seen[e.Path]
		if !ok || got.Dir != e.Dir || got.SHA256 != e.SHA256 {
			return none, fmt.Errorf("%w: %q does not match the manifest", ErrBadArchive, e.Path)
		}
		delete(seen, e.Path)
	}
	return m, nil
}

// checkMember accepts only the names a backup writes, so a restore can never be
// made to write anywhere else.
func checkMember(name string, dir bool) error {
	bad := fmt.Errorf("%w: unexpected member %q", ErrBadArchive, name)
	if name == "" || name != path.Clean(name) || path.IsAbs(name) || strings.ContainsAny(name, "\\\x00:") {
		return bad
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || part == "." {
			return bad
		}
	}
	switch name {
	case memberDB, memberSecretKey, memberNginxConf, memberNginxMain, memberNginxHTTP:
		if dir {
			return bad
		}
		return nil
	case memberSites, memberIncludes, memberSSL:
		if !dir {
			return bad
		}
		return nil
	}
	for _, root := range []string{memberSites, memberIncludes, memberSSL} {
		if strings.HasPrefix(name, root+"/") {
			return nil
		}
	}
	return bad
}
