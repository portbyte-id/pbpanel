package nginx

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// RedirectKind is how a redirect rule matches the request path.
type RedirectKind string

// Redirect kinds. An exact rule matches the path alone; a prefix rule matches
// the path and everything under it, and passes the rest on to the target; a regex
// rule matches with a Go-compatible (PCRE-subset) expression and may use $1..$9
// in its target.
const (
	RedirectExact  RedirectKind = "exact"
	RedirectPrefix RedirectKind = "prefix"
	RedirectRegex  RedirectKind = "regex"
)

// MaxRedirects is the most redirect rules one site may hold. A larger import is
// refused, not truncated.
const MaxRedirects = 10000

// MaxRedirectNote is the longest note a rule may carry, in bytes.
const MaxRedirectNote = 200

// redirectCodes are the status codes a rule may answer with. nginx `return` needs
// a literal code, so the renderer groups rules by code.
var redirectCodes = map[int]bool{301: true, 302: true, 307: true, 308: true}

// Redirect is one redirect rule of a site.
type Redirect struct {
	Kind RedirectKind `json:"kind"`
	// Source is the path (exact, prefix) or the expression (regex) to match.
	Source string `json:"source"`
	// Target is a path or an http(s) URL to send the request to.
	Target string `json:"target"`
	Code   int    `json:"code"`
	// KeepQuery appends the request's query string to the target.
	KeepQuery bool   `json:"keep_query"`
	Note      string `json:"note"`
}

// CheckError says which row and field of a rule set or header set is wrong. Row is
// the 1-based row of a list or CSV import, 0 when the error is not about a row.
type CheckError struct {
	Row   int
	Field string
	Msg   string
}

func (e *CheckError) Error() string {
	if e.Row > 0 {
		return fmt.Sprintf("row %d: %s: %s", e.Row, e.Field, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Msg)
}

func checkErr(row int, field, format string, args ...any) error {
	return &CheckError{Row: row, Field: field, Msg: fmt.Sprintf(format, args...)}
}

// AsCheckError returns the CheckError inside err, if there is one.
func AsCheckError(err error) (*CheckError, bool) {
	var ce *CheckError
	if errors.As(err, &ce) {
		return ce, true
	}
	return nil, false
}

// safeURLChars are the bytes a path or URL target may carry without quoting
// trouble in nginx: unreserved characters, the sub-delimiters that appear in
// paths, and a percent sign for an encoded byte. Quotes, semicolons, braces,
// backslashes, spaces and the dollar sign (outside a capture) are refused.
const safeURLChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~/:@!&,=+%"

// safeSourceChars are the bytes an exact or prefix source may carry. A percent
// sign is not one of them: nginx matches the decoded path, so an encoded source
// would never match.
const safeSourceChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~/:@!&,=+"

func onlyChars(s, allowed string) bool {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune(allowed, rune(s[i])) {
			return false
		}
	}
	return true
}

// captureRef matches a $1..$9 capture reference in a regex rule's target.
var captureRef = regexp.MustCompile(`\$[1-9]`)

// CheckRedirects validates a whole rule set and returns a normalised copy. The
// order of the input is kept: it is the order nginx tries the regex rules in. An
// error names the first row that is wrong.
func CheckRedirects(in []Redirect) ([]Redirect, error) {
	if len(in) > MaxRedirects {
		return nil, checkErr(0, "redirects", "at most %d rules a site", MaxRedirects)
	}
	out := make([]Redirect, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i, r := range in {
		c, err := checkRedirect(i+1, r)
		if err != nil {
			return nil, err
		}
		key := string(c.Kind) + "\x00" + c.Source
		if seen[key] {
			return nil, checkErr(i+1, "source", "%s is listed twice as a %s rule", c.Source, c.Kind)
		}
		seen[key] = true
		out = append(out, c)
	}
	// Two exact rules that send each other around are a loop the panel can see
	// without a request. A loop through a prefix or regex rule is only found by the
	// check endpoint, as the plan says.
	back := make(map[string]string)
	for _, r := range out {
		if r.Kind == RedirectExact && strings.HasPrefix(r.Target, "/") {
			back[r.Source] = r.Target
		}
	}
	for i, r := range out {
		if r.Kind != RedirectExact || !strings.HasPrefix(r.Target, "/") {
			continue
		}
		if next, ok := back[r.Target]; ok && next == r.Source {
			return nil, checkErr(i+1, "target", "%s and %s send each other around", r.Source, r.Target)
		}
	}
	return out, nil
}

func checkRedirect(row int, r Redirect) (Redirect, error) {
	switch r.Kind {
	case RedirectExact, RedirectPrefix, RedirectRegex:
	default:
		return r, checkErr(row, "kind", "choose exact, prefix or regex")
	}
	if !redirectCodes[r.Code] {
		return r, checkErr(row, "code", "choose 301, 302, 307 or 308")
	}
	if len(r.Note) > MaxRedirectNote {
		return r, checkErr(row, "note", "at most %d bytes", MaxRedirectNote)
	}
	for _, c := range r.Note {
		if c < 0x20 || c == 0x7f {
			return r, checkErr(row, "note", "may not contain control characters")
		}
	}
	r.Note = strings.TrimSpace(r.Note)
	src := strings.TrimSpace(r.Source)
	var err error
	switch r.Kind {
	case RedirectRegex:
		err = checkRegex(src)
	default:
		src, err = checkSourcePath(src, r.Kind)
	}
	if err != nil {
		return r, checkErr(row, "source", "%v", err)
	}
	r.Source = src
	tgt, err := checkTarget(strings.TrimSpace(r.Target), r.Kind)
	if err != nil {
		return r, checkErr(row, "target", "%v", err)
	}
	r.Target = tgt
	if r.Kind != RedirectRegex && r.Target == r.Source {
		return r, checkErr(row, "target", "is the same as the source; the rule would loop")
	}
	return r, nil
}

// checkSourcePath validates an exact or prefix source: a clean absolute path with
// no trailing slash (except "/" itself, which a prefix rule may not use, since it
// would take the whole site).
func checkSourcePath(p string, kind RedirectKind) (string, error) {
	switch {
	case p == "":
		return "", errors.New("is required")
	case !strings.HasPrefix(p, "/"):
		return "", fmt.Errorf("%q must start with /", p)
	case path.Clean(p) != p && p != "/":
		return "", fmt.Errorf("%q must be a clean path with no . or .. segments", p)
	case p != "/" && strings.HasSuffix(p, "/"):
		return "", fmt.Errorf("%q must not end with /", p)
	case kind == RedirectPrefix && p == "/":
		return "", errors.New("a prefix rule on / would send the whole site; use a regex rule for part of it")
	case !onlyChars(p, safeSourceChars):
		return "", fmt.Errorf("%q has a character a path rule cannot match (use a regex rule)", p)
	}
	return p, nil
}

// checkRegex validates a regex rule's source. The expression is compiled with
// Go's regexp, so an expression Go refuses is refused here; nginx reads it with
// PCRE, which has more syntax, so a Go-only expression is a stricter subset. The
// characters that would end or break the nginx map key are refused outright.
func checkRegex(s string) error {
	switch {
	case s == "":
		return errors.New("is required")
	case strings.HasPrefix(s, "~"):
		return errors.New("must not start with ~: the panel adds it")
	case strings.ContainsAny(s, "\"';{}"):
		return errors.New("may not contain quotes, ;, { or }")
	case strings.ContainsAny(s, " \t\r\n"):
		return errors.New("may not contain spaces")
	case len(s) > 500:
		return errors.New("is longer than 500 bytes")
	}
	if _, err := regexp.Compile(s); err != nil {
		return fmt.Errorf("is not a valid regular expression: %v", err)
	}
	return nil
}

// checkTarget validates a rule's target. A regex target may carry $1..$9; any
// other $ is refused, because nginx would expand it.
func checkTarget(t string, kind RedirectKind) (string, error) {
	if t == "" {
		return "", errors.New("is required")
	}
	rest := t
	if kind == RedirectRegex {
		rest = captureRef.ReplaceAllString(t, "")
	}
	if strings.Contains(rest, "$") {
		if kind == RedirectRegex {
			return "", errors.New("may use only $1 to $9 for captures")
		}
		return "", errors.New("may not contain $: a rule's target is a fixed path or URL")
	}
	if strings.ContainsAny(rest, "?#") {
		return "", errors.New("may not contain ? or #: keep the query string with the keep-query setting instead")
	}
	switch {
	case strings.HasPrefix(t, "/"):
		if !onlyChars(rest, safeURLChars) {
			return "", fmt.Errorf("%q has a character nginx cannot write unquoted", t)
		}
		if strings.Contains(rest, "//") {
			return "", fmt.Errorf("%q has an empty path segment", t)
		}
		return t, nil
	case strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://"):
		u, err := url.Parse(rest)
		if err != nil || u.Host == "" || u.User != nil {
			return "", fmt.Errorf("%q is not a valid http or https URL", t)
		}
		if !onlyChars(rest, safeURLChars) {
			return "", fmt.Errorf("%q has a character nginx cannot write unquoted", t)
		}
		return t, nil
	}
	return "", fmt.Errorf("%q must start with / or with http:// or https://", t)
}
