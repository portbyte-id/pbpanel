package security

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/firewall"
	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/sysinfo"
)

func summarise(fs []Finding) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Check + " " + f.Target + " " + string(f.Severity)
	}
	slices.Sort(out)
	return out
}

func wantFindings(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	slices.Sort(want)
	if g := summarise(got); !slices.Equal(g, want) {
		t.Errorf("findings:\n got %s\nwant %s", strings.Join(g, "\n     "), strings.Join(want, "\n     "))
	}
}

// ubuntuCloud is `sshd -T` of a stock Ubuntu 26.04 cloud image, trimmed.
const ubuntuCloud = `port 22
usepam yes
maxauthtries 6
permitrootlogin yes
pubkeyauthentication yes
passwordauthentication no
kbdinteractiveauthentication no
permitemptypasswords no
authorizedkeysfile .ssh/authorized_keys .ssh/authorized_keys2
`

func TestSSHFindings(t *testing.T) {
	wantFindings(t, sshFindings(ParseSSHConfig([]byte(ubuntuCloud))),
		"ssh.root_login permitrootlogin low", "ssh.max_auth_tries maxauthtries low", "ssh.default_port port info")
	// With passwords accepted, the same root login is a password login.
	open := strings.Replace(ubuntuCloud, "passwordauthentication no", "passwordauthentication yes", 1)
	wantFindings(t, sshFindings(ParseSSHConfig([]byte(open))),
		"ssh.root_login permitrootlogin high", "ssh.password_auth passwordauthentication high",
		"ssh.max_auth_tries maxauthtries low", "ssh.default_port port info")
	// PAM's prompt accepts a password even with PasswordAuthentication off.
	kbd := "port 2222\nusepam yes\npermitrootlogin prohibit-password\nkbdinteractiveauthentication yes\nmaxauthtries 4\npermitemptypasswords yes\n"
	wantFindings(t, sshFindings(ParseSSHConfig([]byte(kbd))),
		"ssh.password_auth passwordauthentication medium", "ssh.empty_passwords permitemptypasswords critical")
}

type errCmd struct{}

func (errCmd) Output(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("sshd: not found")
}

func TestSSHUnreadableKeepsOldFindings(t *testing.T) {
	res, err := (&sshScanner{cmd: errCmd{}}).Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings, "ssh.unreadable - medium")
	if !res.Keep(Finding{Check: "ssh.root_login"}) || res.Keep(Finding{Check: "ssh.unreadable"}) {
		t.Error("an unreadable config must keep the other findings")
	}
}

type fakeUpdates struct {
	pending osdep.PendingUpdates
	auto    osdep.AutoUpdates
	reboot  bool
	listsAt time.Time
	refresh error
	applied []bool
	setAuto []bool
}

func (f *fakeUpdates) RefreshLists(context.Context) error { return f.refresh }
func (f *fakeUpdates) ListsUpdatedAt() (time.Time, error) { return f.listsAt, nil }
func (f *fakeUpdates) Pending(context.Context) (osdep.PendingUpdates, error) {
	return f.pending, nil
}
func (f *fakeUpdates) RebootRequired() (bool, []string)                       { return f.reboot, []string{"linux-image"} }
func (f *fakeUpdates) AutoUpdates(context.Context) (osdep.AutoUpdates, error) { return f.auto, nil }
func (f *fakeUpdates) SetAutoUpdates(_ context.Context, on bool) error {
	f.setAuto = append(f.setAuto, on)
	return nil
}
func (f *fakeUpdates) Apply(_ context.Context, securityOnly bool, w io.Writer) error {
	f.applied = append(f.applied, securityOnly)
	_, _ = io.WriteString(w, "Setting up openssl\n")
	return nil
}

func TestUpdatesFindingsAndPackageList(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	up := &fakeUpdates{
		pending: osdep.PendingUpdates{Packages: []osdep.Package{{Name: "openssl", From: "1", To: "2"}, {Name: "gpg", From: "1", To: "2", Security: true}}},
		auto:    osdep.AutoUpdates{Installed: true}, reboot: true,
		listsAt: now.Add(-8 * 24 * time.Hour), refresh: errors.New("offline"),
	}
	st := testStore(t)
	s := New(Options{Store: st, Settings: fakeSettings{}, Updates: up, Now: func() time.Time { return now }})
	ctx := context.Background()
	if err := s.Run(ctx, "manual", []Family{FamilyUpdates}, nil); err != nil {
		t.Fatal(err)
	}
	open, err := s.Findings(ctx, "open", FamilyUpdates)
	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, open, "updates.security - high", "updates.pending - low", "updates.reboot_required - medium",
		"updates.unattended_off - medium", "updates.lists_stale - low")
	list, err := s.Packages(ctx)
	if err != nil || len(list.Packages) != 2 || list.ScannedAt == nil || !list.Reboot {
		t.Fatalf("packages = %+v, %v", list, err)
	}

	up.pending = osdep.PendingUpdates{}
	var out strings.Builder
	if err := s.ApplyUpdates(ctx, true, &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(up.applied, []bool{true}) || !strings.Contains(out.String(), "Setting up openssl") {
		t.Fatalf("applied %v, output %q", up.applied, out.String())
	}
	if list, err = s.Packages(ctx); err != nil || len(list.Packages) != 0 {
		t.Fatalf("after apply = %+v, %v", list, err)
	}
}

type fakeFW struct {
	state firewall.State
	rules []firewall.Rule
}

func (f fakeFW) State(context.Context) (firewall.State, error)  { return f.state, nil }
func (f fakeFW) Rules(context.Context) ([]firewall.Rule, error) { return f.rules, nil }

func listener(proto, addr string, port int, process string) sysinfo.Listener {
	return sysinfo.Listener{Proto: proto, Addr: netip.MustParseAddr(addr), Port: port, Process: process}
}

func TestExposureMatrix(t *testing.T) {
	listeners := []sysinfo.Listener{
		listener("tcp", "0.0.0.0", 22, "sshd"), listener("tcp", "::", 80, "nginx"), listener("tcp", "0.0.0.0", 8443, "panel"),
		listener("tcp", "127.0.0.1", 6379, "redis"), listener("tcp", "0.0.0.0", 8099, "python3"),
		listener("tcp", "10.0.0.5", 9100, "exporter"), listener("udp", "0.0.0.0", 51000, "chrony"),
		listener("udp", "fe80::1", 546, "networkd"), listener("tcp", "0.0.0.0", 8088, "docker-proxy"),
		listener("tcp", "127.0.0.1", 8089, "docker-proxy"),
	}
	rules := []firewall.Rule{
		{PortStart: 9100, PortEnd: 9100, Protocol: firewall.ProtoTCP, Enabled: true},
		{PortStart: 5000, PortEnd: 5010, Protocol: firewall.ProtoBoth, Enabled: true},
	}
	state := firewall.State{Enabled: true, SSHPorts: []int{22}, PanelPort: 8443, DockerPorts: []firewall.PublishedPort{
		{Container: "web", Port: 8088, Protocol: "tcp"}, {Container: "local", Port: 8089, Protocol: "tcp"},
	}}
	scan := func(st firewall.State) []Finding {
		x := &exposureScanner{fw: fakeFW{state: st, rules: rules}, listeners: func() ([]sysinfo.Listener, error) { return listeners, nil }}
		res, err := x.Scan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return res.Findings
	}
	wantFindings(t, scan(state), "exposure.public_listener tcp/8099 info",
		"exposure.docker_published tcp/8088 high", "exposure.unused_rule both/5000-5010 info")
	state.Enabled = false
	wantFindings(t, scan(state), "exposure.firewall_off - high", "exposure.public_listener tcp/8099 high",
		"exposure.docker_published tcp/8088 high", "exposure.unused_rule both/5000-5010 info")
}

type fakeSettings map[string]string

func (f fakeSettings) get(name, fallback string) string {
	if v, ok := f[name]; ok {
		return v
	}
	return fallback
}

var settingDefaults = map[string]string{
	"panel.port": "8443", "login.max_attempts": "5", "login.lockout": "15m", "session.idle_timeout": "30m",
	"cron.allow_shell": "false", "security.integrity.exclude": "wp-content/cache,node_modules",
	"security.integrity.max_files": "1000", "security.integrity.max_hash_bytes": "1024",
	"security.integrity.clamav": "true", "security.ssh.confirm_window": "2m",
}

func (f fakeSettings) Str(_ context.Context, n string) (string, error) {
	return f.get(n, settingDefaults[n]), nil
}
func (f fakeSettings) Int(ctx context.Context, n string) (int, error) {
	s, _ := f.Str(ctx, n)
	v := 0
	for _, r := range s {
		v = v*10 + int(r-'0')
	}
	return v, nil
}
func (f fakeSettings) Bool(ctx context.Context, n string) (bool, error) {
	s, _ := f.Str(ctx, n)
	return s == "true", nil
}
func (f fakeSettings) Duration(ctx context.Context, n string) (time.Duration, error) {
	s, _ := f.Str(ctx, n)
	return time.ParseDuration(s)
}

func TestPanelFindings(t *testing.T) {
	scan := func(p *panelScanner) []Finding {
		res, err := p.Scan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return res.Findings
	}
	wantFindings(t, scan(&panelScanner{set: fakeSettings{}}), "panel.default_port panel.port info")
	bad := &panelScanner{
		set:           fakeSettings{"panel.port": "9000", "login.max_attempts": "50", "session.idle_timeout": "24h", "cron.allow_shell": "true"},
		bootstrapCert: func() (bool, bool) { return true, true },
		latest:        func(context.Context) (string, string, bool) { return "v1", "v2", true },
	}
	wantFindings(t, scan(bad), "panel.bootstrap_cert - medium", "panel.outdated - medium", "panel.login_throttle_weak login low",
		"panel.idle_timeout_long session.idle_timeout low", "panel.cron_shell cron.allow_shell info")
}
