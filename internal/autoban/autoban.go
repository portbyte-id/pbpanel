// Package autoban bans abusive addresses from what the panel's monitors see
// (docs/design/auto-ban-plan.md). fw_bans is the record of every ban; the kernel
// sets PANEL-BLOCK matches are a cache of the active ones.
package autoban

import (
	"container/list"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/portbyte-id/server-panel/internal/abuseipdb"
	"github.com/portbyte-id/server-panel/internal/firewall"
	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

// Jail names.
const (
	JailSSHD       = "sshd"
	JailPanelLogin = "panel_login"
	JailWAF        = "waf"
	JailHTTP4xx    = "http_4xx"
	JailScanner    = "scanner"
	JailAbuseIPDB  = "abuseipdb"
	// JailManual marks a ban the operator made. It has no jail configuration.
	JailManual = "manual"
)

// Why a ban stopped being active.
const (
	liftedExpired   = "expired"
	liftedOperator  = "operator"
	liftedAllowlist = "allowlist"
)

const (
	queueSize = 8192
	// maxWindows bounds the addresses being counted; the least recently seen is
	// forgotten first.
	maxWindows     = 100_000
	maxEvidence    = 20
	maxDetail      = 200
	configTTL      = 2 * time.Second
	sweepEvery     = time.Minute
	digestEvery    = 15 * time.Minute
	trustRequests  = 24 * time.Hour
	sshTrustCached = time.Minute
)

// Settings is the part of the settings registry the engine reads.
type Settings interface {
	Str(ctx context.Context, name string) (string, error)
	Bool(ctx context.Context, name string) (bool, error)
	Int(ctx context.Context, name string) (int, error)
	Duration(ctx context.Context, name string) (time.Duration, error)
	Set(ctx context.Context, name, value string) error
}

// Reputation is the AbuseIPDB client.
type Reputation interface {
	Check(ctx context.Context, ip netip.Addr) (score int, err error)
	Report(ctx context.Context, ip netip.Addr, categories []int, comment string) error
}

// Options configures an Engine. Store, Settings and Cmd are required.
type Options struct {
	Store    *store.Store
	Settings Settings
	Cmd      firewall.Cmd
	IPv6     bool
	Notify   notify.Emitter
	// Audit records that the ban limit was hit. Nil records nothing.
	Audit func(ctx context.Context, action, target string, detail any)
	// HostAddrs lists this host's own addresses. Nil reads the interfaces.
	HostAddrs func() []netip.Addr
	// SSHAccepted lists addresses with a successful SSH login within span.
	SSHAccepted func(ctx context.Context, span time.Duration) ([]string, error)
	// Reputation builds an AbuseIPDB client for a key. Nil uses the real one.
	Reputation func(key string) Reputation
	// HaveIPSet reports whether ipset is installed. Nil looks it up.
	HaveIPSet func() bool
	Now       func() time.Time
	Logger    *slog.Logger
}

// Engine counts events per address and bans the ones that cross a jail's limit.
type Engine struct {
	o       Options
	now     func() time.Time
	log     *slog.Logger
	notify  notify.Emitter
	queue   chan Observation
	lookups chan netip.Addr
	reports chan int64
	dropped atomic.Uint64

	cfgMu sync.Mutex
	cfg   *config

	// winMu guards the sliding windows.
	winMu   sync.Mutex
	windows map[windowKey]*list.Element
	lru     *list.List

	// opMu serialises everything that changes fw_bans.
	opMu     sync.Mutex
	recent   []time.Time // new automatic bans in the last minute
	capped   bool
	lastDrop time.Time
	digests  map[string]*digest

	trustMu sync.Mutex
	trusted map[netip.Addr]time.Time // authenticated panel requests
	sshAt   time.Time
	sshIPs  []netip.Addr

	seenMu   sync.Mutex
	seenDay  string
	seenAddr map[netip.Addr]bool // addresses already looked up today
}

// New builds an Engine. Call Run to start it.
func New(o Options) (*Engine, error) {
	if o.Store == nil || o.Settings == nil || o.Cmd == nil {
		return nil, errors.New("autoban: Store, Settings and Cmd are required")
	}
	e := &Engine{
		o: o, now: o.Now, log: o.Logger, notify: notify.Or(o.Notify),
		queue: make(chan Observation, queueSize), lookups: make(chan netip.Addr, 256), reports: make(chan int64, 256),
		windows: map[windowKey]*list.Element{}, lru: list.New(),
		digests: map[string]*digest{}, trusted: map[netip.Addr]time.Time{}, seenAddr: map[netip.Addr]bool{},
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.o.HostAddrs == nil {
		e.o.HostAddrs = interfaceAddrs
	}
	if e.o.HaveIPSet == nil {
		e.o.HaveIPSet = firewall.HaveIPSet
	}
	if e.o.Reputation == nil {
		e.o.Reputation = func(key string) Reputation { return abuseipdb.New(key) }
	}
	return e, nil
}

// Run processes events and sweeps expired bans until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { e.runAbuse(ctx) })
	defer wg.Wait()

	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	e.Sweep(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case o := <-e.queue:
			e.process(ctx, o)
		case <-sweep.C:
			e.Sweep(ctx)
		}
	}
}

// config is the settings and jails as last read.
type config struct {
	at           time.Time
	enabled      bool
	maxPerMinute int
	ignore       []netip.Prefix
	banPrivate   bool
	trustLogins  time.Duration
	v6Prefix     int
	history      time.Duration
	jails        map[string]Jail
}

// config reads the settings and jails, at most every configTTL. A read that fails
// keeps the last good values.
func (e *Engine) config(ctx context.Context) *config {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	now := e.now()
	if e.cfg != nil && now.Sub(e.cfg.at) < configTTL {
		return e.cfg
	}
	c, err := e.readConfig(ctx)
	if err != nil {
		e.log.Error("auto-ban: read the configuration", "error", err)
		if e.cfg != nil {
			e.cfg.at = now
			return e.cfg
		}
		return &config{jails: map[string]Jail{}} // nothing enabled
	}
	c.at = now
	e.cfg = c
	return c
}

func (e *Engine) readConfig(ctx context.Context) (*config, error) {
	s := e.o.Settings
	c := &config{}
	var errs [8]error
	c.enabled, errs[0] = s.Bool(ctx, settings.KeyAutobanEnabled)
	c.maxPerMinute, errs[1] = s.Int(ctx, settings.KeyAutobanMaxPerMinute)
	var ignore string
	ignore, errs[2] = s.Str(ctx, settings.KeyAutobanIgnore)
	c.ignore, errs[3] = settings.CIDRList(ignore)
	c.banPrivate, errs[4] = s.Bool(ctx, settings.KeyAutobanBanPrivate)
	c.trustLogins, errs[5] = s.Duration(ctx, settings.KeyAutobanTrustLogins)
	c.v6Prefix, errs[6] = s.Int(ctx, settings.KeyAutobanIPv6Prefix)
	c.history, errs[7] = s.Duration(ctx, settings.KeyAutobanHistory)
	if err := errors.Join(errs[:]...); err != nil {
		return nil, err
	}
	jails, err := e.Jails(ctx)
	if err != nil {
		return nil, err
	}
	c.jails = make(map[string]Jail, len(jails))
	for _, j := range jails {
		c.jails[j.Name] = j
	}
	return c, nil
}

func (e *Engine) invalidate() {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	e.cfg = nil
}

// JailActive reports whether events for a jail would count now, so a source can
// skip its own work when they would not.
func (e *Engine) JailActive(ctx context.Context, name string) bool {
	c := e.config(ctx)
	return c.enabled && c.jails[name].Enabled
}

// Window is how far back a jail counts events, or zero when it is not counting.
func (e *Engine) Window(ctx context.Context, name string) time.Duration {
	if !e.JailActive(ctx, name) {
		return 0
	}
	return time.Duration(e.config(ctx).jails[name].WindowSeconds) * time.Second
}

// SetEnabled turns automatic banning on or off.
func (e *Engine) SetEnabled(ctx context.Context, on bool) error {
	v := "false"
	if on {
		v = "true"
	}
	if err := e.o.Settings.Set(ctx, settings.KeyAutobanEnabled, v); err != nil {
		return err
	}
	e.invalidate()
	return nil
}

func interfaceAddrs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Addr().Unmap())
		}
	}
	return out
}
