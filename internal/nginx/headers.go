package nginx

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Alias redirect modes: what a request for an alias name gets.
const (
	AliasOff       = "off"
	AliasToPrimary = "to_primary"
	AliasWWWToApex = "www_to_apex"
	AliasApexToWWW = "apex_to_www"
)

// Frame options the security preset may send.
const (
	FrameDeny       = "DENY"
	FrameSameOrigin = "SAMEORIGIN"
)

// MaxCustomHeaders is the most custom headers one site may carry.
const MaxCustomHeaders = 50

// MaxCSP is the longest Content-Security-Policy value, in bytes.
const MaxCSP = 4096

// Security is the security preset. Enabled sends X-Content-Type-Options,
// Referrer-Policy and Permissions-Policy, plus X-Frame-Options when Frame is set.
// HSTS is separate: it is sent only by a site that has a certificate, and its
// value is the same for every site.
type Security struct {
	Enabled bool   `json:"enabled"`
	HSTS    bool   `json:"hsts"`
	Frame   string `json:"frame"`
}

// CSP is the Content-Security-Policy header. ReportOnly sends the report-only
// header instead, which logs violations without blocking them.
type CSP struct {
	Policy     string `json:"policy"`
	ReportOnly bool   `json:"report_only"`
}

// CORS answers cross-origin requests from the listed origins. "*" allows any
// origin and may not be combined with Credentials. The methods and request
// headers a preflight may use are fixed for v1; a preflight echoes the headers
// the browser asks for, from any origin, which a browser only honours for an
// allowed origin.
type CORS struct {
	Origins     []string `json:"origins"`
	Credentials bool     `json:"credentials"`
}

// CustomHeader is a header the operator names. Path, when set, limits the header
// to a path prefix; empty or "/" sends it on every path.
type CustomHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Path  string `json:"path"`
}

// HeaderConfig is a site's response headers and its alias redirect, as stored.
type HeaderConfig struct {
	AliasRedirect string         `json:"alias_redirect"`
	Security      Security       `json:"security"`
	CSP           CSP            `json:"csp"`
	CORS          CORS           `json:"cors"`
	Custom        []CustomHeader `json:"custom"`
}

// Names the panel sends itself. A custom header may not repeat one of them.
var presetHeaders = map[string]bool{
	"strict-transport-security":           true,
	"x-content-type-options":              true,
	"referrer-policy":                     true,
	"permissions-policy":                  true,
	"x-frame-options":                     true,
	"content-security-policy":             true,
	"content-security-policy-report-only": true,
	"access-control-allow-origin":         true,
	"access-control-allow-credentials":    true,
	"access-control-allow-methods":        true,
	"access-control-allow-headers":        true,
	"vary":                                true,
	"alt-svc":                             true,
}

// deniedHeaders are names a custom header may never set: they belong to the
// connection or the framing, and a wrong value breaks the response.
var deniedHeaders = map[string]bool{
	"set-cookie":        true,
	"content-length":    true,
	"transfer-encoding": true,
	"connection":        true,
	"host":              true,
	"server":            true,
}

// HSTSValue is what the HSTS header says. Preload and includeSubDomains are not
// offered: both reach every subdomain and are hard to undo.
const HSTSValue = "max-age=31536000"

// CheckHeaders validates a header configuration and returns its normalised copy.
// hasCert says whether the site has a certificate, which HSTS needs.
func CheckHeaders(c HeaderConfig, hasCert bool) (HeaderConfig, error) {
	switch c.AliasRedirect {
	case "":
		c.AliasRedirect = AliasOff
	case AliasOff, AliasToPrimary, AliasWWWToApex, AliasApexToWWW:
	default:
		return c, checkErr(0, "alias_redirect", "choose off, to_primary, www_to_apex or apex_to_www")
	}
	switch c.Security.Frame {
	case "", FrameDeny, FrameSameOrigin:
	default:
		return c, checkErr(0, "security.frame", "choose DENY or SAMEORIGIN")
	}
	if c.Security.HSTS && !hasCert {
		return c, checkErr(0, "security.hsts", "needs a certificate: HSTS tells browsers to use HTTPS only")
	}
	csp, err := checkCSP(c.CSP.Policy)
	if err != nil {
		return c, checkErr(0, "csp.policy", "%v", err)
	}
	c.CSP.Policy = csp
	if c.CSP.Policy == "" && c.CSP.ReportOnly {
		return c, checkErr(0, "csp.report_only", "needs a policy")
	}
	origins, err := checkOrigins(c.CORS.Origins)
	if err != nil {
		return c, checkErr(0, "cors.origins", "%v", err)
	}
	c.CORS.Origins = origins
	if c.CORS.Credentials && len(origins) == 0 {
		return c, checkErr(0, "cors.credentials", "needs at least one origin")
	}
	for _, o := range origins {
		if o == "*" && c.CORS.Credentials {
			return c, checkErr(0, "cors.origins", "* may not be combined with credentials; list the origins")
		}
	}
	if len(c.Custom) > MaxCustomHeaders {
		return c, checkErr(0, "custom", "at most %d custom headers a site", MaxCustomHeaders)
	}
	seen := make(map[string]bool, len(c.Custom))
	out := make([]CustomHeader, 0, len(c.Custom))
	for i, h := range c.Custom {
		row := i + 1
		name := strings.TrimSpace(h.Name)
		lower := strings.ToLower(name)
		switch {
		case name == "":
			return c, checkErr(row, "name", "is required")
		case !headerNameOK(name):
			return c, checkErr(row, "name", "%q may contain only letters, digits and hyphens", name)
		case deniedHeaders[lower]:
			return c, checkErr(row, "name", "%s is set by the connection or by nginx; the panel will not send it", name)
		case presetHeaders[lower]:
			return c, checkErr(row, "name", "%s is set by the security, CSP or CORS settings above; use those", name)
		case seen[lower]:
			return c, checkErr(row, "name", "%s is listed twice", name)
		}
		seen[lower] = true
		if err := checkHeaderValue(h.Value); err != nil {
			return c, checkErr(row, "value", "%v", err)
		}
		p, err := checkHeaderPath(h.Path)
		if err != nil {
			return c, checkErr(row, "path", "%v", err)
		}
		out = append(out, CustomHeader{Name: name, Value: h.Value, Path: p})
	}
	c.Custom = out
	return c, nil
}

// headerNameOK is the token a header name may use here: letters, digits and
// hyphens. The restriction is wider than RFC 7230 needs, and it keeps the name
// safe to write bare into a directive and into a variable name.
func headerNameOK(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}

// checkHeaderValue accepts printable ASCII that nginx reads unchanged inside a
// double-quoted string: no quote, backslash or dollar sign, and no spaces at the
// ends (nginx keeps them, the browser does not, so the operator would see a
// difference nothing explains).
func checkHeaderValue(v string) error {
	switch {
	case v == "":
		return errors.New("is required; an empty header is not sent")
	case len(v) > 1024:
		return errors.New("is longer than 1024 bytes")
	case v != strings.TrimSpace(v):
		return errors.New("may not start or end with a space")
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' || c == '$' {
			return fmt.Errorf("may contain only printable ASCII without quotes, backslashes or $ (found %q)", c)
		}
	}
	return nil
}

// checkHeaderPath validates a custom header's path limit and returns its canonical
// form: "" for every path, otherwise a clean absolute prefix.
func checkHeaderPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "", nil
	}
	if _, err := checkSourcePath(p, RedirectPrefix); err != nil {
		return "", err
	}
	return p, nil
}

// checkCSP validates the policy text. It is free text, so the check is only that
// it can sit inside a quoted nginx value.
func checkCSP(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if len(p) > MaxCSP {
		return "", fmt.Errorf("is longer than %d bytes", MaxCSP)
	}
	return p, checkHeaderValue(p)
}

// checkOrigins validates CORS origins and returns them in their given order without
// duplicates. An origin is "*" or scheme://host[:port], with no path, query or
// trailing slash.
func checkOrigins(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		if o != "*" {
			u, err := url.Parse(o)
			switch {
			case err != nil || (u.Scheme != "http" && u.Scheme != "https"):
				return nil, fmt.Errorf("%q must be http:// or https:// and a host", raw)
			case u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
				return nil, fmt.Errorf("%q must be only scheme, host and optional port", raw)
			case !onlyChars(o, safeURLChars):
				return nil, fmt.Errorf("%q has a character nginx cannot write unquoted", raw)
			}
		}
		if seen[o] {
			continue
		}
		seen[o] = true
		out = append(out, o)
	}
	return out, nil
}

// Empty reports whether the configuration sends nothing at all: no alias
// redirect, no preset, no CSP, no CORS and no custom header. The site file then
// needs no headers or redirects block, and an existing one is left empty.
func (c HeaderConfig) Empty() bool {
	return (c.AliasRedirect == "" || c.AliasRedirect == AliasOff) &&
		c.Security == (Security{}) && c.CSP == (CSP{}) &&
		len(c.CORS.Origins) == 0 && !c.CORS.Credentials && len(c.Custom) == 0
}

// InheritanceWarnings lists the locations of a site file that set their own
// add_header. nginx does not pass the server-level headers into such a location,
// so the site's headers stop there (the trap in redirects-headers-plan §2). The
// scan is a line match, not a parse: lines inside the panel's blocks are skipped,
// a location is a line that opens with `location` and ends with `{`, and a line
// that is just `}` closes the innermost open block. A location it cannot follow
// is left out rather than guessed at.
func InheritanceWarnings(content []byte) []string {
	type scope struct {
		location  string
		addHeader *bool
	}
	var (
		stack   []scope
		flagged []string
		inBlock bool
	)
	for _, raw := range strings.Split(string(content), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "# >>> pb:"):
			inBlock = true
			continue
		case strings.HasPrefix(line, "# <<< pb:"):
			inBlock = false
			continue
		case inBlock || line == "" || strings.HasPrefix(line, "#"):
			continue
		}
		if strings.HasPrefix(line, "}") {
			if n := len(stack); n > 0 {
				if top := stack[n-1]; top.location != "" && top.addHeader != nil && *top.addHeader {
					flagged = append(flagged, top.location)
				}
				stack = stack[:n-1]
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "}"))
		}
		if strings.HasPrefix(line, "add_header ") {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].location != "" {
					*stack[i].addHeader = true
					break
				}
			}
		}
		if strings.HasSuffix(line, "{") {
			s := scope{addHeader: new(bool)}
			if strings.HasPrefix(line, "location ") {
				s.location = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "location "), "{"))
				if s.location == "" {
					s.location = "(unnamed)"
				}
			}
			stack = append(stack, s)
		}
	}
	out := make([]string, 0, len(flagged))
	for _, name := range flagged {
		out = append(out, fmt.Sprintf("location %s sets its own add_header, so the site's headers do not reach it; move that header to the server level, or repeat the site's headers inside the location", name))
	}
	return out
}
