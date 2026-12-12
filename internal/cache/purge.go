package cache

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Purger removes cached responses from the zone directories. nginx has no purge
// module, so the panel does it from outside: nginx keeps serving and treats a
// vanished file as a miss.
//
// The on-disk layout is nginx's for "levels=1:2": a response lives at
// <dir>/<last hex digit of md5>/<two hex digits before those>/<md5>, and the
// file starts with a header that contains a line "KEY: <key>". The key is
// scheme + method + host + URI, as the site's cache key builds it.
type Purger struct {
	// Root is the cache root (the nginx CacheDir); a site's zones sit under it.
	Root string
	// Chown, when set, is called with each zone directory the purge recreates,
	// so the caller can give it to the nginx worker user.
	Chown func(dir string) error
}

// cachedMethods are the methods nginx stores, and so the ones a purge covers.
var cachedMethods = []string{"GET", "HEAD"}

// cachedSchemes are the schemes a purge covers: a page is stored under the
// scheme it was fetched with.
var cachedSchemes = []string{"http", "https"}

// SiteDir is the directory that holds all of a site's zones.
func (p Purger) SiteDir(domain string) string {
	return filepath.Join(p.Root, "sites", domain)
}

// zoneDirs returns the existing zone directories of a site.
func (p Purger) zoneDirs(domain string) []string {
	fcgi, proxy := Dirs(p.Root, domain)
	var out []string
	for _, d := range []string{fcgi, proxy} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// PurgeSite removes every cached response of the site at once. Each existing
// zone directory is renamed aside and replaced by an empty one, so nginx sees an
// empty zone straight away and the slow delete runs on a directory nobody reads.
// Chown, when set, gives each new empty directory to the nginx worker user.
func (p Purger) PurgeSite(domain string) error {
	for _, dir := range p.zoneDirs(domain) {
		aside := dir + ".purge"
		if err := os.RemoveAll(aside); err != nil {
			return fmt.Errorf("cache: clear %s: %w", aside, err)
		}
		if err := os.Rename(dir, aside); err != nil {
			return fmt.Errorf("cache: move %s aside: %w", dir, err)
		}
		if err := os.Mkdir(dir, 0o750); err != nil {
			return fmt.Errorf("cache: recreate %s: %w", dir, err)
		}
		if p.Chown != nil {
			if err := p.Chown(dir); err != nil {
				return fmt.Errorf("cache: give %s to the worker user: %w", dir, err)
			}
		}
		if err := os.RemoveAll(aside); err != nil {
			return fmt.Errorf("cache: remove %s: %w", aside, err)
		}
	}
	return nil
}

// PurgeURL removes the cached copies of one URI for each host (the domain and
// its aliases). The key is computed for both schemes and both methods, so every
// stored variant of the page goes.
func (p Purger) PurgeURL(domain string, hosts []string, uri string) (int, error) {
	if !strings.HasPrefix(uri, "/") {
		return 0, fmt.Errorf("cache: purge URI %q must start with /", uri)
	}
	removed := 0
	for _, dir := range p.zoneDirs(domain) {
		for _, host := range hosts {
			for _, scheme := range cachedSchemes {
				for _, method := range cachedMethods {
					key := scheme + method + host + uri
					f := entryPath(dir, key)
					err := os.Remove(f)
					switch {
					case err == nil:
						removed++
					case !os.IsNotExist(err):
						return removed, fmt.Errorf("cache: remove %s: %w", f, err)
					}
				}
			}
		}
	}
	return removed, nil
}

// PurgePrefix removes every cached response of the hosts whose URI starts with
// prefix. It walks the zone, so it is slow on a large zone; progress is called
// with the number of files read so far, every 1000 files, so a job can show it.
func (p Purger) PurgePrefix(domain string, hosts []string, prefix string, progress func(read int)) (int, error) {
	if !strings.HasPrefix(prefix, "/") {
		return 0, fmt.Errorf("cache: purge prefix %q must start with /", prefix)
	}
	want := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		want[h] = true
	}
	removed, read := 0, 0
	for _, dir := range p.zoneDirs(domain) {
		err := filepath.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					// nginx removes entries while the walk runs; a vanished file is a miss.
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			read++
			if progress != nil && read%1000 == 0 {
				progress(read)
			}
			key, ok := readKey(f)
			if !ok || !matchesKey(key, want, prefix) {
				return nil
			}
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("cache: remove %s: %w", f, err)
			}
			removed++
			return nil
		})
		if err != nil {
			return removed, err
		}
	}
	if progress != nil {
		progress(read)
	}
	return removed, nil
}

// entryPath is where nginx stores the response for a key under levels=1:2.
func entryPath(dir, key string) string {
	sum := md5.Sum([]byte(key))
	m := hex.EncodeToString(sum[:])
	return filepath.Join(dir, m[31:32], m[29:31], m)
}

// readKey reads the "KEY:" line from the first kilobyte of a cache file.
func readKey(file string) (string, bool) {
	f, err := os.Open(file)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 1024)
	n, _ := f.Read(buf)
	i := bytes.Index(buf[:n], []byte("\nKEY: "))
	if i < 0 {
		return "", false
	}
	rest := buf[i+len("\nKEY: ") : n]
	if j := bytes.IndexByte(rest, '\n'); j >= 0 {
		rest = rest[:j]
	}
	return string(rest), true
}

// matchesKey reports whether a stored key is a cached GET or HEAD of one of the
// hosts with a URI under prefix.
func matchesKey(key string, hosts map[string]bool, prefix string) bool {
	// https first: "http" is a prefix of "https".
	rest, ok := strings.CutPrefix(key, "https")
	if !ok {
		rest, ok = strings.CutPrefix(key, "http")
	}
	if !ok {
		return false
	}
	method := ""
	for _, m := range cachedMethods {
		if after, found := strings.CutPrefix(rest, m); found {
			method, rest = m, after
			break
		}
	}
	if method == "" {
		return false
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return false
	}
	host, uri := rest[:slash], rest[slash:]
	return hosts[host] && strings.HasPrefix(uri, prefix)
}

// SiteBytes is the size on disk of a site's zones. It walks the files, so it is
// slow on a large zone; the caller decides how often to ask.
func (p Purger) SiteBytes(domain string) (int64, error) {
	var total int64
	for _, dir := range p.zoneDirs(domain) {
		err := filepath.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			total += info.Size()
			return nil
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
