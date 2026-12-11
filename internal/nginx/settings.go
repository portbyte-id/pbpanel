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
	}
}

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
