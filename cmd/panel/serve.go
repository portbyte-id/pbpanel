package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/portbyte-id/server-panel/internal/appsec"
	"github.com/portbyte-id/server-panel/internal/audit"
	"github.com/portbyte-id/server-panel/internal/auth"
	"github.com/portbyte-id/server-panel/internal/clamav"
	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/geoip"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/jobs"
	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/security"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sites"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/wafmon"
	"github.com/portbyte-id/server-panel/internal/webui"
	"github.com/portbyte-id/server-panel/web"
)

// Fallbacks used only when a login-policy setting cannot be read. They match
// the registry defaults, so a database hiccup never turns the throttle off.
const (
	fallbackIdle     = 30 * time.Minute
	fallbackAttempts = 5
	fallbackLockout  = 15 * time.Minute

	sweepEvery = time.Hour
	stopGrace  = 15 * time.Second
)

// appsecService is the open-appsec agent as the HTTP layer takes it, or nil when
// the nginx stack (and with it the manager) could not be built. The nil check is
// explicit because a nil *appsec.Manager inside an interface is not nil.
func appsecService(stack *nginxStack) httpapi.AppsecService {
	if stack == nil || stack.Appsec == nil {
		return nil
	}
	return stack.Appsec
}

// serve runs the daemon: it opens the store, wires every package into the HTTP
// handler, listens on panel.bind:panel.port and stops cleanly on SIGTERM or
// SIGINT. A port change from the UI rebinds the listener without a restart.
func serve(ctx context.Context, _ []string) error {
	layout := defaultLayout()

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	st, err := store.Open(layout.DBPath())
	if err != nil {
		return fmt.Errorf("serve: open database: %w", err)
	}
	defer func() { _ = st.Close() }()

	reg, err := settings.New(st)
	if err != nil {
		return fmt.Errorf("serve: settings: %w", err)
	}

	// The login policy reads the registry on every call, so a change in the UI
	// applies to the next login without a restart.
	authSvc := auth.NewService(st, auth.SystemClock{},
		func() time.Duration { return durationSetting(ctx, reg, "session.idle_timeout", fallbackIdle) },
		func() int { return intSetting(ctx, reg, "login.max_attempts", fallbackAttempts) },
		func() time.Duration { return durationSetting(ctx, reg, "login.lockout", fallbackLockout) },
	)

	notifySvc, notifyAdmin := newNotify(ctx, st, reg, layout, logger)
	jobsMgr, err := jobs.New(st, jobs.WithOnFinish(jobsNotifyHook(notifySvc)))
	if err != nil {
		return fmt.Errorf("serve: jobs: %w", err)
	}

	dist, err := web.Dist()
	if err != nil {
		return fmt.Errorf("serve: embedded interface: %w", err)
	}
	ui, err := webui.Handler(dist)
	if err != nil {
		return fmt.Errorf("serve: embedded interface: %w", err)
	}

	paths := httpapi.CertPaths{CertFile: layout.CertPath(), KeyFile: layout.KeyPath()}
	bind, err := reg.Str(ctx, "panel.bind")
	if err != nil {
		return fmt.Errorf("serve: panel.bind: %w", err)
	}
	port, err := reg.Int(ctx, "panel.port")
	if err != nil {
		return fmt.Errorf("serve: panel.port: %w", err)
	}
	// A port change takes effect on restart, so the new port is opened here and the
	// old rule is replaced. A failure is logged: the panel still serves on the port.
	if err := openPanelPort(ctx, port); err != nil {
		logger.Warn("panel port is not open in the host firewall", "port", port, "error", err)
	}

	// Building the stack touches neither Docker nor the disk; a failure here is
	// a wiring problem, and the nginx routes then answer 503.
	var nginxDeps *httpapi.NginxDeps
	// The open-appsec agent's hooks. They stay nil when the nginx stack could not
	// be built, so the Store card and the firewall's engine fields answer 503, which
	// is what a host without a build looks like.
	var (
		appsecAvailable func(ctx context.Context) appsec.Availability
		openAppsecInUse func(ctx context.Context) (bool, error)
	)
	ed, err := newEditor(st, layout)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	// Undo an apply the last run died in, before anything reads or reloads a file
	// it wrote. The nginx reconciler does this too, but only on a host where Docker
	// is up; the program files of the apps must not wait for that. It reloads
	// nothing and is a no-op the second time.
	if restored, err := ed.Recover(); err != nil {
		logger.Error("restoring files from an unfinished apply failed", "error", err)
	} else if len(restored) > 0 {
		logger.Warn("restored files from an unfinished apply", "paths", restored)
	}
	auditW := audit.New(st.DB(),
		audit.WithMirrorPath(filepath.Join(layout.LogsDir(), "audit.log")),
		audit.WithLogger(logger))

	// Certificates before the sites model: it renders tls.conf from the store.
	var (
		tlsSvc   *tlsStack
		tlsState sites.TLSState
		tlsDeps  *httpapi.TLSDeps
	)
	if tlsSvc, err = newTLS(st, reg, layout, auditW, logger, notifySvc); err != nil {
		logger.Error("TLS is not available", "error", err)
		tlsSvc = nil
	} else {
		tlsState, tlsDeps = tlsSvc.state(), tlsSvc.Deps
	}

	nginxStack, err := newNginxStack(st, reg, layout, jobsMgr, ed, tlsState, logger)
	if err != nil {
		logger.Error("nginx is not available", "error", err)
		nginxStack = nil
	} else {
		nginxDeps = nginxStack.deps()
		if tlsDeps != nil {
			tlsDeps.Sites = nginxStack.Sites
		}
		if nginxStack.Appsec != nil {
			appsecAvailable = nginxStack.appsecAvailability
			openAppsecInUse = nginxStack.openAppsecInUse
		}
	}

	files := newFileManager(ctx, st, reg, layout, logger, nginxStack)
	appsSvc, runtimesSvc := newApps(st, ed, layout, logger)
	// An isolated site's account changes under the apps attached to it: their
	// program files are rewritten and supervisord restarts them.
	if nginxStack != nil && nginxStack.Sites != nil {
		if rs, ok := appsSvc.(interface {
			ResyncSite(ctx context.Context, site string) error
		}); ok {
			nginxStack.Sites.SetAccountChanged(rs.ResyncSite)
		}
	}

	// A nil *sites.Manager inside the interface would not compare equal to nil.
	var siteList siteLister
	if nginxStack != nil {
		siteList = nginxStack.Sites
	}
	sweep := &notifySweep{}
	builtins := cronBuiltins(tlsSvc)
	builtins[cron.BuiltinNotifySweep] = sweep.run
	trashClean, uploadClean := diskCleanups(files)
	diskSvc := newDisk(st, layout.Root, siteList, trashClean, uploadClean, reg, logger)
	builtins[cron.BuiltinDiskScan] = runDiskScan(diskSvc, reg)
	// A nil sites manager (nginx not available) leaves the interface nil too.
	var maint maintScheduler
	if nginxStack != nil && nginxStack.Sites != nil {
		maint = nginxStack.Sites
	}
	builtins[cron.BuiltinSiteMaint] = siteMaintBuiltin(maint, notifySvc)
	backups, err := newBackup(st, reg, layout, backupNotifier(notifySvc))
	if err != nil {
		logger.Error("backups are not available", "error", err)
		backups = nil
	}
	addBackupBuiltins(builtins, backups, logger)
	// Built after the services it reads; the built-ins ask for it when they run.
	var sec *security.Service
	addSecurityBuiltins(builtins, func() *security.Service { return sec })
	m7 := newM7(st, reg, layout, appsSvc, siteList, builtins, logger, notifySvc)
	// A deleted site's cron jobs and apps are detached, so none keeps its account.
	if nginxStack != nil && nginxStack.Sites != nil {
		nginxStack.Sites.SetDetacher(func(ctx context.Context, domain string) (sites.Detached, error) {
			var d sites.Detached
			if m7.cron != nil {
				names, err := m7.cron.DetachSite(ctx, domain)
				if err != nil {
					return d, err
				}
				d.CronJobs = names
			}
			if ap, ok := appsSvc.(interface {
				DetachSite(ctx context.Context, site string) ([]string, error)
			}); ok {
				names, err := ap.DetachSite(ctx, domain)
				if err != nil {
					return d, err
				}
				d.Apps = names
			}
			return d, nil
		})
	}

	// Traffic and WAF events come from the logs nginx writes; the collector only
	// reads them, so it runs whether or not nginx is up.
	wafCollector := wafmon.New(wafmon.Options{
		Dir:    filepath.FromSlash(nginx.Paths{Root: filepath.ToSlash(layout.Root)}.SiteLogDir()),
		Logger: logger,
	})
	// The country database behind the world map. Loaded at once when it was
	// downloaded before; the first download is an action on the WAF page.
	geo := geoip.NewStore(filepath.Join(layout.Root, "panel", "geoip"))
	mstack := newMetrics(ctx, st, reg, layout, notifySvc, certSource(tlsSvc), m7.sampler, m7.services, wafCollector, siteList, diskSvc, logger)
	analyticsSvc := newAnalytics(ctx, mstack, reg, geo, wafCollector, layout, logger)
	go wafCollector.Run(ctx)
	var metricsSvc httpapi.MetricsService
	var alertsSvc httpapi.AlertsService
	if mstack != nil {
		metricsSvc = mstack.Service
		if mstack.Alerts != nil {
			alertsSvc = mstack.Alerts
		}
	}

	// listener is assigned below; Rebind runs only on requests, which cannot
	// arrive before it is serving.
	var listener *httpapi.Listener
	if tlsDeps != nil {
		tlsDeps.PanelCerts = func() *httpapi.CertReloader {
			if listener == nil {
				return nil
			}
			return listener.Certs()
		}
	}
	fwSvc := newFirewall(ctx, st, reg, logger)
	sweep.bind(notifySvc, sweepSource{firewall: firewallSource(fwSvc), sites: siteSource(siteList), certs: certSource(tlsSvc)})
	bans := newAutoban(ctx, st, reg, wafCollector, auditW, notifySvc, fwSvc, logger)
	clam := clamav.New(clamav.Options{})
	updater := newUpdate(layout)
	sec = newSecurity(ctx, securityDeps{
		store: st, settings: reg, notify: notifySvc, logger: logger,
		firewall: fwSvc, sites: siteList, clamav: clam, sshAuth: m7.SSHAuth, update: updater,
		certs: func() *httpapi.CertReloader {
			if listener == nil {
				return nil
			}
			return listener.Certs()
		},
	})
	handler, err := httpapi.New(httpapi.Deps{
		Store:          st,
		Settings:       reg,
		Notify:         notifyAdmin,
		Auth:           authSvc,
		Audit:          auditW,
		Jobs:           jobsMgr,
		UI:             ui,
		Nginx:          nginxDeps,
		Appsec:         appsecService(nginxStack),
		Clamav:         clam,
		Security:       securityService(sec),
		OpenAppsec:     appsecAvailable,
		WAFEngineInUse: openAppsecInUse,
		Files:          files,
		Firewall:       fwSvc,
		Bans:           bans,
		IPSet:          ipsetInstaller{},
		Apps:           appsSvc,
		Runtimes:       runtimesSvc,
		TLS:            tlsDeps,
		Sysinfo:        m7.Sysinfo,
		Logs:           m7.Logs,
		Cron:           m7.Cron,
		Metrics:        metricsSvc,
		Alerts:         alertsSvc,
		Routes:         mstack.routeService(),
		PHPSlowlog:     slowlogReader(layout),
		WAFMon:         wafCollector,
		Analytics:      analyticsSvc,
		Geo:            geo,
		SSHAuth:        m7.SSHAuth,
		Docker:         newDockerMgmt(logger),
		Disk:           diskSvc,
		Backups:        backupService(backups),
		Update:         updater,
		Rebind: func(p int) error {
			url, err := listener.ChangePort(p)
			if err == nil {
				if ferr := openPanelPort(ctx, p); ferr != nil {
					logger.Warn("panel port is not open in the host firewall", "port", p, "error", ferr)
				}
				logger.Info("panel port changed", "url", url)
			}
			return err
		},
		Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	listener, err = httpapi.NewListener(handler, paths, bind, httpapi.DefaultGrace)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	if err := listener.Start(port); err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	logger.Info("panel listening", "bind", bind, "port", listener.Port())

	go sweepSessions(ctx, authSvc, logger)
	waitM7 := m7.start(ctx, logger)
	if m7.cron != nil {
		// The default jobs exist now; the disk scan follows du.schedule.
		if err := applyDiskSchedule(ctx, m7.cron, reg); err != nil {
			logger.Error("disk scan schedule", "error", err)
		}
	}
	waitMetrics := mstack.start(ctx)
	if tlsSvc != nil {
		tlsSvc.startAutoIP(ctx, reg, auditW, logger)
	}

	// After the listener: a slow image build or an absent Docker must not keep
	// the operator out of the panel that can show them why.
	if nginxStack != nil {
		nginxStack.start(ctx, logger)
	}

	<-ctx.Done()
	logger.Info("panel stopping")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	if err := listener.Close(shutdownCtx); err != nil {
		logger.Warn("listener did not stop cleanly", "error", err)
	}
	// Cron cancels the jobs it started when ctx ends; give them the grace period
	// to record their outcome.
	waitM7(stopGrace)
	waitMetrics(stopGrace)
	return nil
}

// sweepSessions deletes expired and revoked sessions once an hour.
func sweepSessions(ctx context.Context, svc *auth.Service, logger *slog.Logger) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := svc.Sessions().Sweep(ctx); err != nil {
				logger.Warn("session sweep failed", "error", err)
			}
		}
	}
}

func durationSetting(ctx context.Context, reg *settings.Registry, name string, fallback time.Duration) time.Duration {
	d, err := reg.Duration(ctx, name)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func intSetting(ctx context.Context, reg *settings.Registry, name string, fallback int) int {
	n, err := reg.Int(ctx, name)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}
