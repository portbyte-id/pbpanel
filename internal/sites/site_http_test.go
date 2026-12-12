package sites

import (
	"errors"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/nginx"
)

func createStatic(t *testing.T, r *rig, domain string) {
	t.Helper()
	if _, err := r.m.Create(ctx, CreateInput{Domain: domain, Kind: KindStatic}); err != nil {
		t.Fatalf("create %s: %v", domain, err)
	}
}

func oneRedirect() []nginx.Redirect {
	return []nginx.Redirect{{Kind: nginx.RedirectExact, Source: "/old", Target: "/new", Code: 301, KeepQuery: true}}
}

func TestSetRedirectsWritesBlockAndSiteMap(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	if _, err := r.m.SetRedirects(ctx, "a.test", oneRedirect()); err != nil {
		t.Fatalf("set redirects: %v", err)
	}
	mapFile, err := r.fs.ReadFile(r.m.p.SiteHTTPFile("a.test"))
	if err != nil {
		t.Fatalf("the site http file was not written: %v", err)
	}
	if !strings.Contains(string(mapFile), `"/old" "/new";`) {
		t.Errorf("the map does not hold the rule:\n%s", mapFile)
	}
	site, err := r.fs.ReadFile(r.m.p.SiteFile("a.test"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(site), "if ($pb_r_") {
		t.Errorf("the redirects block does not return the rule:\n%s", site)
	}
	got, err := r.m.Redirects(ctx, "a.test")
	if err != nil || len(got) != 1 || got[0].Source != "/old" {
		t.Fatalf("stored rules = %+v, %v", got, err)
	}
}

func TestSetRedirectsRollsBackWhenNginxRejects(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	if _, err := r.m.SetRedirects(ctx, "a.test", oneRedirect()); err != nil {
		t.Fatalf("first save: %v", err)
	}
	before, _ := r.fs.ReadFile(r.m.p.SiteHTTPFile("a.test"))
	r.ap.err = &confedit.ApplyError{Stage: confedit.StageValidate, Err: errors.New("rejected")}
	if _, err := r.m.SetRedirects(ctx, "a.test", []nginx.Redirect{{Kind: nginx.RedirectExact, Source: "/x", Target: "/y", Code: 302}}); err == nil {
		t.Fatal("a rejected apply must fail")
	}
	got, err := r.m.Redirects(ctx, "a.test")
	if err != nil || len(got) != 1 || got[0].Source != "/old" {
		t.Errorf("the database was not restored: %+v, %v", got, err)
	}
	after, _ := r.fs.ReadFile(r.m.p.SiteHTTPFile("a.test"))
	if string(before) != string(after) {
		t.Errorf("the map file changed on a rejected apply")
	}
}

func TestSetRedirectsRefusesBadRowWithoutWriting(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	applied := len(r.ap.applied)
	in := []nginx.Redirect{
		{Kind: nginx.RedirectExact, Source: "/a", Target: "/b", Code: 301},
		{Kind: nginx.RedirectExact, Source: "/c", Target: "/d", Code: 200},
	}
	_, err := r.m.SetRedirects(ctx, "a.test", in)
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Field != "code" || !strings.Contains(ve.Msg, "row 2") {
		t.Fatalf("want a code error on row 2, got %v", err)
	}
	if len(r.ap.applied) != applied {
		t.Errorf("nothing may be applied for a refused list: %d applies after the refusal, %d before", len(r.ap.applied), applied)
	}
}

func TestSetRedirectsInsertsMissingMarkersIntoOldSiteFile(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	site, _ := r.fs.ReadFile(r.m.p.SiteFile("a.test"))
	var kept []string
	for _, line := range strings.Split(string(site), "\n") {
		if strings.Contains(line, "pb:redirects") || strings.Contains(line, "pb:headers") {
			continue
		}
		kept = append(kept, line)
	}
	if err := r.fs.WriteFile(r.m.p.SiteFile("a.test"), []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.SetRedirects(ctx, "a.test", oneRedirect()); err != nil {
		t.Fatalf("set redirects on an old site file: %v", err)
	}
	after, _ := r.fs.ReadFile(r.m.p.SiteFile("a.test"))
	if !nginx.HasBlock(after, nginx.BlockRedirects) {
		t.Fatalf("the redirects block was not inserted:\n%s", after)
	}
	if strings.Index(string(after), "pb:waf") > strings.Index(string(after), "pb:redirects") {
		t.Errorf("the redirects block must sit after the firewall block:\n%s", after)
	}
}

func TestSetHeadersRefusesHSTSWithoutCertificate(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	_, err := r.m.SetHeaders(ctx, "a.test", nginx.HeaderConfig{Security: nginx.Security{HSTS: true}})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Field != "security.hsts" {
		t.Fatalf("want a security.hsts error, got %v", err)
	}
}

func TestSetHeadersWritesPresetAndHidesBackendCopies(t *testing.T) {
	r := newRig(t)
	createStatic(t, r, "a.test")
	cfg := nginx.HeaderConfig{Security: nginx.Security{Enabled: true, Frame: nginx.FrameDeny}}
	if _, err := r.m.SetHeaders(ctx, "a.test", cfg); err != nil {
		t.Fatalf("set headers: %v", err)
	}
	site, _ := r.fs.ReadFile(r.m.p.SiteFile("a.test"))
	for _, want := range []string{`add_header X-Frame-Options "DENY" always;`, "proxy_hide_header X-Frame-Options;"} {
		if !strings.Contains(string(site), want) {
			t.Errorf("site file misses %q:\n%s", want, site)
		}
	}
}
