package autoban

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/sshauth"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// fakeSets simulates ipset: "name prefix" -> timeout argument.
type fakeSets struct {
	mu      sync.Mutex
	entries map[string]string
}

func (f *fakeSets) Output(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for k, v := range f.entries {
		set, addr, _ := strings.Cut(k, " ")
		if set == args[1] {
			b.WriteString("add " + set + " " + strings.TrimSuffix(addr, "/32") + " timeout " + v + " packets 3 bytes 180\n")
		}
	}
	return []byte(b.String()), nil
}

func (f *fakeSets) RunStdin(_ context.Context, stdin, _ string, args ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	apply := func(fields []string) {
		switch fields[0] {
		case "add":
			f.entries[fields[1]+" "+fields[2]] = fields[4]
		case "del":
			delete(f.entries, fields[1]+" "+fields[2])
		case "flush":
			for k := range f.entries {
				if strings.HasPrefix(k, fields[1]+" ") {
					delete(f.entries, k)
				}
			}
		}
	}
	if slices.Contains(args, "restore") {
		for l := range strings.SplitSeq(strings.TrimSpace(stdin), "\n") {
			apply(strings.Fields(l))
		}
		return nil
	}
	apply(args)
	return nil
}

func (f *fakeSets) has(set, addr string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.entries[set+" "+addr]
	return v, ok
}

type events struct{ got []notify.Event }

func (e *events) Emit(_ context.Context, ev notify.Event) { e.got = append(e.got, ev) }

type rig struct {
	t      *testing.T
	ctx    context.Context
	e      *Engine
	st     *store.Store
	reg    *settings.Registry
	sets   *fakeSets
	sent   *events
	now    time.Time
	ssh    []string
	audits []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg, err := settings.New(st)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, ctx: context.Background(), st: st, reg: reg, sets: &fakeSets{entries: map[string]string{}},
		sent: &events{}, now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	r.e, err = New(Options{
		Store: st, Settings: reg, Cmd: r.sets, IPv6: true, Notify: r.sent,
		Now:         func() time.Time { return r.now },
		HaveIPSet:   func() bool { return true },
		HostAddrs:   func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("198.51.100.1")} },
		SSHAccepted: func(context.Context, time.Duration) ([]string, error) { return r.ssh, nil },
		Audit:       func(_ context.Context, action, _ string, _ any) { r.audits = append(r.audits, action) },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.set(settings.KeyAutobanEnabled, "true")
	r.exec(`UPDATE fw_state SET enabled = 1, confirmed_v4 = '-A PANEL-BLOCK -m set --match-set panel-ban4 src -j DROP'`)
	return r
}

func (r *rig) set(key, value string) {
	r.t.Helper()
	if err := r.reg.Set(r.ctx, key, value); err != nil {
		r.t.Fatal(err)
	}
	r.e.invalidate()
}

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.st.DB().ExecContext(r.ctx, q, args...); err != nil {
		r.t.Fatal(err)
	}
}

// hit feeds n distinct events from ip to a jail.
func (r *rig) hit(jail, ip string, n int) {
	for range n {
		r.now = r.now.Add(time.Second)
		r.e.process(r.ctx, Observation{Jail: jail, Addr: netip.MustParseAddr(ip), Detail: "event"})
	}
}

// drain processes what the sources queued.
func (r *rig) drain() {
	for len(r.e.queue) > 0 {
		r.e.process(r.ctx, <-r.e.queue)
	}
}

func (r *rig) bans(history bool) []Ban {
	r.t.Helper()
	b, err := r.e.List(r.ctx, ListQuery{History: history})
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

func (r *rig) jail(name string) Jail {
	r.t.Helper()
	jails, err := r.e.Jails(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, j := range jails {
		if j.Name == name {
			return j
		}
	}
	r.t.Fatalf("no jail %s", name)
	return Jail{}
}

func (r *rig) enableJail(name string) {
	r.t.Helper()
	j := r.jail(name)
	j.Enabled = true
	if _, err := r.e.SetJail(r.ctx, j); err != nil {
		r.t.Fatal(err)
	}
}

func TestBanAtThresholdWithinWindow(t *testing.T) {
	r := newRig(t)
	r.hit(JailSSHD, "203.0.113.9", 4)
	r.now = r.now.Add(11 * time.Minute) // the first four fall out of the window
	r.hit(JailSSHD, "203.0.113.9", 4)
	if n := len(r.bans(false)); n != 0 {
		t.Fatalf("banned below the threshold: %d", n)
	}
	r.hit(JailSSHD, "203.0.113.9", 1)
	bans := r.bans(false)
	if len(bans) != 1 {
		t.Fatalf("bans = %d", len(bans))
	}
	b := bans[0]
	if b.Addr != "203.0.113.9/32" || b.Events != 5 || b.Reason != "5 failed SSH logins in 10m" || len(b.Evidence) != 5 || b.Hits != 3 {
		t.Fatalf("ban = %+v", b)
	}
	if got := b.ExpiresAt.Sub(b.CreatedAt); got != time.Hour {
		t.Fatalf("duration = %v", got)
	}
	if v, ok := r.sets.has("panel-ban4", "203.0.113.9/32"); !ok || v != "3600" {
		t.Fatalf("set entry = %q %v", v, ok)
	}
	r.hit(JailSSHD, "203.0.113.9", 20) // already banned
	if n := len(r.bans(false)); n != 1 {
		t.Fatalf("banned twice: %d", n)
	}
}

func TestSSHRecordsOfOneConnectionCountOnce(t *testing.T) {
	r := newRig(t)
	for port := range 4 {
		for range 3 {
			r.e.ObserveSSH(sshauth.Attempt{IP: "203.0.113.9", Port: 1000 + port, Outcome: sshauth.OutcomeFailed, At: r.now})
		}
	}
	r.drain()
	if n := len(r.bans(false)); n != 0 {
		t.Fatalf("four connections banned: %d", n)
	}
}

func TestDisabledJailAndEngineIgnoreEvents(t *testing.T) {
	r := newRig(t)
	r.hit(JailScanner, "203.0.113.9", 10) // off by default
	r.set(settings.KeyAutobanEnabled, "false")
	r.hit(JailSSHD, "203.0.113.9", 10)
	if n := len(r.bans(false)); n != 0 {
		t.Fatalf("bans = %d", n)
	}
}

func TestEscalationExpiryAndPermanentAfter(t *testing.T) {
	r := newRig(t)
	j := r.jail(JailSSHD)
	j.PermanentAfter = 3
	if _, err := r.e.SetJail(r.ctx, j); err != nil {
		t.Fatal(err)
	}
	var got []time.Duration
	for range 4 {
		r.hit(JailSSHD, "203.0.113.9", 5)
		b := r.bans(false)[0]
		if b.ExpiresAt == nil {
			got = append(got, 0)
			continue
		}
		got = append(got, b.ExpiresAt.Sub(b.CreatedAt))
		r.now = b.ExpiresAt.Add(time.Second)
		r.e.Sweep(r.ctx)
		if n := len(r.bans(false)); n != 0 {
			t.Fatalf("expired ban still active: %d", n)
		}
	}
	want := []time.Duration{time.Hour, 4 * time.Hour, 16 * time.Hour, 0}
	if !slices.Equal(got, want) {
		t.Fatalf("durations = %v, want %v", got, want)
	}
	h := r.bans(true)
	if len(h) != 3 || h[0].LiftedBy != "expired" || h[0].Offense != 3 {
		t.Fatalf("history = %+v", h)
	}
	if v, _ := r.sets.has("panel-ban4", "203.0.113.9/32"); v != "0" {
		t.Fatalf("permanent entry timeout = %q", v)
	}
}

func TestIPv6BansThePrefix(t *testing.T) {
	r := newRig(t)
	for i := range 5 {
		r.hit(JailSSHD, "2001:db8:1:2::"+strconv.Itoa(i+1), 1)
	}
	b := r.bans(false)
	if len(b) != 1 || b[0].Addr != "2001:db8:1:2::/64" || b[0].Family != 6 {
		t.Fatalf("bans = %+v", b)
	}
	if _, ok := r.sets.has("panel-ban6", "2001:db8:1:2::/64"); !ok {
		t.Fatal("not in the v6 set")
	}
}

func TestNeverBan(t *testing.T) {
	r := newRig(t)
	r.set(settings.KeyAutobanIgnore, "192.0.2.0/28, 2001:db8:f::/48")
	r.exec(`INSERT INTO fw_allowlist (addr, comment) VALUES ('192.0.2.64/28', '')`)
	r.exec(`INSERT INTO sessions (id_hash, created_at, last_seen_at, ip, user_agent, csrf_token) VALUES (x'01', ?, ?, '192.0.2.100', '', '')`,
		r.now.Format(time.RFC3339Nano), r.now.Format(time.RFC3339Nano))
	r.e.Trust("192.0.2.101")
	r.ssh = []string{"192.0.2.102"}
	for _, ip := range []string{
		"127.0.0.1", "10.1.2.3", "100.64.0.9", "fe80::1", "198.51.100.1",
		"192.0.2.5", "192.0.2.70", "192.0.2.100", "192.0.2.101", "192.0.2.102", "2001:db8:f::1",
	} {
		r.hit(JailSSHD, ip, 5)
		if n := len(r.bans(false)); n != 0 {
			t.Fatalf("%s was banned", ip)
		}
		var field *FieldError
		if _, err := r.e.Ban(r.ctx, ManualRequest{Addr: ip, Duration: time.Hour}); !errors.As(err, &field) || !field.Refused {
			t.Fatalf("manual ban of %s: %v", ip, err)
		}
	}
	// A CIDR that only overlaps a spared address is refused too.
	if _, err := r.e.Ban(r.ctx, ManualRequest{Addr: "192.0.2.96/28", Duration: time.Hour}); err == nil {
		t.Fatal("overlapping CIDR banned")
	}
	r.set(settings.KeyAutobanBanPrivate, "true")
	r.hit(JailSSHD, "10.1.2.3", 5)
	if n := len(r.bans(false)); n != 1 {
		t.Fatalf("ban_private: bans = %d", n)
	}
}

func TestUnbanIgnoresOldEvents(t *testing.T) {
	r := newRig(t)
	r.hit(JailSSHD, "203.0.113.9", 5)
	before := r.now
	if err := r.e.Unban(r.ctx, r.bans(false)[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.sets.has("panel-ban4", "203.0.113.9/32"); ok {
		t.Fatal("still in the set")
	}
	// A backfill replays the lines that led to the ban.
	for i := range 5 {
		r.e.process(r.ctx, Observation{Jail: JailSSHD, Addr: netip.MustParseAddr("203.0.113.9"), At: before.Add(-time.Duration(i) * time.Second)})
	}
	if n := len(r.bans(false)); n != 0 {
		t.Fatalf("re-banned from old lines: %d", n)
	}
	r.hit(JailSSHD, "203.0.113.9", 5)
	if n := len(r.bans(false)); n != 1 {
		t.Fatalf("new events did not ban: %d", n)
	}
}

func TestCapDropsAndReportsOnce(t *testing.T) {
	r := newRig(t)
	r.set(settings.KeyAutobanMaxPerMinute, "2")
	for i := range 5 {
		r.hit(JailSSHD, "203.0.113."+strconv.Itoa(i+1), 5)
	}
	if n := len(r.bans(false)); n != 2 {
		t.Fatalf("bans = %d", n)
	}
	if len(r.sent.got) != 1 || r.sent.got[0].Kind != notify.KindBanCapHit || !slices.Equal(r.audits, []string{"autoban.cap_hit"}) {
		t.Fatalf("events = %+v audits = %v", r.sent.got, r.audits)
	}
	r.now = r.now.Add(2 * time.Minute)
	r.e.Sweep(r.ctx)
	if last := r.sent.got[len(r.sent.got)-1]; !last.Resolved {
		t.Fatalf("not resolved: %+v", last)
	}
}

func TestDigestOnePerJailPerWindow(t *testing.T) {
	r := newRig(t)
	r.hit(JailSSHD, "203.0.113.1", 5)
	r.hit(JailSSHD, "203.0.113.2", 5)
	r.e.Sweep(r.ctx)
	if len(r.sent.got) != 0 {
		t.Fatal("sent before the window closed")
	}
	r.now = r.now.Add(digestEvery)
	r.e.Sweep(r.ctx)
	if len(r.sent.got) != 1 || r.sent.got[0].Subject != "2 addresses banned by sshd" {
		t.Fatalf("events = %+v", r.sent.got)
	}
}

func TestManualBanExtendPermanentAndAllow(t *testing.T) {
	r := newRig(t)
	b, err := r.e.Ban(r.ctx, ManualRequest{Addr: "203.0.113.50", Duration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.Ban(r.ctx, ManualRequest{Addr: "203.0.113.50", Duration: time.Hour}); !errors.Is(err, ErrAlreadyBanned) {
		t.Fatalf("duplicate: %v", err)
	}
	if b, err = r.e.Extend(r.ctx, b.ID, time.Hour); err != nil || b.ExpiresAt.Sub(r.now) != 2*time.Hour {
		t.Fatalf("extend: %v %v", err, b.ExpiresAt)
	}
	if b, err = r.e.MakePermanent(r.ctx, b.ID); err != nil || b.ExpiresAt != nil {
		t.Fatalf("permanent: %v %v", err, b.ExpiresAt)
	}
	if err := r.e.LiftAllowed(r.ctx, "203.0.113.0/24"); err != nil {
		t.Fatal(err)
	}
	if h := r.bans(true); len(h) != 1 || h[0].LiftedBy != "allowlist" {
		t.Fatalf("history = %+v", h)
	}
	if err := r.e.Unban(r.ctx, b.ID); !errors.Is(err, ErrNotActive) {
		t.Fatalf("unban a lifted ban: %v", err)
	}
	for _, bad := range []ManualRequest{{Addr: "nonsense", Permanent: true}, {Addr: "0.0.0.0/0", Permanent: true}, {Addr: "203.0.113.1", Duration: time.Second}} {
		var field *FieldError
		if _, err := r.e.Ban(r.ctx, bad); !errors.As(err, &field) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

func TestRequestAndWAFSources(t *testing.T) {
	r := newRig(t)
	r.enableJail(JailScanner)
	for range 3 {
		r.e.ObserveRequest(wafmon.Request{IP: "203.0.113.7", Path: "/.ENV", Status: 404, Time: r.now})
		r.e.ObserveRequest(wafmon.Request{IP: "203.0.113.8", Path: "/index.html", Status: 404, Time: r.now})
		r.e.ObserveWAF(wafmon.Event{IP: "203.0.113.6", Action: "detected", Time: r.now})
	}
	for range 5 {
		r.e.ObserveWAF(wafmon.Event{IP: "203.0.113.5", Action: "blocked", Time: r.now})
		r.e.ObserveLogin("203.0.113.4") // needs ten
	}
	r.drain()
	var got []string
	for _, b := range r.bans(false) {
		got = append(got, b.Jail+" "+b.Addr)
	}
	slices.Sort(got)
	want := []string{"scanner 203.0.113.7/32", "waf 203.0.113.5/32"}
	if !slices.Equal(got, want) {
		t.Fatalf("bans = %v, want %v", got, want)
	}
}

func TestSummaryReason(t *testing.T) {
	r := newRig(t)
	want := func(reason string, enforced bool) {
		t.Helper()
		s, err := r.e.Summary(r.ctx)
		if err != nil || s.Reason != reason || s.Enforced != enforced {
			t.Fatalf("summary = %+v %v, want %q %v", s, err, reason, enforced)
		}
	}
	want("", true)
	r.set(settings.KeyAutobanEnabled, "false")
	want("apply_needed", true)
	r.exec(`UPDATE fw_state SET confirmed_v4 = ''`)
	want("off", false)
	r.set(settings.KeyAutobanEnabled, "true")
	want("apply_needed", false)
	r.exec(`UPDATE fw_state SET enabled = 0`)
	want("firewall_off", false)
}

func TestSweepSyncsTheSetsAndFlushEmptiesThem(t *testing.T) {
	r := newRig(t)
	if _, err := r.e.Ban(r.ctx, ManualRequest{Addr: "203.0.113.50", Permanent: true}); err != nil {
		t.Fatal(err)
	}
	r.sets.entries = map[string]string{"panel-ban4 192.0.2.9/32": "10"} // one lost, one stray
	r.e.Sweep(r.ctx)
	if _, ok := r.sets.has("panel-ban4", "203.0.113.50/32"); !ok {
		t.Fatal("ban not restored to the set")
	}
	if _, ok := r.sets.has("panel-ban4", "192.0.2.9/32"); ok {
		t.Fatal("stray entry left")
	}
	n, err := r.e.Flush(r.ctx)
	if err != nil || n != 1 || len(r.sets.entries) != 0 {
		t.Fatalf("flush = %d %v %v", n, err, r.sets.entries)
	}
}

func TestSetJailValidation(t *testing.T) {
	r := newRig(t)
	for field, change := range map[string]func(*Jail){
		"threshold":     func(j *Jail) { j.Threshold = 0 },
		"windowSeconds": func(j *Jail) { j.WindowSeconds = 5 },
		"factor":        func(j *Jail) { j.Factor = 0.5 },
		"maxBanSeconds": func(j *Jail) { j.MaxBanSeconds = j.BanSeconds - 1 },
		"statuses":      func(j *Jail) { j.Statuses = []int{200} },
	} {
		j := r.jail(JailHTTP4xx)
		change(&j)
		var fe *FieldError
		if _, err := r.e.SetJail(r.ctx, j); !errors.As(err, &fe) || fe.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	if _, err := r.e.SetJail(r.ctx, Jail{Name: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown jail: %v", err)
	}
}

type fakeAbuse struct {
	score   int
	checked []netip.Addr
	reports []string
}

func (f *fakeAbuse) Check(_ context.Context, a netip.Addr) (int, error) {
	f.checked = append(f.checked, a)
	return f.score, nil
}

func (f *fakeAbuse) Report(_ context.Context, a netip.Addr, _ []int, comment string) error {
	f.reports = append(f.reports, a.String()+" "+comment)
	return nil
}

// lookups runs what the engine queued for AbuseIPDB.
func (r *rig) lookups() {
	r.t.Helper()
	for len(r.e.lookups) > 0 {
		if err := r.e.lookup(r.ctx, <-r.e.lookups); err != nil {
			r.t.Fatal(err)
		}
	}
}

func TestReputation(t *testing.T) {
	r := newRig(t)
	fake := &fakeAbuse{score: 100}
	r.e.o.Reputation = func(string) Reputation { return fake }
	r.enableJail(JailAbuseIPDB)

	r.hit(JailSSHD, "203.0.113.9", 1)
	r.lookups()
	if len(fake.checked) != 0 {
		t.Fatal("contacted AbuseIPDB without a key")
	}

	r.set(settings.KeyAbuseIPDBAPIKey, "k")
	r.set(settings.KeyAutobanBanPrivate, "true")
	r.hit(JailSSHD, "10.0.0.5", 1)     // private: never sent
	r.hit(JailSSHD, "203.0.113.10", 3) // one lookup a day
	r.lookups()
	if len(fake.checked) != 1 {
		t.Fatalf("checked = %v", fake.checked)
	}
	b := r.bans(false)
	if len(b) != 1 || b[0].Jail != JailAbuseIPDB || *b[0].AbuseScore != 100 {
		t.Fatalf("bans = %+v", b)
	}
	if err := r.e.Report(r.ctx, b[0].ID); !errors.Is(err, ErrNotReportable) {
		t.Fatalf("an AbuseIPDB ban was reported back: %v", err)
	}

	m, err := r.e.Ban(r.ctx, ManualRequest{Addr: "203.0.113.20", Permanent: true, Reason: "user alice"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.e.Report(r.ctx, m.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.reports) != 1 || strings.Contains(fake.reports[0], "alice") {
		t.Fatalf("reports = %v", fake.reports)
	}
}

func TestLookupBudget(t *testing.T) {
	r := newRig(t)
	fake := &fakeAbuse{}
	r.e.o.Reputation = func(string) Reputation { return fake }
	r.set(settings.KeyAbuseIPDBAPIKey, "k")
	r.set(settings.KeyAbuseIPDBBudget, "1")
	r.enableJail(JailAbuseIPDB)
	for _, a := range []string{"203.0.113.1", "203.0.113.2", "203.0.113.1"} {
		if err := r.e.lookup(r.ctx, netip.MustParseAddr(a)); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.checked) != 1 {
		t.Fatalf("checked = %v", fake.checked)
	}
}
