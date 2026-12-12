package sites

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/portbyte-id/server-panel/internal/nginx"
)

// TestAccountOfFollowsTheIsolationOfASite pins what cron jobs and apps attached to
// a site run as: www until the site is isolated, its user while it is, www again
// after, and an error for a domain that is not a site.
func TestAccountOfFollowsTheIsolationOfASite(t *testing.T) {
	r := newPHPRig(t)
	r.create(t, "a.test", "8.3")
	db := r.st.DB()

	got, err := AccountOf(ctx, db, "a.test")
	if err != nil || got != nginx.WWWUser {
		t.Fatalf("not isolated: AccountOf = %q, %v; want %s", got, err, nginx.WWWUser)
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO site_users (domain, name, uid, gid, state, hardened, created_at) VALUES ('a.test', 's_a_test', 20000, 20000, 'isolating', 0, 'x')`,
	); err != nil {
		t.Fatal(err)
	}
	// An isolate job that has not finished yet still gives the shared account.
	if got, _ := AccountOf(ctx, db, "a.test"); got != nginx.WWWUser {
		t.Fatalf("while isolating: AccountOf = %q; want %s", got, nginx.WWWUser)
	}

	if _, err := db.ExecContext(ctx, `UPDATE site_users SET state = 'isolated' WHERE domain = 'a.test'`); err != nil {
		t.Fatal(err)
	}
	if got, err := AccountOf(ctx, db, "a.test"); err != nil || got != "s_a_test" {
		t.Fatalf("isolated: AccountOf = %q, %v; want s_a_test", got, err)
	}

	if _, err := AccountOf(ctx, db, "missing.test"); err == nil || !strings.Contains(err.Error(), "no such site") {
		t.Fatalf("unknown site: err = %v; want no such site", err)
	}
}

// TestDeleteReportsWhatTheDetacherLeftBehind pins the delete result: the cron jobs
// and apps of the site are listed, and a detacher that fails is an error.
func TestDeleteReportsWhatTheDetacherLeftBehind(t *testing.T) {
	r := newRig(t)
	if _, err := r.m.Create(ctx, CreateInput{Domain: "a.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	r.m.SetDetacher(func(_ context.Context, domain string) (Detached, error) {
		if domain != "a.test" {
			t.Errorf("detacher got %q", domain)
		}
		return Detached{CronJobs: []string{"nightly"}, Apps: []string{"worker"}}, nil
	})
	res, err := r.m.Delete(ctx, "a.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Detached.CronJobs) != 1 || res.Detached.CronJobs[0] != "nightly" ||
		len(res.Detached.Apps) != 1 || res.Detached.Apps[0] != "worker" {
		t.Fatalf("Detached = %+v", res.Detached)
	}

	if _, err := r.m.Create(ctx, CreateInput{Domain: "b.test", Kind: KindStatic}); err != nil {
		t.Fatal(err)
	}
	r.m.SetDetacher(func(context.Context, string) (Detached, error) { return Detached{}, errors.New("boom") })
	if _, err := r.m.Delete(ctx, "b.test"); err == nil || !strings.Contains(err.Error(), "not detached") {
		t.Fatalf("Delete with a failing detacher = %v; want a not-detached error", err)
	}
}
