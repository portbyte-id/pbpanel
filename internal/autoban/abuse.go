package autoban

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/portbyte-id/server-panel/internal/settings"
)

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// public reports whether an address may be sent to a third party.
func public(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// client returns the AbuseIPDB client, or nil when no key is set.
func (e *Engine) client(ctx context.Context) Reputation {
	key, err := e.o.Settings.Str(ctx, settings.KeyAbuseIPDBAPIKey)
	if err != nil || key == "" {
		return nil
	}
	return e.o.Reputation(key)
}

// queueLookup asks for an address's score on its first event of the day, when the
// abuseipdb jail is on.
func (e *Engine) queueLookup(c *config, a netip.Addr) {
	if !c.jails[JailAbuseIPDB].Enabled || !public(a) {
		return
	}
	e.seenMu.Lock()
	defer e.seenMu.Unlock()
	day := e.now().UTC().Format(time.DateOnly)
	if day != e.seenDay || len(e.seenAddr) >= maxWindows {
		e.seenDay, e.seenAddr = day, map[netip.Addr]bool{}
	}
	if e.seenAddr[a] {
		return
	}
	e.seenAddr[a] = true
	select {
	case e.lookups <- a:
	default:
	}
}

// queueReport reports an automatic ban when the operator turned that on.
func (e *Engine) queueReport(ctx context.Context, b Ban) {
	on, err := e.o.Settings.Bool(ctx, settings.KeyAbuseIPDBReport)
	if err != nil || !on || b.Jail == JailAbuseIPDB {
		return
	}
	select {
	case e.reports <- b.ID:
	default:
	}
}

// runAbuse makes the network calls, away from the event loop.
func (e *Engine) runAbuse(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case a := <-e.lookups:
			if err := e.lookup(ctx, a); err != nil {
				e.log.Warn("auto-ban: AbuseIPDB lookup", "error", err)
			}
		case id := <-e.reports:
			err := e.Report(ctx, id)
			if err != nil && !errors.Is(err, ErrNoAbuseKey) && !errors.Is(err, ErrNotReportable) {
				e.log.Warn("auto-ban: AbuseIPDB report", "ban", id, "error", err)
			}
		}
	}
}

// lookup scores one address, within the day's budget and cache, and bans it when
// the score reaches the jail's threshold.
func (e *Engine) lookup(ctx context.Context, a netip.Addr) error {
	c := e.config(ctx)
	j := c.jails[JailAbuseIPDB]
	if !c.enabled || !j.Enabled {
		return nil
	}
	db := e.o.Store.DB()
	var score int
	err := db.QueryRowContext(ctx, `SELECT score FROM fw_abuse_cache WHERE addr = ? AND checked_at > ?`,
		a.String(), stamp(e.now().Add(-24*time.Hour))).Scan(&score)
	if errors.Is(err, sql.ErrNoRows) {
		client := e.client(ctx)
		if client == nil {
			return nil
		}
		budget, err := e.o.Settings.Int(ctx, settings.KeyAbuseIPDBBudget)
		if err != nil {
			return err
		}
		var used int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fw_abuse_cache WHERE checked_at >= ?`,
			stamp(e.now().UTC().Truncate(24*time.Hour))).Scan(&used); err != nil {
			return err
		}
		if used >= budget {
			return nil
		}
		if score, err = client.Check(ctx, a); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO fw_abuse_cache (addr, score, checked_at) VALUES (?, ?, ?)
			 ON CONFLICT (addr) DO UPDATE SET score = excluded.score, checked_at = excluded.checked_at`,
			a.String(), score, stamp(e.now())); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if score < j.Threshold {
		return nil
	}
	return e.banReputation(ctx, c, j, a, score)
}

func (e *Engine) banReputation(ctx context.Context, c *config, j Jail, a netip.Addr, score int) error {
	p := banPrefix(a, c.v6Prefix)
	if e.NeverBan(ctx, p) != "" {
		return nil
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	last, err := e.latest(ctx, p)
	if err != nil {
		return err
	}
	// An address the operator released today stays released.
	if last != nil && (e.active(last) || (last.LiftedBy == liftedOperator && last.LiftedAt != nil && e.now().Sub(*last.LiftedAt) < 24*time.Hour)) {
		return nil
	}
	if over, err := e.overCap(ctx, c); err != nil || over {
		return err
	}
	offense, err := e.offense(ctx, c, p)
	if err != nil {
		return err
	}
	now := e.now().UTC()
	b, err := e.insert(ctx, p, j.Name, fmt.Sprintf("AbuseIPDB score %d", score),
		[]Evidence{{now, a.String(), "AbuseIPDB confidence score"}}, 1, offense, j.duration(offense), &score)
	if err != nil {
		return err
	}
	e.recent = append(e.recent, e.now())
	e.addDigest(b)
	return nil
}

// reportCategories are AbuseIPDB's: 18 brute force, 21 web app attack, 22 SSH.
var reportCategories = map[string][]int{
	JailSSHD:       {18, 22},
	JailPanelLogin: {18},
	JailWAF:        {21},
	JailHTTP4xx:    {21},
	JailScanner:    {21},
	JailManual:     {18},
}

// Report sends one ban to AbuseIPDB, once. The comment carries counts only: the
// evidence holds user names and paths that are not the panel's to publish.
func (e *Engine) Report(ctx context.Context, id int64) error {
	client := e.client(ctx)
	if client == nil {
		return ErrNoAbuseKey
	}
	b, err := e.Get(ctx, id)
	if err != nil {
		return err
	}
	if b.ReportedAt != nil {
		return nil
	}
	raw := b.Addr
	if len(b.Evidence) > 0 {
		raw = b.Evidence[0].Addr
	}
	p, err := netip.ParsePrefix(raw)
	a := p.Addr()
	if err != nil {
		if a, err = netip.ParseAddr(raw); err != nil {
			return ErrNotReportable
		}
	}
	categories, ok := reportCategories[b.Jail]
	if !ok || !public(a) {
		return ErrNotReportable
	}
	comment := b.Reason + " (server-panel automatic ban)"
	if b.Jail == JailManual {
		comment = "Abusive address blocked by a server administrator"
	}
	if err := client.Report(ctx, a, categories, comment); err != nil {
		return err
	}
	_, err = e.o.Store.DB().ExecContext(ctx, `UPDATE fw_bans SET reported_at = ? WHERE id = ?`, stamp(e.now()), id)
	return err
}
