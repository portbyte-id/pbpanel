package cache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveDefaults(t *testing.T) {
	c, err := Config{Preset: PresetMicrocache}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if c.TTLSeconds != DefaultMicroTTL || c.MaxSizeMB != DefaultMaxSizeMB || c.ZoneMB != DefaultZoneMB {
		t.Fatalf("microcache defaults: %+v", c)
	}
	c, err = Config{Preset: PresetStandard}.Resolve()
	if err != nil || c.TTLSeconds != DefaultTTL {
		t.Fatalf("standard default ttl: %+v %v", c, err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]Config{
		"unknown preset":  {Preset: "turbo", TTLSeconds: 5},
		"microcache 11s":  {Preset: PresetMicrocache, TTLSeconds: 11},
		"negative ttl":    {Preset: PresetStandard, TTLSeconds: -1},
		"bad bypass path": {Preset: PresetStandard, TTLSeconds: 60, BypassPaths: []string{"/a b"}},
		"dotdot path":     {Preset: PresetStandard, TTLSeconds: 60, BypassPaths: []string{"/a/../b"}},
		"bad cookie":      {Preset: PresetStandard, TTLSeconds: 60, BypassCookies: []string{"a;b"}},
		"zone too big":    {Preset: PresetStandard, TTLSeconds: 60, ZoneMB: 5000},
		"max too small":   {Preset: PresetStandard, TTLSeconds: 60, MaxSizeMB: 1},
	}
	for name, c := range cases {
		if _, err := c.Resolve(); err == nil {
			t.Errorf("%s: accepted %+v", name, c)
		}
	}
}

func TestRenderOffRendersNothing(t *testing.T) {
	r, err := Render("example.com", Config{Preset: PresetOff}, "/var/cache", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.HTTP) != 0 || len(r.Server) != 0 {
		t.Fatalf("off with no static ttl should render nothing, got %q / %q", r.HTTP, r.Server)
	}
}

func TestRenderMicrocachePHP(t *testing.T) {
	r, err := Render("example.com", Config{Preset: PresetMicrocache, TTLSeconds: 3}, "/opt/pb/cache/nginx", true, false)
	if err != nil {
		t.Fatal(err)
	}
	http, server := string(r.HTTP), string(r.Server)
	for _, want := range []string{
		"fastcgi_cache_path /opt/pb/cache/nginx/sites/example.com/fcgi levels=1:2 keys_zone=pb_c_example_dcom:10m max_size=1024m inactive=1d use_temp_path=off;",
		"map $http_cookie $pb_nc_cookie_example_dcom",
	} {
		if !strings.Contains(http, want) {
			t.Errorf("http part lacks %q\n%s", want, http)
		}
	}
	if strings.Contains(http, "proxy_cache_path") {
		t.Errorf("site without proxy routes got a proxy zone")
	}
	for _, want := range []string{
		"fastcgi_cache pb_c_example_dcom;",
		"fastcgi_cache_valid 200 301 302 3s;",
		"fastcgi_ignore_headers Cache-Control Expires;",
		"fastcgi_cache_bypass $pb_nc_cookie_example_dcom $pb_nc_path_example_dcom $http_authorization;",
		"fastcgi_no_cache $pb_nc_cookie_example_dcom $pb_nc_path_example_dcom $http_authorization;",
		"fastcgi_cache_lock on;",
	} {
		if !strings.Contains(server, want) {
			t.Errorf("server part lacks %q\n%s", want, server)
		}
	}
	if strings.Contains(server, "proxy_cache") {
		t.Errorf("no proxy location, but server part has proxy_cache")
	}
}

func TestRenderStandardKeepsCacheControl(t *testing.T) {
	r, err := Render("a.test", Config{Preset: PresetStandard}, "/c", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(r.Server), "ignore_headers") {
		t.Fatalf("standard must honour Cache-Control, got:\n%s", r.Server)
	}
	if !strings.Contains(string(r.HTTP), "proxy_cache_path /c/sites/a.test/proxy") {
		t.Fatalf("proxy zone missing:\n%s", r.HTTP)
	}
	if !strings.Contains(string(r.Server), "proxy_cache pb_p_a_dtest;") {
		t.Fatalf("proxy cache missing:\n%s", r.Server)
	}
}

func TestRenderWordPressBypassLists(t *testing.T) {
	r, err := Render("wp.test", Config{Preset: PresetWordPress, BypassPaths: []string{"/promo.php"}}, "/c", true, false)
	if err != nil {
		t.Fatal(err)
	}
	http := string(r.HTTP)
	for _, want := range []string{`wordpress_logged_in_`, `woocommerce_items_in_cart`, `~^/wp-admin 1;`, `~^/wp-login[.]php 1;`, `~^/promo[.]php 1;`} {
		if !strings.Contains(http, want) {
			t.Errorf("wordpress preset lacks %q\n%s", want, http)
		}
	}
}

func TestRenderStaticExpiry(t *testing.T) {
	r, err := Render("s.test", Config{Preset: PresetOff, StaticTTLSeconds: 2592000}, "/c", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(r.HTTP), "_cache_path") {
		t.Fatalf("off preset must not write a zone")
	}
	if !strings.Contains(string(r.HTTP), "map $sent_http_content_type $pb_exp_s_dtest") {
		t.Fatalf("expiry map missing:\n%s", r.HTTP)
	}
	if !strings.Contains(string(r.Server), "expires $pb_exp_s_dtest;") {
		t.Fatalf("expires missing:\n%s", r.Server)
	}
}

func TestRenderXCacheHeader(t *testing.T) {
	r, err := Render("x.test", Config{Preset: PresetStandard, XCacheHeader: true}, "/c", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.Server), "add_header X-Cache $upstream_cache_status always;") {
		t.Fatalf("x-cache header missing:\n%s", r.Server)
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	if _, err := Render("Bad Domain", Config{Preset: PresetStandard}, "/c", true, false); err == nil {
		t.Error("accepted a domain with a space")
	}
	if _, err := Render("ok.test", Config{Preset: PresetStandard}, "/c d", true, false); err == nil {
		t.Error("accepted a cache root with a space")
	}
	if _, err := Render("ok.test", Config{Preset: PresetStandard}, "relative", true, false); err == nil {
		t.Error("accepted a relative cache root")
	}
}

func TestIDIsInjective(t *testing.T) {
	seen := map[string]string{}
	for _, d := range []string{"a-b.test", "a_b.test", "a.b.test", "a-b-test", "a_u.test"} {
		id := ID(d)
		if prev, ok := seen[id]; ok {
			t.Fatalf("%s and %s share id %s", prev, d, id)
		}
		seen[id] = d
	}
}

// writeEntry writes a cache file in nginx's layout: a header, then the key line.
func writeEntry(t *testing.T, dir, key string) string {
	t.Helper()
	f := entryPath(dir, key)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "\x01\x02binary-header\nKEY: " + key + "\nHTTP/1.1 200 OK\n\nbody"
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func exists(t *testing.T, f string) bool {
	t.Helper()
	_, err := os.Stat(f)
	return err == nil
}

func TestPurgeURL(t *testing.T) {
	root := t.TempDir()
	fcgi, _ := Dirs(root, "example.com")
	keep := writeEntry(t, fcgi, "httpsGETexample.com/b")
	gone := writeEntry(t, fcgi, "httpGETexample.com/a")
	goneHTTPS := writeEntry(t, fcgi, "httpsGETexample.com/a")
	goneHead := writeEntry(t, fcgi, "httpsHEADexample.com/a")
	alias := writeEntry(t, fcgi, "httpGETwww.example.com/a")

	n, err := Purger{Root: root}.PurgeURL("example.com", []string{"example.com", "www.example.com"}, "/a")
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("removed %d, want 4", n)
	}
	if exists(t, goneHTTPS) {
		t.Fatal("the https GET variant survived")
	}
	if exists(t, gone) || exists(t, goneHead) || exists(t, alias) {
		t.Fatal("a matching variant survived")
	}
	if !exists(t, keep) {
		t.Fatal("the purge removed a file it should not have")
	}
}

func TestPurgePrefix(t *testing.T) {
	root := t.TempDir()
	fcgi, proxy := Dirs(root, "example.com")
	hit1 := writeEntry(t, fcgi, "httpsGETexample.com/blog/one")
	hit2 := writeEntry(t, proxy, "httpsGETexample.com/blog/two")
	miss := writeEntry(t, fcgi, "httpsGETexample.com/shop")
	other := writeEntry(t, fcgi, "httpsGETother.com/blog/x")

	var reads []int
	n, err := Purger{Root: root}.PurgePrefix("example.com", []string{"example.com"}, "/blog", func(r int) { reads = append(reads, r) })
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("removed %d, want 2", n)
	}
	if exists(t, hit1) || exists(t, hit2) {
		t.Fatal("prefix entries survived")
	}
	if !exists(t, miss) || !exists(t, other) {
		t.Fatal("entries outside the prefix or host were removed")
	}
	if len(reads) == 0 {
		t.Fatal("progress was never reported")
	}
}

func TestPurgeSiteRemovesZone(t *testing.T) {
	root := t.TempDir()
	fcgi, _ := Dirs(root, "gone.test")
	writeEntry(t, fcgi, "httpsGETgone.test/")
	p := Purger{Root: root}
	if err := p.PurgeSite("gone.test"); err != nil {
		t.Fatal(err)
	}
	// nginx keeps working on the zone, so the directory is recreated empty.
	if exists(t, entryPath(fcgi, "httpsGETgone.test/")) {
		t.Fatal("cached entry still there")
	}
	if !exists(t, fcgi) {
		t.Fatal("zone directory must be recreated for nginx")
	}
	// Purging a site with no zone is not an error.
	if err := p.PurgeSite("never.test"); err != nil {
		t.Fatal(err)
	}
}

func TestMatchesKeyHTTPS(t *testing.T) {
	hosts := map[string]bool{"e.test": true}
	if !matchesKey("httpsGETe.test/x", hosts, "/") {
		t.Fatal("https key not matched")
	}
	if !matchesKey("httpGETe.test/x", hosts, "/") {
		t.Fatal("http key not matched")
	}
	if matchesKey("httpsPOSTe.test/x", hosts, "/") {
		t.Fatal("POST key matched")
	}
}

func TestParseSizeMB(t *testing.T) {
	good := map[string]int{"1g": 1024, "512m": 512, "2G": 2048, " 16M ": 16}
	for in, want := range good {
		got, err := ParseSizeMB(in)
		if err != nil || got != want {
			t.Errorf("ParseSizeMB(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1024", "1t", "g", "1.5g", "-1m"} {
		if _, err := ParseSizeMB(in); err == nil {
			t.Errorf("ParseSizeMB(%q) must refuse a size without a whole number and a unit", in)
		}
	}
}

func TestSiteBytesSumsZoneFiles(t *testing.T) {
	root := t.TempDir()
	fcgi, proxy := Dirs(root, "sized.test")
	writeEntry(t, fcgi, "httpsGETsized.test/a")
	writeEntry(t, proxy, "httpsGETsized.test/b")
	p := Purger{Root: root}
	got, err := p.SiteBytes("sized.test")
	if err != nil || got <= 0 {
		t.Fatalf("SiteBytes = %d, %v; want the size of the two entries", got, err)
	}
	if empty, err := p.SiteBytes("never.test"); err != nil || empty != 0 {
		t.Fatalf("a site with no zone must be 0 bytes, got %d, %v", empty, err)
	}
}
