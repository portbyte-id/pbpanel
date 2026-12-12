package nginx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"regexp"
	"strings"
)

// Maintenance mode (docs/design/maintenance-mode-plan.md). A site in maintenance
// answers 503 with Retry-After and a page. The panel owns three things for it: the
// `pb:maint` block of the site file, a geo file that says which addresses see the
// real site, and the page file. Nothing else in the site file is touched.

const (
	// MaintMaxPage is the largest custom page accepted, in bytes.
	MaintMaxPage = 256 << 10
	// MaintMaxAllow caps the address allow-list.
	MaintMaxAllow = 100
	// MaintMaxOpenPaths caps the paths that stay open during maintenance.
	MaintMaxOpenPaths = 20
	// MaintRetryAfter is the Retry-After value in seconds. Schedules (which
	// would give an end time) are not built yet, so it is a fixed hour.
	MaintRetryAfter = 3600
)

var (
	maintPathRE  = regexp.MustCompile(`^/[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*$`)
	maintTokenRE = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// MaintID is the short name a domain's maintenance variables use. A domain has
// dots, which nginx variable names cannot have; the hash of the domain keeps the
// name stable and unique per site.
func MaintID(domain string) string {
	sum := sha256.Sum256([]byte(domain))
	return hex.EncodeToString(sum[:6])
}

// MaintVar is the geo variable holding the site's per-address switch: 1 means
// "show maintenance", 0 means "let this address through".
func MaintVar(domain string) string { return "pb_maint_" + MaintID(domain) }

// MaintCookie is the cookie that carries a bypass token.
func MaintCookie(domain string) string { return "pb_maint_" + MaintID(domain) }

// CheckMaintAllow validates and normalises an address allow-list. Each entry is a
// single address or a CIDR range; single addresses come back with their full
// prefix so the geo file reads the same everywhere.
func CheckMaintAllow(raw []string) ([]string, error) {
	if len(raw) > MaintMaxAllow {
		return nil, fmt.Errorf("at most %d addresses or ranges", MaintMaxAllow)
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		s := strings.TrimSpace(r)
		if s == "" {
			continue
		}
		var canon string
		if strings.Contains(s, "/") {
			_, n, err := net.ParseCIDR(s)
			if err != nil {
				return nil, fmt.Errorf("%q is not a CIDR range", s)
			}
			canon = n.String()
		} else {
			ip := net.ParseIP(s)
			if ip == nil {
				return nil, fmt.Errorf("%q is not an IP address or CIDR range", s)
			}
			if v4 := ip.To4(); v4 != nil {
				canon = v4.String() + "/32"
			} else {
				canon = ip.String() + "/128"
			}
		}
		if !seen[canon] {
			seen[canon] = true
			out = append(out, canon)
		}
	}
	return out, nil
}

// CheckMaintOpenPaths validates the prefixes that stay open during maintenance.
// They are plain path segments only ([A-Za-z0-9_-]), so the regex nginx builds from
// them needs no escaping; a dot or a space is refused.
func CheckMaintOpenPaths(raw []string) ([]string, error) {
	if len(raw) > MaintMaxOpenPaths {
		return nil, fmt.Errorf("at most %d paths", MaintMaxOpenPaths)
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		s := strings.TrimSpace(r)
		if s == "" {
			continue
		}
		if len(s) > 200 || !maintPathRE.MatchString(s) {
			return nil, fmt.Errorf("%q must start with / and use only letters, digits, - and _ (the root cannot be left open)", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// CheckMaintPage refuses a custom page that is too large.
func CheckMaintPage(page string) error {
	if len(page) > MaintMaxPage {
		return fmt.Errorf("the page is larger than %d KiB", MaintMaxPage>>10)
	}
	return nil
}

// NewMaintToken returns a bypass token: 128 random bits in hex, from the caller's
// random source.
func NewMaintToken(random []byte) (string, error) {
	if len(random) != 16 {
		return "", errors.New("nginx: a maintenance token needs 16 random bytes")
	}
	return hex.EncodeToString(random), nil
}

// MaintConfig is everything one site's maintenance render needs.
type MaintConfig struct {
	Domain string
	// Active is whether maintenance is on for the site. A disabled site renders no
	// maintenance even when Active is set: disabled wins (plan D8).
	Active   bool
	Disabled bool
	// Allow is the address allow-list, normalised by CheckMaintAllow.
	Allow []string
	// OpenPaths are prefixes normalised by CheckMaintOpenPaths.
	OpenPaths []string
	// Token is the bypass token; it must match maintTokenRE when Active.
	Token string
	// RetryAfter is the Retry-After in seconds: the time left in a scheduled
	// window. Zero means MaintRetryAfter.
	RetryAfter int
}

// MaintRender is what a site's maintenance renders to: the server-level block, the
// http-level geo file, and the page nginx serves.
type MaintRender struct {
	Block []byte
	HTTP  []byte
	Page  []byte
}

// maintOffHTTP is the geo file content when maintenance is off: a comment, so the
// file exists and the include glob stays quiet.
func maintOffHTTP(domain string) []byte {
	return []byte("# Managed by PB panel: maintenance is off for " + domain + ".\n")
}

// RenderMaint renders a site's maintenance files. page is the custom page, or nil
// for the built-in one. When the site is not in maintenance (off, or disabled), the
// block is empty and the geo file is a comment.
func (p Paths) RenderMaint(c MaintConfig, page []byte) (MaintRender, error) {
	if c.Domain == "" {
		return MaintRender{}, errors.New("nginx: maintenance needs a domain")
	}
	if len(page) > MaintMaxPage {
		return MaintRender{}, fmt.Errorf("nginx: maintenance page: %w", CheckMaintPage(string(page)))
	}
	on := c.Active && !c.Disabled
	if !on {
		return MaintRender{HTTP: maintOffHTTP(c.Domain)}, nil
	}
	if !maintTokenRE.MatchString(c.Token) {
		return MaintRender{}, errors.New("nginx: maintenance needs a bypass token of 32 hex digits")
	}
	allow, err := CheckMaintAllow(c.Allow)
	if err != nil {
		return MaintRender{}, fmt.Errorf("nginx: maintenance allow-list: %w", err)
	}
	open, err := CheckMaintOpenPaths(c.OpenPaths)
	if err != nil {
		return MaintRender{}, fmt.Errorf("nginx: maintenance open paths: %w", err)
	}
	if len(page) == 0 {
		page = DefaultMaintPage(c.Domain)
	}
	v, ck := MaintVar(c.Domain), MaintCookie(c.Domain)

	var geo bytes.Buffer
	fmt.Fprintf(&geo, "# Managed by PB panel: maintenance addresses for %s. Rewritten on every change.\n", c.Domain)
	fmt.Fprintf(&geo, "geo $%s {\n    default 1;\n", v)
	for _, a := range allow {
		fmt.Fprintf(&geo, "    %s 0;\n", a)
	}
	geo.WriteString("}\n")

	var b bytes.Buffer
	// Server level only: the if/set/return/rewrite forms are safe here. Anything
	// that needs add_header or a cookie lives in a location (R1 in the plan).
	fmt.Fprintf(&b, "set $pb_maint_hit 0;\n")
	fmt.Fprintf(&b, "set $pb_maint $%s;\n", v)
	fmt.Fprintf(&b, "if ($cookie_%s = \"%s\") { set $pb_maint 0; }\n", ck, c.Token)
	fmt.Fprintf(&b, "if ($uri ~ \"^/\\.well-known/acme-challenge/\") { set $pb_maint 0; }\n")
	if len(open) > 0 {
		fmt.Fprintf(&b, "if ($uri ~ \"^(%s)(/|$)\") { set $pb_maint 0; }\n", strings.Join(open, "|"))
	}
	fmt.Fprintf(&b, "if ($arg_pb_bypass = \"%s\") { rewrite ^ /.pb-maint-bypass last; }\n", c.Token)
	fmt.Fprintf(&b, "if ($pb_maint = 1) { set $pb_maint_hit 1; return 503; }\n")
	fmt.Fprintf(&b, "error_page 503 @pb_maint;\n")
	fmt.Fprintf(&b, "location = /.pb-maint-bypass {\n")
	fmt.Fprintf(&b, "    add_header Set-Cookie \"%s=%s; Path=/; Max-Age=86400; HttpOnly; Secure; SameSite=Lax\" always;\n", ck, c.Token)
	fmt.Fprintf(&b, "    return 302 /;\n}\n")
	fmt.Fprintf(&b, "location @pb_maint {\n")
	// A 503 from the application itself (not from this block) keeps its own answer.
	fmt.Fprintf(&b, "    if ($pb_maint_hit = 0) { return 503; }\n")
	fmt.Fprintf(&b, "    root %s;\n", p.MaintDir())
	fmt.Fprintf(&b, "    try_files /%s.html =503;\n", c.Domain)
	retry := c.RetryAfter
	if retry <= 0 {
		retry = MaintRetryAfter
	}
	fmt.Fprintf(&b, "    add_header Retry-After %d always;\n", retry)
	fmt.Fprintf(&b, "    add_header Cache-Control \"no-store\" always;\n}\n")

	return MaintRender{Block: b.Bytes(), HTTP: geo.Bytes(), Page: page}, nil
}

var maintPageTmpl = template.Must(template.New("maint").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{.}} is under maintenance</title>
<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:grid;place-items:center;background:#f6f6f4;color:#222}main{max-width:32rem;padding:2rem;text-align:center}</style>
</head>
<body><main><h1>Under maintenance</h1><p>{{.}} is being updated and will be back shortly.</p></main></body>
</html>
`))

// DefaultMaintPage is the built-in maintenance page for a domain. The name is
// escaped by html/template.
func DefaultMaintPage(domain string) []byte {
	var b bytes.Buffer
	if err := maintPageTmpl.Execute(&b, domain); err != nil {
		// The template has no fallible parts; a failure here is a programming error.
		panic(err)
	}
	return b.Bytes()
}
