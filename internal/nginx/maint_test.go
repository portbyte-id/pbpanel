package nginx

import (
	"strings"
	"testing"
)

const testToken = "0123456789abcdef0123456789abcdef"

func TestRenderMaintOff(t *testing.T) {
	p := Paths{Root: "/www"}
	r, err := p.RenderMaint(MaintConfig{Domain: "a.test", Active: false}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Block != nil || r.Page != nil {
		t.Fatalf("off renders no block and no page, got block=%q page=%q", r.Block, r.Page)
	}
	if strings.Contains(string(r.HTTP), "geo ") {
		t.Fatalf("off must not define the geo variable: %s", r.HTTP)
	}
}

func TestRenderMaintDisabledWins(t *testing.T) {
	p := Paths{Root: "/www"}
	r, err := p.RenderMaint(MaintConfig{Domain: "a.test", Active: true, Disabled: true, Token: testToken}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Block != nil {
		t.Fatalf("a disabled site renders no maintenance block: %s", r.Block)
	}
}

func TestRenderMaintOn(t *testing.T) {
	p := Paths{Root: "/www"}
	v := MaintVar("a.test")
	r, err := p.RenderMaint(MaintConfig{
		Domain: "a.test", Active: true, Token: testToken,
		Allow:     []string{"10.0.0.0/8", "203.0.113.7/32"},
		OpenPaths: []string{"/api/health", "/wp-admin"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	block := string(r.Block)
	for _, want := range []string{
		"set $pb_maint $" + v + ";",
		"if ($cookie_" + MaintCookie("a.test") + " = \"" + testToken + "\") { set $pb_maint 0; }",
		"if ($uri ~ \"^/\\.well-known/acme-challenge/\") { set $pb_maint 0; }",
		"if ($uri ~ \"^(/api/health|/wp-admin)(/|$)\") { set $pb_maint 0; }",
		"if ($arg_pb_bypass = \"" + testToken + "\") { rewrite ^ /.pb-maint-bypass last; }",
		"if ($pb_maint = 1) { set $pb_maint_hit 1; return 503; }",
		"error_page 503 @pb_maint;",
		"location = /.pb-maint-bypass {",
		"location @pb_maint {",
		"if ($pb_maint_hit = 0) { return 503; }",
		"root " + p.MaintDir() + ";",
		"try_files /a.test.html =503;",
		"add_header Retry-After 3600 always;",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q\n%s", want, block)
		}
	}
	geo := string(r.HTTP)
	if !strings.Contains(geo, "geo $"+v+" {") || !strings.Contains(geo, "default 1;") {
		t.Fatalf("geo file has no default-deny switch:\n%s", geo)
	}
	if !strings.Contains(geo, "10.0.0.0/8 0;") || !strings.Contains(geo, "203.0.113.7/32 0;") {
		t.Fatalf("geo file lacks the allow-list:\n%s", geo)
	}
	if !strings.Contains(string(r.Page), "a.test") {
		t.Fatalf("built-in page does not name the site")
	}
}

func TestRenderMaintRejectsBadInput(t *testing.T) {
	p := Paths{Root: "/www"}
	cases := map[string]MaintConfig{
		"short token": {Domain: "a.test", Active: true, Token: "abc"},
		"root open":   {Domain: "a.test", Active: true, Token: testToken, OpenPaths: []string{"/"}},
		"regex open":  {Domain: "a.test", Active: true, Token: testToken, OpenPaths: []string{"/a.b"}},
		"bad allow":   {Domain: "a.test", Active: true, Token: testToken, Allow: []string{"not-an-ip"}},
		"no domain":   {Active: true, Token: testToken},
	}
	for name, c := range cases {
		if _, err := p.RenderMaint(c, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := p.RenderMaint(MaintConfig{Domain: "a.test", Active: true, Token: testToken}, make([]byte, MaintMaxPage+1)); err == nil {
		t.Error("an oversized page: want an error")
	}
}

func TestCheckMaintAllowNormalises(t *testing.T) {
	got, err := CheckMaintAllow([]string{"192.0.2.1", " 10.0.0.0/8 ", "192.0.2.1", "2001:db8::1", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.1/32", "10.0.0.0/8", "2001:db8::1/128"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMaintIDIsStablePerDomain(t *testing.T) {
	if MaintID("a.test") == MaintID("b.test") {
		t.Fatal("the variable name must be stable per domain and differ between domains")
	}
	if len(MaintID("a.test")) != 12 {
		t.Fatalf("id length %d, want 12", len(MaintID("a.test")))
	}
}

func TestInsertMaintAfterWAF(t *testing.T) {
	content := []byte("server {\n    # >>> pb:waf\n    # <<< pb:waf\n}\n")
	out, ok := InsertBlock(content, BlockMaint)
	if !ok {
		t.Fatal("InsertBlock refused a server block")
	}
	s := string(out)
	if strings.Index(s, "# >>> pb:maint") < strings.Index(s, "# <<< pb:waf") {
		t.Fatalf("maintenance inserted before the firewall block:\n%s", s)
	}
}
