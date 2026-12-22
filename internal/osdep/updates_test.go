package osdep

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const simulated = `NOTE: This is only a simulation!
The following upgrades have been deferred due to phasing:
  fwupd libfwupd3
The following packages will be upgraded:
  apt docker-ce gpg
Inst apt [3.2.1ubuntu0.1] (3.2.2ubuntu0.1 Ubuntu:26.04/resolute-updates [arm64])
Inst docker-ce [5:29.10.0-1~ubuntu.26.04~resolute] (5:29.10.2-1~ubuntu.26.04~resolute Docker CE:resolute [arm64])
Inst gpg [2.4.8-4ubuntu3.1] (2.4.8-4ubuntu3.2 Ubuntu:26.04/resolute-updates, Ubuntu:26.04/resolute-security [arm64]) []
Inst dmidecode (3.6-2ubuntu1 Ubuntu:26.04/resolute-security [arm64])
Conf apt (3.2.2ubuntu0.1 Ubuntu:26.04/resolute-updates [arm64])
`

func TestParseSimulatedUpgrade(t *testing.T) {
	got := ParseSimulatedUpgrade([]byte(simulated))
	want := []Package{
		{Name: "apt", From: "3.2.1ubuntu0.1", To: "3.2.2ubuntu0.1"},
		{Name: "docker-ce", From: "5:29.10.0-1~ubuntu.26.04~resolute", To: "5:29.10.2-1~ubuntu.26.04~resolute"},
		{Name: "gpg", From: "2.4.8-4ubuntu3.1", To: "2.4.8-4ubuntu3.2", Security: true},
		{Name: "dmidecode", To: "3.6-2ubuntu1", Security: true},
	}
	if !slices.Equal(got.Packages, want) || got.Phased != 2 {
		t.Fatalf("got %+v", got)
	}
	if empty := ParseSimulatedUpgrade([]byte("0 upgraded, 0 newly installed.\n")); len(empty.Packages) != 0 || empty.Packages == nil {
		t.Fatalf("empty = %+v", empty)
	}
}

type fakeCommander struct {
	calls []string
	out   map[string]string // by command name
	fail  map[string]bool
}

func (f *fakeCommander) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.fail[name] {
		return nil, errors.New("exit status 1")
	}
	return []byte(f.out[name]), nil
}

func (f *fakeCommander) Stream(_ context.Context, _ io.Writer, name string, args ...string) error {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return nil
}

func testUpdates(c Commander, written *string) *UbuntuUpdates {
	u := NewUbuntuUpdates(c)
	u.root = fstest.MapFS{}
	u.unitID = func() string { return "x" }
	u.writeFile = func(_ string, data []byte, _ os.FileMode) error {
		*written = string(data)
		return nil
	}
	return u
}

func TestApplyRunsInItsOwnUnit(t *testing.T) {
	c := &fakeCommander{}
	var written string
	u := testUpdates(c, &written)
	if err := u.Apply(context.Background(), false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(context.Background(), true, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, call := range c.calls {
		if !strings.HasPrefix(call, "systemd-run --wait --pipe --collect --quiet --unit=pbpanel-apt-x ") {
			t.Errorf("not in a transient unit: %s", call)
		}
	}
	if !strings.HasSuffix(c.calls[0], "upgrade --with-new-pkgs") || strings.Contains(c.calls[0], "dist-upgrade") {
		t.Errorf("apply all: %s", c.calls[0])
	}
	if !strings.HasSuffix(c.calls[1], "unattended-upgrade --verbose") {
		t.Errorf("security only: %s", c.calls[1])
	}
}

func TestAutoUpdates(t *testing.T) {
	ctx := context.Background()
	c := &fakeCommander{out: map[string]string{
		"dpkg-query": "install ok installed", "apt-config": `APT::Periodic::Unattended-Upgrade "1";` + "\n",
	}}
	var written string
	u := testUpdates(c, &written)
	if a, err := u.AutoUpdates(ctx); err != nil || !a.Installed || !a.Enabled {
		t.Fatalf("auto = %+v, %v", a, err)
	}
	c.out["apt-config"] = `APT::Periodic::Unattended-Upgrade "0";`
	if a, err := u.AutoUpdates(ctx); err != nil || a.Enabled {
		t.Fatalf("off = %+v, %v", a, err)
	}
	c.fail = map[string]bool{"dpkg-query": true}
	c.calls = nil
	if err := u.SetAutoUpdates(ctx, true); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(c.calls, func(s string) bool { return strings.HasPrefix(s, "apt-get install") }) {
		t.Errorf("the missing package was not installed: %q", c.calls)
	}
	if !strings.Contains(written, "#clear Unattended-Upgrade::Allowed-Origins;") ||
		strings.Contains(written, `"${distro_id}:${distro_codename}";`) {
		t.Errorf("origins are not security only:\n%s", written)
	}
	if err := u.SetAutoUpdates(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(written, `APT::Periodic::Unattended-Upgrade "0";`) {
		t.Errorf("off:\n%s", written)
	}
}
