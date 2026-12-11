package nginx

import (
	"strings"
	"testing"
)

func proxyFile(t *testing.T, routes ...ProxyRoute) []byte {
	t.Helper()
	b, err := RenderProxy(routes)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An operator's extra directive in a route's location survives a change of that
// route's target; only proxy_pass moves.
func TestMergeProxyChangesOnlyProxyPass(t *testing.T) {
	old := proxyFile(t, ProxyRoute{Path: "/", Target: "http://127.0.0.1:3000"})
	have := strings.Replace(string(old), "    proxy_http_version 1.1;", "    proxy_read_timeout 300s;\n    proxy_http_version 1.1;", 1)
	have = strings.Replace(have, "proxy_set_header Host $host;", "proxy_set_header Host app.internal; # mine", 1)

	got := string(MergeProxy([]byte(have), proxyFile(t, ProxyRoute{Path: "/", Target: "http://127.0.0.1:4000"})))

	want := strings.ReplaceAll(have, "127.0.0.1:3000", "127.0.0.1:4000")
	if got != want {
		t.Errorf("merge changed more than the target.\n--- want\n%s\n--- got\n%s", want, got)
	}
}

func TestMergeProxyStripPrefixUpdatesPassAndComment(t *testing.T) {
	old := proxyFile(t, ProxyRoute{Path: "/api", Target: "http://127.0.0.1:8080"})
	have := strings.Replace(string(old), "    proxy_http_version 1.1;", "    client_max_body_size 1g;\n    proxy_http_version 1.1;", 1)
	got := string(MergeProxy([]byte(have), proxyFile(t, ProxyRoute{Path: "/api", Target: "http://127.0.0.1:8080", StripPrefix: true})))
	for _, w := range []string{"proxy_pass http://127.0.0.1:8080/;", "# /api -> http://127.0.0.1:8080, prefix stripped", "client_max_body_size 1g;"} {
		if !strings.Contains(got, w) {
			t.Errorf("merged file lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "prefix kept") {
		t.Errorf("stale comment left:\n%s", got)
	}
}

func TestMergeProxyAddsAndRemovesRoutes(t *testing.T) {
	a := ProxyRoute{Path: "/a", Target: "http://127.0.0.1:1"}
	b := ProxyRoute{Path: "/b", Target: "http://127.0.0.1:2"}
	have := strings.Replace(string(proxyFile(t, a, b)), "location /a {\n", "location /a {\n    proxy_read_timeout 9s;\n", 1)

	// Drop /b, add /c: /a keeps its own line, /b goes, /c arrives whole.
	c := ProxyRoute{Path: "/c", Target: "http://127.0.0.1:3"}
	got := string(MergeProxy([]byte(have), proxyFile(t, a, c)))
	if !strings.Contains(got, "proxy_read_timeout 9s;") || strings.Contains(got, "/b") || !strings.Contains(got, "location /c {") || !strings.Contains(got, "# /c -> http://127.0.0.1:3, prefix kept") {
		t.Errorf("routes not merged:\n%s", got)
	}
	if strings.Count(got, "location ") != 2 {
		t.Errorf("want two locations:\n%s", got)
	}
}

func TestMergeProxyKeepsLocationsTheOperatorWrote(t *testing.T) {
	a := ProxyRoute{Path: "/a", Target: "http://127.0.0.1:1"}
	have := string(proxyFile(t, a)) + "\nlocation /status {\n    stub_status;\n}\n"
	got := string(MergeProxy([]byte(have), proxyFile(t, ProxyRoute{Path: "/a", Target: "http://127.0.0.1:9"})))
	if !strings.Contains(got, "location /status {\n    stub_status;\n}") || !strings.Contains(got, "127.0.0.1:9;") {
		t.Errorf("operator location lost or route not updated:\n%s", got)
	}
}

func TestMergeProxyFromAndToNoRoutes(t *testing.T) {
	none := proxyFile(t)
	one := proxyFile(t, ProxyRoute{Path: "/", Target: "http://127.0.0.1:3000"})
	if got := MergeProxy(none, one); string(got) != string(one) {
		t.Errorf("first route:\n%s", got)
	}
	if got := MergeProxy(one, none); string(got) != string(none) {
		t.Errorf("last route removed:\n%s", got)
	}
}

func TestMergeProxyReinsertsAMissingProxyPass(t *testing.T) {
	route := ProxyRoute{Path: "/", Target: "http://127.0.0.1:3000"}
	have := strings.Replace(string(proxyFile(t, route)), "    proxy_pass http://127.0.0.1:3000;\n", "", 1)
	got := string(MergeProxy([]byte(have), proxyFile(t, route)))
	if !strings.Contains(got, "\n    proxy_pass http://127.0.0.1:3000;\n") {
		t.Errorf("proxy_pass not restored:\n%s", got)
	}
}

func tlsBody(t *testing.T, redirect bool) []byte {
	t.Helper()
	b, err := testPaths.RenderTLS("a.test", &TLS{
		CertFile: "/www/panel/ssl/sites/a.test/fullchain.pem", KeyFile: "/www/panel/ssl/sites/a.test/privkey.pem", RedirectHTTP: redirect,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What an older panel wrote into a TLS block, cipher lines included.
func legacyTLS(t *testing.T) string {
	b := string(tlsBody(t, false))
	legacy := legacyTLSComment + "\n" +
		"ssl_conf_command Ciphersuites TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256:TLS_AES_256_GCM_SHA384;\n" +
		"ssl_ciphers ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305:ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384;\n" +
		"ssl_prefer_server_ciphers on;\n" +
		"ssl_conf_command Options PrioritizeChaCha;\n"
	return strings.Replace(b, "ssl_session_cache", legacy+"ssl_session_cache", 1)
}

func TestMergeTLSDropsOnlyUntouchedLegacyCipherLines(t *testing.T) {
	fresh := tlsBody(t, false)
	got := string(MergeBlock(BlockTLS, []byte(legacyTLS(t)), fresh))
	for _, bad := range []string{"ssl_ciphers", "Ciphersuites", "PrioritizeChaCha", "ssl_prefer_server_ciphers", "ChaCha20 first"} {
		if strings.Contains(got, bad) {
			t.Errorf("legacy line %q kept:\n%s", bad, got)
		}
	}
	if strings.Contains(got, "\n\n\n") {
		t.Errorf("blank lines piled up:\n%s", got)
	}

	// A line the operator changed is theirs.
	custom := strings.Replace(legacyTLS(t), "ECDHE-RSA-AES256-GCM-SHA384;", "ECDHE-RSA-AES256-GCM-SHA384:AES128-SHA;", 1)
	got = string(MergeBlock(BlockTLS, []byte(custom), fresh))
	if !strings.Contains(got, "AES128-SHA") {
		t.Errorf("operator's ssl_ciphers dropped:\n%s", got)
	}
}

func TestMergeTLSKeepsOperatorTuningAndFollowsTheCertificate(t *testing.T) {
	have := strings.Replace(string(tlsBody(t, false)), "ssl_session_timeout 1d;", "ssl_session_timeout 4h;\nssl_stapling on;", 1)
	have = strings.ReplaceAll(have, "/www/panel/ssl/sites/a.test/", "/old/")

	got := string(MergeBlock(BlockTLS, []byte(have), tlsBody(t, true)))
	for _, w := range []string{"ssl_session_timeout 4h;", "ssl_stapling on;", "ssl_certificate /www/panel/ssl/sites/a.test/fullchain.pem;", "ssl_certificate_key /www/panel/ssl/sites/a.test/privkey.pem;", "return 301 https://$host$request_uri;"} {
		if !strings.Contains(got, w) {
			t.Errorf("merged TLS block lacks %q:\n%s", w, got)
		}
	}
	// And the redirect goes away again without touching the tuning.
	back := string(MergeBlock(BlockTLS, []byte(got), tlsBody(t, false)))
	if strings.Contains(back, "pb_https_redirect") || !strings.Contains(back, "ssl_stapling on;") {
		t.Errorf("redirect not removed cleanly:\n%s", back)
	}
	// Asking for the redirect twice changes nothing.
	again := string(MergeBlock(BlockTLS, []byte(got), tlsBody(t, true)))
	if again != got+"" && strings.TrimSpace(again) != strings.TrimSpace(got) {
		t.Errorf("a second identical merge changed the block:\n--- first\n%s\n--- second\n%s", got, again)
	}
}

func TestMergeTLSTakesTheWholeBodyWhenThereWasNoCertificate(t *testing.T) {
	none, _ := testPaths.RenderTLS("a.test", nil)
	if got := MergeBlock(BlockTLS, none, tlsBody(t, false)); string(got) != string(tlsBody(t, false)) {
		t.Errorf("first certificate:\n%s", got)
	}
	if got := MergeBlock(BlockTLS, tlsBody(t, false), none); string(got) != string(none) {
		t.Errorf("certificate removed:\n%s", got)
	}
}

func TestMergeNamesAndPHPChangeOnlyTheirDirective(t *testing.T) {
	names, _ := RenderNames("a.test", []string{"www.a.test"})
	have := string(names) + "client_max_body_size 5m;\n"
	fresh, _ := RenderNames("a.test", []string{"www.a.test", "b.test"})
	got := string(MergeBlock(BlockNames, []byte(have), fresh))
	if !strings.Contains(got, "server_name a.test www.a.test b.test;") || !strings.Contains(got, "client_max_body_size 5m;") {
		t.Errorf("names merge:\n%s", got)
	}

	const sock = "/www/panel/run/php-8.3-c_test.sock"
	php, _ := testPaths.RenderPHP(sock, "")
	have = strings.Replace(string(php), "    try_files $uri =404;", "    try_files $uri =404;\n    fastcgi_read_timeout 600s;", 1)
	fresh, _ = testPaths.RenderPHP("/www/panel/run/php-8.4-c_test.sock", "/index.php?$args")
	got = string(MergeBlock(BlockPHP, []byte(have), fresh))
	for _, w := range []string{"fastcgi_read_timeout 600s;", "fastcgi_pass unix:/www/panel/run/php-8.4-c_test.sock;", "try_files $uri $uri/ /index.php?$args;"} {
		if !strings.Contains(got, w) {
			t.Errorf("php merge lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "php-8.3") || strings.Count(got, "try_files $uri =404;") != 1 {
		t.Errorf("php merge touched the wrong lines:\n%s", got)
	}
}

func TestMergeKeepsAnOperatorEditedListenBlock(t *testing.T) {
	listen, _ := RenderListen()
	have := string(listen) + "listen 8080;\n"
	if got := MergeBlock(BlockListen, []byte(have), listen); string(got) != have {
		t.Errorf("listen block rewritten:\n%s", got)
	}
}
