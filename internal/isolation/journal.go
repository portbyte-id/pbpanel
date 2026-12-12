package isolation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Entry is one inode's ownership and mode before an isolation change touched it.
// Mode is the full st_mode, so a symlink is recognised on restore and only its
// owner is put back.
type Entry struct {
	Path string `json:"p"`
	UID  int    `json:"u"`
	GID  int    `json:"g"`
	Mode uint32 `json:"m"`
}

// Journal is the record of every change a job made, one JSON line per inode. It is
// written before the change to that inode, so a crash between the two leaves the
// journal saying more than happened, which restore tolerates. Lines are written
// unbuffered: a process crash cannot lose them.
type Journal struct {
	f *os.File
}

// OpenJournal creates the journal file, replacing a leftover one. The directory is
// created with 0700: the file names every path of a site and its old owners.
func OpenJournal(path string) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("isolation: journal directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("isolation: create journal %s: %w", path, err)
	}
	return &Journal{f: f}, nil
}

// Record writes one entry. It must return before the inode is changed.
func (j *Journal) Record(e Entry) error {
	if j == nil {
		return nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := j.f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("isolation: write journal: %w", err)
	}
	return nil
}

// Close closes the file. It does not remove it: the caller decides, after a
// successful job or after a restore.
func (j *Journal) Close() error {
	if j == nil {
		return nil
	}
	return j.f.Close()
}

// ReadJournal reads every entry of a journal file, oldest first. A missing file is
// no entries: a job that failed before it wrote anything has nothing to restore.
func ReadJournal(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("isolation: open journal %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var out []Entry
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var e Entry
			if jerr := json.Unmarshal(line, &e); jerr != nil {
				// A torn last line is the job's crash, not corruption; the entries
				// before it are complete and that is all a restore needs.
				if errors.Is(err, io.EOF) {
					break
				}
				return nil, fmt.Errorf("isolation: journal %s: %w", path, jerr)
			}
			out = append(out, e)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Owners is what Restore needs from the filesystem. The real one is an os-backed
// implementation; tests substitute one.
type Owners interface {
	Lchown(path string, uid, gid int) error
	Chmod(path string, mode uint32) error
}

// OSOwners changes owners and modes on the real filesystem.
type OSOwners struct{}

// Lchown implements Owners; it never follows a symlink.
func (OSOwners) Lchown(path string, uid, gid int) error { return os.Lchown(path, uid, gid) }

// Chmod implements Owners.
func (OSOwners) Chmod(path string, mode uint32) error {
	return os.Chmod(path, fs.FileMode(mode&0o7777))
}

// Restore puts every journaled inode back: owner first, then mode, newest entry
// first, so a directory's children are fixed before the directory itself. A path
// that no longer exists is skipped: removing it was the job's own change. Every
// failure is collected, and the restore goes on past it.
func Restore(ctx context.Context, entries []Entry, o Owners) error {
	var errs []error
	for _, e := range slices.Backward(entries) {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := o.Lchown(e.Path, e.UID, e.GID); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("restore owner of %s: %w", e.Path, err))
			continue
		}
		// A symlink has no mode of its own to restore; its owner was the last thing to change.
		if e.Mode&sIFMT == sIFLNK {
			continue
		}
		if err := o.Chmod(e.Path, e.Mode); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("restore mode of %s: %w", e.Path, err))
		}
	}
	return errors.Join(errs...)
}
