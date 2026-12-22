package autoban

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/sshauth"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// Observation is one countable event from one address.
type Observation struct {
	Jail   string
	Addr   netip.Addr
	At     time.Time // zero means now
	Detail string
	// Once, when set, counts events sharing it once within the window.
	Once string
}

// Observe queues an event. It never blocks: when the engine is behind, the event
// is dropped and counted.
func (e *Engine) Observe(o Observation) {
	select {
	case e.queue <- o:
	default:
		e.dropped.Add(1)
	}
}

func (e *Engine) observeIP(jail, ip string, at time.Time, detail, once string) {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	e.Observe(Observation{Jail: jail, Addr: a.Unmap().WithZone(""), At: at, Detail: detail, Once: once})
}

// ObserveLogin counts a failed panel login.
func (e *Engine) ObserveLogin(ip string) {
	if e.JailActive(context.Background(), JailPanelLogin) {
		e.observeIP(JailPanelLogin, ip, time.Time{}, "failed panel login", "")
	}
}

// ObserveSSH counts a failed SSH attempt. One connection that fails logs more than
// one record, so records sharing a source port count once.
func (e *Engine) ObserveSSH(a sshauth.Attempt) {
	if a.Outcome != sshauth.OutcomeFailed {
		return
	}
	e.observeIP(JailSSHD, a.IP, a.At,
		fmt.Sprintf("failed SSH %s login for %q", a.Method, a.User), a.IP+":"+strconv.Itoa(a.Port))
}

// ObserveWAF counts a request the web application firewall blocked.
func (e *Engine) ObserveWAF(ev wafmon.Event) {
	if ev.Action != "blocked" || !e.JailActive(context.Background(), JailWAF) {
		return
	}
	e.observeIP(JailWAF, ev.IP, ev.Time, strings.TrimSpace(ev.Site+" blocked "+ev.Method+" "+ev.URI), "")
}

// ObserveRequest feeds the access-log jails. It runs for every request, so it only
// filters and queues.
func (e *Engine) ObserveRequest(r wafmon.Request) {
	c := e.config(context.Background())
	if !c.enabled || strings.HasPrefix(r.Path, "/.well-known/acme-challenge/") {
		return
	}
	detail := func() string {
		return fmt.Sprintf("%s %s %s → %d", r.Site, r.Method, r.Path, r.Status)
	}
	if j := c.jails[JailHTTP4xx]; j.Enabled && slices.Contains(j.Statuses, r.Status) {
		e.observeIP(JailHTTP4xx, r.IP, r.Time, detail(), "")
	}
	if j := c.jails[JailScanner]; j.Enabled {
		path := strings.ToLower(r.Path)
		for _, p := range j.Paths {
			if strings.HasPrefix(path, strings.ToLower(p)) {
				e.observeIP(JailScanner, r.IP, r.Time, detail(), "")
				break
			}
		}
	}
}

type windowKey struct {
	jail string
	addr netip.Prefix
}

type sample struct {
	At     time.Time `json:"at"`
	Addr   string    `json:"addr"`
	Detail string    `json:"detail"`
	once   string
}

type window struct {
	key    windowKey
	events []sample
}

// banPrefix is what banning one address covers.
func banPrefix(a netip.Addr, v6Bits int) netip.Prefix {
	if a.Is4() {
		return host(a)
	}
	p, err := a.Prefix(v6Bits)
	if err != nil {
		return host(a)
	}
	return p
}

// process counts one event and bans when the jail's limit is reached.
func (e *Engine) process(ctx context.Context, o Observation) {
	c := e.config(ctx)
	j, ok := c.jails[o.Jail]
	if !c.enabled || !ok || !j.Enabled || !o.Addr.IsValid() {
		return
	}
	now := e.now()
	if o.At.IsZero() || o.At.After(now) {
		o.At = now
	}
	cutoff := now.Add(-time.Duration(j.WindowSeconds) * time.Second)
	if o.At.Before(cutoff) {
		return // a backfilled line from before the window
	}
	addr := o.Addr.Unmap().WithZone("")
	e.queueLookup(c, addr)
	if len(o.Detail) > maxDetail {
		o.Detail = strings.ToValidUTF8(o.Detail[:maxDetail], "")
	}
	key := windowKey{o.Jail, banPrefix(addr, c.v6Prefix)}

	e.winMu.Lock()
	w := e.window(key)
	w.events = slices.DeleteFunc(w.events, func(s sample) bool { return s.At.Before(cutoff) })
	if o.Once != "" && slices.ContainsFunc(w.events, func(s sample) bool { return s.once == o.Once }) {
		e.winMu.Unlock()
		return
	}
	w.events = append(w.events, sample{At: o.At.UTC(), Addr: addr.String(), Detail: o.Detail, once: o.Once})
	if len(w.events) > j.Threshold {
		w.events = slices.Delete(w.events, 0, len(w.events)-j.Threshold)
	}
	var full []sample
	if len(w.events) >= j.Threshold {
		full = slices.Clone(w.events)
	}
	e.winMu.Unlock()

	if full == nil {
		return
	}
	keep, err := e.autoBan(ctx, c, j, key.addr, full)
	if err != nil {
		e.log.Error("auto-ban failed", "jail", j.Name, "address", key.addr, "error", err)
	}
	e.winMu.Lock()
	defer e.winMu.Unlock()
	if el, ok := e.windows[key]; ok {
		if len(keep) == 0 {
			e.lru.Remove(el)
			delete(e.windows, key)
			return
		}
		el.Value.(*window).events = keep
	}
}

// window returns the window for key, newest first in the eviction order. The
// caller holds winMu.
func (e *Engine) window(key windowKey) *window {
	if el, ok := e.windows[key]; ok {
		e.lru.MoveToFront(el)
		return el.Value.(*window)
	}
	if e.lru.Len() >= maxWindows {
		last := e.lru.Back()
		delete(e.windows, last.Value.(*window).key)
		e.lru.Remove(last)
	}
	w := &window{key: key}
	e.windows[key] = e.lru.PushFront(w)
	return w
}
