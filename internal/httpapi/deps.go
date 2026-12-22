package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/portbyte-id/server-panel/internal/appsec"
	"github.com/portbyte-id/server-panel/internal/audit"
	"github.com/portbyte-id/server-panel/internal/auth"
	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

// defaultActor is the account name recorded when Deps does not name one. The
// panel has exactly one admin (decision 3), so there is one name to record.
const defaultActor = "admin"

// AuditWriter is the audit package's write path, narrowed to the one method the
// middleware calls. *audit.Writer implements it; tests substitute a recorder.
type AuditWriter interface {
	Write(ctx context.Context, e audit.Entry) error
}

// Deps is everything the HTTP layer is given. It is a value, built once by the
// caller and never mutated, which is what keeps handlers free of globals.
type Deps struct {
	Store    *store.Store
	Settings *settings.Registry
	Auth     *auth.Service
	Audit    AuditWriter
	Jobs     *jobs.Manager
	// UI serves the embedded single-page app. Nil leaves the panel API-only,
	// which is what the httptest suites want: they assert on JSON, not HTML.
	UI     http.Handler
	Logger *slog.Logger

	// Rebind moves the live listener to a new port and returns only after the
	// new one is serving; an error means nothing changed. Nil disables live
	// port changes (the httptest suites, which have no listener).
	Rebind func(port int) error

	// Nginx carries the nginx and sites features. Nil leaves their routes
	// answering 503, which is what a host without Docker looks like.
	Nginx *NginxDeps

	// Files is the file manager. Nil leaves /api/fm answering 503.
	Files FileManager

	// Firewall is the iptables firewall. Nil leaves /api/firewall answering 503.
	Firewall FirewallService

	// Security is the security checks. Nil leaves /api/security answering 503.
	Security SecurityService
	// Bans is the automatic-ban engine. Nil leaves /api/firewall/bans answering 503.
	Bans BanService

	// IPSet installs the tool the ban sets need when auto-ban is turned on.
	IPSet IPSetInstaller

	// Apps runs Go, Node.js and command apps under supervisord. Nil leaves
	// /api/apps answering 503, which is what a host without supervisord looks like.
	Apps AppsService

	// Runtimes installs Node.js versions. Nil leaves /api/runtimes answering 503.
	Runtimes RuntimesService

	// TLS carries certificates for sites and the panel. Nil leaves the TLS
	// routes answering 503.
	TLS *TLSDeps

	// Sysinfo is the host sampler and the service allowlist. Nil leaves
	// /api/sysinfo and /api/services answering 503.
	Sysinfo SysinfoService

	// Logs is the log viewer. Nil leaves /api/logs answering 503.
	Logs LogsService

	// Cron is the job scheduler. Nil leaves /api/cron answering 503.
	Cron CronService

	// Notify is the notification bell, list, channels and delivery log. Nil leaves
	// /api/notify answering 503.
	Notify NotifyService

	// Metrics is the stored history: host, disk, service and site charts, and the
	// alert rules. Nil leaves /api/metrics and /api/alerts answering 503.
	Metrics MetricsService

	// Alerts is the threshold alert rules over the metrics history. Nil leaves
	// /api/alerts answering 503.
	Alerts AlertsService

	// Routes is the slow-request view: per-route totals, the slowest requests
	// and pool saturation warnings. Nil leaves those routes answering 503.
	Routes RouteService

	// PHPSlowlog reads a site's PHP-FPM slow log. Nil leaves its route
	// answering 503.
	PHPSlowlog SlowlogReader

	// WAFMon is the traffic monitor and WAF event reader. Nil leaves
	// /api/waf/traffic, /requests and /events answering 503.
	WAFMon WAFMonitor

	// Appsec is the open-appsec agent: the Store card, and its install and
	// uninstall jobs. Nil leaves /api/appsec answering 503, which is what a panel
	// without the engine's package looks like.
	Appsec AppsecService

	// Clamav is ClamAV: the Store card, its install and uninstall jobs, and the
	// scan action the file manager offers. Nil leaves /api/clamav answering 503.
	Clamav ClamavService

	// OpenAppsec carries the engine's state into the firewall status and overview
	// JSON: the availability verdict, the agent's version and the tracking warning
	// the interface renders verbatim. Nil leaves those fields out.
	OpenAppsec func(ctx context.Context) appsec.Availability

	// WAFEngineInUse reports whether any site's firewall runs the open-appsec
	// engine. The uninstall job refuses while it does. Nil reads as no site using
	// it, which is what the httptest suites want.
	WAFEngineInUse func(ctx context.Context) (bool, error)

	// Geo is the country database behind the world map. Nil leaves the map
	// empty and the download answering 503.
	Geo GeoSource

	// Analytics is the traffic analytics behind each site's Analytics page. Nil
	// leaves its routes answering 503.
	Analytics AnalyticsService

	// SSHAuth is the SSH login-attempt monitor over the sshd journal. Nil leaves
	// /api/ssh/attempts answering 503.
	SSHAuth SSHAuthMonitor

	// Docker is the Docker page: listings, resource monitor and container
	// controls. Nil leaves /api/docker answering 503.
	Docker DockerService

	// Disk is the disk explorer: scans, folder trees, growth, owners and
	// cleanups. Nil leaves /api/disk answering 503.
	Disk DiskService

	// Backups is the panel configuration backups. Nil leaves /api/backups
	// answering 503.
	Backups BackupService

	// Update is the version check and the detached upgrade. Nil leaves
	// /api/update answering 503.
	Update UpdateService

	// Actor is the single admin account's username, recorded in /api/me and as
	// the audit actor. Empty means defaultActor.
	Actor string
}

// validate fills in the optional fields and reports a dependency the server
// cannot run without. A missing one is a wiring mistake, so it fails at
// construction rather than on the first request that needs it.
func (d *Deps) validate() error {
	switch {
	case d.Store == nil:
		return errors.New("httpapi: Deps.Store is required")
	case d.Settings == nil:
		return errors.New("httpapi: Deps.Settings is required")
	case d.Auth == nil:
		return errors.New("httpapi: Deps.Auth is required")
	case d.Audit == nil:
		return errors.New("httpapi: Deps.Audit is required")
	case d.Jobs == nil:
		return errors.New("httpapi: Deps.Jobs is required")
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Actor == "" {
		d.Actor = defaultActor
	}
	return nil
}
