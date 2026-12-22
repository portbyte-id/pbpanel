package security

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
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

const (
	perCheckCap = 200 // findings of one check in one site
	clamavCap   = 100 // files handed to ClamAV in one scan
)

// SiteRoot is one web root to check, with the account that should own it.
type SiteRoot struct {
	Domain string
	Root   string
	UID    int
	GID    int
}

// SiteBaseline describes what is stored about one site.
type SiteBaseline struct {
	Site        string     `json:"site"`
	Root        string     `json:"root"`
	BaselinedAt *time.Time `json:"baselined_at,omitempty"`
	Files       int        `json:"files"`
	Truncated   bool       `json:"truncated"`
}

// ErrNoScanner means there is no virus scanner to ask right now.
var ErrNoScanner = errors.New("security: ClamAV is not ready")

type integrityScanner struct {
	st    *store.Store
	sites func(ctx context.Context) ([]SiteRoot, error)
	set   Settings
	now   func() time.Time
	// virus returns the signature found in a file, "" for a clean one. It
	// returns ErrNoScanner when ClamAV is not ready.
	virus func(ctx context.Context, path string) (string, error)
}

func (x *integrityScanner) Family() Family { return FamilyIntegrity }

type fileEntry struct {
	size  int64
	mtime string
	sum   string // empty above the hash limit
}

type pathIssue struct {
	rel      string
	mode     fs.FileMode
	uid, gid int
}

type tree struct {
	files     map[string]fileEntry
	writable  []pathIssue
	owners    []pathIssue
	truncated bool
	unread    int
}

type walkLimits struct {
	exclude  []string
	maxFiles int
	maxHash  int64
}

func (x *integrityScanner) limits(ctx context.Context) (walkLimits, error) {
	ex, err := x.set.Str(ctx, settings.KeySecurityExclude)
	if err != nil {
		return walkLimits{}, err
	}
	maxFiles, err := x.set.Int(ctx, settings.KeySecurityMaxFiles)
	if err != nil {
		return walkLimits{}, err
	}
	maxHash, err := x.set.Int(ctx, settings.KeySecurityMaxHashBytes)
	if err != nil {
		return walkLimits{}, err
	}
	l := walkLimits{maxFiles: maxFiles, maxHash: int64(maxHash)}
	for _, e := range strings.Split(ex, ",") {
		if e = strings.Trim(strings.TrimSpace(e), "/"); e != "" {
			l.exclude = append(l.exclude, path.Clean(e))
		}
	}
	return l, nil
}

// excluded matches a prefix of the path inside the site; a bare folder name such
// as node_modules matches at any depth.
func excluded(rel string, list []string) bool {
	for _, e := range list {
		if rel == e || strings.HasPrefix(rel, e+"/") {
			return true
		}
		if !strings.Contains(e, "/") && slices.Contains(strings.Split(rel, "/"), e) {
			return true
		}
	}
	return false
}

// openSame opens rel only if it is still the regular file or directory info
// describes. O_NONBLOCK keeps a FIFO swapped in from hanging the scan.
func openSame(root *os.Root, rel string, info fs.FileInfo) (*os.File, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(info, now) || now.Mode().Type() != info.Mode().Type() {
		_ = f.Close()
		return nil, fmt.Errorf("security: %s changed while it was being read", rel)
	}
	return f, nil
}

func hashFile(root *os.Root, rel string, info fs.FileInfo, maxHash int64) (fileEntry, error) {
	e := fileEntry{size: info.Size(), mtime: stamp(info.ModTime())}
	if info.Size() > maxHash {
		return e, nil
	}
	f, err := openSame(root, rel, info)
	if err != nil {
		return e, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxHash+1)); err != nil {
		return e, err
	}
	e.sum = hex.EncodeToString(h.Sum(nil))
	return e, nil
}

// walk reads one web root. It never follows a symlink, and os.Root keeps every
// open inside the root even if a directory is swapped for one while it runs.
func walk(ctx context.Context, site SiteRoot, l walkLimits) (tree, error) {
	t := tree{files: map[string]fileEntry{}}
	root, err := os.OpenRoot(site.Root)
	if err != nil {
		return t, err
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if rel == "." {
				return err
			}
			t.unread++
			return nil
		}
		if rel != "." && excluded(rel, l.exclude) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := root.Lstat(rel)
		if err != nil {
			t.unread++
			return nil
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		if info.Mode().Perm()&0o002 != 0 {
			t.writable = append(t.writable, pathIssue{rel: rel, mode: info.Mode()})
		}
		if uid, gid, ok := ownerOf(info); ok && (uid != site.UID || gid != site.GID) {
			t.owners = append(t.owners, pathIssue{rel: rel, mode: info.Mode(), uid: uid, gid: gid})
		}
		if info.IsDir() {
			return nil
		}
		if len(t.files) >= l.maxFiles {
			t.truncated = true
			return fs.SkipAll
		}
		e, err := hashFile(root, rel, info, l.maxHash)
		if err != nil {
			t.unread++
			return nil
		}
		t.files[rel] = e
		return nil
	})
	return t, err
}

var codeExt = map[string]bool{
	".php": true, ".phtml": true, ".phar": true, ".inc": true,
	".php3": true, ".php4": true, ".php5": true, ".php6": true, ".php7": true, ".php8": true,
}

func isCode(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	return codeExt[path.Ext(base)] || base == ".htaccess" || base == ".user.ini"
}

// inUploads reports a script under a folder visitors upload into.
func inUploads(rel string) bool {
	if !codeExt[strings.ToLower(path.Ext(rel))] {
		return false
	}
	parts := strings.Split(strings.ToLower(rel), "/")
	return slices.ContainsFunc(parts[:len(parts)-1], func(p string) bool {
		return p == "uploads" || p == "upload" || p == "files"
	})
}

func (x *integrityScanner) baseline(ctx context.Context, site string) (map[string]fileEntry, bool, error) {
	var root string
	err := x.st.DB().QueryRowContext(ctx, `SELECT root FROM security_integrity_sites WHERE site = ?`, site).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := x.st.DB().QueryContext(ctx, `SELECT path, size, mtime, sha256 FROM security_integrity_files WHERE site = ?`, site)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]fileEntry{}
	for rows.Next() {
		var p string
		var e fileEntry
		if err := rows.Scan(&p, &e.size, &e.mtime, &e.sum); err != nil {
			return nil, false, err
		}
		out[p] = e
	}
	return out, true, rows.Err()
}

// differs compares content when both sides have it, else size and time.
func differs(old, now fileEntry) bool {
	if old.sum != "" && now.sum != "" {
		return old.sum != now.sum
	}
	return old.size != now.size || old.mtime != now.mtime
}

func (x *integrityScanner) Scan(ctx context.Context) (Result, error) {
	sites, err := x.sites(ctx)
	if err != nil {
		return Result{}, err
	}
	l, err := x.limits(ctx)
	if err != nil {
		return Result{}, err
	}
	useAV, err := x.set.Bool(ctx, settings.KeySecurityClamAV)
	if err != nil {
		return Result{}, err
	}
	if err := x.prune(ctx, sites); err != nil {
		return Result{}, err
	}

	var res Result
	kept := map[string]bool{} // sites whose old file findings stay
	keepMalware := false
	viruses, noScanner := 0, x.virus == nil
	for _, s := range sites {
		t, err := walk(ctx, s, l)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if err != nil {
			kept[s.Domain] = true
			res.Findings = append(res.Findings, Finding{Check: "integrity.unreadable", Target: s.Domain, Severity: Low,
				Title: "The files of " + s.Domain + " could not be checked", Evidence: []string{err.Error()}})
			continue
		}
		base, has, err := x.baseline(ctx, s.Domain)
		if err != nil {
			return Result{}, err
		}
		flagged := siteFindings(&res, s, t, base, has)
		if t.truncated {
			kept[s.Domain] = true
		}
		if t.unread > 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: %d file(s) could not be read", s.Domain, t.unread))
		}
		res.Notes = append(res.Notes, fmt.Sprintf("%s: %d file(s) checked", s.Domain, len(t.files)))

		if !useAV {
			continue
		}
		for _, rel := range flagged {
			if noScanner || viruses >= clamavCap {
				keepMalware = true
				break
			}
			viruses++
			sig, err := x.virus(ctx, path.Join(s.Root, rel))
			if err != nil {
				keepMalware = true
				if errors.Is(err, ErrNoScanner) {
					noScanner = true
					res.Notes = append(res.Notes, "virus check skipped: ClamAV is not ready")
					break
				}
				res.Notes = append(res.Notes, "virus check: "+err.Error())
				continue
			}
			if sig != "" {
				res.Findings = append(res.Findings, Finding{Check: "integrity.malware", Target: s.Domain + ":" + rel, Severity: Critical,
					Title: "Malware in " + s.Domain + "/" + rel, Evidence: []string{sig, path.Join(s.Root, rel)}})
			}
		}
	}
	res.Keep = func(f Finding) bool {
		site, _, isFile := strings.Cut(f.Target, ":")
		return (isFile && kept[site]) || (keepMalware && f.Check == "integrity.malware")
	}
	return res, nil
}

// siteFindings adds one site's findings and returns the files worth a virus check.
func siteFindings(res *Result, s SiteRoot, t tree, base map[string]fileEntry, has bool) []string {
	if !has {
		res.Findings = append(res.Findings, Finding{Check: "integrity.no_baseline", Target: s.Domain, Severity: Info,
			Title: s.Domain + " has no file baseline", Evidence: []string{"changes to its code cannot be noticed until one is recorded"}})
	}
	if t.truncated {
		res.Findings = append(res.Findings, Finding{Check: "integrity.truncated", Target: s.Domain, Severity: Low,
			Title:    s.Domain + " has more files than the check reads",
			Evidence: []string{fmt.Sprintf("%d files were checked; raise security.integrity.max_files or exclude folders", len(t.files))}})
	}

	var changed, added, uploads []string
	other := 0
	for rel, e := range t.files {
		if inUploads(rel) {
			uploads = append(uploads, rel)
		}
		if !has {
			continue
		}
		old, known := base[rel]
		switch {
		case known && !differs(old, e):
		case !isCode(rel):
			other++
		case known:
			changed = append(changed, rel)
		default:
			added = append(added, rel)
		}
	}
	if other > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%s: %d other file(s) differ from the baseline", s.Domain, other))
	}

	emit := func(check string, sev Severity, title string, rels []string, evidence func(string) []string) {
		slices.Sort(rels)
		for i, rel := range rels {
			if i == perCheckCap {
				last := &res.Findings[len(res.Findings)-1]
				last.Evidence = append(last.Evidence, fmt.Sprintf("and %d more", len(rels)-perCheckCap))
				return
			}
			res.Findings = append(res.Findings, Finding{Check: check, Target: s.Domain + ":" + rel, Severity: sev,
				Title: title + ": " + s.Domain + "/" + rel, Evidence: evidence(rel)})
		}
	}
	about := func(rel string) []string {
		e := t.files[rel]
		return []string{path.Join(s.Root, rel), fmt.Sprintf("%d bytes, last written %s", e.size, e.mtime)}
	}
	emit("integrity.php_changed", High, "Code changed", changed, about)
	emit("integrity.php_new", High, "New code file", added, about)
	emit("integrity.php_in_uploads", High, "Script in an upload folder", uploads, about)

	byRel := func(list []pathIssue) ([]string, map[string]pathIssue) {
		m := map[string]pathIssue{}
		rels := make([]string, len(list))
		for i, p := range list {
			rels[i], m[p.rel] = p.rel, p
		}
		return rels, m
	}
	writable, modes := byRel(t.writable)
	emit("integrity.world_writable", Medium, "Writable by every account", writable, func(rel string) []string {
		return []string{path.Join(s.Root, rel), "mode " + modes[rel].mode.Perm().String()}
	})
	owned, owners := byRel(t.owners)
	emit("integrity.wrong_owner", Low, "Owned by the wrong account", owned, func(rel string) []string {
		p := owners[rel]
		return []string{path.Join(s.Root, rel), fmt.Sprintf("owned by %d:%d, expected %d:%d", p.uid, p.gid, s.UID, s.GID)}
	})

	flagged := slices.Concat(changed, added, uploads)
	slices.Sort(flagged)
	return slices.Compact(flagged)
}

// prune forgets the baselines of sites that are gone or moved.
func (x *integrityScanner) prune(ctx context.Context, sites []SiteRoot) error {
	live := map[string]string{}
	for _, s := range sites {
		live[s.Domain] = s.Root
	}
	stored, err := x.stored(ctx)
	if err != nil {
		return err
	}
	for name, b := range stored {
		if live[name] == b.Root {
			continue
		}
		if err := x.st.WithTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM security_integrity_files WHERE site = ?`, name); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM security_integrity_sites WHERE site = ?`, name)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (x *integrityScanner) stored(ctx context.Context) (map[string]SiteBaseline, error) {
	rows, err := x.st.DB().QueryContext(ctx, `SELECT site, root, baselined_at, files, truncated FROM security_integrity_sites`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]SiteBaseline{}
	for rows.Next() {
		var b SiteBaseline
		var at string
		if err := rows.Scan(&b.Site, &b.Root, &at, &b.Files, &b.Truncated); err != nil {
			return nil, err
		}
		b.BaselinedAt = stampPtr(at)
		out[b.Site] = b
	}
	return out, rows.Err()
}

// Sites lists every site with a web root and its baseline, if it has one.
func (x *integrityScanner) Sites(ctx context.Context) ([]SiteBaseline, error) {
	sites, err := x.sites(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := x.stored(ctx)
	if err != nil {
		return nil, err
	}
	out := []SiteBaseline{}
	for _, s := range sites {
		b, ok := stored[s.Domain]
		if !ok || b.Root != s.Root {
			b = SiteBaseline{Site: s.Domain, Root: s.Root}
		}
		out = append(out, b)
	}
	return out, nil
}

func (x *integrityScanner) site(ctx context.Context, domain string) (SiteRoot, error) {
	sites, err := x.sites(ctx)
	if err != nil {
		return SiteRoot{}, err
	}
	for _, s := range sites {
		if s.Domain == domain {
			return s, nil
		}
	}
	return SiteRoot{}, fmt.Errorf("%w: %s has no web root", ErrNotFound, domain)
}

// Baseline records the current tree of a site as the good one.
func (x *integrityScanner) Baseline(ctx context.Context, domain string, progress func(string)) error {
	s, err := x.site(ctx, domain)
	if err != nil {
		return err
	}
	l, err := x.limits(ctx)
	if err != nil {
		return err
	}
	progress("Reading " + s.Root)
	t, err := walk(ctx, s, l)
	if err != nil {
		return err
	}
	err = x.st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM security_integrity_files WHERE site = ?`, domain); err != nil {
			return err
		}
		ins, err := tx.PrepareContext(ctx, `INSERT INTO security_integrity_files (site, path, size, mtime, sha256) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer func() { _ = ins.Close() }()
		for rel, e := range t.files {
			if _, err := ins.ExecContext(ctx, domain, rel, e.size, e.mtime, e.sum); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO security_integrity_sites (site, root, baselined_at, files, truncated)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (site) DO UPDATE SET root = excluded.root,
			baselined_at = excluded.baselined_at, files = excluded.files, truncated = excluded.truncated`,
			domain, s.Root, stamp(x.now()), len(t.files), t.truncated)
		return err
	})
	if err != nil {
		return err
	}
	progress(fmt.Sprintf("Recorded %d file(s)", len(t.files)))
	return nil
}

// FixFile carries out the fix of one file finding, on the file as it is now.
func (x *integrityScanner) FixFile(ctx context.Context, fix Fix, target string) error {
	domain, rel, ok := strings.Cut(target, ":")
	if !ok || !fs.ValidPath(rel) {
		return fmt.Errorf("%w: not a file finding", ErrInvalid)
	}
	s, err := x.site(ctx, domain)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return fmt.Errorf("%w: %s is no longer a file or folder", ErrInvalid, rel)
	}
	if fix == FixAcceptFile {
		l, err := x.limits(ctx)
		if err != nil {
			return err
		}
		e, err := hashFile(root, rel, info, l.maxHash)
		if err != nil {
			return err
		}
		_, err = x.st.DB().ExecContext(ctx, `INSERT INTO security_integrity_files (site, path, size, mtime, sha256)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (site, path) DO UPDATE SET
			size = excluded.size, mtime = excluded.mtime, sha256 = excluded.sha256`, domain, rel, e.size, e.mtime, e.sum)
		return err
	}
	// The change is made through the open file, so a swapped symlink cannot
	// redirect it.
	f, err := openSame(root, rel, info)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	switch fix {
	case FixChmod:
		keep := info.Mode() & (fs.ModePerm | fs.ModeSetgid | fs.ModeSticky)
		return f.Chmod(keep &^ 0o002)
	case FixChown:
		return f.Chown(s.UID, s.GID)
	}
	return ErrNoFix
}
