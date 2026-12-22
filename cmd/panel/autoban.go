package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"text/tabwriter"
	"time"

	"github.com/portbyte-id/server-panel/internal/audit"
	"github.com/portbyte-id/server-panel/internal/autoban"
	"github.com/portbyte-id/server-panel/internal/firewall"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sshauth"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/tls"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// sshPollEvery is how often the sshd jail reads the journal.
const sshPollEvery = 5 * time.Second

// hostAddrs are this server's own addresses, which are never banned.
func hostAddrs() []netip.Addr {
	var out []netip.Addr
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p.Addr().Unmap())
			}
		}
	}
	if ip, ok := tls.PublicIPv4(); ok {
		if a, err := netip.ParseAddr(ip); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// newAutoban builds the ban engine, feeds it from the monitors and starts it. A
// host without the firewall has no engine and its routes answer 503.
func newAutoban(ctx context.Context, st *store.Store, reg *settings.Registry, waf *wafmon.Collector,
	auditW *audit.Writer, notifier notify.Emitter, fw httpapi.FirewallService, logger *slog.Logger) httpapi.BanService {
	if fw == nil {
		return nil
	}
	journal := sshauth.Journalctl{Run: nginx.ExecRunner{}}
	eng, err := autoban.New(autoban.Options{
		Store: st, Settings: reg, Cmd: firewall.ExecCmd{}, IPv6: firewall.HostHasIPv6(),
		Notify:    notifier,
		HostAddrs: hostAddrs,
		Audit: func(ctx context.Context, action, target string, detail any) {
			if err := auditW.Write(ctx, audit.Entry{Actor: "autoban", Action: action, Target: target, Result: audit.Success, Detail: detail}); err != nil {
				logger.Error("auto-ban: audit", "error", err)
			}
		},
		SSHAccepted: func(ctx context.Context, span time.Duration) ([]string, error) {
			return journal.Accepted(ctx, nil, span)
		},
		Logger: logger,
	})
	if err != nil {
		logger.Error("automatic bans are not available", "error", err)
		return nil
	}
	waf.Observe(eng.ObserveRequest)
	waf.ObserveEvents(eng.ObserveWAF)
	go eng.Run(ctx)
	go followSSH(ctx, eng, &sshauth.Follower{Journal: journal}, logger)
	return eng
}

// followSSH feeds failed SSH logins to the sshd jail while it is on.
func followSSH(ctx context.Context, eng *autoban.Engine, f *sshauth.Follower, logger *slog.Logger) {
	t := time.NewTicker(sshPollEvery)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		window := eng.Window(ctx, autoban.JailSSHD)
		if window == 0 {
			f.Reset()
			continue
		}
		attempts, err := f.Poll(ctx, window)
		if err != nil && !failing {
			logger.Warn("auto-ban: read the sshd journal", "error", err)
		}
		failing = err != nil
		for _, a := range attempts {
			eng.ObserveSSH(a)
		}
	}
}

// ipsetInstaller installs ipset when automatic bans are turned on without it.
type ipsetInstaller struct{}

func (ipsetInstaller) Installed() bool { return firewall.HaveIPSet() }

func (ipsetInstaller) Install(ctx context.Context) error {
	return osdep.NewUbuntu(osdep.DefaultRunner()).InstallPackages(ctx, []string{"ipset"})
}

// consoleBans opens the engine for a one-shot command: the database and ipset,
// with no daemon.
func consoleBans(dbPath string) (*autoban.Engine, func(), error) {
	st, err := openStore(dbPath)
	if err != nil {
		return nil, nil, err
	}
	reg, err := settings.New(st)
	if err == nil {
		var eng *autoban.Engine
		eng, err = autoban.New(autoban.Options{
			Store: st, Settings: reg, Cmd: firewall.ExecCmd{}, IPv6: firewall.HostHasIPv6(),
		})
		if err == nil {
			return eng, func() { _ = st.Close() }, nil
		}
	}
	_ = st.Close()
	return nil, nil, err
}

// banList prints the active bans (`pbp ban list`).
func banList(ctx context.Context, w io.Writer, dbPath string) error {
	eng, done, err := consoleBans(dbPath)
	if err != nil {
		return err
	}
	defer done()
	bans, err := eng.List(ctx, autoban.ListQuery{Limit: 500})
	if err != nil {
		return fmt.Errorf("ban list: %w", err)
	}
	if len(bans) == 0 {
		_, err = fmt.Fprintln(w, "no active bans")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ADDRESS\tJAIL\tEXPIRES\tREASON")
	for _, b := range bans {
		expires := "never"
		if b.ExpiresAt != nil {
			expires = b.ExpiresAt.Local().Format("2006-01-02 15:04")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", b.Addr, b.Jail, expires, b.Reason)
	}
	return tw.Flush()
}

// banFlush lifts every ban from a console (`pbp ban flush`).
func banFlush(ctx context.Context, w io.Writer, dbPath string) error {
	eng, done, err := consoleBans(dbPath)
	if err != nil {
		return err
	}
	defer done()
	n, err := eng.Flush(ctx)
	if err != nil {
		return fmt.Errorf("ban flush: %w", err)
	}
	_, err = fmt.Fprintf(w, "lifted %d bans\n", n)
	return err
}

// unban lifts the bans covering one address (`pbp unban <addr>`).
func unban(ctx context.Context, w io.Writer, dbPath, addr string) error {
	eng, done, err := consoleBans(dbPath)
	if err != nil {
		return err
	}
	defer done()
	n, err := eng.UnbanAddr(ctx, addr)
	if err != nil {
		return fmt.Errorf("unban: %w", err)
	}
	if n == 0 {
		return errors.New("unban: no active ban covers " + addr)
	}
	_, err = fmt.Fprintf(w, "lifted %d bans covering %s\n", n, addr)
	return err
}
