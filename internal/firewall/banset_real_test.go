package firewall

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/store"
)

// TestRealBanSets drives the real ipset and iptables. It replaces rules, so run it
// only in a throwaway network namespace:
//
//	PANEL_REAL_IPSET=1 unshare -n sh -c 'ip link set lo up; ./firewall.test -test.run RealBanSets -test.v'
func TestRealBanSets(t *testing.T) {
	if os.Getenv("PANEL_REAL_IPSET") != "1" {
		t.Skip("set PANEL_REAL_IPSET=1 inside a private network namespace")
	}
	ctx := context.Background()
	cmd := ExecCmd{}
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ipv6 := HostHasIPv6()

	m, err := NewManager(Options{Store: st, Cmd: cmd, IPv6: ipv6})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Apply(ctx, RenderInput{PanelPort: 8443, SSHPorts: []int{22}, BanSets: true})
	if err != nil {
		t.Fatalf("apply with ban sets: %v", err)
	}
	if err := m.Confirm(ctx, p.Token); err != nil {
		t.Fatal(err)
	}

	want := []SetEntry{
		{netip.MustParsePrefix("192.0.2.1/32"), time.Hour},
		{netip.MustParsePrefix("192.0.2.2/32"), 0},
		{netip.MustParsePrefix("198.51.100.0/24"), 90 * 24 * time.Hour},
	}
	if ipv6 {
		want = append(want, SetEntry{netip.MustParsePrefix("2001:db8:1::/64"), time.Hour})
	}
	if err := SyncSets(ctx, cmd, ipv6, want); err != nil {
		t.Fatalf("sync: %v", err)
	}
	got, err := ListBans(ctx, cmd, ipv6)
	if err != nil || len(got) != len(want) {
		t.Fatalf("list = %v %v", got, err)
	}
	if s := got[want[1].Prefix]; s.Timeout != 0 {
		t.Fatalf("permanent entry = %+v", s)
	}
	if s := got[want[2].Prefix]; s.Timeout < maxSetTimeout-time.Minute {
		t.Fatalf("long ban = %+v", s)
	}
	if err := SyncSets(ctx, cmd, ipv6, want); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	l, err := net.Listen("tcp", "127.0.0.1:8443")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	// PANEL-INPUT accepts loopback before the block chain, so hook the block chain
	// alone in front of it for the drop check.
	if err := cmd.RunStdin(ctx, "", "iptables", "-I", "INPUT", "1", "-j", ChainBlock); err != nil {
		t.Fatal(err)
	}
	dial := func() error {
		c, err := net.DialTimeout("tcp", "127.0.0.1:8443", time.Second)
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if err := dial(); err != nil {
		t.Fatalf("before the ban: %v", err)
	}
	loop := netip.MustParsePrefix("127.0.0.1/32")
	if err := AddBan(ctx, cmd, SetEntry{loop, time.Minute}); err != nil {
		t.Fatal(err)
	}
	if dial() == nil {
		t.Fatal("a banned address connected")
	}
	if got, _ := ListBans(ctx, cmd, ipv6); got[loop].Packets == 0 {
		t.Fatalf("no hits counted: %+v", got[loop])
	}
	if err := DelBan(ctx, cmd, loop); err != nil {
		t.Fatal(err)
	}
	if err := dial(); err != nil {
		t.Fatalf("after the unban: %v", err)
	}
	if err := FlushSets(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.RunStdin(ctx, "", "iptables", "-D", "INPUT", "-j", ChainBlock); err != nil {
		t.Fatal(err)
	}

	// Boot restore: unhooked, sets gone, then both come back.
	for _, fc := range families(ipv6) {
		if err := cmd.RunStdin(ctx, restoreText(snapshot{}), fc.restore, "--noflush"); err != nil {
			t.Fatal(err)
		}
	}
	if err := DestroySets(ctx, cmd); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if err := DestroySets(ctx, cmd); err != nil {
		t.Fatalf("destroying absent sets: %v", err)
	}
	if err := FlushSets(ctx, cmd); err != nil {
		t.Fatalf("flushing absent sets: %v", err)
	}
	if got, err := ListBans(ctx, cmd, ipv6); err != nil || len(got) != 0 {
		t.Fatalf("listing absent sets: %v %v", got, err)
	}
	if err := RestoreConfirmed(ctx, st, cmd); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if err := m.Disable(ctx); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if out, err := cmd.Output(ctx, "ipset", "list", "-n"); err != nil || len(out) != 0 {
		t.Fatalf("sets left behind: %q %v", out, err)
	}
}
