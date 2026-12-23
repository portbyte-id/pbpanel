package sites

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/portbyte-id/server-panel/internal/confedit"
	"github.com/portbyte-id/server-panel/internal/isolation"
	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/php"
)

// Isolation states, as site_users.state stores them (migration 0032).
const (
	isoIsolating = "isolating"
	isoIsolated  = "isolated"
	isoReverting = "reverting"
)

// Tree modes an isolated site is given (D2): directories 0750, files 0640. nginx
// reads through the group; nobody else reads at all.
const (
	isoDirMode  = 0o750
	isoFileMode = 0o640
	// Tree modes a site is given when it goes back to the shared pool: the
	// modes prepareRoot gives a new web root.
	sharedDirMode  = 0o755
	sharedFileMode = 0o644
)

// IsolationOptions are the host hooks the isolate jobs need. Options.Isolation
// nil leaves isolation unavailable: the routes refuse and no site can be isolated.
type IsolationOptions struct {
	// Accounts creates users, groups and memberships.
	Accounts isolation.Accounts
	// JournalDir holds one journal per site while its job runs. Created 0700.
	JournalDir string
	// Probe answers the HTTP status of a site's "/" over loopback. A status that
	// changes across the isolation is a failed health check.
	Probe func(ctx context.Context, domain string) (int, error)
	// AccountChanged is called after a site's account changed (isolated, or back
	// to www), so the cron jobs and apps attached to it can follow. It runs with
	// the manager lock released. Nil does nothing.
	AccountChanged func(ctx context.Context, domain string) error
}

// RunsCodeOn reports whether host, as a domain or an alias, belongs to a site that
// passes requests to code: PHP or a proxied backend. Such a site sees the cookies a
// browser sends it; a static one does not. host is lower-case punycode, the form a
// browser sends. Like AccountOf it takes the database, so the session check does
// not depend on the site manager.
func RunsCodeOn(ctx context.Context, db *sql.DB, host string) (bool, error) {
	var found bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sites s
			WHERE (s.domain = ?1 OR s.domain = (SELECT domain FROM site_aliases WHERE alias = ?1))
			  AND (s.kind <> 'static' OR s.php_version IS NOT NULL
			       OR EXISTS (SELECT 1 FROM site_proxy_routes r WHERE r.domain = s.domain)))`, host).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("sites: look up %s: %w", host, err)
	}
	return found, nil
}

// AccountOf names the account a site's processes run as: the site user once its
// isolation is complete, www otherwise. Cron jobs and apps attached to a site use
// it. It takes the database, not a Manager, so the scheduler does not depend on
// the site manager. A domain that is not a site is an error.
func AccountOf(ctx context.Context, db *sql.DB, domain string) (string, error) {
	var name, state sql.NullString
	err := db.QueryRowContext(ctx,
		`SELECT u.name, u.state FROM sites s LEFT JOIN site_users u ON u.domain = s.domain WHERE s.domain = ?`, domain,
	).Scan(&name, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("no such site")
	}
	if err != nil {
		return "", fmt.Errorf("read the site: %w", err)
	}
	if state.String == isoIsolated && name.Valid {
		return name.String, nil
	}
	return nginx.WWWUser, nil
}

// SetAccountChanged sets the hook AccountChanged calls. The panel sets it once the
// apps manager exists, which is built after the site manager. It is set before
// the daemon serves requests, so no lock guards it.
func (m *Manager) SetAccountChanged(fn func(ctx context.Context, domain string) error) {
	if m.iso != nil {
		m.iso.AccountChanged = fn
	}
}

// accountChanged tells the attached jobs that a site's account moved.
func (m *Manager) accountChanged(ctx context.Context, domain string) error {
	if m.iso == nil || m.iso.AccountChanged == nil {
		return nil
	}
	if err := m.iso.AccountChanged(ctx, domain); err != nil {
		return fmt.Errorf("the site %s changed account, but its attached jobs were not updated: %w", domain, err)
	}
	return nil
}

// IsolationState is what the API shows for one site.
type IsolationState struct {
	Domain   string  `json:"domain"`
	Isolated bool    `json:"isolated"`
	State    string  `json:"state"`
	User     string  `json:"user,omitempty"`
	UID      int     `json:"uid,omitempty"`
	Hardened bool    `json:"hardened"`
	Checks   []Check `json:"checks"`
}

// Check is one thing the status page reports.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// isoRow is one site_users row.
type isoRow struct {
	name     string
	uid      int
	state    string
	hardened bool
}

// ErrNotIsolated refuses an operation that needs an isolated site.
var ErrNotIsolated = errors.New("sites: the site is not isolated")

// isoRowOf reads a site's isolation row. ok is false when it has none.
func (m *Manager) isoRowOf(ctx context.Context, domain string) (isoRow, bool, error) {
	var r isoRow
	var hardened int
	err := m.st.DB().QueryRowContext(ctx,
		`SELECT name, uid, state, hardened FROM site_users WHERE domain = ?`, domain,
	).Scan(&r.name, &r.uid, &r.state, &hardened)
	if errors.Is(err, sql.ErrNoRows) {
		return isoRow{}, false, nil
	}
	if err != nil {
		return isoRow{}, false, fmt.Errorf("sites: read the isolation of %s: %w", domain, err)
	}
	r.hardened = hardened != 0
	return r, true, nil
}

// poolIsolation is what a site's pool renders with: isolated only when the
// store says the isolation is complete. An isolating, reverting or absent row
// renders the shared pool.
func (m *Manager) poolIsolation(ctx context.Context, domain string) (php.Isolation, error) {
	if m.php == nil {
		return php.Isolation{}, nil
	}
	r, ok, err := m.isoRowOf(ctx, domain)
	if err != nil || !ok || r.state != isoIsolated {
		return php.Isolation{}, err
	}
	return php.Isolation{User: r.name, DataDir: m.php.Paths().SiteDataDir(domain), Hardened: r.hardened}, nil
}

func (m *Manager) setIsoState(ctx context.Context, domain, state string) error {
	_, err := m.st.DB().ExecContext(ctx, `UPDATE site_users SET state = ? WHERE domain = ?`, state, domain)
	if err != nil {
		return fmt.Errorf("sites: set the isolation state of %s to %s: %w", domain, state, err)
	}
	return nil
}

// usedIDs is every uid the store has handed to a site.
func (m *Manager) usedIDs(ctx context.Context) (map[int]bool, error) {
	rows, err := m.st.DB().QueryContext(ctx, `SELECT uid FROM site_users`)
	if err != nil {
		return nil, fmt.Errorf("sites: read site uids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	used := map[int]bool{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		used[id] = true
	}
	return used, rows.Err()
}

// journalPath is a site's journal file.
func (m *Manager) journalPath(domain string) string {
	return filepath.Join(m.iso.JournalDir, domain+".journal")
}

// IsolationAvailable reports whether this host can isolate sites at all.
func (m *Manager) IsolationAvailable() bool { return m.iso != nil && m.php != nil }

// isolationAvailable refuses the jobs when the host did not configure isolation.
func (m *Manager) isolationAvailable() error {
	if m.iso == nil || m.php == nil {
		return invalid("isolation", "isolation is not available on this host")
	}
	return nil
}

// phpSiteOf returns a PHP site and its version: isolation is for PHP sites only.
func (m *Manager) phpSiteOf(ctx context.Context, domain string) (Site, string, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return Site{}, "", err
	}
	ver, err := m.requirePHP(s)
	if err != nil {
		return Site{}, "", err
	}
	return s, ver, nil
}

// Isolate gives a PHP site its own user and moves its tree to that user. The
// steps run in order and every one is recorded so a failure rolls them back:
//
//  1. the user and its group, and the site's data directory;
//  2. www joins the site's group, and nginx is reloaded so its workers read it;
//  3. the error log and the whole web root change owner, journaled before each
//     change;
//  4. the pool is rewritten to run as the user and FPM is reloaded;
//  5. the health check compares the site's status with the one it had before.
//
// Until step 4 the pool is still www, which can still read the tree through the
// group. The status before the change is taken first: a site that already fails
// its health check is refused rather than blamed on the isolation.
func (m *Manager) Isolate(ctx context.Context, domain string, say func(string)) error {
	if err := m.isolationAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	err := m.isolateLocked(ctx, domain, say)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.accountChanged(ctx, domain)
}

// isolateLocked is Isolate's body. The caller holds m.mu: Create calls it while it
// holds the lock too, so a site created with isolate_new cannot race an isolate
// or a removal of the same site.
func (m *Manager) isolateLocked(ctx context.Context, domain string, say func(string)) error {
	s, ver, err := m.phpSiteOf(ctx, domain)
	if err != nil {
		return err
	}
	if _, ok, err := m.isoRowOf(ctx, domain); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("%w: %s already has an isolation job or state; remove it first", ErrConflict, domain)
	}
	before, err := m.iso.Probe(ctx, domain)
	if err != nil {
		return invalid("isolation", "the site does not answer its health check before the change: %v", err)
	}
	used, err := m.usedIDs(ctx)
	if err != nil {
		return err
	}
	uid, err := isolation.Allocate(ctx, m.iso.Accounts, used)
	if err != nil {
		return err
	}
	name := isolation.UserName(s.PHPPool)
	if err := isolation.ValidUserName(name); err != nil {
		return err
	}
	if _, err := m.st.DB().ExecContext(ctx,
		`INSERT INTO site_users (domain, name, uid, gid, state, hardened, created_at) VALUES (?, ?, ?, ?, ?, 0, ?)`,
		domain, name, uid, uid, isoIsolating, m.now().UTC().Format("2006-01-02T15:04:05Z"),
	); err != nil {
		return fmt.Errorf("sites: record the isolation of %s: %w", domain, err)
	}
	st := &isoSteps{}
	if err := m.runIsolate(ctx, s, ver, name, uid, before, st, say); err != nil {
		rbErr := m.dismantle(ctx, s, isoIsolating, st, say)
		if rbErr != nil {
			return errors.Join(fmt.Errorf("isolating %s failed and was not fully rolled back (journal %s): %w", domain, m.journalPath(domain), err), rbErr)
		}
		return fmt.Errorf("isolating %s failed; everything was rolled back: %w", domain, err)
	}
	// The journal only serves a rollback; the isolation has succeeded, so it goes.
	// A leftover file is harmless (the next isolate truncates it), so a failure
	// to remove it does not fail the job.
	_ = os.Remove(m.journalPath(domain))
	return nil
}

// isoSteps records what an isolate job has changed, so the rollback undoes
// exactly that and nothing more.
type isoSteps struct {
	userMade, dataMade, grouped, logChanged, poolChanged bool
}

func (m *Manager) runIsolate(ctx context.Context, s Site, ver, name string, uid, before int, st *isoSteps, say func(string)) error {
	say("creating the user " + name)
	if err := m.iso.Accounts.EnsureSystemUser(ctx, name, uid, uid); err != nil {
		return err
	}
	st.userMade = true

	dataDir := m.php.Paths().SiteDataDir(s.Domain)
	say("preparing " + dataDir)
	st.dataMade = true
	if err := prepareDataDir(dataDir, uid); err != nil {
		return err
	}

	say("letting " + nginx.WWWUser + " read the site group")
	if err := m.iso.Accounts.AddToGroup(ctx, nginx.WWWUser, name); err != nil {
		return err
	}
	st.grouped = true
	if _, err := m.ap.Apply(ctx, confedit.Change{
		Services: []confedit.Service{m.svc}, Reason: "isolate " + s.Domain + ": nginx picks up the site group",
	}); err != nil {
		return err
	}

	say("giving the error log to " + name)
	if err := m.chownLog(s.Domain, uid); err != nil {
		return err
	}
	st.logChanged = true

	say("changing the owner of " + s.Root)
	j, err := isolation.OpenJournal(m.journalPath(s.Domain))
	if err != nil {
		return err
	}
	_, err = isolation.ChownTree(ctx, s.Root, uid, uid, isoDirMode, isoFileMode, j, func(n int) {
		say(fmt.Sprintf("%d inodes changed", n))
	})
	if cerr := j.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		return err
	}

	say("switching the PHP pool to " + name)
	ps, err := m.poolSettings(ctx, s.Domain)
	if err != nil {
		return err
	}
	f, err := m.renderPoolFile(s, ver, ps, php.Isolation{User: name, DataDir: dataDir})
	if err != nil {
		return err
	}
	st.poolChanged = true
	if _, err := m.ap.Apply(ctx, confedit.Change{
		Files: []confedit.File{f}, Services: []confedit.Service{m.php.Service(ver, true)}, Reason: "isolate " + s.Domain,
	}); err != nil {
		return err
	}

	say("health check")
	after, err := m.iso.Probe(ctx, s.Domain)
	if err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	if after != before {
		return fmt.Errorf("health check: the site answered %d before the change and %d after it", before, after)
	}
	return m.setIsoState(ctx, s.Domain, isoIsolated)
}

// prepareDataDir creates a site's data directory and its tmp, sessions and
// uploads subdirectories, all owned by the site's user and closed to others.
func prepareDataDir(dir string, uid int) error {
	for _, d := range []string{dir, dir + "/tmp", dir + "/sessions", dir + "/uploads"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("sites: create %s: %w", d, err)
		}
		if err := os.Lchown(d, uid, uid); err != nil {
			return fmt.Errorf("sites: give %s to %d: %w", d, uid, err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return fmt.Errorf("sites: mode of %s: %w", d, err)
		}
	}
	return nil
}

// chownLog gives a site's PHP error log to uid. The log is created first if it is
// missing; the workers write it after they drop privileges.
func (m *Manager) chownLog(domain string, uid int) error {
	name := m.php.Paths().ErrorLog(domain)
	if _, err := os.Stat(name); err != nil {
		if err := m.prepareLog(domain); err != nil {
			return err
		}
	}
	if err := os.Lchown(name, uid, uid); err != nil {
		return fmt.Errorf("sites: give %s to %d: %w", name, uid, err)
	}
	return nil
}

// dismantle undoes an isolation, whatever state it is in. For an isolate job that
// failed (state isolating) the journal is replayed, so every inode returns to the
// owner it had. For an isolated site, or one whose revert was interrupted, the
// tree is walked back to www. Either way the steps run in this order: the pool
// goes back to the shared pool first, so no process runs as the user while its
// files change; then the files; then the error log; then the group membership,
// the data directory and the user; and last the store row. A step that fails
// leaves the row, so a retry picks up from here.
func (m *Manager) dismantle(ctx context.Context, s Site, state string, st *isoSteps, say func(string)) error {
	if err := m.isolationAvailable(); err != nil {
		return err
	}
	r, ok, err := m.isoRowOf(ctx, s.Domain)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if st == nil {
		st = &isoSteps{userMade: true, dataMade: true, grouped: true, logChanged: true, poolChanged: true}
	}
	ver := ""
	if s.PHPVersion != nil {
		ver = *s.PHPVersion
	}
	if state != isoIsolating {
		if err := m.setIsoState(ctx, s.Domain, isoReverting); err != nil {
			return err
		}
	}
	jpath := m.journalPath(s.Domain)
	var errs []error
	if st.poolChanged && ver != "" {
		say("returning the PHP pool to " + nginx.WWWUser)
		errs = append(errs, m.restorePool(ctx, s, ver))
	}
	if state == isoIsolating {
		say("restoring the journal")
		entries, err := isolation.ReadJournal(jpath)
		if err != nil {
			errs = append(errs, err)
		} else if err := isolation.Restore(ctx, entries, isolation.OSOwners{Root: s.Root}); err != nil {
			errs = append(errs, fmt.Errorf("restore %s from its journal %s: %w", s.Domain, jpath, err))
		}
	} else {
		say("giving the web root back to " + nginx.WWWUser)
		errs = append(errs, m.revertTree(ctx, s.Root, r.uid, jpath, say))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	_ = os.Remove(jpath)
	if st.logChanged {
		if err := os.Lchown(m.php.Paths().ErrorLog(s.Domain), nginx.WWWUID, nginx.WWWGID); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("give the error log back to %s: %w", nginx.WWWUser, err))
		}
	}
	if st.grouped {
		if err := m.iso.Accounts.RemoveFromGroup(ctx, nginx.WWWUser, r.name); err != nil {
			errs = append(errs, err)
		}
	}
	if st.dataMade {
		if err := os.RemoveAll(m.php.Paths().SiteDataDir(s.Domain)); err != nil {
			errs = append(errs, fmt.Errorf("remove the data directory of %s: %w", s.Domain, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if st.userMade {
		say("removing the user " + r.name)
		if err := m.iso.Accounts.RemoveSiteUser(ctx, r.name); err != nil {
			return fmt.Errorf("remove the user %s (it stays recorded; retry the removal): %w", r.name, err)
		}
	}
	if _, err := m.st.DB().ExecContext(ctx, `DELETE FROM site_users WHERE domain = ?`, s.Domain); err != nil {
		return fmt.Errorf("sites: delete the isolation row of %s: %w", s.Domain, err)
	}
	return nil
}

// restorePool rewrites the site's pool for the shared user and reloads FPM. The
// row's state is read as it is now, so callers set it before they call this.
func (m *Manager) restorePool(ctx context.Context, s Site, ver string) error {
	return m.applyIsolatedPool(ctx, s, ver)
}

// revertTree walks a tree to www, journaled. A failure is returned as it is: the
// row stays reverting and a retry walks the tree again.
func (m *Manager) revertTree(ctx context.Context, root string, siteUID int, jpath string, say func(string)) error {
	j, err := isolation.OpenJournal(jpath)
	if err != nil {
		return err
	}
	_, err = isolation.ReturnTree(ctx, root, siteUID, nginx.WWWUID, nginx.WWWGID, sharedDirMode, sharedFileMode, j, func(n int) {
		say(fmt.Sprintf("%d inodes changed", n))
	})
	if cerr := j.Close(); err == nil && cerr != nil {
		err = cerr
	}
	return err
}

// RemoveIsolation takes a site's isolation away: the files go back to www, the
// user and its group are deleted. It also finishes an interrupted isolate or
// revert.
func (m *Manager) RemoveIsolation(ctx context.Context, domain string, say func(string)) error {
	if err := m.isolationAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	err := m.removeLocked(ctx, domain, say)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.accountChanged(ctx, domain)
}

func (m *Manager) removeLocked(ctx context.Context, domain string, say func(string)) error {
	s, _, err := m.phpSiteOf(ctx, domain)
	if err != nil {
		return err
	}
	r, ok, err := m.isoRowOf(ctx, domain)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotIsolated
	}
	return m.dismantle(ctx, s, r.state, nil, say)
}

// FixOwnership makes every inode of an isolated site's tree belong to the site's
// user again, for files that came in as root (an upload that did not go through
// the file manager, a restore). It is journal-less: the target owner is the same
// one it already should have, so an interruption is finished by running it again.
func (m *Manager) FixOwnership(ctx context.Context, domain string, say func(string)) (int, error) {
	if err := m.isolationAvailable(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, _, err := m.phpSiteOf(ctx, domain)
	if err != nil {
		return 0, err
	}
	r, ok, err := m.isoRowOf(ctx, domain)
	if err != nil {
		return 0, err
	}
	if !ok || r.state != isoIsolated {
		return 0, ErrNotIsolated
	}
	return isolation.ChownTree(ctx, s.Root, r.uid, r.uid, isoDirMode, isoFileMode, nil, func(n int) {
		say(fmt.Sprintf("%d inodes changed", n))
	})
}

// SetHardened switches a site's hardened preset. Only an isolated site has one.
func (m *Manager) SetHardened(ctx context.Context, domain string, hardened bool) error {
	if err := m.isolationAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ver, err := m.phpSiteOf(ctx, domain)
	if err != nil {
		return err
	}
	r, ok, err := m.isoRowOf(ctx, domain)
	if err != nil {
		return err
	}
	if !ok || r.state != isoIsolated {
		return ErrNotIsolated
	}
	val := 0
	if hardened {
		val = 1
	}
	if _, err := m.st.DB().ExecContext(ctx, `UPDATE site_users SET hardened = ? WHERE domain = ?`, val, domain); err != nil {
		return fmt.Errorf("sites: store the hardened setting of %s: %w", domain, err)
	}
	if err := m.applyIsolatedPool(ctx, s, ver); err != nil {
		if _, rbErr := m.st.DB().ExecContext(ctx, `UPDATE site_users SET hardened = ? WHERE domain = ?`, r.hardenedInt(), domain); rbErr != nil {
			return errors.Join(err, fmt.Errorf("restoring the stored hardened setting of %s: %w", domain, rbErr))
		}
		return err
	}
	return nil
}

// applyIsolatedPool rewrites a site's pool from the store and reloads FPM.
func (m *Manager) applyIsolatedPool(ctx context.Context, s Site, ver string) error {
	ps, err := m.poolSettings(ctx, s.Domain)
	if err != nil {
		return err
	}
	f, err := m.poolFile(ctx, s, ver, ps)
	if err != nil {
		return err
	}
	_, err = m.ap.Apply(ctx, confedit.Change{
		Files: []confedit.File{f}, Services: []confedit.Service{m.php.Service(ver, true)}, Reason: "php pool " + s.Domain + ": isolation settings",
	})
	return err
}

func (r isoRow) hardenedInt() int {
	if r.hardened {
		return 1
	}
	return 0
}

// IsolationOf reports a site's isolation state and the checks behind it.
func (m *Manager) IsolationOf(ctx context.Context, domain string) (IsolationState, error) {
	s, err := m.get(ctx, m.st.DB(), domain)
	if err != nil {
		return IsolationState{}, err
	}
	// Checks is always a JSON array, never null: the SPA reads its length.
	out := IsolationState{Domain: s.Domain, Checks: []Check{}}
	r, ok, err := m.isoRowOf(ctx, s.Domain)
	if err != nil {
		return IsolationState{}, err
	}
	if !ok {
		return out, nil
	}
	out.State, out.User, out.UID, out.Hardened = r.state, r.name, r.uid, r.hardened
	out.Isolated = r.state == isoIsolated
	if m.iso == nil {
		return out, nil
	}
	member, err := m.iso.Accounts.IsMember(ctx, nginx.WWWUser, r.name)
	out.Checks = append(out.Checks, Check{Name: "nginx_in_group", OK: err == nil && member,
		Detail: fmt.Sprintf("%s is a member of %s", nginx.WWWUser, r.name)})
	if s.Root != "" {
		uid, _, err := isolation.Owner(s.Root)
		out.Checks = append(out.Checks, Check{Name: "root_owner", OK: err == nil && uid == r.uid,
			Detail: fmt.Sprintf("the web root belongs to uid %d; the site user is %d", uid, r.uid)})
	}
	return out, nil
}

// OwnerOf is the file manager's owner hook: for a real path inside an isolated
// site's web root it returns that site's uid and gid, and ok. It takes the
// longest matching root. Paths outside every isolated root get ok false.
func (m *Manager) OwnerOf(ctx context.Context, real string) (uid, gid int, ok bool, err error) {
	rows, err := m.st.DB().QueryContext(ctx,
		`SELECT s.root, u.uid FROM site_users u JOIN sites s ON s.domain = u.domain WHERE u.state = ?`, isoIsolated)
	if err != nil {
		return 0, 0, false, fmt.Errorf("sites: read isolated roots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	best := -1
	for rows.Next() {
		var root string
		var id int
		if err := rows.Scan(&root, &id); err != nil {
			return 0, 0, false, err
		}
		root = strings.TrimSuffix(root, "/")
		if root == "" {
			continue
		}
		if real == root || strings.HasPrefix(real, root+"/") {
			if len(root) > best {
				best, uid, gid, ok = len(root), id, id, true
			}
		}
	}
	return uid, gid, ok, rows.Err()
}
