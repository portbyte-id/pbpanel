package nginx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// HTTPSettings are the global options the common-settings form owns. They are
// rendered into panel-main.conf and panel-http.conf; nginx.conf sets none of
// them, so the form and the raw file never contradict one another.
type HTTPSettings struct {
	// WorkerProcesses is `auto` or a count.
	WorkerProcesses string `json:"worker_processes"`
	// ClientMaxBodySize is an nginx size: digits with an optional k, m or g;
	// `0` turns the check off.
	ClientMaxBodySize string `json:"client_max_body_size"`
	Gzip              bool   `json:"gzip"`
	// Timeouts are in seconds.
	KeepaliveTimeout    int  `json:"keepalive_timeout"`
	ClientBodyTimeout   int  `json:"client_body_timeout"`
	ClientHeaderTimeout int  `json:"client_header_timeout"`
	SendTimeout         int  `json:"send_timeout"`
	ServerTokens        bool `json:"server_tokens"`
	// TLSCiphers lists the bulk ciphers HTTPS sites offer, most preferred first,
	// as comma-separated names from TLSCipherNames. Empty means the default.
	TLSCiphers string `json:"tls_ciphers"`
	// Compression is the algorithms and levels for response bodies. Gzip is the
	// `gzip` switch above, always on by default, and its level lives here.
	Compression Compression `json:"compression"`
	// HTTP3 is the QUIC listener every HTTPS site gets, and what it advertises.
	HTTP3 HTTP3 `json:"http3"`
}

// Compression is how response bodies are compressed. Levels follow the usual
// on-the-fly sweet spots: higher levels cost much more CPU on dynamic responses
// for little gain. Brotli and zstd are optional in a build; a build that lacks
// one renders it off (see Capabilities.Effective).
type Compression struct {
	Brotli      bool     `json:"brotli"`
	BrotliLevel int      `json:"brotli_level"`
	Zstd        bool     `json:"zstd"`
	ZstdLevel   int      `json:"zstd_level"`
	GzipLevel   int      `json:"gzip_level"`
	Types       []string `json:"types"`
	// Static serves precompressed files (`.br`, `.zst`, `.gz`) beside an asset
	// when the file exists, instead of compressing it per request.
	Static bool `json:"static"`
}

// HTTP3 is the QUIC side of HTTPS. Enabled removes the QUIC listeners and the
// Alt-Svc header from every site at once; a site then answers over TCP only.
type HTTP3 struct {
	Enabled bool `json:"enabled"`
	// Retry makes nginx send an address-validation token before it accepts a
	// QUIC connection: it stops a spoofed source from being used to amplify
	// traffic, at the cost of one extra round trip per new connection.
	Retry bool `json:"retry"`
	// GSO lets the kernel segment UDP sends in one call. Needs kernel support.
	GSO bool `json:"gso"`
}

// DefaultCompressTypes are the MIME types every algorithm compresses: the types
// gzip has always compressed, plus web manifests, WebAssembly, fonts and icons.
// Images, video and archives are already compressed and are not listed.
var DefaultCompressTypes = []string{
	"text/plain", "text/css", "text/xml", "text/javascript", "application/json",
	"application/javascript", "application/xml", "application/rss+xml", "image/svg+xml",
	"application/manifest+json", "application/wasm", "font/ttf", "font/otf",
	"image/x-icon", "application/vnd.ms-fontobject",
}

// TLS cipher names a setting may list. The suites are all AEAD and forward
// secret. XChaCha20-Poly1305 is not among them: TLS defines no suite for it, and
// OpenSSL (so nginx) cannot negotiate one.
const (
	CipherChaCha20 = "chacha20"
	CipherAES128   = "aes128"
	CipherAES256   = "aes256"
)

// DefaultTLSCiphers is the order a fresh install offers: ChaCha20 first, since a
// client without AES in hardware runs it several times faster.
const DefaultTLSCiphers = CipherChaCha20 + "," + CipherAES128 + "," + CipherAES256

// tlsSuites maps a cipher name to its TLS 1.3 suite and its two TLS 1.2 suites
// (ECDSA and RSA certificates).
var tlsSuites = map[string]struct{ tls13, tls12 string }{
	CipherChaCha20: {"TLS_CHACHA20_POLY1305_SHA256", "ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305"},
	CipherAES128:   {"TLS_AES_128_GCM_SHA256", "ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256"},
	CipherAES256:   {"TLS_AES_256_GCM_SHA384", "ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384"},
}

// cipherList is the setting as a list: the default when empty.
func (s HTTPSettings) cipherList() []string {
	if strings.TrimSpace(s.TLSCiphers) == "" {
		return strings.Split(DefaultTLSCiphers, ",")
	}
	parts := strings.Split(s.TLSCiphers, ",")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(p)
	}
	return parts
}

// tlsDirectives renders the cipher names as the two suite lists nginx takes.
func (s HTTPSettings) tlsDirectives() (tls13, tls12 string, chacha bool) {
	var a, b []string
	for _, c := range s.cipherList() {
		a = append(a, tlsSuites[c].tls13)
		b = append(b, tlsSuites[c].tls12)
		chacha = chacha || c == CipherChaCha20
	}
	return strings.Join(a, ":"), strings.Join(b, ":"), chacha
}

// DefaultHTTPSettings are what a fresh install renders.
func DefaultHTTPSettings() HTTPSettings {
	return HTTPSettings{
		WorkerProcesses:     "auto",
		ClientMaxBodySize:   "100m",
		Gzip:                true,
		KeepaliveTimeout:    65,
		ClientBodyTimeout:   60,
		ClientHeaderTimeout: 60,
		SendTimeout:         60,
		ServerTokens:        false,
		TLSCiphers:          DefaultTLSCiphers,
		Compression: Compression{
			Brotli:      true,
			BrotliLevel: 4,
			Zstd:        false, // off until its module has had a soak (plan D2)
			ZstdLevel:   3,
			GzipLevel:   5,
			Types:       append([]string(nil), DefaultCompressTypes...),
			Static:      true,
		},
		HTTP3: HTTP3{Enabled: true, Retry: false, GSO: true},
	}
}

// typeList is the type list of one algorithm's directive. gzip compresses text/html
// without being told, so it is left out there; brotli and zstd compress it only
// when it is listed, so it is put first.
func (c Compression) typeList(html bool) string {
	var out []string
	if html {
		out = append(out, "text/html")
	}
	for _, t := range c.Types {
		if t != "text/html" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " ")
}

// maxCompressTypes bounds the editable type list: a longer one is a typo or an
// attempt to make the rendered directive unreadable.
const maxCompressTypes = 64

// mimeRe is the shape of a type nginx accepts without quoting: lower case, no
// characters that could end a directive.
var mimeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*/[a-z0-9][a-z0-9.+-]*$`)

// SettingsError is a rejected settings value, for a 422 that names the field.
type SettingsError struct {
	Field string
	Msg   string
}

func (e *SettingsError) Error() string { return "nginx settings: " + e.Field + ": " + e.Msg }

var bodySizeRe = regexp.MustCompile(`^[0-9]{1,6}[kKmMgG]?$`)

const maxTimeoutSeconds = 3600

// Validate checks every field. A value that passes is safe to write into a
// directive: the checks are what keep a form field from carrying a `;` or a
// newline into the config.
func (s HTTPSettings) Validate() error {
	bad := func(field, format string, args ...any) error {
		return &SettingsError{Field: field, Msg: fmt.Sprintf(format, args...)}
	}
	if s.WorkerProcesses != "auto" {
		n, err := strconv.Atoi(s.WorkerProcesses)
		if err != nil || n < 1 || n > 128 || strconv.Itoa(n) != s.WorkerProcesses {
			return bad("worker_processes", "must be `auto` or a number from 1 to 128")
		}
	}
	if !bodySizeRe.MatchString(s.ClientMaxBodySize) {
		return bad("client_max_body_size", "must be digits with an optional k, m or g, for example 100m (0 turns the limit off)")
	}
	for _, t := range []struct {
		field string
		v     int
	}{
		{"keepalive_timeout", s.KeepaliveTimeout},
		{"client_body_timeout", s.ClientBodyTimeout},
		{"client_header_timeout", s.ClientHeaderTimeout},
		{"send_timeout", s.SendTimeout},
	} {
		if t.v < 1 || t.v > maxTimeoutSeconds {
			return bad(t.field, "must be from 1 to %d seconds", maxTimeoutSeconds)
		}
	}
	seen := map[string]bool{}
	for _, c := range s.cipherList() {
		if _, ok := tlsSuites[c]; !ok {
			return bad("tls_ciphers", "%q is not a cipher this panel offers; use chacha20, aes128 or aes256", c)
		}
		if seen[c] {
			return bad("tls_ciphers", "%s is listed twice", c)
		}
		seen[c] = true
	}
	c := s.Compression
	for _, l := range []struct {
		field     string
		v, lo, hi int
	}{
		{"compression.brotli_level", c.BrotliLevel, 1, 11},
		{"compression.zstd_level", c.ZstdLevel, 1, 19},
		{"compression.gzip_level", c.GzipLevel, 1, 9},
	} {
		if l.v < l.lo || l.v > l.hi {
			return bad(l.field, "must be from %d to %d", l.lo, l.hi)
		}
	}
	if len(c.Types) == 0 || len(c.Types) > maxCompressTypes {
		return bad("compression.types", "list from 1 to %d MIME types", maxCompressTypes)
	}
	for _, t := range c.Types {
		if len(t) > 127 || !mimeRe.MatchString(t) {
			return bad("compression.types", "%q is not a MIME type such as text/css", t)
		}
	}
	return nil
}

// onOff is nginx's spelling of a bool.
func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// safeToken rejects anything that could end a directive or open a block when
// written into a config file. Renderers call it on every value that did not
// come from a validated type, so a caller bug cannot become a config injection.
func safeToken(what, v string) error {
	if v == "" {
		return fmt.Errorf("nginx: %s is empty", what)
	}
	if strings.ContainsAny(v, " \t\r\n;{}$\"'\\#\x00") {
		return fmt.Errorf("nginx: %s %q contains a character that is not allowed in a config value", what, v)
	}
	return nil
}
