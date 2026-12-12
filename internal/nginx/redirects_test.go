package nginx

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckRedirects(t *testing.T) {
	ok := []Redirect{
		{Kind: RedirectExact, Source: "/old", Target: "/new", Code: 301, KeepQuery: true},
		{Kind: RedirectPrefix, Source: "/blog", Target: "/news", Code: 302},
		{Kind: RedirectRegex, Source: `^/item/([0-9]+)\.html$`, Target: "/products/$1", Code: 308},
		{Kind: RedirectExact, Source: "/ext", Target: "https://example.org/landing", Code: 307, Note: " moved "},
	}
	got, err := CheckRedirects(ok)
	if err != nil {
		t.Fatalf("valid rules refused: %v", err)
	}
	if got[3].Note != "moved" {
		t.Errorf("note not trimmed: %q", got[3].Note)
	}
	if got[0].Source != "/old" || got[1].Kind != RedirectPrefix {
		t.Errorf("order or fields changed: %+v", got)
	}

	cases := []struct {
		name  string
		rules []Redirect
		row   int
		field string
	}{
		{"unknown kind", []Redirect{{Kind: "fuzzy", Source: "/a", Target: "/b", Code: 301}}, 1, "kind"},
		{"code 200", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "/b", Code: 200}}, 1, "code"},
		{"relative source", []Redirect{{Kind: RedirectExact, Source: "a", Target: "/b", Code: 301}}, 1, "source"},
		{"dot dot", []Redirect{{Kind: RedirectExact, Source: "/a/../b", Target: "/c", Code: 301}}, 1, "source"},
		{"trailing slash", []Redirect{{Kind: RedirectExact, Source: "/a/", Target: "/c", Code: 301}}, 1, "source"},
		{"percent in source", []Redirect{{Kind: RedirectExact, Source: "/a%20b", Target: "/c", Code: 301}}, 1, "source"},
		{"prefix on root", []Redirect{{Kind: RedirectPrefix, Source: "/", Target: "/c", Code: 301}}, 1, "source"},
		{"regex with quote", []Redirect{{Kind: RedirectRegex, Source: `^/a"$`, Target: "/c", Code: 301}}, 1, "source"},
		{"regex does not compile", []Redirect{{Kind: RedirectRegex, Source: `^/a(`, Target: "/c", Code: 301}}, 1, "source"},
		{"regex with tilde", []Redirect{{Kind: RedirectRegex, Source: `~^/a`, Target: "/c", Code: 301}}, 1, "source"},
		{"dollar in exact target", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "/c$1", Code: 301}}, 1, "target"},
		{"capture in prefix target", []Redirect{{Kind: RedirectPrefix, Source: "/a", Target: "/c/$1", Code: 301}}, 1, "target"},
		{"query in target", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "/c?x=1", Code: 301}}, 1, "target"},
		{"target without scheme", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "c", Code: 301}}, 1, "target"},
		{"url without host", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "https://", Code: 301}}, 1, "target"},
		{"source equals target", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "/a", Code: 301}}, 1, "target"},
		{"two rules bounce", []Redirect{
			{Kind: RedirectExact, Source: "/a", Target: "/b", Code: 301},
			{Kind: RedirectExact, Source: "/b", Target: "/a", Code: 301},
		}, 1, "target"},
		{"duplicate source", []Redirect{
			{Kind: RedirectExact, Source: "/a", Target: "/b", Code: 301},
			{Kind: RedirectExact, Source: "/a", Target: "/c", Code: 302},
		}, 2, "source"},
		{"control char in note", []Redirect{{Kind: RedirectExact, Source: "/a", Target: "/b", Code: 301, Note: "x\ny"}}, 1, "note"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckRedirects(tc.rules)
			ce, ok := AsCheckError(err)
			if !ok {
				t.Fatalf("want a CheckError, got %v", err)
			}
			if ce.Row != tc.row || ce.Field != tc.field {
				t.Errorf("got row %d field %q (%s); want row %d field %q", ce.Row, ce.Field, ce.Msg, tc.row, tc.field)
			}
		})
	}
}

func TestCheckRedirectsLimit(t *testing.T) {
	var many []Redirect
	for i := 0; i <= MaxRedirects; i++ {
		many = append(many, Redirect{Kind: RedirectExact, Source: fmt.Sprintf("/p%d", i), Target: "/x", Code: 301})
	}
	if _, err := CheckRedirects(many); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over the limit must be refused, got %v", err)
	}
	if _, err := CheckRedirects(many[:MaxRedirects]); err != nil {
		t.Fatalf("exactly the limit must pass: %v", err)
	}
}
