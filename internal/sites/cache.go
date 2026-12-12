package sites

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/portbyte-id/server-panel/internal/cache"
	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

// SiteCacheResult is what SetCache did.
type SiteCacheResult struct {
	Cache cache.Config    `json:"cache"`
	Apply confedit.Result `json:"-"`
}

// Cache returns a site's page-cache settings with the defaults filled in. A
// site that never had a setting is off.
func (m *Manager) Cache(ctx context.Context, domain string) (cache.Config, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return cache.Config{}, err
	}
	stored, err := loadCache(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return cache.Config{}, err
	}
	return stored.Resolve()
}

// SetCache replaces a site's page-cache settings. The settings are validated
// before anything is written. The zone directories exist before nginx reloads
// (nginx would create them as root, which the worker user cannot write), the
// site file's pb:cache block and the site's http file are written through
// confedit (`nginx -t`, then reload), and the stored settings are replaced. A
// rejected apply puts the stored settings back.
func (m *Manager) SetCache(ctx context.Context, domain string, in cache.Config) (SiteCacheResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return SiteCacheResult{}, err
	}
	cfg, err := in.Resolve()
	if err != nil {
		return SiteCacheResult{}, invalid("cache", "%s", err.Error())
	}
	prev, err := loadCache(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return SiteCacheResult{}, err
	}
	rendered, err := m.renderCacheFor(s, cfg)
	if err != nil {
		return SiteCacheResult{}, err
	}
	files, err := m.cacheFiles(ctx, s, rendered)
	if err != nil {
		return SiteCacheResult{}, err
	}
	if cfg.Preset != cache.PresetOff {
		if err := m.makeZones(s); err != nil {
			return SiteCacheResult{}, err
		}
	}
	if err := m.st.WithTx(ctx, func(tx *sql.Tx) error {
		return storeCache(ctx, tx, s.Domain, cfg)
	}); err != nil {
		return SiteCacheResult{}, fmt.Errorf("sites: store the cache settings of %s: %w", s.Domain, err)
	}
	restore := func(err error) error {
		rbErr := m.st.WithTx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			return storeCache(context.WithoutCancel(ctx), tx, s.Domain, prev)
		})
		if rbErr != nil {
			return errors.Join(err, fmt.Errorf("sites: restoring the cache settings of %s in the database: %w", s.Domain, rbErr))
		}
		return err
	}
	res, err := m.ap.Apply(ctx, confedit.Change{Files: files, Services: []confedit.Service{m.svc}, Reason: "cache " + s.Domain})
	if err != nil {
		return SiteCacheResult{}, restore(err)
	}
	if cfg.Preset == cache.PresetOff {
		// Nothing references the zones now. A leftover directory is harmless,
		// so a failure to remove it does not undo a change nginx has accepted.
		_ = m.fs.RemoveAll(m.purger().SiteDir(s.Domain))
	}
	return SiteCacheResult{Cache: cfg, Apply: res}, nil
}

// purger is the cache package's purge over this manager's cache root. Its
// chown gives recreated zone directories to the worker user through the FS seam.
func (m *Manager) purger() cache.Purger {
	return cache.Purger{Root: m.p.CacheDir(), Chown: func(dir string) error {
		return m.fs.Chown(dir, nginx.WWWUID, nginx.WWWGID)
	}}
}

// renderCache renders a site's stored cache settings.
func (m *Manager) renderCache(ctx context.Context, s Site) (cache.Rendered, error) {
	cfg, err := loadCache(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return cache.Rendered{}, err
	}
	return m.renderCacheFor(s, cfg)
}

// renderCacheFor renders a site's cache with the given settings. A PHP site has
// the FastCGI zone; a site with a proxy route has the proxy zone.
func (m *Manager) renderCacheFor(s Site, cfg cache.Config) (cache.Rendered, error) {
	return cache.Render(s.Domain, cfg, m.p.CacheDir(), s.PHPVersion != nil, len(s.ProxyRoutes) > 0)
}

// cacheFiles is what one cache change writes: the site file with its pb:cache
// block (inserted into a file that predates it, when there is something to say),
// the site's http file with the zones and maps, and the settings files when they
// are stale.
func (m *Manager) cacheFiles(ctx context.Context, s Site, cr cache.Rendered) ([]confedit.File, error) {
	patch, err := m.newPatch(s)
	if err != nil {
		return nil, err
	}
	if err := patch.putBlock(nginx.BlockCache, cr.Server, len(cr.Server) > 0); err != nil {
		return nil, err
	}
	rules, h, err := loadSiteHTTP(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return nil, err
	}
	hasCert, err := m.hasCert(ctx, s.Domain)
	if err != nil {
		return nil, err
	}
	docs, err := renderSiteHTTP(m.p, s.Domain, rules, h, hasCert, cr)
	if err != nil {
		return nil, checkInvalid(err)
	}
	files := patch.files()
	files = append(files, confedit.File{Path: m.p.SiteHTTPFile(s.Domain), Content: docs.File})
	stale, err := m.staleSettingsFiles(ctx)
	if err != nil {
		return nil, err
	}
	return append(files, stale...), nil
}

// makeZones creates the zone directories a site's preset needs, owned by the
// nginx worker user. Its parent directory is world-traversable so the worker can
// reach the zones; the zones themselves are not.
func (m *Manager) makeZones(s Site) error {
	fcgi, proxy := cache.Dirs(m.p.CacheDir(), s.Domain)
	var dirs []string
	if s.PHPVersion != nil {
		dirs = append(dirs, fcgi)
	}
	if len(s.ProxyRoutes) > 0 {
		dirs = append(dirs, proxy)
	}
	if len(dirs) == 0 {
		return nil
	}
	parent := path.Dir(fcgi)
	if err := m.fs.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("sites: create the cache directory of %s: %w", s.Domain, err)
	}
	for _, dir := range dirs {
		if err := m.fs.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("sites: create the cache zone %s: %w", dir, err)
		}
		if err := m.fs.Chown(dir, nginx.WWWUID, nginx.WWWGID); err != nil {
			return fmt.Errorf("sites: give the cache zone %s to %s: %w", dir, nginx.WWWUser, err)
		}
	}
	return nil
}

// ensureCacheZones makes the zones of a site whose stored preset is on. The
// whole-file renders and the boot reconcile call it, since a host that rebooted
// has lost nothing but still needs the directories before nginx starts.
func (m *Manager) ensureCacheZones(ctx context.Context, s Site) error {
	cfg, err := loadCache(ctx, m.st.DB(), s.Domain)
	if err != nil {
		return err
	}
	if cfg.Preset == "" || cfg.Preset == cache.PresetOff {
		return nil
	}
	return m.makeZones(s)
}

// loadCache reads a site's stored cache settings. A site with no row has none.
func loadCache(ctx context.Context, q queryer, domain string) (cache.Config, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT json FROM site_cache WHERE domain = ?`, domain).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cache.Config{}, nil
	}
	if err != nil {
		return cache.Config{}, fmt.Errorf("sites: read the cache settings of %s: %w", domain, err)
	}
	var c cache.Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return cache.Config{}, fmt.Errorf("sites: the stored cache settings of %s are unreadable: %w", domain, err)
	}
	return c, nil
}

// storeCache replaces a site's cache settings.
func storeCache(ctx context.Context, tx *sql.Tx, domain string, c cache.Config) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("sites: encode the cache settings of %s: %w", domain, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO site_cache (domain, json) VALUES (?, ?)`, domain, string(raw)); err != nil {
		return fmt.Errorf("sites: store the cache settings of %s: %w", domain, err)
	}
	return nil
}

// PurgeScope names what a purge removes.
type PurgeScope string

// The purge scopes: the whole site's cache, one URL, or every URL under a prefix.
const (
	PurgeScopeSite   PurgeScope = "site"
	PurgeScopeURL    PurgeScope = "url"
	PurgeScopePrefix PurgeScope = "prefix"
)

// CheckPurge checks a purge request before a job is started, so a bad request is
// refused without queuing anything: the scope must be known, and a URL or prefix
// must be a path that starts with a slash and has no whitespace or quotes.
func CheckPurge(scope PurgeScope, value string) error {
	switch scope {
	case PurgeScopeSite:
		return nil
	case PurgeScopeURL, PurgeScopePrefix:
		if !strings.HasPrefix(value, "/") || len(value) > 2048 || strings.ContainsAny(value, " \t\r\n\"'\\;{}") {
			return invalid("value", "the %s to purge must start with / and contain no spaces or quotes", scope)
		}
		return nil
	}
	return invalid("scope", "the scope must be site, url or prefix, not %q", scope)
}

// PurgeCache removes a site's cached responses: all of them, one URL, or every
// URL under a prefix. It returns how many cached responses were removed; a site
// purge returns 0, since it empties the zones without counting them. progress,
// when set, is called as a prefix purge reads files. Other features call this as
// the hook that clears a site's cache after a change that makes it stale.
func (m *Manager) PurgeCache(ctx context.Context, domain string, scope PurgeScope, value string, progress func(read int)) (int, error) {
	if err := CheckPurge(scope, value); err != nil {
		return 0, err
	}
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return 0, err
	}
	p := m.purger()
	hosts := append([]string{s.Domain}, s.Aliases...)
	switch scope {
	case PurgeScopeURL:
		return p.PurgeURL(s.Domain, hosts, value)
	case PurgeScopePrefix:
		return p.PurgePrefix(s.Domain, hosts, value, progress)
	}
	return 0, p.PurgeSite(s.Domain)
}

// PurgeAllCache empties the zones of every site and returns how many sites it
// went through. A site with no zone is a no-op.
func (m *Manager) PurgeAllCache(ctx context.Context) (int, error) {
	list, err := m.List(ctx)
	if err != nil {
		return 0, err
	}
	p := m.purger()
	for i, s := range list {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		if err := p.PurgeSite(s.Domain); err != nil {
			return i, err
		}
	}
	return len(list), nil
}

// CacheBytes is the size on disk of a site's cache zones.
func (m *Manager) CacheBytes(ctx context.Context, domain string) (int64, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return 0, err
	}
	return m.purger().SiteBytes(s.Domain)
}
