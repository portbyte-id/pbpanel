package security

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
	"github.com/portbyte-id/server-panel/internal/sysinfo"
)

const defaultSSHWindow = 2 * time.Minute

// Options wires a Service to the host. Store and Settings are required; a nil
// seam leaves its family reporting that it is not available.
type Options struct {
	Store    *store.Store
	Settings Settings
	Notify   notify.Emitter
	Logger   *slog.Logger
	Now      func() time.Time

	Updates   osdep.Updates
	Cmd       Commander
	Firewall  Firewall
	Listeners func() ([]sysinfo.Listener, error)
	Sites     func(ctx context.Context) ([]SiteRoot, error)
	Virus     func(ctx context.Context, path string) (string, error)

	BootstrapCert func() (bootstrap, known bool)
	Release       func(ctx context.Context) (current, latest string, available bool)

	// SSHDir is sshd_config.d; HostFS holds /etc/passwd and the key files.
	SSHDir   string
	HostFS   fs.FS
	KeyUsers func(ctx context.Context) (map[string]bool, error)
	After    func(time.Duration, func()) (stop func())
}

// Service is the Security page's backend.
type Service struct {
	*Engine
	st        *store.Store
	updates   osdep.Updates
	ssh       *sshFixer
	integrity *integrityScanner

	packageOps sync.Mutex // one package operation at a time
}

// ErrUnavailable means the host cannot do what was asked.
var ErrUnavailable = errors.New("security: not available on this host")

// ErrAptBusy means a package operation is already running.
var ErrAptBusy = errors.New("security: a package operation is already running")

// New builds the service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.SSHDir == "" {
		o.SSHDir = "/etc/ssh/sshd_config.d"
	}
	if o.HostFS == nil {
		o.HostFS = os.DirFS("/")
	}
	if o.After == nil {
		o.After = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	s := &Service{st: o.Store, updates: o.Updates}
	scanners := []Scanner{&panelScanner{set: o.Settings, bootstrapCert: o.BootstrapCert, latest: o.Release}}
	if o.Updates != nil {
		scanners = append(scanners, &updatesScanner{up: o.Updates, st: o.Store, now: o.Now})
	}
	if o.Cmd != nil {
		scanners = append(scanners, &sshScanner{cmd: o.Cmd})
		s.ssh = &sshFixer{
			st: o.Store, cmd: o.Cmd, dir: o.SSHDir, host: o.HostFS, now: o.Now, after: o.After,
			keyUsers: o.KeyUsers, logger: o.Logger,
			window: func() time.Duration {
				d, err := o.Settings.Duration(context.Background(), settings.KeySecuritySSHWindow)
				if err != nil || d <= 0 {
					return defaultSSHWindow
				}
				return d
			},
		}
	}
	if o.Firewall != nil && o.Listeners != nil {
		scanners = append(scanners, &exposureScanner{fw: o.Firewall, listeners: o.Listeners})
	}
	if o.Sites != nil {
		s.integrity = &integrityScanner{st: o.Store, sites: o.Sites, set: o.Settings, now: o.Now, virus: o.Virus}
		scanners = append(scanners, s.integrity)
	}
	s.Engine = NewEngine(EngineOptions{Store: o.Store, Scanners: scanners, Notify: o.Notify, Now: o.Now, Logger: o.Logger})
	if s.ssh != nil {
		s.ssh.reverted = s.rescanSSH
	}
	return s
}

func (s *Service) rescanSSH() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.Rescan(ctx, []Family{FamilySSH}, nil); err != nil {
		s.logger.Warn("security: rescan SSH", "error", err)
	}
}

// Recover undoes an SSH change the last run did not see confirmed.
func (s *Service) Recover(ctx context.Context) error {
	if s.ssh == nil {
		return nil
	}
	return s.ssh.Recover(ctx)
}

// Packages is the upgradable packages the last scan saw.
func (s *Service) Packages(ctx context.Context) (PackageList, error) {
	list := PackageList{PendingUpdates: osdep.PendingUpdates{Packages: []osdep.Package{}}}
	if err := getState(ctx, s.st, statePackages, &list); err != nil {
		return PackageList{}, err
	}
	return list, nil
}

// ApplyUpdates installs the pending updates, then rescans so the findings and the
// package list say what is left.
func (s *Service) ApplyUpdates(ctx context.Context, securityOnly bool, out io.Writer) error {
	if s.updates == nil {
		return ErrUnavailable
	}
	if !s.packageOps.TryLock() {
		return ErrAptBusy
	}
	defer s.packageOps.Unlock()
	applyErr := s.updates.Apply(ctx, securityOnly, out)
	check := "updates.pending"
	if securityOnly {
		check = "updates.security"
	}
	kind, detail := "fixed", "updates were installed"
	if applyErr != nil {
		kind, detail = "fix_failed", applyErr.Error()
	}
	s.Note(ctx, check, "-", kind, detail)
	return errors.Join(applyErr, s.Rescan(ctx, []Family{FamilyUpdates}, func(line string) { _, _ = fmt.Fprintln(out, line) }))
}

// SetAutoUpdates turns unattended security updates on or off.
func (s *Service) SetAutoUpdates(ctx context.Context, enabled bool, out io.Writer) error {
	if s.updates == nil {
		return ErrUnavailable
	}
	if !s.packageOps.TryLock() {
		return ErrAptBusy
	}
	defer s.packageOps.Unlock()
	if err := s.updates.SetAutoUpdates(ctx, enabled); err != nil {
		s.Note(ctx, "updates.unattended_off", "-", "fix_failed", err.Error())
		return err
	}
	if enabled {
		s.Note(ctx, "updates.unattended_off", "-", "fixed", "automatic security updates were turned on")
	}
	return s.Rescan(ctx, []Family{FamilyUpdates}, func(line string) { _, _ = fmt.Fprintln(out, line) })
}

// FixSSH applies an SSH finding's fix, to be confirmed before it expires.
func (s *Service) FixSSH(ctx context.Context, f Finding, value string) (SSHPending, []string, error) {
	if s.ssh == nil {
		return SSHPending{}, nil, ErrUnavailable
	}
	p, warnings, err := s.ssh.Apply(ctx, f.Check, value)
	if err != nil {
		if !errors.Is(err, ErrLockout) && !errors.Is(err, ErrSSHPending) && !errors.Is(err, ErrInvalid) {
			s.Note(ctx, f.Check, f.Target, "fix_failed", err.Error())
		}
		return SSHPending{}, nil, err
	}
	s.Note(ctx, f.Check, f.Target, "fixed", "applied, waiting to be confirmed")
	s.rescanSSH()
	return p, warnings, nil
}

// PendingSSH is the change waiting for a confirmation, nil when there is none.
func (s *Service) PendingSSH(ctx context.Context) (*SSHPending, error) {
	if s.ssh == nil {
		return nil, nil
	}
	p, err := s.ssh.pending(ctx)
	if errors.Is(err, ErrNoSSHPending) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ConfirmSSH keeps the pending SSH change.
func (s *Service) ConfirmSSH(ctx context.Context, token string) error {
	if s.ssh == nil {
		return ErrUnavailable
	}
	return s.ssh.Confirm(ctx, token)
}

// RevertSSH undoes the pending SSH change now.
func (s *Service) RevertSSH(ctx context.Context) error {
	if s.ssh == nil {
		return ErrUnavailable
	}
	return s.ssh.Revert(ctx)
}

// Baselines lists the sites the integrity check covers.
func (s *Service) Baselines(ctx context.Context) ([]SiteBaseline, error) {
	if s.integrity == nil {
		return nil, ErrUnavailable
	}
	return s.integrity.Sites(ctx)
}

// Baseline records a site's current files as the good ones and rescans.
func (s *Service) Baseline(ctx context.Context, site string, progress func(string)) error {
	if s.integrity == nil {
		return ErrUnavailable
	}
	if err := s.integrity.Baseline(ctx, site, progress); err != nil {
		return err
	}
	return s.Rescan(ctx, []Family{FamilyIntegrity}, progress)
}

// FixFile carries out the fix of a file finding and marks it resolved, without
// reading every site again.
func (s *Service) FixFile(ctx context.Context, f Finding) error {
	if s.integrity == nil {
		return ErrUnavailable
	}
	if err := s.integrity.FixFile(ctx, f.Fix, f.Target); err != nil {
		s.Note(ctx, f.Check, f.Target, "fix_failed", err.Error())
		return err
	}
	return s.resolve(ctx, f)
}

// AptBusy reports whether a package operation is running.
func (s *Service) AptBusy() bool {
	if s.packageOps.TryLock() {
		s.packageOps.Unlock()
		return false
	}
	return true
}
