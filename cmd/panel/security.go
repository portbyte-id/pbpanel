package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"time"

	"github.com/portbyte-id/server-panel/internal/clamav"
	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/firewall"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/security"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sshauth"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/sysinfo"
	"github.com/portbyte-id/server-panel/internal/update"
)

// The account web roots belong to unless a site is isolated.
const wwwUID, wwwGID = 1500, 1500

// pubkeyWindow is how far back the SSH journal is read for key logins.
const pubkeyWindow = 30 * 24 * time.Hour

type securityDeps struct {
	store    *store.Store
	settings *settings.Registry
	notify   notify.Emitter
	logger   *slog.Logger

	firewall httpapi.FirewallService
	sites    siteLister
	clamav   *clamav.Manager
	sshAuth  httpapi.SSHAuthMonitor
	update   httpapi.UpdateService
	certs    func() *httpapi.CertReloader
}

// newSecurity builds the security checks. It returns nil on a host that is not
// Linux, and the routes then answer 503.
func newSecurity(ctx context.Context, d securityDeps) *security.Service {
	if runtime.GOOS != "linux" {
		return nil
	}
	o := security.Options{
		Store: d.store, Settings: d.settings, Notify: d.notify, Logger: d.logger,
		Updates:   osdep.NewUbuntuUpdates(&osdep.ExecRunner{Env: osdep.UbuntuEnv}),
		Cmd:       firewall.ExecCmd{},
		Listeners: func() ([]sysinfo.Listener, error) { return sysinfo.Listeners("/proc") },
	}
	// A host without a firewall leaves d.firewall nil, and the assertion fails.
	if fw, ok := d.firewall.(security.Firewall); ok {
		o.Firewall = fw
	}
	if d.sites != nil {
		o.Sites = securitySites(d.store, d.sites)
	}
	if d.clamav != nil {
		o.Virus = securityVirus(d.clamav)
	}
	if d.sshAuth != nil {
		o.KeyUsers = keyUsers(d.sshAuth)
	}
	if d.certs != nil {
		o.BootstrapCert = func() (bool, bool) {
			c := d.certs()
			if c == nil {
				return false, false
			}
			return c.IsBootstrap(), true
		}
	}
	if u, ok := d.update.(*update.Service); ok {
		o.Release = func(ctx context.Context) (string, string, bool) {
			info := u.Check.Info(ctx, false)
			return info.Current, info.Latest, info.Available
		}
	}
	svc := security.New(o)
	// Before the routes: a change nobody confirmed must not survive a restart.
	if err := svc.Recover(ctx); err != nil {
		d.logger.Error("security: an unconfirmed SSH change could not be reverted", "error", err)
	}
	return svc
}

// securityService keeps a nil *security.Service from becoming a non-nil interface.
func securityService(s *security.Service) httpapi.SecurityService {
	if s == nil {
		return nil
	}
	return s
}

// securitySites lists the web roots of the sites that have one, with the account
// each should belong to.
func securitySites(st *store.Store, sites siteLister) func(context.Context) ([]security.SiteRoot, error) {
	return func(ctx context.Context) ([]security.SiteRoot, error) {
		list, err := sites.List(ctx)
		if err != nil {
			return nil, err
		}
		var out []security.SiteRoot
		for _, s := range list {
			if s.Root == "" {
				continue
			}
			r := security.SiteRoot{Domain: s.Domain, Root: s.Root, UID: wwwUID, GID: wwwGID}
			err := st.DB().QueryRowContext(ctx, `SELECT uid, gid FROM site_users WHERE domain = ? AND state = 'isolated'`, s.Domain).
				Scan(&r.UID, &r.GID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("security: read the account of %s: %w", s.Domain, err)
			}
			out = append(out, r)
		}
		return out, nil
	}
}

func securityVirus(c *clamav.Manager) func(context.Context, string) (string, error) {
	return func(ctx context.Context, path string) (string, error) {
		if !c.Status(ctx).Ready() {
			return "", security.ErrNoScanner
		}
		res, err := c.Scan(ctx, path, nil)
		if len(res.Infected) > 0 {
			return res.Infected[0].Signature, nil
		}
		return "", err
	}
}

func keyUsers(mon httpapi.SSHAuthMonitor) func(context.Context) (map[string]bool, error) {
	return func(ctx context.Context) (map[string]bool, error) {
		rep, err := mon.Attempts(ctx, sshauth.Query{Range: pubkeyWindow, Outcome: sshauth.OutcomeSuccess, Limit: 1000})
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for _, a := range rep.Attempts {
			if a.Method == sshauth.MethodPublicKey {
				out[a.User] = true
			}
		}
		return out, nil
	}
}

// addSecurityBuiltins registers the two scheduled scans. They are registered even
// without the service, so their jobs still show and say why they failed.
func addSecurityBuiltins(builtins map[string]cron.BuiltinFunc, svc func() *security.Service) {
	scan := func(families ...security.Family) cron.BuiltinFunc {
		return func(ctx context.Context, out io.Writer) error {
			s := svc()
			if s == nil {
				return errors.New("security checks are not available on this host")
			}
			return s.Run(ctx, "cron", families, func(line string) { _, _ = fmt.Fprintln(out, line) })
		}
	}
	// The file check reads every web root, so it has its own job and time.
	others := slices.DeleteFunc(slices.Clone(security.Families), func(f security.Family) bool { return f == security.FamilyIntegrity })
	builtins[cron.BuiltinSecurityScan] = scan(others...)
	builtins[cron.BuiltinSecurityIntegrity] = scan(security.FamilyIntegrity)
}
