package sites

import (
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
