package cron

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// siteAccounts is a fake site table: a domain maps to the account its jobs run as.
// A domain that is not in it is not a site.
type siteAccounts struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *siteAccounts) set(domain, account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[domain] = account
}

func (s *siteAccounts) lookup(_ context.Context, site string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	acct, ok := s.m[site]
	if !ok {
		return "", errors.New("no such site")
	}
	return acct, nil
}

// siteRig is a rig whose site table starts with a.test on www, and whose users
// include the isolated site account s_a.
func siteRig(t *testing.T) (*rig, *siteAccounts) {
	t.Helper()
	sites := &siteAccounts{m: map[string]string{"a.test": "www"}}
	r := newRig(t, func(o *Options) {
		o.SiteAccount = sites.lookup
		base := o.LookupUser
		o.LookupUser = func(name string) (Account, error) {
			if name == "s_a" {
				return Account{Name: "s_a", UID: 20001, GID: 20001, Home: "/nonexistent"}, nil
			}
			return base(name)
		}
	})
	return r, sites
}

func TestAttachedJobTakesTheSiteAccount(t *testing.T) {
	r, sites := siteRig(t)
	ctx := context.Background()

	spec := argvSpec("attached")
	spec.User = "root" // ignored: the site decides
	spec.Site = "a.test"
	j, err := r.svc.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if j.User != "www" || j.Site != "a.test" {
		t.Fatalf("attached job = user %q site %q, want www and a.test", j.User, j.Site)
	}

	// Isolation: the site's account moves. Get and List show it.
	sites.set("a.test", "s_a")
	got, err := r.svc.Get(ctx, j.ID)
	if err != nil || got.User != "s_a" {
		t.Fatalf("Get after isolation = %+v, %v; want user s_a", got, err)
	}
	list, err := r.svc.List(ctx)
	if err != nil || len(list) != 1 || list[0].User != "s_a" {
		t.Fatalf("List after isolation = %+v, %v; want user s_a", list, err)
	}

	// The run uses the site account even when the job it is handed still says www.
	stale := j
	stale.User = "www"
	_ = r.svc.runJob(ctx, stale, 0)
	r.ex.mu.Lock()
	calls := append([]Command(nil), r.ex.calls...)
	r.ex.mu.Unlock()
	if len(calls) != 1 || calls[0].User.Name != "s_a" || calls[0].User.UID != 20001 {
		t.Fatalf("run as %+v, want the site account s_a", calls)
	}
}

func TestAttachedJobRefusesAnUnknownSite(t *testing.T) {
	r, _ := siteRig(t)
	spec := argvSpec("orphan")
	spec.Site = "missing.test"
	if _, err := r.svc.Create(context.Background(), spec); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create on an unknown site = %v, want ErrInvalid", err)
	}
}

func TestAttachedJobWithoutSiteSupportRefuses(t *testing.T) {
	r := newRig(t) // no SiteAccount
	spec := argvSpec("attached")
	spec.Site = "a.test"
	if _, err := r.svc.Create(context.Background(), spec); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create without a site resolver = %v, want ErrInvalid", err)
	}
}

// TestDetachSiteDisablesJobsAndFallsBackToWww: when a site is deleted its jobs are
// disabled, lose the site and run as www, and no other job is touched.
func TestDetachSiteDisablesJobsAndFallsBackToWww(t *testing.T) {
	r, _ := siteRig(t)
	ctx := context.Background()
	spec := argvSpec("attached")
	spec.Site = "a.test"
	if _, err := r.svc.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Create(ctx, argvSpec("free")); err != nil {
		t.Fatal(err)
	}

	names, err := r.svc.DetachSite(ctx, "a.test")
	if err != nil || len(names) != 1 || names[0] != "attached" {
		t.Fatalf("DetachSite = %v, %v; want [attached]", names, err)
	}
	list, err := r.svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range list {
		switch j.Name {
		case "attached":
			if j.Site != "" || j.Enabled || j.User != "www" {
				t.Fatalf("detached job = %+v; want no site, disabled, user www", j)
			}
		case "free":
			if !j.Enabled || j.Site != "" {
				t.Fatalf("unrelated job changed: %+v", j)
			}
		}
	}
	if again, err := r.svc.DetachSite(ctx, "a.test"); err != nil || len(again) != 0 {
		t.Fatalf("second DetachSite = %v, %v; want nothing", again, err)
	}
}
