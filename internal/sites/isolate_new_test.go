//go:build linux

package sites

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// createNew makes a PHP site the way the create form does, with the isolate_new
// hook set as the test wants.
func createNew(t *testing.T, r *isoRig, domain string) CreateResult {
	t.Helper()
	root := filepath.Join(r.root, "services", "sites", domain)
	res, err := r.m.Create(ctx, CreateInput{Domain: domain, Kind: KindPHP, PHPVersion: "8.3", Root: root})
	if err != nil {
		t.Fatalf("create %s: %v", domain, err)
	}
	return res
}

// With sites.isolate_new on, the site is created and isolated under the lock Create
// holds, and the isolation is recorded. Needs root for the real ownership change.
func TestCreateIsolatesTheNewSiteWhenTheSettingIsOn(t *testing.T) {
	requireRoot(t)
	r := newIsoRig(t, constProbe(200))
	r.m.isolateNew = func(context.Context) bool { return true }

	res := createNew(t, r, "new.test")
	if res.IsolationWarning != "" {
		t.Fatalf("isolation warning = %q, want none", res.IsolationWarning)
	}
	st, err := r.m.IsolationOf(ctx, "new.test")
	if err != nil || !st.Isolated || st.State != isoIsolated {
		t.Fatalf("IsolationOf = %+v, %v; want isolated", st, err)
	}
}

// A failed isolation does not take the site away: it is created, not isolated, and
// the reason comes back as a warning. The probe fails before anything changes, so
// Create still changes the web root's owner, so this runs as root too.
func TestCreateKeepsTheSiteWhenIsolationFails(t *testing.T) {
	requireRoot(t) // Create hands the web root to www on the real filesystem
	r := newIsoRig(t, func(context.Context, string) (int, error) { return 0, errors.New("refused") })
	r.m.isolateNew = func(context.Context) bool { return true }

	res := createNew(t, r, "refused.test")
	if res.IsolationWarning == "" {
		t.Fatal("a failed isolation gave no warning")
	}
	if _, ok, err := r.m.isoRowOf(ctx, "refused.test"); err != nil || ok {
		t.Fatalf("a refused isolation left a row: ok=%v err=%v", ok, err)
	}
	if _, err := r.m.get(ctx, r.m.st.DB(), "refused.test"); err != nil {
		t.Fatalf("the site is gone after a failed isolation: %v", err)
	}
}

// With the setting off (the default), a new site is not isolated and the hook is
// not asked for a warning.
func TestCreateLeavesTheSiteAloneWhenTheSettingIsOff(t *testing.T) {
	requireRoot(t) // Create hands the web root to www on the real filesystem
	r := newIsoRig(t, constProbe(200))
	r.m.isolateNew = func(context.Context) bool { return false }

	res := createNew(t, r, "plain.test")
	if res.IsolationWarning != "" {
		t.Fatalf("isolation warning = %q with the setting off", res.IsolationWarning)
	}
	if _, ok, err := r.m.isoRowOf(ctx, "plain.test"); err != nil || ok {
		t.Fatalf("a site created with the setting off has an isolation row: ok=%v err=%v", ok, err)
	}
}
