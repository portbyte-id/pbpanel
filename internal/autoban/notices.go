package autoban

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
)

// digest collects one jail's bans, so an attack sends one message and not hundreds.
type digest struct {
	start time.Time
	count int
	lines []string
}

var jailNouns = map[string]string{
	JailSSHD:       "failed SSH logins",
	JailPanelLogin: "failed panel logins",
	JailWAF:        "blocked requests",
	JailHTTP4xx:    "client errors",
	JailScanner:    "probe requests",
}

func jailEvents(jail string) string {
	if n, ok := jailNouns[jail]; ok {
		return n
	}
	return "events"
}

// shortDuration writes 10m and 1h, not 10m0s and 1h0m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// addDigest records an automatic ban for the next message. The caller holds opMu.
func (e *Engine) addDigest(b Ban) {
	d := e.digests[b.Jail]
	if d == nil {
		d = &digest{start: e.now()}
		e.digests[b.Jail] = d
	}
	d.count++
	if len(d.lines) < 10 {
		d.lines = append(d.lines, b.Addr+": "+b.Reason)
	}
}

// capHit reports that bans are being dropped. The caller holds opMu.
func (e *Engine) capHit(ctx context.Context, why string) {
	e.log.Warn("auto-ban: ban limit reached; further bans are dropped", "reason", why)
	if e.o.Audit != nil {
		e.o.Audit(ctx, "autoban.cap_hit", "firewall", map[string]string{"reason": why})
	}
	e.notify.Emit(ctx, notify.Event{
		Kind: notify.KindBanCapHit, Key: notify.KindBanCapHit, Source: "autoban",
		Subject: "Automatic bans are being dropped: " + why,
		Body:    "Addresses that cross a jail's limit are not banned until the rate falls.",
		Link:    "/firewall?tab=bans",
	})
}

// flushNotices sends the digests whose window has closed and clears the cap
// warning after a quiet minute. The caller holds opMu.
func (e *Engine) flushNotices(ctx context.Context) {
	now := e.now()
	jails := make([]string, 0, len(e.digests))
	for jail, d := range e.digests {
		if now.Sub(d.start) >= digestEvery {
			jails = append(jails, jail)
		}
	}
	slices.Sort(jails)
	for _, jail := range jails {
		d := e.digests[jail]
		delete(e.digests, jail)
		noun := "addresses"
		if d.count == 1 {
			noun = "address"
		}
		e.notify.Emit(ctx, notify.Event{
			Kind: notify.KindBanAdded, Key: notify.KindBanAdded + ":" + jail, Source: "autoban",
			Subject: fmt.Sprintf("%d %s banned by %s", d.count, noun, jail),
			Body:    strings.Join(d.lines, "\n"),
			Link:    "/firewall?tab=bans&jail=" + jail,
		})
	}
	if e.capped && now.Sub(e.lastDrop) > time.Minute {
		e.capped = false
		e.notify.Emit(ctx, notify.Event{
			Kind: notify.KindBanCapHit, Key: notify.KindBanCapHit, Source: "autoban", Resolved: true,
			Subject: "Automatic bans are no longer being dropped",
			Link:    "/firewall?tab=bans",
		})
	}
}
