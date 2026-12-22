package firewall

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// preDocker is the ruleset text as it was stored before ChainForward existed.
func preDocker(text string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if !strings.Contains(l, ChainForward) {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

func TestWithForwardMatchesRenderer(t *testing.T) {
	in := RenderInput{
		SSHPorts: []int{22}, PanelPort: 8443, HookV4: true, HookV6: true,
		Allowlist: []AllowEntry{{Addr: "192.0.2.7", Comment: "office --dport 1 -j ACCEPT"}},
		Blocklist: []BlockEntry{{Addr: "198.51.100.0/24", Comment: "scanner"}},
		Rules: []Rule{
			{PortStart: 5000, PortEnd: 5100, Protocol: ProtoBoth, Source: "10.0.0.0/8", Comment: "app", Enabled: true},
			{PortStart: 8080, PortEnd: 8080, Protocol: ProtoTCP, Enabled: true},
		},
	}
	r := Render(in)
	for _, want := range []string{r.V4, r.V6} {
		if got := withForward(preDocker(want)); got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
		if got := withForward(want); got != want {
			t.Fatal("a current ruleset must not change")
		}
	}
}

// confirmOld leaves the host as an older build left it after a reboot: a confirmed,
// live ruleset with no ChainForward anywhere.
func confirmOld(t *testing.T, h *harness, m *Manager) {
	t.Helper()
	ctx := context.Background()
	p, err := m.Apply(ctx, input(8080))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Confirm(ctx, p.Token); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"confirmed_v4", "confirmed_v6"} {
		var text string
		if err := h.st.DB().QueryRow(`SELECT ` + col + ` FROM fw_state WHERE id = 1`).Scan(&text); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.DB().Exec(`UPDATE fw_state SET `+col+` = ? WHERE id = 1`, preDocker(text)); err != nil {
			t.Fatal(err)
		}
	}
	for _, bin := range []string{"iptables", "ip6tables"} {
		delete(h.fake.exists, bin+":"+ChainForward)
		delete(h.fake.chains, bin+":"+ChainForward)
		h.fake.docker[bin] = false
	}
}

func TestReconcileDockerCreatesChainForOldRuleset(t *testing.T) {
	h := newHarness(t)
	m := h.manager(t, true)
	confirmOld(t, h, m)
	if err := m.ReconcileDocker(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"iptables", "ip6tables"} {
		rules := h.fake.chains[bin+":"+ChainForward]
		if !h.fake.docker[bin] {
			t.Fatalf("%s: DOCKER-USER not hooked", bin)
		}
		if !slices.Contains(rules, "-A PANEL-FORWARD -p tcp -m conntrack --ctorigdstport 8080 -j RETURN") ||
			rules[len(rules)-1] != "-A PANEL-FORWARD -j DROP" {
			t.Fatalf("%s: published ports not filtered: %q", bin, rules)
		}
	}
}

func TestReconcileDockerDisabledDoesNothing(t *testing.T) {
	h := newHarness(t)
	m := h.manager(t, true)
	if err := m.ReconcileDocker(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.fake.docker["iptables"] || len(h.fake.restores) != 0 {
		t.Fatal("a disabled firewall was touched")
	}
}

func TestRollbackRestoresForwardChain(t *testing.T) {
	h := newHarness(t)
	m := h.manager(t, false)
	ctx := context.Background()
	p, err := m.Apply(ctx, input(8080))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Confirm(ctx, p.Token); err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(h.fake.chains["iptables:"+ChainForward])
	if _, err := m.Apply(ctx, input(9000)); err != nil {
		t.Fatal(err)
	}
	h.tm.fireAll()
	if got := h.fake.chains["iptables:"+ChainForward]; !slices.Equal(got, want) {
		t.Fatalf("forward chain after rollback: %q, want %q", got, want)
	}
}
