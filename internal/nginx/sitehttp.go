package nginx

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The redirect and header rules render to three things. The maps (one file per
// site, in SiteHTTPDir, read at http level) hold the lookups. The redirects block
// and the headers block (server level, in the site file) hold the directives
// that use them. Every variable name carries a 6-hex digest of the domain, so two
// sites in one http context never share one.

// codeOrder is the fixed order the redirect `if` lines are written in.
var codeOrder = []int{301, 302, 307, 308}

// siteStem is the 6-hex digest of a domain that names the site's variables.
func siteStem(domain string) string {
	sum := sha256.Sum256([]byte(domain))
	return hex.EncodeToString(sum[:])[:6]
}

// redirectVar is the variable that holds the target of the rules answering code.
func redirectVar(stem string, code int) string { return fmt.Sprintf("pb_r_%s_%d", stem, code) }

// keepVar is the variable that holds the query-string suffix of those rules.
func keepVar(stem string, code int) string { return fmt.Sprintf("pb_k_%s_%d", stem, code) }

// corsVar is the variable that echoes an allowed origin.
func corsVar(stem string) string { return "pb_cors_" + stem }

// headerVar is the variable of a custom header limited to a path prefix: the
// value on the matching paths, empty (so not sent) elsewhere.
func headerVar(stem string, i int) string { return fmt.Sprintf("pb_h_%s_%d", stem, i) }

// aliasVar is the per-request flag of the alias redirect. It is a server-level
// variable, so a fixed name is safe: each server block has its own.
const aliasVar = "pb_alias"

// aliasRule returns the condition and target host of the alias redirect, or ""
// when the site has none.
func aliasRule(domain, mode string) (cond, host string, err error) {
	switch mode {
	case "", AliasOff:
		return "", "", nil
	case AliasToPrimary:
		return `$host != "` + domain + `"`, domain, nil
	case AliasWWWToApex:
		if strings.HasPrefix(domain, "www.") {
			return "", "", errors.New("nginx: www_to_apex needs a site whose primary name is the apex, not " + domain)
		}
		return `$host = "www.` + domain + `"`, domain, nil
	case AliasApexToWWW:
		if strings.HasPrefix(domain, "www.") {
			return "", "", errors.New("nginx: apex_to_www needs a site whose primary name is the apex, not " + domain)
		}
		return `$host = "` + domain + `"`, "www." + domain, nil
	}
	return "", "", fmt.Errorf("nginx: unknown alias redirect %q", mode)
}

// mapKey is the quoted key of a rule in its map. An exact rule is the path; a
// prefix rule is a regex that matches the path and what follows it at a segment
// boundary, and the value gets the rest back through $1; a regex rule is the
// expression as written. Quoting keeps `;`, `{` and `}` out of nginx's reach.
func mapKey(r Redirect) string {
	switch r.Kind {
	case RedirectPrefix:
		return `"~^` + regexp.QuoteMeta(r.Source) + `(/.*)?$"`
	case RedirectRegex:
		return `"~` + r.Source + `"`
	}
	return `"` + r.Source + `"`
}

// mapValue is the target a rule's map returns. A prefix rule appends the rest of
// the path, which the key captured.
func mapValue(r Redirect) string {
	if r.Kind == RedirectPrefix {
		return r.Target + "$1"
	}
	return r.Target
}

// RenderSiteHTTP renders a site's http-context file: the redirect maps grouped
// by status code, the CORS origin echo and the path-limited header values. A
// site with none of them gets a comment-only file, so the include glob has
// nothing to read for it.
func (p Paths) RenderSiteHTTP(domain string, redirects []Redirect, h HeaderConfig, hasCert bool) ([]byte, error) {
	if err := safeToken("domain", domain); err != nil {
		return nil, err
	}
	rules, err := CheckRedirects(redirects)
	if err != nil {
		return nil, err
	}
	h, err = CheckHeaders(h, hasCert)
	if err != nil {
		return nil, err
	}
	stem := siteStem(domain)
	var b strings.Builder
	fmt.Fprintf(&b, "# Managed by PB panel (redirect and header maps for %s). Rewritten on every save; edit the rules in the panel.\n", domain)
	for _, code := range codeOrder {
		var targets, keeps []string
		for _, r := range rules {
			if r.Code != code {
				continue
			}
			targets = append(targets, fmt.Sprintf("    %s \"%s\";", mapKey(r), mapValue(r)))
			if r.KeepQuery {
				keeps = append(keeps, fmt.Sprintf("    %s \"$is_args$args\";", mapKey(r)))
			}
		}
		if len(targets) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\nmap $uri $%s {\n    default \"\";\n%s\n}\n", redirectVar(stem, code), strings.Join(targets, "\n"))
		fmt.Fprintf(&b, "\nmap $uri $%s {\n    default \"\";\n%s\n}\n", keepVar(stem, code), strings.Join(keeps, "\n"))
	}
	if origins := h.CORS.Origins; len(origins) > 0 && !hasWildcard(origins) {
		lines := make([]string, 0, len(origins))
		for _, o := range origins {
			lines = append(lines, fmt.Sprintf("    \"%s\" \"%s\";", o, o))
		}
		fmt.Fprintf(&b, "\nmap $http_origin $%s {\n    default \"\";\n%s\n}\n", corsVar(stem), strings.Join(lines, "\n"))
	}
	for i, c := range h.Custom {
		if c.Path == "" {
			continue
		}
		fmt.Fprintf(&b, "\nmap $uri $%s {\n    default \"\";\n    \"~^%s(/|$)\" \"%s\";\n}\n",
			headerVar(stem, i+1), regexp.QuoteMeta(c.Path), c.Value)
	}
	return []byte(b.String()), nil
}

// hasWildcard reports whether the origin list is "*", which is sent as is.
func hasWildcard(origins []string) bool {
	return slices.Contains(origins, "*")
}

// RenderRedirectsBlock renders the body of a site's redirects block: the alias
// redirect first (it is the rule that sends every alias to the primary name), then
// one `if` per status code that has rules.
func RenderRedirectsBlock(domain string, redirects []Redirect, h HeaderConfig) ([]byte, error) {
	if err := safeToken("domain", domain); err != nil {
		return nil, err
	}
	rules, err := CheckRedirects(redirects)
	if err != nil {
		return nil, err
	}
	h, err = CheckHeaders(h, true)
	if err != nil {
		return nil, err
	}
	cond, host, err := aliasRule(domain, h.AliasRedirect)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("# Managed by PB panel (redirects). Rewritten on every save; the rules live in the panel.\n")
	if cond != "" {
		// The ACME path is exempted the way tls.conf exempts it: nginx has no
		// "and", so the flag is set, then cleared for the challenge path.
		fmt.Fprintf(&b, "set $%s \"\";\nif (%s) {\n    set $%s 1;\n}\n", aliasVar, cond, aliasVar)
		fmt.Fprintf(&b, "if ($uri ~ ^/\\.well-known/acme-challenge/) {\n    set $%s \"\";\n}\n", aliasVar)
		fmt.Fprintf(&b, "if ($%s) {\n    return 301 $scheme://%s$request_uri;\n}\n", aliasVar, host)
	}
	stem := siteStem(domain)
	present := make(map[int]bool)
	for _, r := range rules {
		present[r.Code] = true
	}
	for _, code := range codeOrder {
		if !present[code] {
			continue
		}
		v := redirectVar(stem, code)
		fmt.Fprintf(&b, "if ($%s) {\n    return %d $%s$%s;\n}\n", v, code, v, keepVar(stem, code))
	}
	return []byte(b.String()), nil
}

// RenderHeadersBlock renders the body of a site's headers block: the security
// preset, the CSP, the CORS answer and preflight, the custom headers, and the
// backend's copies of the same headers hidden so the panel's value is the only
// one. hasCert says whether HSTS may be sent.
func RenderHeadersBlock(domain string, h HeaderConfig, hasCert bool) ([]byte, error) {
	if err := safeToken("domain", domain); err != nil {
		return nil, err
	}
	h, err := CheckHeaders(h, hasCert)
	if err != nil {
		return nil, err
	}
	stem := siteStem(domain)
	var lines []string
	var hide []string
	add := func(name, value string) {
		lines = append(lines, fmt.Sprintf("add_header %s \"%s\" always;", name, value))
		hide = append(hide, name)
	}
	addVar := func(name, variable string) {
		lines = append(lines, fmt.Sprintf("add_header %s $%s always;", name, variable))
		hide = append(hide, name)
	}
	if h.Security.Enabled {
		add("X-Content-Type-Options", "nosniff")
		add("Referrer-Policy", "strict-origin-when-cross-origin")
		add("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if h.Security.Frame != "" {
			add("X-Frame-Options", h.Security.Frame)
		}
	}
	if h.Security.HSTS && hasCert {
		add("Strict-Transport-Security", HSTSValue)
	}
	if h.CSP.Policy != "" {
		name := "Content-Security-Policy"
		if h.CSP.ReportOnly {
			name += "-Report-Only"
		}
		add(name, h.CSP.Policy)
	}
	if len(h.CORS.Origins) > 0 {
		if hasWildcard(h.CORS.Origins) {
			add("Access-Control-Allow-Origin", "*")
		} else {
			addVar("Access-Control-Allow-Origin", corsVar(stem))
		}
		if h.CORS.Credentials {
			add("Access-Control-Allow-Credentials", "true")
		}
		add("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
		addVar("Access-Control-Allow-Headers", "http_access_control_request_headers")
		// Vary is not hidden from the backend: its own Vary values still matter.
		lines = append(lines, "add_header Vary Origin always;")
		lines = append(lines, "if ($request_method = OPTIONS) {\n    return 204;\n}")
	}
	for i, c := range h.Custom {
		if c.Path == "" {
			add(c.Name, c.Value)
			continue
		}
		// A path-limited header is not hidden from the backend: the backend's copy
		// still stands on every other path.
		lines = append(lines, fmt.Sprintf("add_header %s $%s always;", c.Name, headerVar(stem, i+1)))
	}
	var b strings.Builder
	b.WriteString("# Managed by PB panel (response headers). Rewritten on every save; the values live in the panel.\n")
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	seen := make(map[string]bool, len(hide))
	var names []string
	for _, n := range hide {
		if !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "proxy_hide_header %s;\nfastcgi_hide_header %s;\n", n, n)
	}
	return []byte(b.String()), nil
}
