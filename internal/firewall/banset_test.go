package firewall

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/store"
)

// ipsetLog answers the ipset calls and records them; everything else goes to the
// fake iptables. order holds the tool of every call that changed something.
type ipsetLog struct {
	*fakeTables
	save    string
	fail    bool
	calls   []string
	batches []string
	order   []string
}

func (f *ipsetLog) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name != "ipset" {
		return f.fakeTables.Output(ctx, name, args...)
	}
	if args[1] == BanSet4 {
		return []byte(f.save), nil
	}
	return nil, nil
}

func (f *ipsetLog) RunStdin(ctx context.Context, stdin, name string, args ...string) error {
	if name == "ipset" {
		if f.fail {
			return errors.New("ipset: not found")
		}
		f.calls = append(f.calls, strings.Join(args, " "))
		if stdin != "" {
			f.batches = append(f.batches, stdin)
		}
		f.order = append(f.order, name)
		return nil
	}
	if strings.HasSuffix(name, "-restore") && args[0] != "--test" {
		f.order = append(f.order, name)
	}
	return f.fakeTables.RunStdin(ctx, stdin, name, args...)
}

func TestRenderBanSets(t *testing.T) {
	in := RenderInput{Blocklist: []BlockEntry{{Addr: "203.0.113.0/24"}}}
	if off := Render(in); strings.Contains(off.V4, "match-set") || strings.Contains(off.V6, "match-set") {
		t.Fatal("set line rendered with BanSets off")
	}
	in.BanSets = true
	on := Render(in)
	i := strings.Index(on.V4, "-A PANEL-BLOCK -m set --match-set panel-ban4 src -j DROP\n")
	if i < 0 || i > strings.Index(on.V4, "-s 203.0.113.0/24") {
		t.Fatalf("set line must come before the blocklist:\n%s", on.V4)
	}
	if !strings.Contains(on.V6, "--match-set panel-ban6 src -j DROP") || strings.Contains(on.V6, "panel-ban4") {
		t.Fatalf("v6:\n%s", on.V6)
	}
}

func TestSyncSetsDiff(t *testing.T) {
	f := &ipsetLog{fakeTables: newFake(), save: "create panel-ban4 hash:net\n" +
		"add panel-ban4 192.0.2.1 timeout 3590 packets 4 bytes 1\n" + // within tolerance
		"add panel-ban4 192.0.2.2 timeout 60\n" + // drifted
		"add panel-ban4 192.0.2.3 timeout 0\n"} // not wanted
	want := []SetEntry{
		{netip.MustParsePrefix("192.0.2.1/32"), time.Hour},
		{netip.MustParsePrefix("192.0.2.2/32"), time.Hour},
		{netip.MustParsePrefix("192.0.2.4/32"), 0},
		{netip.MustParsePrefix("2001:db8::/64"), 90 * 24 * time.Hour},
	}
	if err := SyncSets(context.Background(), f, true, want); err != nil {
		t.Fatal(err)
	}
	if len(f.batches) != 1 {
		t.Fatalf("batches = %q", f.batches)
	}
	got := f.batches[0]
	for _, l := range []string{
		"add panel-ban4 192.0.2.2/32 timeout 3600\n",
		"add panel-ban4 192.0.2.4/32 timeout 0\n",
		"add panel-ban6 2001:db8::/64 timeout 2000000\n", // clamped
		"del panel-ban4 192.0.2.3/32\n",
	} {
		if !strings.Contains(got, l) {
			t.Errorf("missing %q in %q", l, got)
		}
	}
	if strings.Contains(got, "192.0.2.1/32") {
		t.Errorf("unchanged entry rewritten: %q", got)
	}
}

// banStore is a confirmed ruleset with ban sets, one live ban and one expired.
func banStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := Render(RenderInput{BanSets: true, PanelPort: 8443, SSHPorts: []int{22}, HookV4: true, HookV6: true})
	mustExec := func(q string, args ...any) {
		if _, err := st.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`UPDATE fw_state SET enabled = 1, confirmed_v4 = ?, confirmed_v6 = ?`, r.V4, r.V6)
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(BanTimeLayout) }
	ins := `INSERT INTO fw_bans (addr, family, jail, reason, events, created_at, expires_at) VALUES (?, 4, 'sshd', 'r', 1, ?, ?)`
	mustExec(ins, "192.0.2.1/32", at(0), at(time.Hour))
	mustExec(ins, "192.0.2.2/32", at(-2*time.Hour), at(-time.Hour))
	return st
}

func TestRestoreLoadsSetsBeforeRules(t *testing.T) {
	st := banStore(t)
	f := &ipsetLog{fakeTables: newFake()}
	if err := RestoreConfirmed(context.Background(), st, f); err != nil {
		t.Fatal(err)
	}
	first := -1
	for i, c := range f.order {
		if strings.HasSuffix(c, "-restore") {
			first = i
			break
		}
	}
	if first < 1 || f.order[first-1] != "ipset" {
		t.Fatalf("order = %v", f.order)
	}
	if len(f.batches) != 1 || !strings.Contains(f.batches[0], "192.0.2.1/32 timeout 35") || strings.Contains(f.batches[0], "192.0.2.2") {
		t.Fatalf("batches = %q", f.batches)
	}
}

func TestRestoreWithoutIPSetKeepsTheRest(t *testing.T) {
	st := banStore(t)
	f := &ipsetLog{fakeTables: newFake(), fail: true}
	if err := RestoreConfirmed(context.Background(), st, f); err == nil {
		t.Fatal("the failure must be reported")
	}
	if len(f.restores) == 0 || strings.Contains(strings.Join(f.restores, ""), "match-set") {
		t.Fatalf("restores = %q", f.restores)
	}
	if !strings.Contains(f.restores[0], "--dport 8443") {
		t.Fatal("the panel port rule was lost")
	}
}

func TestDisableDestroysSets(t *testing.T) {
	st := banStore(t)
	f := &ipsetLog{fakeTables: newFake()}
	if err := disableAll(context.Background(), st, f, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, ";"); got != "destroy panel-ban4;destroy panel-ban6" {
		t.Fatalf("calls = %q", got)
	}
}
