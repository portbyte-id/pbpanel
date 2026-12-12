package cache

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Rendered is what one site's cache adds to its files.
//
// HTTP belongs in the site's per-site http-context file (one file per domain,
// included from panel-http.conf). It holds the cache zones, the bypass maps and
// the static expiry map: everything that must sit at http level. Server belongs
// in the body of the site's pb:cache block: the directives that switch caching on
// for the server's PHP and proxy locations, which inherit them.
//
// The two are separate so the redirects and headers feature can share the http
// file: it appends its own maps to HTTP, and the cache part is one function's
// output, not spliced into anyone else's text.
type Rendered struct {
	HTTP   []byte
	Server []byte
}

// Dirs returns the two zone directories of a site under cacheRoot: one for
// FastCGI (PHP) responses and one for proxy responses. Each is created by the
// caller, owned by the nginx worker user.
func Dirs(cacheRoot, domain string) (fastcgi, proxy string) {
	base := path.Join(cacheRoot, "sites", domain)
	return path.Join(base, "fcgi"), path.Join(base, "proxy")
}

// ID turns a domain into the token used in nginx variable and zone names. It is
// injective: "_" is escaped first, so "a-b" and "a_b" can never collide.
func ID(domain string) string {
	r := strings.NewReplacer("_", "_u", ".", "_d", "-", "_h")
	return r.Replace(domain)
}

// Zone names. Zone names must be unique across the whole nginx configuration,
// hence the id.
func fcgiZone(id string) string  { return "pb_c_" + id }
func proxyZone(id string) string { return "pb_p_" + id }

var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// Render produces the cache files of one site. A site with the Off preset and
// no static expiry renders nothing: the caller then removes the site's files.
// hasPHP and hasProxy say which locations exist; a directive for a location the
// site lacks would be dead weight, so only the ones present are written.
func Render(domain string, c Config, cacheRoot string, hasPHP, hasProxy bool) (Rendered, error) {
	if !domainPattern.MatchString(domain) {
		return Rendered{}, fmt.Errorf("cache: domain %q is not a plain host name", domain)
	}
	if !cleanAbs(cacheRoot) {
		return Rendered{}, ErrBadRoot
	}
	c, err := c.Resolve()
	if err != nil {
		return Rendered{}, err
	}
	if c.Preset == PresetOff && c.StaticTTLSeconds == 0 {
		return Rendered{}, nil
	}
	id := ID(domain)
	var httpPart, serverPart strings.Builder

	fmt.Fprintf(&httpPart, "# Managed by PB panel (caching) for %s. Rewritten when the cache settings change.\n", domain)
	if c.Preset != PresetOff {
		fcgiDir, proxyDir := Dirs(cacheRoot, domain)
		zoneSpec := fmt.Sprintf("levels=1:2 keys_zone=%%s:%dm max_size=%dm inactive=%s use_temp_path=off", c.ZoneMB, c.MaxSizeMB, inactiveAge)
		if hasProxy {
			fmt.Fprintf(&httpPart, "proxy_cache_path %s %s;\n", proxyDir, fmt.Sprintf(zoneSpec, proxyZone(id)))
		}
		if hasPHP {
			fmt.Fprintf(&httpPart, "fastcgi_cache_path %s %s;\n", fcgiDir, fmt.Sprintf(zoneSpec, fcgiZone(id)))
		}
		writeBypassMaps(&httpPart, id, c)
	}
	if c.StaticTTLSeconds > 0 {
		writeStaticMap(&httpPart, id, c.StaticTTLSeconds)
	}

	fmt.Fprintf(&serverPart, "# Managed by PB panel (caching). Preset: %s.\n", c.Preset)
	if c.Preset != PresetOff {
		bypass := fmt.Sprintf("$pb_nc_cookie_%s $pb_nc_path_%s $http_authorization", id, id)
		if hasPHP {
			writeCacheDirectives(&serverPart, "fastcgi", fcgiZone(id), c, bypass)
		}
		if hasProxy {
			writeCacheDirectives(&serverPart, "proxy", proxyZone(id), c, bypass)
		}
	}
	if c.StaticTTLSeconds > 0 {
		fmt.Fprintf(&serverPart, "expires $pb_exp_%s;\n", id)
	}
	if c.XCacheHeader && c.Preset != PresetOff {
		serverPart.WriteString("add_header X-Cache $upstream_cache_status always;\n")
	}
	return Rendered{HTTP: []byte(httpPart.String()), Server: []byte(serverPart.String())}, nil
}

// writeCacheDirectives writes one module's cache directives. The module prefix
// is "fastcgi" or "proxy"; nginx spells every directive with it.
func writeCacheDirectives(b *strings.Builder, module, zone string, c Config, bypass string) {
	fmt.Fprintf(b, "%s_cache %s;\n", module, zone)
	fmt.Fprintf(b, "%s_cache_key $scheme$request_method$host$request_uri;\n", module)
	fmt.Fprintf(b, "%s_cache_valid 200 301 302 %ds;\n", module, c.TTLSeconds)
	fmt.Fprintf(b, "%s_cache_use_stale error timeout updating http_500 http_503;\n", module)
	fmt.Fprintf(b, "%s_cache_background_update on;\n", module)
	fmt.Fprintf(b, "%s_cache_lock on;\n", module)
	// The bypass and no_cache lists are the same: a request that bypasses is
	// also not stored. Methods other than GET and HEAD are never cached by
	// nginx's default *_cache_methods.
	fmt.Fprintf(b, "%s_cache_bypass %s;\n", module, bypass)
	fmt.Fprintf(b, "%s_no_cache %s;\n", module, bypass)
	if c.Preset == PresetMicrocache {
		// Only microcache ignores the application's Cache-Control and Expires,
		// on purpose: its card says so. Set-Cookie is never ignored.
		fmt.Fprintf(b, "%s_ignore_headers Cache-Control Expires;\n", module)
	}
}

// writeBypassMaps writes the two maps that feed the bypass list: one for cookie
// names, one for URI prefixes. Both lists are the preset's plus the operator's.
func writeBypassMaps(b *strings.Builder, id string, c Config) {
	cookies := c.BypassCookies
	paths := c.BypassPaths
	if c.Preset == PresetWordPress {
		cookies = append(append([]string{}, wordPressCookies...), c.BypassCookies...)
		paths = append(append([]string{}, wordPressPaths...), c.BypassPaths...)
	}
	fmt.Fprintf(b, "map $http_cookie $pb_nc_cookie_%s {\n    default 0;\n", id)
	if len(cookies) > 0 {
		// A name matches at the start of the header or after a "; ", so
		// "wp_logged_in" does not match "xwp_logged_in".
		fmt.Fprintf(b, "    \"~(^|;[ ]*)(%s)\" 1;\n", strings.Join(cookies, "|"))
	}
	b.WriteString("}\n")

	fmt.Fprintf(b, "map $uri $pb_nc_path_%s {\n    default 0;\n", id)
	for _, p := range paths {
		fmt.Fprintf(b, "    ~^%s 1;\n", regexEscapePath(p))
	}
	b.WriteString("}\n")
}

// regexEscapePath escapes the dots of a validated path so it reads as a literal
// in an nginx regex. The validator allowed no other regex metacharacter.
func regexEscapePath(p string) string {
	return strings.ReplaceAll(p, ".", "[.]")
}

// writeStaticMap writes the map that gives images, CSS, JavaScript and fonts the
// static TTL. Every other response keeps nginx's default: no expiry header.
func writeStaticMap(b *strings.Builder, id string, seconds int) {
	v := fmt.Sprintf("%ds", seconds)
	fmt.Fprintf(b, "map $sent_http_content_type $pb_exp_%s {\n", id)
	b.WriteString("    default off;\n")
	fmt.Fprintf(b, "    ~^image/ %s;\n", v)
	fmt.Fprintf(b, "    text/css %s;\n", v)
	fmt.Fprintf(b, "    ~^(application|text)/javascript %s;\n", v)
	fmt.Fprintf(b, "    ~^(font/|application/(font|x-font)) %s;\n", v)
	b.WriteString("}\n")
}

// cleanAbs reports whether p is a clean absolute path with nothing an nginx
// file would read as syntax.
func cleanAbs(p string) bool {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	return !strings.ContainsAny(p, " \t\r\n;'\"$\\{}")
}
