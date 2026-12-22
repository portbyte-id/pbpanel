package osdep

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Package is one upgradable package.
type Package struct {
	Name     string `json:"name"`
	From     string `json:"from"` // empty for a package the upgrade would add
	To       string `json:"to"`
	Security bool   `json:"security"`
}

// PendingUpdates is what an upgrade would do now.
type PendingUpdates struct {
	Packages []Package `json:"packages"`
	// Phased counts upgrades the distribution is still rolling out; they are not
	// pending on this host yet.
	Phased int `json:"phased"`
}

// AutoUpdates is the state of unattended security updates.
type AutoUpdates struct {
	Installed bool `json:"installed"`
	Enabled   bool `json:"enabled"`
}

// Updates is the package-update half of the distro boundary.
type Updates interface {
	RefreshLists(ctx context.Context) error
	// ListsUpdatedAt is when the package index was last refreshed.
	ListsUpdatedAt() (time.Time, error)
	Pending(ctx context.Context) (PendingUpdates, error)
	RebootRequired() (bool, []string)
	AutoUpdates(ctx context.Context) (AutoUpdates, error)
	SetAutoUpdates(ctx context.Context, enabled bool) error
	// Apply installs the pending updates, or only the security ones, writing the
	// package manager's output to w. It never reboots.
	Apply(ctx context.Context, securityOnly bool, w io.Writer) error
}

// Commander runs commands whose output the caller needs.
type Commander interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
	Stream(ctx context.Context, w io.Writer, name string, args ...string) error
}

// Output implements Commander.
func (r *ExecRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := r.command(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		return stdout.Bytes(), fmt.Errorf("osdep: %s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

// Stream implements Commander.
func (r *ExecRunner) Stream(ctx context.Context, w io.Writer, name string, args ...string) error {
	cmd := r.command(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("osdep: %s exited with status %d", name, exit.ExitCode())
		}
		return fmt.Errorf("osdep: %s: %w", name, err)
	}
	return nil
}

const unattendedConf = "/etc/apt/apt.conf.d/51pbpanel-unattended"

// UbuntuUpdates implements Updates with apt.
type UbuntuUpdates struct {
	cmd       Commander
	root      fs.FS // the host's filesystem, paths without a leading slash
	writeFile func(name string, data []byte, perm os.FileMode) error
	unitID    func() string
}

var _ Updates = (*UbuntuUpdates)(nil)

// NewUbuntuUpdates returns the apt implementation. Production passes an
// ExecRunner carrying UbuntuEnv.
func NewUbuntuUpdates(c Commander) *UbuntuUpdates {
	return &UbuntuUpdates{
		cmd: c, root: os.DirFS("/"), writeFile: os.WriteFile,
		unitID: func() string { return strconv.FormatInt(time.Now().UnixNano(), 36) },
	}
}

// RefreshLists implements Updates.
func (u *UbuntuUpdates) RefreshLists(ctx context.Context) error {
	_, err := u.cmd.Output(ctx, "apt-get", "-q", "-o", "DPkg::Lock::Timeout=60", "update")
	return err
}

// ListsUpdatedAt implements Updates.
func (u *UbuntuUpdates) ListsUpdatedAt() (time.Time, error) {
	// apt keeps the server's timestamp on an index file, so the stamps and the
	// cache it rebuilds after a refresh are the better answer.
	var newest time.Time
	for _, p := range []string{"var/lib/apt/periodic/update-success-stamp", "var/cache/apt/pkgcache.bin", "var/lib/apt/lists/partial"} {
		if info, err := fs.Stat(u.root, p); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	entries, err := fs.ReadDir(u.root, "var/lib/apt/lists")
	if err != nil {
		return time.Time{}, fmt.Errorf("osdep: read the package lists: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "lock" {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest, nil
}

// Pending implements Updates with a simulated upgrade.
func (u *UbuntuUpdates) Pending(ctx context.Context) (PendingUpdates, error) {
	out, err := u.cmd.Output(ctx, "apt-get", "-s", "-o", "Debug::NoLocking=1", "upgrade", "--with-new-pkgs")
	if err != nil {
		return PendingUpdates{}, err
	}
	return ParseSimulatedUpgrade(out), nil
}

// ParseSimulatedUpgrade reads `apt-get -s upgrade` output. A package is a
// security update when any archive offering the new version ends in -security.
func ParseSimulatedUpgrade(out []byte) PendingUpdates {
	p := PendingUpdates{Packages: []Package{}}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	phasing := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasSuffix(line, "deferred due to phasing:") {
			phasing = true
			continue
		}
		if phasing {
			if strings.HasPrefix(line, "  ") {
				p.Phased += len(strings.Fields(line))
				continue
			}
			phasing = false
		}
		// Inst name [old] (new Origin:ver/archive, Origin:ver/archive [arch]) [..]
		rest, ok := strings.CutPrefix(line, "Inst ")
		if !ok {
			continue
		}
		head, tail, ok := strings.Cut(rest, "(")
		if !ok {
			continue
		}
		inner, _, ok := strings.Cut(tail, ")")
		if !ok {
			continue
		}
		f := strings.Fields(head)
		if len(f) == 0 {
			continue
		}
		pkg := Package{Name: f[0]}
		if len(f) > 1 {
			pkg.From = strings.Trim(f[1], "[]")
		}
		pkg.To, inner, _ = strings.Cut(inner, " ")
		if i := strings.LastIndex(inner, " ["); i >= 0 {
			inner = inner[:i]
		}
		for _, a := range strings.Split(inner, ", ") {
			if strings.HasSuffix(a, "-security") {
				pkg.Security = true
			}
		}
		p.Packages = append(p.Packages, pkg)
	}
	return p
}

// RebootRequired implements Updates.
func (u *UbuntuUpdates) RebootRequired() (bool, []string) {
	if _, err := fs.Stat(u.root, "var/run/reboot-required"); err != nil {
		return false, nil
	}
	var pkgs []string
	if data, err := fs.ReadFile(u.root, "var/run/reboot-required.pkgs"); err == nil {
		seen := map[string]bool{}
		for _, l := range strings.Fields(string(data)) {
			if !seen[l] {
				seen[l] = true
				pkgs = append(pkgs, l)
			}
		}
	}
	return true, pkgs
}

// AutoUpdates implements Updates.
func (u *UbuntuUpdates) AutoUpdates(ctx context.Context) (AutoUpdates, error) {
	var a AutoUpdates
	// dpkg-query exits non-zero for a package it has never heard of.
	out, err := u.cmd.Output(ctx, "dpkg-query", "-W", "-f=${Status}", "unattended-upgrades")
	a.Installed = err == nil && strings.HasSuffix(strings.TrimSpace(string(out)), " installed")
	out, err = u.cmd.Output(ctx, "apt-config", "dump", "APT::Periodic::Unattended-Upgrade")
	if err != nil {
		return a, err
	}
	_, value, _ := strings.Cut(strings.TrimSpace(string(out)), `"`)
	value = strings.TrimSuffix(value, `";`)
	a.Enabled = a.Installed && value != "" && value != "0"
	return a, nil
}

// SetAutoUpdates implements Updates. The panel's file sorts after the
// distribution's and replaces its list of origins with the security ones.
func (u *UbuntuUpdates) SetAutoUpdates(ctx context.Context, enabled bool) error {
	if enabled {
		a, err := u.AutoUpdates(ctx)
		if err != nil {
			return err
		}
		if !a.Installed {
			if _, err := u.cmd.Output(ctx, "apt-get", "install", "-y", "--no-install-recommends",
				"-o", "DPkg::Lock::Timeout=300", "unattended-upgrades"); err != nil {
				return err
			}
		}
	}
	body := "// Written by the panel. Change it on the Security page.\n"
	if enabled {
		body += `APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
#clear Unattended-Upgrade::Allowed-Origins;
Unattended-Upgrade::Allowed-Origins {
	"${distro_id}:${distro_codename}-security";
	"${distro_id}ESMApps:${distro_codename}-apps-security";
	"${distro_id}ESM:${distro_codename}-infra-security";
};
`
	} else {
		body += "APT::Periodic::Unattended-Upgrade \"0\";\n"
	}
	if err := u.writeFile(unattendedConf, []byte(body), 0o644); err != nil {
		return fmt.Errorf("osdep: write %s: %w", unattendedConf, err)
	}
	return nil
}

// Apply implements Updates. apt runs in its own transient unit, so it does not
// inherit the panel's sandboxing and survives a panel restart.
func (u *UbuntuUpdates) Apply(ctx context.Context, securityOnly bool, w io.Writer) error {
	args := []string{"--wait", "--pipe", "--collect", "--quiet", "--unit=pbpanel-apt-" + u.unitID(),
		"--setenv=DEBIAN_FRONTEND=noninteractive", "--setenv=NEEDRESTART_MODE=l"}
	if securityOnly {
		args = append(args, "unattended-upgrade", "--verbose")
	} else {
		args = append(args, "apt-get", "-y",
			"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
			"-o", "DPkg::Lock::Timeout=300", "upgrade", "--with-new-pkgs")
	}
	return u.cmd.Stream(ctx, w, "systemd-run", args...)
}
