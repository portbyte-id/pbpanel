// Package cache builds a site's page cache: the nginx zones and maps for its
// http context, the server-level directives for its pb:cache block, and the
// purge of cache files from the outside (nginx has no purge module).
//
// The package does not import the nginx package. Its output is text that the
// nginx package places into the site's files, so the two never depend on each
// other.
package cache

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Presets are the cache policies an operator picks. Off turns the page cache
// off; a site may still have static expiry on its own.
const (
	PresetOff        = "off"
	PresetMicrocache = "microcache"
	PresetStandard   = "standard"
	PresetWordPress  = "wordpress"
)

// Defaults and limits. Microcache is 1 to 10 seconds by design: long enough to
// absorb a burst, short enough that a page never looks stale to a person.
const (
	DefaultMicroTTL   = 5
	DefaultTTL        = 600
	DefaultMaxSizeMB  = 1024
	DefaultZoneMB     = 10
	MinMaxSizeMB      = 16
	MaxMaxSizeMB      = 1 << 20
	MinZoneMB         = 1
	MaxZoneMB         = 1024
	MaxMicroTTL       = 10
	MaxTTL            = 31536000
	MaxStaticTTL      = 31536000
	maxBypassEntries  = 32
	maxBypassPathLen  = 200
	maxBypassCookieLn = 64
	// inactiveAge is how long an entry nobody asked for stays on disk.
	inactiveAge = "1d"
)

// wordPressCookies and wordPressPaths are the WordPress preset's bypass
// lists. The operator's own lists are added to them.
var (
	wordPressCookies = []string{"wordpress_logged_in_", "wp-postpass_", "comment_author_", "woocommerce_items_in_cart"}
	wordPressPaths   = []string{"/wp-admin", "/wp-login.php", "/cart", "/checkout", "/my-account", "/xmlrpc.php", "/wp-json"}
)

// Config is one site's cache settings, as stored and as the API carries them.
type Config struct {
	Preset string `json:"preset"`
	// TTLSeconds is the fallback lifetime of a cached 200, 301 or 302. Microcache
	// ignores the application's own Cache-Control and uses this value.
	TTLSeconds int `json:"ttl_seconds"`
	// MaxSizeMB caps the zone's size on disk.
	MaxSizeMB int `json:"max_size_mb"`
	// ZoneMB is the shared-memory size of the key zone (about 80 000 keys per 10 MB).
	ZoneMB int `json:"zone_mb"`
	// BypassPaths and BypassCookies are added to the preset's own lists. A
	// path is a prefix of the request URI; a cookie is a name prefix.
	BypassPaths   []string `json:"bypass_paths"`
	BypassCookies []string `json:"bypass_cookies"`
	// StaticTTLSeconds sets the expiry of images, CSS, JavaScript and fonts. Zero
	// leaves static assets alone.
	StaticTTLSeconds int `json:"static_ttl_seconds"`
	// XCacheHeader adds an X-Cache response header with the cache status.
	XCacheHeader bool `json:"x_cache_header"`
}

// Presets lists the valid preset names.
func Presets() []string {
	return []string{PresetOff, PresetMicrocache, PresetStandard, PresetWordPress}
}

// Resolve fills the defaults and checks the result. The returned value is the
// one Render and the store use.
func (c Config) Resolve() (Config, error) {
	if c.Preset == "" {
		c.Preset = PresetOff
	}
	if c.TTLSeconds == 0 {
		c.TTLSeconds = DefaultTTL
		if c.Preset == PresetMicrocache {
			c.TTLSeconds = DefaultMicroTTL
		}
	}
	if c.MaxSizeMB == 0 {
		c.MaxSizeMB = DefaultMaxSizeMB
	}
	if c.ZoneMB == 0 {
		c.ZoneMB = DefaultZoneMB
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate checks a resolved Config.
func (c Config) Validate() error {
	switch c.Preset {
	case PresetOff, PresetMicrocache, PresetStandard, PresetWordPress:
	default:
		return fmt.Errorf("cache: unknown preset %q", c.Preset)
	}
	if c.Preset == PresetMicrocache && (c.TTLSeconds < 1 || c.TTLSeconds > MaxMicroTTL) {
		return fmt.Errorf("cache: microcache lasts 1 to %d seconds, not %d", MaxMicroTTL, c.TTLSeconds)
	}
	if c.TTLSeconds < 1 || c.TTLSeconds > MaxTTL {
		return fmt.Errorf("cache: ttl must be 1 to %d seconds", MaxTTL)
	}
	if c.MaxSizeMB < MinMaxSizeMB || c.MaxSizeMB > MaxMaxSizeMB {
		return fmt.Errorf("cache: max size must be %d to %d MB", MinMaxSizeMB, MaxMaxSizeMB)
	}
	if c.ZoneMB < MinZoneMB || c.ZoneMB > MaxZoneMB {
		return fmt.Errorf("cache: zone size must be %d to %d MB", MinZoneMB, MaxZoneMB)
	}
	if c.StaticTTLSeconds < 0 || c.StaticTTLSeconds > MaxStaticTTL {
		return fmt.Errorf("cache: static ttl must be 0 to %d seconds", MaxStaticTTL)
	}
	if len(c.BypassPaths) > maxBypassEntries || len(c.BypassCookies) > maxBypassEntries {
		return fmt.Errorf("cache: at most %d bypass paths and %d bypass cookies", maxBypassEntries, maxBypassEntries)
	}
	for _, p := range c.BypassPaths {
		if err := checkBypassPath(p); err != nil {
			return err
		}
	}
	for _, n := range c.BypassCookies {
		if err := checkCookieName(n); err != nil {
			return err
		}
	}
	return nil
}

var (
	pathPattern   = regexp.MustCompile(`^/[A-Za-z0-9_./-]*$`)
	cookiePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// checkBypassPath accepts a plain absolute path. The characters are limited so
// the path can be written as an nginx regex without escaping anything but dots.
func checkBypassPath(p string) error {
	switch {
	case !pathPattern.MatchString(p):
		return fmt.Errorf("cache: bypass path %q must be an absolute path of letters, digits, / . _ -", p)
	case len(p) > maxBypassPathLen:
		return fmt.Errorf("cache: bypass path %q is longer than %d characters", p, maxBypassPathLen)
	case strings.Contains(p, ".."):
		return fmt.Errorf("cache: bypass path %q may not contain a parent segment", p)
	}
	return nil
}

func checkCookieName(n string) error {
	if !cookiePattern.MatchString(n) || len(n) > maxBypassCookieLn {
		return fmt.Errorf("cache: bypass cookie %q must be letters, digits, _ or - (at most %d)", n, maxBypassCookieLn)
	}
	return nil
}

// ErrBadRoot is returned for a cache root that cannot go into an nginx file.
var ErrBadRoot = errors.New("cache: root must be a clean absolute path with no spaces or quotes")

var sizePattern = regexp.MustCompile(`^([0-9]{1,7})([mMgG])$`)

// ParseSizeMB reads a size such as "512m" or "1g" into megabytes. The unit is
// required: a bare number would be read as bytes by one reader and as megabytes
// by another.
func ParseSizeMB(v string) (int, error) {
	m := sizePattern.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return 0, fmt.Errorf("cache: a size is a whole number and a unit, m or g, such as 1g or 512m; got %q", v)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, fmt.Errorf("cache: size %q is out of range", v)
	}
	if m[2] == "g" || m[2] == "G" {
		n *= 1024
	}
	return n, nil
}
