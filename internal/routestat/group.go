// Package routestat turns parsed access-log requests into per-route and
// slowest-request aggregates. It has no storage of its own: the metrics package
// flushes what it holds. See docs/design/slow-requests-plan.md (D2, D4, D5).
package routestat

import (
	"net"
	"strings"
	"unicode/utf8"
)

// MaxRouteBytes caps one route name. A longer one is cut and marked with an
// ellipsis, so a pathological URL cannot bloat a row.
const MaxRouteBytes = 200

// MaxSegments is how many path segments a route keeps; deeper paths collapse
// into "/…" after the sixth.
const MaxSegments = 6

// OtherRoute is the name of the row that holds every route evicted from the
// bounded per-hour table, so totals stay exact.
const OtherRoute = "(other)"

// Pattern is an operator-written route rule. Match is a path prefix, optionally
// ending in "/*" (the star is dropped: "/blog/*" matches "/blog/x" and
// "/blog/a/b"). Route is the name given to every matching path.
type Pattern struct {
	Match string
	Route string
}

// staticExt are asset extensions that group per extension ("*.css") so that
// static files do not crowd pages out of the route table.
var staticExt = map[string]bool{
	"css": true, "js": true, "map": true, "png": true, "jpg": true, "jpeg": true,
	"gif": true, "svg": true, "webp": true, "avif": true, "ico": true, "woff": true,
	"woff2": true, "ttf": true, "eot": true, "mp4": true, "webm": true, "mp3": true,
}

// StripQuery removes the query string and fragment from a request target.
func StripQuery(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if path == "" {
		return "/"
	}
	return path
}

// Route groups a request target into a route name (D2). Patterns run first, in
// order; then static extensions; then each segment is normalised: all digits
// become ":n", UUIDs ":uuid", hex of 16 or more characters ":hex", and
// token-like strings of 20 or more characters with both letters and digits
// ":tok". Paths deeper than MaxSegments collapse into "/…".
func Route(path string, patterns []Pattern) string {
	path = StripQuery(path)
	for _, p := range patterns {
		m := strings.TrimSuffix(p.Match, "*")
		if m != "" && strings.HasPrefix(path, m) && p.Route != "" {
			return capRoute(p.Route)
		}
	}
	if ext, ok := staticExtOf(path); ok {
		return "*." + ext
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	collapsed := false
	if len(segs) > MaxSegments {
		segs = segs[:MaxSegments]
		collapsed = true
	}
	for i, s := range segs {
		segs[i] = normaliseSegment(s)
	}
	out := "/" + strings.Join(segs, "/")
	if collapsed {
		out += "/…"
	}
	return capRoute(out)
}

func staticExtOf(path string) (string, bool) {
	last := path[strings.LastIndexByte(path, '/')+1:]
	dot := strings.LastIndexByte(last, '.')
	if dot <= 0 || dot == len(last)-1 {
		return "", false
	}
	ext := strings.ToLower(last[dot+1:])
	return ext, staticExt[ext]
}

func normaliseSegment(s string) string {
	switch {
	case s == "":
		return s
	case allDigits(s):
		return ":n"
	case isUUID(s):
		return ":uuid"
	case len(s) >= 16 && allHex(s):
		return ":hex"
	case len(s) >= 20 && isTokenLike(s):
		return ":tok"
	}
	return s
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func allHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isHex(s[i]) {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			if !isHex(s[i]) {
				return false
			}
		}
	}
	return true
}

// isTokenLike reports a base64-ish run with at least one letter and one digit,
// the shape of session tokens and reset codes.
func isTokenLike(s string) bool {
	var letter, digit bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digit = true
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			letter = true
		case c == '-', c == '_', c == '+', c == '/', c == '=', c == '.':
		default:
			return false
		}
	}
	return letter && digit
}

// capRoute cuts s to MaxRouteBytes on a rune boundary, marking the cut.
func capRoute(s string) string {
	if len(s) <= MaxRouteBytes {
		return s
	}
	cut := MaxRouteBytes - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// TruncateIP keeps the network part of an address: /24 for IPv4, /48 for IPv6.
// A value that does not parse is returned as "" so nothing identifying is kept.
func TruncateIP(ip string) string {
	p := net.ParseIP(strings.TrimSpace(ip))
	if p == nil {
		return ""
	}
	if v4 := p.To4(); v4 != nil {
		return v4.Mask(net.CIDRMask(24, 32)).String()
	}
	return p.Mask(net.CIDRMask(48, 128)).String()
}
