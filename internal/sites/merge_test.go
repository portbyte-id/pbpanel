package sites

import (
	"strings"
	"testing"
)

const proxyConf = "/www/panel/nginx/includes/a.test/proxy.conf"

// Saving a route changes that route's proxy_pass and nothing the operator added.
func TestUpdateRouteKeepsTheOperatorsLocationDirectives(t *testing.T) {
	r := newRig(t)
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindProxy, ProxyTarget: "http://127.0.0.1:3000"}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.fs.ReadFile(proxyConf)
	edited := strings.Replace(string(cur), "    proxy_http_version 1.1;", "    proxy_read_timeout 300s;\n    proxy_http_version 1.1;", 1)
	r.fs.files[proxyConf] = []byte(edited)

	routes := []ProxyRoute{{Path: "/", Target: "http://127.0.0.1:4000"}}
	if _, err := r.m.Update(ctx, "a.test", UpdateInput{ProxyRoutes: &routes}); err != nil {
		t.Fatal(err)
	}
	got, _ := r.fs.ReadFile(proxyConf)
	if want := strings.ReplaceAll(edited, "127.0.0.1:3000", "127.0.0.1:4000"); string(got) != want {
		t.Errorf("a route edit changed more than the target.\n--- want\n%s\n--- got\n%s", want, got)
	}
}

// Aliases are one directive of the names block; the operator's own line next to
// it survives, and so does a hand-added directive in the site file.
func TestUpdateAliasesKeepsTheOperatorsLinesInTheBlock(t *testing.T) {
	r := newRig(t)
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.fs.ReadFile(siteFile)
	r.fs.files[siteFile] = []byte(strings.Replace(string(cur), "    server_name a.test;", "    server_name a.test;\n    server_name_in_redirect off;", 1))
	aliases := []string{"www.a.test"}
	if _, err := r.m.Update(ctx, "a.test", UpdateInput{Aliases: &aliases}); err != nil {
		t.Fatal(err)
	}
	got, _ := r.fs.ReadFile(siteFile)
	if !strings.Contains(string(got), "server_name a.test www.a.test;") || !strings.Contains(string(got), "    server_name_in_redirect off;") {
		t.Errorf("names block after an alias change:\n%s", got)
	}
}

// A certificate renewal moves the certificate paths and keeps the operator's
// own TLS tuning, which the boot reconcile used to overwrite as well.
func TestRefreshTLSKeepsOperatorTLSTuning(t *testing.T) {
	store := &fakeTLS{certs: map[string]TLSInfo{"a.test": certFor("a.test", false)}}
	r := newRigTLS(t, store)
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.fs.ReadFile(siteFile)
	r.fs.files[siteFile] = []byte(strings.Replace(string(cur), "ssl_session_timeout 1d;", "ssl_session_timeout 4h;", 1))

	store.certs["a.test"] = certFor("a.test", true)
	if _, err := r.m.RefreshTLS(ctx, "a.test"); err != nil {
		t.Fatal(err)
	}
	got := tlsBlock(t, r)
	if !strings.Contains(got, "ssl_session_timeout 4h;") || !strings.Contains(got, "return 301") {
		t.Errorf("tls block after enabling the redirect:\n%s", got)
	}

	// The boot reconcile renders every managed part again and writes nothing new.
	files, err := r.m.managedFiles(ctx, mustSite(t, r))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == siteFile && !strings.Contains(string(f.Content), "ssl_session_timeout 4h;") {
			t.Errorf("the boot render dropped the operator's tuning:\n%s", f.Content)
		}
	}
}

// A site written before the cipher setting has the panel's own cipher lines in its
// TLS block; normalising removes them so the global setting applies.
func TestNormalizeTLSRemovesTheOldCipherLines(t *testing.T) {
	r := newRigTLS(t, &fakeTLS{certs: map[string]TLSInfo{"a.test": certFor("a.test", false)}})
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.fs.ReadFile(siteFile)
	legacy := "ssl_conf_command Ciphersuites TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384;\nssl_prefer_server_ciphers on;\n"
	r.fs.files[siteFile] = []byte(strings.Replace(string(cur), "ssl_session_cache", legacy+"ssl_session_cache", 1))
	r.ap.applied = nil

	if _, err := r.m.NormalizeTLS(ctx); err != nil {
		t.Fatal(err)
	}
	got := tlsBlock(t, r)
	if strings.Contains(got, "Ciphersuites") || strings.Contains(got, "ssl_prefer_server_ciphers") || !strings.Contains(got, "ssl_session_cache") {
		t.Errorf("tls block after normalising:\n%s", got)
	}

	// Nothing left to change: no apply, no reload.
	r.ap.applied = nil
	if _, err := r.m.NormalizeTLS(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.ap.applied) != 0 {
		t.Errorf("an unchanged site was applied again: %v", r.ap.paths())
	}
}

func mustSite(t *testing.T, r *rig) Site {
	t.Helper()
	s, err := r.m.Get(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
