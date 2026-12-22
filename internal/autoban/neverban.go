package autoban

import (
	"context"
	"net/netip"
	"time"

	"github.com/portbyte-id/server-panel/internal/settings"
)

var alwaysSpared = prefixes("127.0.0.0/8", "::1/128", "0.0.0.0/8", "::/128", "224.0.0.0/4", "ff00::/8")

var privateRanges = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
	"169.254.0.0/16", "fc00::/7", "fe80::/10")

func prefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, v := range s {
		out[i] = netip.MustParsePrefix(v)
	}
	return out
}

func overlapsAny(p netip.Prefix, list []netip.Prefix) bool {
	for _, q := range list {
		if p.Overlaps(q) {
			return true
		}
	}
	return false
}

func host(a netip.Addr) netip.Prefix { return netip.PrefixFrom(a, a.BitLen()) }

// Trust records an authenticated panel request, so the address that made it is not
// banned for a day.
func (e *Engine) Trust(ip string) {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	e.trustMu.Lock()
	defer e.trustMu.Unlock()
	e.trusted[a.Unmap().WithZone("")] = e.now()
}

// NeverBan reports why a prefix must not be banned, or "" when it may be. A check
// that cannot read its source refuses the ban: a missed ban is cheaper than
// locking the operator out.
func (e *Engine) NeverBan(ctx context.Context, p netip.Prefix) string {
	c := e.config(ctx)
	if overlapsAny(p, alwaysSpared) {
		return "it is a loopback or multicast address"
	}
	if !c.banPrivate && overlapsAny(p, privateRanges) {
		return "it is a private address"
	}
	if overlapsAny(p, c.ignore) {
		return "it is on the auto-ban ignore list"
	}
	for _, a := range e.o.HostAddrs() {
		if p.Contains(a) {
			return "it is one of this server's own addresses"
		}
	}
	if domain, err := e.o.Settings.Str(ctx, settings.KeyPanelDomain); err == nil {
		if a, err := netip.ParseAddr(domain); err == nil && p.Contains(a) {
			return "it is the panel's own address"
		}
	}

	allowed, err := e.addresses(ctx, `SELECT addr FROM fw_allowlist`)
	if err != nil {
		return "the allow list could not be read"
	}
	if overlapsAny(p, allowed) {
		return "it is on the firewall allow list"
	}
	since := e.now().Add(-max(c.trustLogins, trustRequests)).UTC().Format(time.RFC3339Nano)
	sessions, err := e.addresses(ctx, `SELECT ip FROM sessions WHERE revoked_at IS NULL AND last_seen_at >= ?`, since)
	if err != nil {
		return "the panel sessions could not be read"
	}
	if overlapsAny(p, sessions) {
		return "it has a panel session"
	}

	if e.recentRequest(p) {
		return "it used the panel in the last day"
	}
	if c.trustLogins > 0 && e.o.SSHAccepted != nil {
		ips, err := e.sshLogins(ctx, c.trustLogins)
		if err != nil {
			// A host without a readable sshd journal has no SSH logins to trust.
			e.log.Debug("auto-ban: read the SSH logins", "error", err)
		}
		for _, a := range ips {
			if p.Contains(a) {
				return "it logged in over SSH recently"
			}
		}
	}
	return ""
}

func (e *Engine) recentRequest(p netip.Prefix) bool {
	e.trustMu.Lock()
	defer e.trustMu.Unlock()
	cutoff := e.now().Add(-trustRequests)
	for a, at := range e.trusted {
		if at.Before(cutoff) {
			delete(e.trusted, a)
			continue
		}
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// sshLogins returns the addresses with a successful SSH login within span, read at
// most once a minute.
func (e *Engine) sshLogins(ctx context.Context, span time.Duration) ([]netip.Addr, error) {
	e.trustMu.Lock()
	defer e.trustMu.Unlock()
	if !e.sshAt.IsZero() && e.now().Sub(e.sshAt) < sshTrustCached {
		return e.sshIPs, nil
	}
	raw, err := e.o.SSHAccepted(ctx, span)
	if err != nil {
		return e.sshIPs, err
	}
	ips := make([]netip.Addr, 0, len(raw))
	for _, s := range raw {
		if a, err := netip.ParseAddr(s); err == nil {
			ips = append(ips, a.Unmap())
		}
	}
	e.sshIPs, e.sshAt = ips, e.now()
	return ips, nil
}

// addresses reads a one-column query of addresses or CIDRs. Values that are
// neither are skipped.
func (e *Engine) addresses(ctx context.Context, query string, args ...any) ([]netip.Prefix, error) {
	rows, err := e.o.Store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []netip.Prefix
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
		} else if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, host(a.Unmap().WithZone("")))
		}
	}
	return out, rows.Err()
}
