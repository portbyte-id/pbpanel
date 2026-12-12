package routestat

import (
	"strings"
	"testing"
)

func TestRouteGrouping(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/", "/"},
		{"", "/"},
		{"/product/123?x=1", "/product/:n"},
		{"/product/456", "/product/:n"},
		{"/a/550e8400-e29b-41d4-a716-446655440000", "/a/:uuid"},
		{"/tok/0123456789abcdef0123", "/tok/:hex"},
		{"/reset/Qx9mZ2lL8pRt4vWz1sYb", "/reset/:tok"},
		{"/reset/plainwordsonly", "/reset/plainwordsonly"},
		{"/static/app.CSS?v=3", "*.css"},
		{"/img/a/b/logo.png", "*.png"},
		{"/a/b/c/d/e/f/g/h", "/a/b/c/d/e/f/…"},
		{"/blog/hello-world", "/blog/hello-world"},
		{"/index.php", "/index.php"},
	}
	for _, tt := range tests {
		if got := Route(tt.path, nil); got != tt.want {
			t.Errorf("Route(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestRoutePatternsRunFirst(t *testing.T) {
	pats := []Pattern{{Match: "/blog/*", Route: "/blog/:slug"}}
	if got := Route("/blog/anything/here.css", pats); got != "/blog/:slug" {
		t.Fatalf("pattern should beat the static rule, got %q", got)
	}
	if got := Route("/shop/1", pats); got != "/shop/:n" {
		t.Fatalf("unmatched path should use the default rule, got %q", got)
	}
}

func TestRouteCapKeepsRuneBoundary(t *testing.T) {
	long := "/" + strings.Repeat("é", 150)
	got := Route(long, nil)
	if len(got) > MaxRouteBytes {
		t.Fatalf("route is %d bytes, want <= %d", len(got), MaxRouteBytes)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("capped route should end in an ellipsis: %q", got)
	}
	for _, r := range got {
		if r == '�' {
			t.Fatalf("cap split a rune: %q", got)
		}
	}
}

func TestTruncateIP(t *testing.T) {
	cases := map[string]string{
		"203.0.113.77":    "203.0.113.0",
		"2001:db8:1:2::9": "2001:db8:1::",
		"not-an-ip":       "",
		"":                "",
	}
	for in, want := range cases {
		if got := TruncateIP(in); got != want {
			t.Errorf("TruncateIP(%q) = %q, want %q", in, got, want)
		}
	}
}
