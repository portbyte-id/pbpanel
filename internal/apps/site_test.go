package apps

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSites is the account of each site: a domain that is not in it is not a site.
type fakeSites map[string]string

func (f fakeSites) account(_ context.Context, site string) (string, error) {
	acct, ok := f[site]
	if !ok {
		return "", &ValidationError{Field: "site", Msg: "no such site"}
	}
	return acct, nil
}

func TestAttachedAppRunsAsTheSiteAccountAndFollowsIt(t *testing.T) {
	r := newRig(t)
	sites := fakeSites{"a.test": "www"}
	r.m.site = sites.account
	ctx := context.Background()

	in := goApp("worker")
	in.User = "root" // replaced: the site decides
	in.Site = "a.test"
	st, _, err := r.m.Create(ctx, in)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if st.User != "www" || st.Site != "a.test" {
		t.Fatalf("attached app = user %q site %q, want www and a.test", st.User, st.Site)
	}

	// Isolation moves the site's account. ResyncSite rewrites the program file
	// and the stored user follows it.
	sites["a.test"] = "s_a"
	if err := r.m.ResyncSite(ctx, "a.test"); err != nil {
		t.Fatalf("ResyncSite: %v", err)
	}
	got, err := r.m.Get(ctx, "worker")
	if err != nil || got.User != "s_a" {
		t.Fatalf("after resync = %+v, %v; want user s_a", got.App, err)
	}
	conf, err := os.ReadFile(filepath.FromSlash(r.m.p.ConfFile("worker")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "user=s_a") {
		t.Fatalf("program file does not run as s_a:\n%s", conf)
	}
}

func TestAttachedAppRefusesAnUnknownSite(t *testing.T) {
	r := newRig(t)
	r.m.site = fakeSites{}.account
	in := goApp("orphan")
	in.Site = "missing.test"
	if _, _, err := r.m.Create(context.Background(), in); err == nil {
		t.Fatal("Create on an unknown site succeeded")
	}
}

func TestResyncWithNoAttachedAppsDoesNothing(t *testing.T) {
	r := newRig(t)
	if err := r.m.ResyncSite(context.Background(), "a.test"); err != nil {
		t.Fatalf("ResyncSite with no attached apps: %v", err)
	}
}

// TestDetachSiteStopsAndClearsTheApp: a deleted site's apps are stopped, lose the
// site and run as www; the program file no longer names the removed account.
func TestDetachSiteStopsAndClearsTheApp(t *testing.T) {
	r := newRig(t)
	sites := fakeSites{"a.test": "www"}
	r.m.site = sites.account
	ctx := context.Background()
	in := goApp("worker")
	in.Site = "a.test"
	if _, _, err := r.m.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	sites["a.test"] = "s_a"
	if err := r.m.ResyncSite(ctx, "a.test"); err != nil {
		t.Fatal(err)
	}

	names, err := r.m.DetachSite(ctx, "a.test")
	if err != nil || len(names) != 1 || names[0] != "worker" {
		t.Fatalf("DetachSite = %v, %v; want [worker]", names, err)
	}
	got, err := r.m.Get(ctx, "worker")
	if err != nil || got.Site != "" || got.User != "www" {
		t.Fatalf("after detach = %+v, %v; want no site, user www", got.App, err)
	}
	conf, err := os.ReadFile(filepath.FromSlash(r.m.p.ConfFile("worker")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(conf), "s_a") || !strings.Contains(string(conf), "user=www") {
		t.Fatalf("program file still names the removed account:\n%s", conf)
	}
}
