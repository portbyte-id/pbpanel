package nginx

import (
	"strings"
	"testing"
)

var fullRedirects = []Redirect{
	{Kind: RedirectExact, Source: "/old", Target: "/new", Code: 301, KeepQuery: true, Note: "moved"},
	{Kind: RedirectPrefix, Source: "/blog", Target: "/news", Code: 302},
	{Kind: RedirectRegex, Source: `^/item/([0-9]+)\.html$`, Target: "/products/$1", Code: 308, KeepQuery: true},
}

var fullHeaders = HeaderConfig{
	AliasRedirect: AliasApexToWWW,
	Security:      Security{Enabled: true, HSTS: true, Frame: FrameSameOrigin},
	CSP:           CSP{Policy: "default-src 'self'; img-src *", ReportOnly: true},
	CORS:          CORS{Origins: []string{"https://app.example.com"}, Credentials: true},
	Custom:        []CustomHeader{{Name: "X-Robots-Tag", Value: "noindex", Path: "/private"}, {Name: "X-Site", Value: "example"}},
}

func TestGoldenRedirectHeaderRenders(t *testing.T) {
	site, err := testPaths.RenderSiteHTTP("example.com", fullRedirects, fullHeaders, true)
	golden(t, "sitehttp-full.conf", mustRender(t, site, err))
	redir, err := RenderRedirectsBlock("example.com", fullRedirects, fullHeaders)
	golden(t, "redirects-full.conf", mustRender(t, redir, err))
	hdr, err := RenderHeadersBlock("example.com", fullHeaders, true)
	golden(t, "headers-full.conf", mustRender(t, hdr, err))

	emptySite, err := testPaths.RenderSiteHTTP("example.com", nil, HeaderConfig{}, false)
	golden(t, "sitehttp-empty.conf", mustRender(t, emptySite, err))
	emptyRedir, err := RenderRedirectsBlock("example.com", nil, HeaderConfig{})
	golden(t, "redirects-empty.conf", mustRender(t, emptyRedir, err))
	emptyHdr, err := RenderHeadersBlock("example.com", HeaderConfig{}, false)
	golden(t, "headers-empty.conf", mustRender(t, emptyHdr, err))
}

func TestHSTSNeedsCertificateInRender(t *testing.T) {
	h := HeaderConfig{Security: Security{Enabled: true, HSTS: true}}
	out, err := RenderHeadersBlock("example.com", h, false)
	if err == nil {
		t.Fatalf("HSTS without a certificate must be refused, got:\n%s", out)
	}
}

func TestRedirectMapsCarryCaptureAndQueryRules(t *testing.T) {
	out, err := testPaths.RenderSiteHTTP("example.com", fullRedirects, HeaderConfig{}, false)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, want := range []string{
		`"/old" "/new";`,
		`"~^/blog(/.*)?$" "/news$1";`,
		`"~^/item/([0-9]+)\.html$" "/products/$1";`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("map is missing %s:\n%s", want, text)
		}
	}
	// The query suffix is only in the keep-query maps, not on the drop rule.
	if strings.Contains(text, `"/blog" "$is_args$args"`) || strings.Contains(text, `"~^/blog(/.*)?$" "$is_args$args"`) {
		t.Errorf("a drop-query rule must not append the query:\n%s", text)
	}
}

func TestInsertBlockOrderAfterWAF(t *testing.T) {
	site := []byte("server {\n    # >>> pb:listen\n    # <<< pb:listen\n    # >>> pb:tls\n    # <<< pb:tls\n    # >>> pb:waf\n    # <<< pb:waf\n    access_log off;\n}\n")
	got, ok := InsertBlock(site, BlockRedirects)
	if !ok {
		t.Fatal("insert refused")
	}
	got, ok = InsertBlock(got, BlockHeaders)
	if !ok {
		t.Fatal("insert headers refused")
	}
	s := string(got)
	waf := strings.Index(s, "# <<< pb:waf")
	redir := strings.Index(s, "# >>> pb:redirects")
	hdr := strings.Index(s, "# >>> pb:headers")
	if waf >= redir || redir >= hdr {
		t.Fatalf("want waf < redirects < headers, got:\n%s", s)
	}
}

func TestInsertBlockWithoutWAFGoesAfterTLS(t *testing.T) {
	site := []byte("server {\n    # >>> pb:tls\n    # <<< pb:tls\n    access_log off;\n}\n")
	got, ok := InsertBlock(site, BlockRedirects)
	if !ok {
		t.Fatal("insert refused")
	}
	s := string(got)
	if strings.Index(s, "# <<< pb:tls") > strings.Index(s, "# >>> pb:redirects") {
		t.Fatalf("redirects must follow tls:\n%s", s)
	}
}
