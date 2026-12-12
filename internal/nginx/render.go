package nginx

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"text/template"
)

// Kind is how a site serves requests.
type Kind string

// Site kinds.
const (
	KindStatic Kind = "static"
	KindProxy  Kind = "proxy"
	KindPHP    Kind = "php"
)

// Names of a site's include files. The panel owns their content; the site file
// pulls them in with one `include` line each, and a missing line is what marks
// a feature detached.
const (
	IncludeListen = "listen.conf"
	IncludeNames  = "names.conf"
	IncludeACME   = "acme.conf"
	IncludeTLS    = "tls.conf"
	IncludeProxy  = "proxy.conf"
	IncludePHP    = "php.conf"
)

// Site is what the templates need about one site.
//
// Kind is the site's primary serving mode, for display and for validating a
// root; it does not decide what is rendered. The template branches on what the
// site actually has: a root, PHP, and proxy routes (all three can be present).
type Site struct {
	Domain      string
	Aliases     []string
	Kind        Kind
	Root        string
	ProxyRoutes []ProxyRoute
	// HasPHP says the site runs PHP. The template writes the PHP locations for
	// it whatever Kind says, so the two can never disagree.
	HasPHP bool
	// Disabled serves the disabled page at "/" in place of the site's content.
	// The root, PHP and proxy parts are then left out of the site file; the
	// certificate challenge location stays, so renewals keep working.
	Disabled bool
	// DisabledPage is the HTML that page serves. Empty means the built-in
	// DisabledPage.
	DisabledPage string
}

// MaxDisabledPage is the largest page a site may serve, in bytes.
const MaxDisabledPage = 8 << 10

// CheckDisabledPage reports why a page cannot go into a site file. The page sits
// inside an nginx single-quoted string, so it may not hold a quote, a backslash
// or a dollar sign (nginx would read them), nor a line break. Empty is fine: it
// means the built-in page.
func CheckDisabledPage(page string) error {
	switch {
	case len(page) > MaxDisabledPage:
		return fmt.Errorf("at most %d bytes", MaxDisabledPage)
	case strings.ContainsAny(page, "'\\$"):
		return errors.New("it may not contain a single quote, a backslash or a dollar sign")
	}
	for _, r := range page {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return errors.New("it may not contain line breaks or control characters")
		}
	}
	return nil
}

// DisabledPage is the answer of a disabled site: a 503 whose body is this page.
// It has no quotes or dollar signs, so it sits inside an nginx single-quoted
// string unchanged.
const DisabledPage = `<!doctype html><html><head><meta charset=utf-8><title>Site disabled</title></head><body><h1>This site is disabled</h1><p>It is switched off on this server.</p></body></html>`

// ProxyRoute sends one path prefix to a backend. Path is a normalised absolute
// path ("/", "/api", "/api/v2"); nginx matches it as a prefix location, so
// "/api" also covers "/api/x" and "/apiary", and the longest prefix wins
// (/api/v2 beats /api). StripPrefix decides whether the matched path prefix
// reaches the backend: with it, /api/x arrives as /x; without it, as /api/x.
type ProxyRoute struct {
	Path        string `json:"path"`
	Target      string `json:"target"`
	StripPrefix bool   `json:"strip_prefix"`
}

// ProxyPass is the proxy_pass argument of the route: nginx strips the matched
// location prefix exactly when the target carries a URI, so the trailing slash
// is the whole of the strip_prefix semantics.
func (r ProxyRoute) ProxyPass() string {
	if r.StripPrefix {
		return r.Target + "/"
	}
	return r.Target
}

// mainConfTemplate is nginx.conf. It sets nothing the settings form owns and
// nothing a site owns, and it is written once: after that the operator edits it.
const mainConfTemplate = `# Generated once by PB panel; from here on this file is yours to edit.
# The include lines below connect it to the settings form and to the sites.
# Remove one and the panel tells you which feature stopped working.
user www;
pid /run/nginx.pid;
error_log {{.ErrorLog}} warn;
include {{.MainInclude}};

events {
    worker_connections 1024;
}

http {
    include {{.MimeTypes}};
    default_type application/octet-stream;
    sendfile on;

    # Sites open their own logs; this keeps a site without one from logging here.
    access_log off;

    # Lets a proxy site pass WebSocket upgrades through.
    map $http_upgrade $connection_upgrade {
        default upgrade;
        ''      close;
    }

    include {{.HTTPInclude}};

    # Requests for a host no site claims get a landing page instead of the first site.
    server {
        listen 80 default_server;
        listen [::]:80 default_server;
        server_name _;

        # An IP-address certificate is validated against the bare address, which
        # no site claims, so the challenge path is answered here.
        location ^~ /.well-known/acme-challenge/ {
            root {{.Webroot}};
            default_type text/plain;
            try_files $uri =404;
        }
` + landingLocation + `
    }

    include {{.SitesGlob}};
}
`

const mainIncludeTemplate = `# Managed by PB panel (Nginx settings). Rewritten on every save; edit it there.
worker_processes {{.WorkerProcesses}};
{{- if .QUICBPF}}

# With more than one worker, a QUIC packet has to reach the worker that owns its
# connection. quic_bpf routes it there (Linux; the master runs as root).
quic_bpf on;
{{- end}}

# The compression modules this build loads, rendered from the settings.
include {{.ModulesConf}};

# The firewall's module loader, present while a site uses ModSecurity. A glob that
# matches nothing is not an error.
include {{.WAFMainDir}}/*.conf;
`

// LogFormat is the access log format of new sites: combined, plus the request
// time, the request id and the upstream time. The traffic monitor reads the
// times from it, and the id ties a line to the firewall's audit event for the
// same request. The upstream time is quoted because nginx writes several values
// ("0.010, 0.004") when a request was retried. Older site files keep the plain
// combined format or the one without the upstream time, which the monitor also
// reads.
const LogFormat = "pbpanel"

const httpIncludeTemplate = `# Managed by PB panel (Nginx settings). Rewritten on every save; edit it there.
log_format ` + LogFormat + ` '$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent" rt=$request_time rid=$request_id urt="$upstream_response_time" cs=$upstream_cache_status';

# The firewall's zones and maps, one file per site.
include {{.WAFHTTPDir}}/*.conf;

# Maintenance address files, one per site in maintenance.
include {{.MaintHTTPDir}}/*.conf;

client_max_body_size {{.ClientMaxBodySize}};
client_body_timeout {{.ClientBodyTimeout}}s;
client_header_timeout {{.ClientHeaderTimeout}}s;
keepalive_timeout {{.KeepaliveTimeout}}s;
send_timeout {{.SendTimeout}}s;
server_tokens {{.ServerTokens}};

# TLS cipher suites for every HTTPS site, most preferred first. TLS 1.3 ignores
# ssl_ciphers, so its order comes from ssl_conf_command Ciphersuites; TLS 1.2 uses
# ssl_ciphers, and ssl_prefer_server_ciphers makes the server's order win.
# PrioritizeChaCha puts ChaCha20 first for a client that lists it first, which a
# phone without AES in hardware does. ssl_conf_command needs nginx 1.19.4+.
ssl_conf_command Ciphersuites {{.TLS13}};
ssl_ciphers {{.TLS12}};
ssl_prefer_server_ciphers on;
{{- if .ChaCha}}
ssl_conf_command Options PrioritizeChaCha;
{{- end}}

gzip {{.Gzip}};
gzip_min_length 1024;
gzip_vary on;
gzip_comp_level {{.GzipLevel}};
gzip_types {{.GzipTypes}};
{{- if .Static}}
gzip_static on;
{{- end}}
{{- if .Brotli}}

brotli on;
brotli_comp_level {{.BrotliLevel}};
brotli_min_length 1024;
brotli_types {{.BrotliTypes}};
{{- if .Static}}
brotli_static on;
{{- end}}
{{- end}}
{{- if .Zstd}}

zstd on;
zstd_comp_level {{.ZstdLevel}};
zstd_min_length 1024;
zstd_types {{.ZstdTypes}};
{{- if .Static}}
zstd_static on;
{{- end}}
{{- end}}
{{- if .QUIC}}

# HTTP/3 transport, for every HTTPS site (the QUIC listeners are in each site's tls block).
quic_retry {{.Retry}};
quic_gso {{.GSO}};
{{- end}}
`

const siteTemplate = `# Managed by PB panel for {{.Domain}}.
# This is the site's one configuration file and all of it is yours to edit.
# The panel keeps the blocks between "# >>> pb:<name>" and "# <<< pb:<name>" up
# to date (domains, certificate, PHP version). Edit inside one and the next change
# made in the panel replaces your edit; delete the marker lines and the panel
# disables the matching control instead of fighting you.
server {
{{.Blocks}}

    access_log {{.AccessLog}} ` + LogFormat + `;
    error_log {{.ErrorLog}};
{{- if .ServesRoot}}

    root {{.Root}};
    index {{.Index}};
{{- end}}
{{- if .Disabled}}

    location / {
        default_type text/html;
        return 503 '{{.DisabledPage}}';
    }
{{- end}}
{{- if .StaticLocation}}

    location / {
        try_files $uri $uri/ =404;
    }
{{- end}}
{{- if .PHPSite}}

{{.PHPBlock}}
{{- end}}
{{- if .HasProxy}}

    include {{.Proxy}};
{{- end}}
}
`

const listenIncludeTemplate = `# Managed by PB panel. Port 443 is added by tls.conf once the site has a certificate.
listen 80;
listen [::]:80;
`

const namesIncludeTemplate = `# Managed by PB panel (site domains).
server_name{{range .}} {{.}}{{end}};
`

// acmeIncludeTemplate answers HTTP-01 challenges from the shared webroot. With
// `root`, nginx appends the whole request URI, so the token file lives at
// <webroot>/.well-known/acme-challenge/<token>, which is where the ACME client
// writes it. The location is a ^~ prefix so no regex location (the PHP one) can
// take the request, and tls.conf exempts the same path from the HTTPS redirect.
const acmeIncludeTemplate = `# Managed by PB panel (certificate challenges).
location ^~ /.well-known/acme-challenge/ {
    root {{.Webroot}};
    default_type text/plain;
    try_files $uri =404;
}
`

// tlsEmptyTemplate is what a site without a certificate gets: nothing that
// nginx could fail on, since a listen 443 ssl without certificate files makes
// `nginx -t` refuse the whole configuration.
const tlsEmptyTemplate = `# Managed by PB panel (TLS). This site has no certificate yet.
`

// tlsIncludeTemplate adds the HTTPS listener to the site's one server block.
//
// The optional redirect lives here, not in a second server block, because the
// site file stays the operator's. A server-level `if` runs before location
// matching, so a second `if` clears the flag for the challenge path; the flag is
// built with set because nginx has no "and". The QUIC listeners carry no
// `reuseport`: nginx allows it on only one `listen` for a given address:port in
// the whole configuration, so a second site with a certificate fails `nginx -t`
// with "duplicate listen options". Without it each worker shares one socket per
// port instead of one per worker.
//
// Alt-Svc is what makes a browser try HTTP/3 at all: it reaches a site over TCP
// first and switches to QUIC only after this header (or an HTTPS DNS record)
// names it. It is set at server level, so a location with its own add_header
// (the challenge page) does not send it; that is harmless. Plain-HTTP responses
// from the same server block carry it too, and browsers ignore it there.
const tlsIncludeTemplate = `# Managed by PB panel (TLS). Rewritten when the certificate changes.
listen 443 ssl;
{{- if .HTTP3}}
listen 443 quic;
{{- end}}
listen [::]:443 ssl;
{{- if .HTTP3}}
listen [::]:443 quic;
{{- end}}
http2 on;
{{- if .HTTP3}}
http3 on;
add_header Alt-Svc 'h3=":443"; ma=86400' always;
{{- end}}

ssl_certificate {{.Cert}};
ssl_certificate_key {{.Key}};
ssl_protocols TLSv1.2 TLSv1.3;

ssl_session_cache shared:SSL:10m;
ssl_session_timeout 1d;
ssl_session_tickets off;
{{- if .Redirect}}

set $pb_https_redirect "";
if ($scheme = http) {
    set $pb_https_redirect 1;
}
if ($uri ~ ^/\.well-known/acme-challenge/) {
    set $pb_https_redirect "";
}
if ($pb_https_redirect) {
    return 301 https://$host$request_uri;
}
{{- end}}
`

// proxyIncludeTemplate renders one prefix location per proxy route.
//
// Host stays $host, the site's own name, for every route: the backend usually
// builds self-referencing URLs and checks an Origin against the public name. A
// backend that needs its own name gets a `proxy_set_header Host <name>;` typed
// into the location by hand.
//
// The proxy_pass argument carries the strip_prefix semantics: a target with a
// URI (the trailing slash ProxyPass adds) makes nginx replace the matched
// location prefix, one without it passes the request URI untouched.
const proxyIncludeTemplate = `# Managed by PB panel (proxy routes).
{{range .}}{{if .StripPrefix}}# {{.Path}} -> {{.Target}}, prefix stripped
{{else}}# {{.Path}} -> {{.Target}}, prefix kept
{{end}}location {{.Path}} {
    proxy_pass {{.ProxyPass}};
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
}
{{end}}`

// phpIncludeTemplate sends a request for a file that does not exist to
// index.php, which is what front-controller applications expect, and passes
// only scripts that exist to FPM, so a crafted path cannot make PHP run a
// file that is not a script. FrontController is the `try_files` fallback the
// site's rewrite preset chose (all three presets pass to index.php; they differ
// in the query string).
const phpIncludeTemplate = `# Managed by PB panel (PHP version and pool).
location / {
    try_files $uri $uri/ {{.FrontController}};
}

location ~ \.php$ {
    try_files $uri =404;
    include {{.FastCGIParams}};
    fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    fastcgi_pass unix:{{.Socket}};
}
`

var tmpl = template.Must(template.New("nginx").Option("missingkey=error").Parse(""))

func init() {
	for name, text := range map[string]string{
		"nginx.conf":      mainConfTemplate,
		"panel-main.conf": mainIncludeTemplate,
		"panel-http.conf": httpIncludeTemplate,
		"site":            siteTemplate,
		"listen":          listenIncludeTemplate,
		"names":           namesIncludeTemplate,
		"acme":            acmeIncludeTemplate,
		"tls":             tlsIncludeTemplate,
		"tls-empty":       tlsEmptyTemplate,
		"proxy":           proxyIncludeTemplate,
		"php":             phpIncludeTemplate,
	} {
		template.Must(tmpl.New(name).Parse(text))
	}
}

func execute(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("nginx: render %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// RenderMainConf renders nginx.conf.
func (p Paths) RenderMainConf() ([]byte, error) {
	return execute("nginx.conf", struct{ MainInclude, HTTPInclude, SitesGlob, Webroot, MimeTypes, ErrorLog string }{
		p.MainIncludePath(), p.HTTPIncludePath(), path.Join(p.SitesDir(), "*.conf"), p.ACMEWebroot(), p.MimeTypes(), p.MainErrorLog(),
	})
}

// RenderMainInclude renders panel-main.conf.
func (p Paths) RenderMainInclude(s HTTPSettings) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return execute("panel-main.conf", struct {
		HTTPSettings
		WAFMainDir, ModulesConf string
		QUICBPF                 bool
	}{s, p.WAFMainDir(), p.ModulesConfPath(), s.HTTP3.Enabled && s.WorkerProcesses != "1"})
}

// RenderHTTPInclude renders panel-http.conf. The settings it renders must be the
// ones the build can run: a Brotli or zstd setting the build lacks has to be off
// first (see Capabilities.Effective), or nginx -t refuses the directive.
func (p Paths) RenderHTTPInclude(s HTTPSettings) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	tls13, tls12, chacha := s.tlsDirectives()
	c := s.Compression
	return execute("panel-http.conf", struct {
		HTTPSettings
		Gzip, ServerTokens string
		WAFHTTPDir         string
		MaintHTTPDir       string
		SiteHTTPDir        string
		TLS13, TLS12       string
		ChaCha             bool
		GzipLevel          int
		GzipTypes          string
		Brotli, Zstd       bool
		BrotliLevel        int
		ZstdLevel          int
		BrotliTypes        string
		ZstdTypes          string
		Static             bool
		QUIC               bool
		Retry, GSO         string
	}{
		HTTPSettings: s,
		Gzip:         onOff(s.Gzip),
		ServerTokens: onOff(s.ServerTokens),
		WAFHTTPDir:   p.WAFHTTPDir(),
		MaintHTTPDir: p.MaintHTTPDir(),
		SiteHTTPDir:  p.SiteHTTPDir(),
		TLS13:        tls13,
		TLS12:        tls12,
		ChaCha:       chacha,
		GzipLevel:    c.GzipLevel,
		GzipTypes:    c.typeList(false),
		Brotli:       c.Brotli,
		Zstd:         c.Zstd,
		BrotliLevel:  c.BrotliLevel,
		ZstdLevel:    c.ZstdLevel,
		BrotliTypes:  c.typeList(true),
		ZstdTypes:    c.typeList(true),
		Static:       c.Static,
		QUIC:         s.HTTP3.Enabled,
		Retry:        onOff(s.HTTP3.Retry),
		GSO:          onOff(s.HTTP3.GSO),
	})
}

// Block names: the parts of a site file the panel keeps up to date in place.
const (
	BlockListen = "listen"
	BlockNames  = "names"
	BlockACME   = "acme"
	BlockTLS    = "tls"
	BlockPHP    = "php"
	// BlockWAF holds the firewall's server-context directives.
	BlockWAF = "waf"
	// BlockMaint holds a site's maintenance switch. It comes after BlockWAF, so
	// blocked addresses stay blocked during maintenance.
	BlockMaint = "maint"
	// BlockRedirects holds the redirect rules' server-context part: the alias
	// redirect and the `if` lines that return a redirect.
	BlockRedirects = "redirects"
	// BlockHeaders holds the response headers the panel sends and the duplicates
	// it hides from the backend.
	BlockHeaders = "headers"
	// BlockCache holds the page cache's server-context directives: the
	// fastcgi_cache and proxy_cache lines that the PHP and proxy locations inherit.
	BlockCache = "cache"
)

// blockOrder is the order the managed blocks sit in a server block, from the top
// of the block down (site-features-roadmap §1). A block inserted into an old file
// goes after the last block before it in this list that the file has.
var blockOrder = []string{BlockListen, BlockNames, BlockACME, BlockTLS, BlockWAF, BlockMaint, BlockRedirects, BlockHeaders, BlockCache}

// BlockMarkers are the two marker lines of a block, without indentation.
func BlockMarkers(name string) (begin, end string) {
	return "# >>> pb:" + name, "# <<< pb:" + name
}

func emptyBlock(name string) string {
	begin, end := BlockMarkers(name)
	return "    " + begin + "\n    " + end
}

// RenderSiteFile renders a site's own file: the whole server block, with an empty
// managed block for each part the panel keeps current. Fill them with
// ReplaceBlock.
//
// What the server block contains is decided by what the site is, not by Kind: a
// root (and, for a static site with no proxy at "/", the static location), the
// PHP locations, and one include line for the proxy routes when it has any. A
// proxy site whose routes include "/" gets no static `location /`, since two
// `location /` blocks do not parse.
func (p Paths) RenderSiteFile(s Site) ([]byte, error) {
	if err := checkSite(p, s); err != nil {
		return nil, err
	}
	if err := CheckDisabledPage(s.DisabledPage); err != nil {
		return nil, fmt.Errorf("nginx: disabled page: %w", err)
	}
	page := s.DisabledPage
	if page == "" {
		page = DisabledPage
	}
	blocks := strings.Join([]string{
		emptyBlock(BlockListen), emptyBlock(BlockNames), emptyBlock(BlockACME), emptyBlock(BlockTLS), emptyBlock(BlockWAF), emptyBlock(BlockMaint),
		emptyBlock(BlockRedirects), emptyBlock(BlockHeaders), emptyBlock(BlockCache),
	}, "\n")
	servesRoot := s.Root != ""
	staticLocation := s.Kind == KindStatic && s.Root != "" && !s.HasPHP && !s.HasProxyRoute("/") && !s.Disabled
	index := "index.html index.htm"
	if s.HasPHP && !s.Disabled {
		index = "index.php index.html index.htm"
	}
	return execute("site", struct {
		Domain, Blocks, PHPBlock                      string
		Proxy                                         string
		AccessLog, ErrorLog, Root, Index              string
		DisabledPage                                  string
		ServesRoot, StaticLocation, PHPSite, HasProxy bool
		Disabled                                      bool
	}{
		Domain: s.Domain, Blocks: blocks, PHPBlock: emptyBlock(BlockPHP),
		Proxy:      p.SiteInclude(s.Domain, IncludeProxy),
		AccessLog:  p.AccessLog(s.Domain),
		ErrorLog:   p.ErrorLog(s.Domain),
		Root:       s.Root,
		Index:      index,
		ServesRoot: servesRoot, StaticLocation: staticLocation,
		PHPSite: s.HasPHP && !s.Disabled, HasProxy: len(s.ProxyRoutes) > 0 && !s.Disabled,
		Disabled: s.Disabled, DisabledPage: page,
	})
}

// HasProxyRoute reports whether the site has a proxy route on exactly path.
func (s Site) HasProxyRoute(path string) bool {
	for _, r := range s.ProxyRoutes {
		if r.Path == path {
			return true
		}
	}
	return false
}

// RenderListen, RenderNames, RenderACME and RenderProxy render a site's
// include files.
func RenderListen() ([]byte, error) { return execute("listen", nil) }

// RenderACME renders acme.conf, which serves the shared challenge webroot.
func (p Paths) RenderACME() ([]byte, error) {
	return execute("acme", struct{ Webroot string }{p.ACMEWebroot()})
}

// TLS is a site's certificate as nginx.conf needs it.
type TLS struct {
	// CertFile is the full chain and KeyFile the private key, both inside the
	// site's certificate directory, where the container can read them.
	CertFile, KeyFile string
	// RedirectHTTP answers every plain-HTTP request except ACME challenges
	// with a 301 to the same URL on HTTPS.
	RedirectHTTP bool
	// HTTP3 is the global switch: the QUIC listeners and Alt-Svc are rendered
	// only when it is on.
	HTTP3 bool
}

// RenderTLS renders tls.conf. A nil t is a site without a certificate and
// renders no directive at all.
func (p Paths) RenderTLS(domain string, t *TLS) ([]byte, error) {
	if t == nil {
		return execute("tls-empty", nil)
	}
	if err := safeToken("domain", domain); err != nil {
		return nil, err
	}
	dir := p.SiteCertDir(domain)
	for what, f := range map[string]string{"certificate": t.CertFile, "private key": t.KeyFile} {
		if err := safeToken(what+" path", f); err != nil {
			return nil, err
		}
		if path.Clean(f) != f || !strings.HasPrefix(f, dir+"/") {
			return nil, fmt.Errorf("nginx: %s %q is outside %s, where the container cannot see it", what, f, dir)
		}
	}
	return execute("tls", struct {
		Cert, Key string
		Redirect  bool
		HTTP3     bool
	}{t.CertFile, t.KeyFile, t.RedirectHTTP, t.HTTP3})
}

// RenderNames renders names.conf: the primary domain first, then the aliases.
func RenderNames(domain string, aliases []string) ([]byte, error) {
	names := append([]string{domain}, aliases...)
	for _, n := range names {
		if err := safeToken("domain", n); err != nil {
			return nil, err
		}
	}
	return execute("names", names)
}

// RenderProxy renders proxy.conf: one prefix location per route. An empty list
// renders a comment-only file, so a site that dropped its last route keeps a
// proxy.conf that parses instead of a dangling include.
func RenderProxy(routes []ProxyRoute) ([]byte, error) {
	if len(routes) == 0 {
		return []byte("# Managed by PB panel (proxy routes). This site has no reverse-proxy route.\n"), nil
	}
	clean := make([]ProxyRoute, 0, len(routes))
	for _, r := range routes {
		p, err := CheckProxyPath(r.Path)
		if err != nil {
			return nil, err
		}
		t, err := CheckProxyTarget(r.Target)
		if err != nil {
			return nil, err
		}
		clean = append(clean, ProxyRoute{Path: p, Target: t, StripPrefix: r.StripPrefix})
	}
	if err := CheckProxyRoutes(clean); err != nil {
		return nil, err
	}
	return execute("proxy", clean)
}

// CheckProxyPath validates a proxy route's path and returns its canonical form:
// an absolute, clean path that is safe to write as an nginx `location` token.
// The root is "/", everything else has no trailing slash.
func CheckProxyPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	switch {
	case p == "":
		return "", errors.New("nginx: proxy route path is required")
	case !strings.HasPrefix(p, "/"):
		return "", fmt.Errorf("nginx: proxy route path %q must start with /", raw)
	case p != "/" && strings.HasSuffix(p, "/"):
		return "", fmt.Errorf("nginx: proxy route path %q must not end with /", raw)
	case path.Clean(p) != p:
		return "", fmt.Errorf("nginx: proxy route path %q must be a clean path with no . or .. segments", raw)
	case strings.Contains(p, "//"):
		return "", fmt.Errorf("nginx: proxy route path %q has an empty segment", raw)
	}
	if err := safeToken("proxy route path", p); err != nil {
		return "", err
	}
	// A location token ends at whitespace or `{`; a regex-sensitive character
	// would change the match from a prefix to something else.
	for _, bad := range []string{" ", "\t", "\r", "\n", "{", "}", ";", "?", "#", "\\", "\"", "'", "=", "(", ")", "[", "]", "$", "~", "^", ",", "*", "|", "&", "%", "+", "!", "<", ">"} {
		if strings.Contains(p, bad) {
			return "", fmt.Errorf("nginx: proxy route path %q may not contain %q", raw, bad)
		}
	}
	return p, nil
}

// CheckProxyRoutes rejects a route set nginx could not serve as the operator
// means it. A duplicate path would be two `location` blocks for one prefix,
// which nginx refuses ("duplicate location"); nested prefixes are allowed, since
// nginx's longest-prefix match sends /api/v2 to the more specific block.
func CheckProxyRoutes(routes []ProxyRoute) error {
	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		if seen[r.Path] {
			return fmt.Errorf("nginx: proxy route %s is listed twice", r.Path)
		}
		seen[r.Path] = true
	}
	return nil
}

// RenderPHP renders php.conf for a pool socket. front is the `try_files`
// fallback the site's rewrite preset chose; an empty front uses the panel's
// generic default (index.php with the original query string). It is one of a
// fixed set of literals, checked against that set because safeToken refuses the
// `$` an nginx variable needs.
func (p Paths) RenderPHP(socket, front string) ([]byte, error) {
	if err := safeToken("php socket", socket); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(socket, p.RunDir()+"/") || path.Clean(socket) != socket {
		return nil, fmt.Errorf("nginx: php socket %q is outside %s, where PHP-FPM keeps its sockets", socket, p.RunDir())
	}
	switch front {
	case "":
		front = "/index.php?$query_string"
	case "/index.php?$query_string", "/index.php?$args":
	default:
		return nil, fmt.Errorf("nginx: front controller %q is not a known preset", front)
	}
	return execute("php", struct{ Socket, FastCGIParams, FrontController string }{socket, p.FastCGIParams(), front})
}

// CheckProxyTarget validates a proxy target and returns its canonical form:
// `http` or `https`, a host, an optional port, and nothing else. A path would
// change what proxy_pass does to the request URI, so it is refused rather than
// passed through.
func CheckProxyTarget(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if err := safeToken("proxy target", raw); err != nil {
		return "", err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("nginx: proxy target %q: %w", raw, err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "", fmt.Errorf("nginx: proxy target %q must start with http:// or https://", raw)
	case u.Hostname() == "":
		return "", fmt.Errorf("nginx: proxy target %q has no host", raw)
	case u.User != nil, u.RawQuery != "", u.Fragment != "", (u.Path != "" && u.Path != "/"):
		return "", fmt.Errorf("nginx: proxy target %q must be only scheme, host and optional port", raw)
	}
	if p := u.Port(); p != "" {
		n := 0
		for _, c := range p {
			n = n*10 + int(c-'0')
		}
		if n < 1 || n > 65535 {
			return "", fmt.Errorf("nginx: proxy target %q has port %s outside 1-65535", raw, p)
		}
	}
	return u.Scheme + "://" + u.Host, nil
}

// checkSite guards the site template. Domains are validated by the sites
// package; this is the second line, and it also checks the path the template
// writes as root. A render may not produce two `location /` blocks, so a site
// with PHP and a proxy route on "/", or a root and a `/` route, is refused here.
func checkSite(p Paths, s Site) error {
	if err := safeToken("domain", s.Domain); err != nil {
		return err
	}
	switch s.Kind {
	case KindStatic, KindPHP:
		if err := safeToken("web root", s.Root); err != nil {
			return err
		}
		if !path.IsAbs(s.Root) || path.Clean(s.Root) != s.Root {
			return fmt.Errorf("nginx: web root %q must be a clean absolute path", s.Root)
		}
		if !p.ServesRoot(s.Root) {
			return fmt.Errorf("nginx: web root %q is outside %s and the allowed web roots, where the container cannot see it", s.Root, p.SitesRoot())
		}
	case KindProxy:
	default:
		return errors.New("nginx: unknown site kind " + string(s.Kind))
	}
	for _, r := range s.ProxyRoutes {
		if _, err := CheckProxyPath(r.Path); err != nil {
			return err
		}
		if _, err := CheckProxyTarget(r.Target); err != nil {
			return err
		}
	}
	if err := CheckProxyRoutes(s.ProxyRoutes); err != nil {
		return err
	}
	switch {
	case s.HasPHP && s.HasProxyRoute("/"):
		return errors.New("nginx: a PHP site cannot also proxy /: both would claim `location /`")
	case !s.HasPHP && s.Root != "" && s.HasProxyRoute("/"):
		return errors.New("nginx: a site with a web root cannot also proxy /: both would claim `location /`")
	case s.Kind == KindProxy && s.Root != "":
		return errors.New("nginx: a proxy site has no web root")
	}
	return nil
}

// HasIncludeLine reports whether content has a line that is exactly
// `include <file>;`, ignoring surrounding whitespace. It is a literal line
// match, not a parse (risk 4): a commented-out include does not count, and a
// config the panel cannot parse still gets a straight answer.
func HasIncludeLine(content []byte, file string) bool {
	want := "include " + file + ";"
	for line := range strings.SplitSeq(string(content), "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// HasBlock reports whether content has both marker lines of the named block, in
// order. Like HasIncludeLine it is a literal line match, not a parse.
func HasBlock(content []byte, name string) bool {
	_, _, ok := findBlock(strings.Split(string(content), "\n"), name)
	return ok
}

func findBlock(lines []string, name string) (begin, end int, ok bool) {
	b, e := BlockMarkers(name)
	begin = -1
	for i, l := range lines {
		switch t := strings.TrimSpace(l); {
		case begin < 0 && t == b:
			begin = i
		case begin >= 0 && t == e:
			return begin, i, true
		}
	}
	return 0, 0, false
}

// InsertBlock adds an empty named block to a site file that has none, the way
// a site made before the block existed gets it. The block goes after the last
// of the panel's other blocks, or, failing that, right after the line that opens
// the server block. It reports false when the file has neither, so the caller
// can say what to add by hand.
func InsertBlock(content []byte, name string) ([]byte, bool) {
	lines := strings.Split(string(content), "\n")
	if _, _, ok := findBlock(lines, name); ok {
		return content, true
	}
	at := -1
	// The blocks before this one in blockOrder, the nearest first. A name the order
	// does not list (the PHP block) goes after the last listed block.
	before := len(blockOrder)
	for i, b := range blockOrder {
		if b == name {
			before = i
		}
	}
	for i := before - 1; i >= 0 && at < 0; i-- {
		if _, end, ok := findBlock(lines, blockOrder[i]); ok {
			at = end
		}
	}
	if at < 0 {
		for i, l := range lines {
			if t := strings.TrimSpace(l); t == "server {" || t == "server{" {
				at = i
				break
			}
		}
	}
	if at < 0 {
		return content, false
	}
	indent := lines[at][:len(lines[at])-len(strings.TrimLeft(lines[at], " \t"))]
	if strings.TrimSpace(lines[at]) == "server {" || strings.TrimSpace(lines[at]) == "server{" {
		indent += "    "
	}
	begin, end := BlockMarkers(name)
	out := append([]string{}, lines[:at+1]...)
	out = append(out, indent+begin, indent+end)
	out = append(out, lines[at+1:]...)
	return []byte(strings.Join(out, "\n")), true
}

// ReplaceBlock puts body between the named block's markers, indented like the
// begin marker, and reports whether the block was there. Everything outside the
// markers is returned byte for byte. A leading "# Managed by PB panel" comment
// of the body is dropped: the markers already say it.
func ReplaceBlock(content []byte, name string, body []byte) ([]byte, bool) {
	lines := strings.Split(string(content), "\n")
	begin, end, ok := findBlock(lines, name)
	if !ok {
		return content, false
	}
	indent := lines[begin][:len(lines[begin])-len(strings.TrimLeft(lines[begin], " \t"))]
	var inner []string
	for i, l := range strings.Split(strings.TrimRight(string(body), "\n"), "\n") {
		if i == 0 && strings.HasPrefix(l, "# Managed by PB panel") {
			continue
		}
		if strings.TrimSpace(l) == "" {
			inner = append(inner, "")
			continue
		}
		inner = append(inner, indent+l)
	}
	out := append([]string{}, lines[:begin+1]...)
	out = append(out, inner...)
	out = append(out, lines[end:]...)
	return []byte(strings.Join(out, "\n")), true
}
