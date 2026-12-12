package nginx

import (
	"strings"
	"testing"
)

func TestCheckHeaders(t *testing.T) {
	good := HeaderConfig{
		Security: Security{Enabled: true, Frame: FrameSameOrigin},
		CSP:      CSP{Policy: "default-src 'self'; img-src *", ReportOnly: true},
		CORS:     CORS{Origins: []string{"https://app.example.com"}},
		Custom:   []CustomHeader{{Name: "X-Robots-Tag", Value: "noindex", Path: "/private"}},
	}
	c, err := CheckHeaders(good, false)
	if err != nil {
		t.Fatalf("valid headers refused: %v", err)
	}
	if c.AliasRedirect != AliasOff {
		t.Errorf("empty alias mode should default to off, got %q", c.AliasRedirect)
	}
	if c.Custom[0].Path != "/private" {
		t.Errorf("custom path should be canonical, got %q", c.Custom[0].Path)
	}

	cases := []struct {
		name  string
		cfg   HeaderConfig
		cert  bool
		field string
	}{
		{"hsts without cert", HeaderConfig{Security: Security{HSTS: true}}, false, "security.hsts"},
		{"bad frame", HeaderConfig{Security: Security{Frame: "ALLOW-FROM x"}}, false, "security.frame"},
		{"bad alias", HeaderConfig{AliasRedirect: "everywhere"}, false, "alias_redirect"},
		{"csp with quote", HeaderConfig{CSP: CSP{Policy: `default-src "self"`}}, false, "csp.policy"},
		{"csp dollar", HeaderConfig{CSP: CSP{Policy: "script-src $x"}}, false, "csp.policy"},
		{"report only without policy", HeaderConfig{CSP: CSP{ReportOnly: true}}, false, "csp.report_only"},
		{"origin with path", HeaderConfig{CORS: CORS{Origins: []string{"https://a.example/x"}}}, false, "cors.origins"},
		{"origin not http", HeaderConfig{CORS: CORS{Origins: []string{"ftp://a.example"}}}, false, "cors.origins"},
		{"wildcard with credentials", HeaderConfig{CORS: CORS{Origins: []string{"*"}, Credentials: true}}, false, "cors.origins"},
		{"credentials without origin", HeaderConfig{CORS: CORS{Credentials: true}}, false, "cors.credentials"},
		{"denied name", HeaderConfig{Custom: []CustomHeader{{Name: "Set-Cookie", Value: "a=b"}}}, false, "name"},
		{"preset name", HeaderConfig{Custom: []CustomHeader{{Name: "Referrer-Policy", Value: "no-referrer"}}}, false, "name"},
		{"name with colon", HeaderConfig{Custom: []CustomHeader{{Name: "X:Y", Value: "1"}}}, false, "name"},
		{"duplicate custom", HeaderConfig{Custom: []CustomHeader{{Name: "X-A", Value: "1"}, {Name: "x-a", Value: "2"}}}, false, "name"},
		{"empty value", HeaderConfig{Custom: []CustomHeader{{Name: "X-A"}}}, false, "value"},
		{"value with quote", HeaderConfig{Custom: []CustomHeader{{Name: "X-A", Value: `a"b`}}}, false, "value"},
		{"value with dollar", HeaderConfig{Custom: []CustomHeader{{Name: "X-A", Value: "$host"}}}, false, "value"},
		{"path not clean", HeaderConfig{Custom: []CustomHeader{{Name: "X-A", Value: "1", Path: "/a/../b"}}}, false, "path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckHeaders(tc.cfg, tc.cert)
			ce, ok := AsCheckError(err)
			if !ok {
				t.Fatalf("want a CheckError, got %v", err)
			}
			if ce.Field != tc.field {
				t.Errorf("field %q (%s); want %q", ce.Field, ce.Msg, tc.field)
			}
		})
	}

	hsts := HeaderConfig{Security: Security{HSTS: true}}
	if _, err := CheckHeaders(hsts, true); err != nil {
		t.Errorf("HSTS with a certificate refused: %v", err)
	}
	wild := HeaderConfig{CORS: CORS{Origins: []string{"*"}}}
	if _, err := CheckHeaders(wild, false); err != nil {
		t.Errorf("wildcard without credentials refused: %v", err)
	}
	if _, err := CheckHeaders(HeaderConfig{Custom: make([]CustomHeader, MaxCustomHeaders+1)}, false); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("over the custom header limit must be refused: %v", err)
	}
}
