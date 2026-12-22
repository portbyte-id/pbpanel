package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/portbyte-id/server-panel/internal/backup"
	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/install"
	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/notify"
	"github.com/portbyte-id/server-panel/internal/osdep"
	"github.com/portbyte-id/server-panel/internal/secretbox"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

const panelUnit = "panel.service"

// backupPaths is where the panel keeps what a backup holds.
func backupPaths(layout install.Layout) backup.Paths {
	p := nginx.Paths{Root: filepath.ToSlash(layout.Root)}
	native := filepath.FromSlash
	return backup.Paths{
		DB:            layout.DBPath(),
		SecretKey:     layout.SecretKeyPath(),
		NginxConf:     native(p.ConfPath()),
		NginxMain:     native(p.MainIncludePath()),
		NginxHTTP:     native(p.HTTPIncludePath()),
		NginxSites:    native(p.SitesDir()),
		NginxIncludes: native(p.IncludesDir()),
		SSL:           layout.SSLDir(),
	}
}

func newBackup(st *store.Store, reg *settings.Registry, layout install.Layout, n backup.Notifier) (*backup.Service, error) {
	key, err := os.ReadFile(layout.SecretKeyPath())
	if err != nil {
		return nil, fmt.Errorf("reading the secret key: %w", err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	return backup.New(backup.Options{Store: st, Settings: reg, Box: box, Paths: backupPaths(layout), Notify: n})
}

// backupNotifier keeps a nil *notify.Service from becoming a non-nil interface.
func backupNotifier(s *notify.Service) backup.Notifier {
	if s == nil {
		return nil
	}
	return s
}

// backupService keeps a nil *backup.Service from becoming a non-nil interface.
func backupService(s *backup.Service) httpapi.BackupService {
	if s == nil {
		return nil
	}
	return s
}

// addBackupBuiltins registers the two backup cron built-ins. They are registered
// even when the service could not be built, so their jobs still show on the Cron
// page and each run says why it failed.
func addBackupBuiltins(builtins map[string]cron.BuiltinFunc, svc *backup.Service, logger *slog.Logger) {
	run := func(fn func(*backup.Service, context.Context, func(string)) error) cron.BuiltinFunc {
		return func(ctx context.Context, out io.Writer) error {
			if svc == nil {
				return errors.New("backups are not available; see the daemon log")
			}
			return fn(svc, ctx, func(line string) {
				if _, err := fmt.Fprintln(out, line); err != nil {
					logger.Warn("backup output lost", "error", err)
				}
			})
		}
	}
	builtins[cron.BuiltinBackup] = run((*backup.Service).RunScheduled)
	builtins[cron.BuiltinBackupVerify] = run((*backup.Service).VerifyNewest)
}

// backupPanel implements `pbp backup panel`.
func backupPanel(ctx context.Context, w io.Writer, layout install.Layout) error {
	st, err := openStore(layout.DBPath())
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	reg, err := settings.New(st)
	if err != nil {
		return err
	}
	svc, err := newBackup(st, reg, layout, nil)
	if err != nil {
		return err
	}
	a, err := svc.Run(ctx, "", func(line string) { printf(w, "%s\n", line) })
	if errors.Is(err, backup.ErrNoKey) {
		return errors.New("set a backup passphrase on the panel's Backups page first")
	}
	if err != nil {
		return err
	}
	dir, err := svc.Dir(ctx)
	if err != nil {
		return err
	}
	printf(w, "%s: %s\n", a.Status, filepath.Join(dir, a.Name))
	return nil
}

// restoreArgs parses `pbp restore panel <file> [--keyring <file>] [--keep-network]`.
func restoreArgs(args []string) (backup.RestoreOptions, error) {
	var o backup.RestoreOptions
	usage := errors.New("usage: pbp restore panel <file> [--keyring <file>] [--keep-network]")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--keep-network":
			o.KeepNetwork = true
		case a == "--keyring" && i+1 < len(args):
			i++
			o.Keyring = args[i]
		case strings.HasPrefix(a, "-") || o.Archive != "":
			return o, usage
		default:
			o.Archive = a
		}
	}
	if o.Archive == "" {
		return o, usage
	}
	return o, nil
}

// restoreHost is what a restore asks of the host.
type restoreHost struct {
	run        osdep.Runner
	passphrase func() (string, bool)
}

// hostPassphrase reads the passphrase without echo from a terminal; a script may
// pipe it in instead.
func hostPassphrase() (string, bool) {
	if p, ok := readPassword(); ok {
		return p, true
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", false
	}
	return strings.TrimRight(line, "\r\n"), true
}

// restorePanel implements `pbp restore panel`. The daemon must be stopped:
// swapping panel.db under it is not safe.
func restorePanel(ctx context.Context, w io.Writer, layout install.Layout, args []string, host restoreHost) error {
	o, err := restoreArgs(args)
	if err != nil {
		return err
	}
	if host.run.Run(ctx, "systemctl", "is-active", "--quiet", panelUnit) == nil {
		return fmt.Errorf("the panel is running: stop it first with `systemctl stop %s`", panelUnit)
	}
	printf(w, "Backup passphrase: ")
	passphrase, ok := host.passphrase()
	printf(w, "\n")
	if !ok || passphrase == "" {
		return errors.New("no passphrase given")
	}
	o.Passphrase, o.Paths = passphrase, backupPaths(layout)
	o.Out = func(line string) { printf(w, "%s\n", line) }

	res, err := backup.Restore(ctx, o)
	if err != nil {
		return err
	}
	printf(w, "Restored the backup of %s taken %s by panel %s.\n",
		res.Manifest.Host, res.Manifest.Created.Format("2006-01-02 15:04 UTC"), res.Manifest.PanelVersion)
	printf(w, "What it replaced is kept in %s\n", res.Aside)
	for _, r := range res.Reset {
		printf(w, "Reset: %s\n", r)
	}
	checkRestoredNginx(ctx, w, layout, &res, host.run)
	if err := host.run.Run(ctx, "systemctl", "start", panelUnit); err != nil {
		return fmt.Errorf("the restore is done, but the panel did not start: %w", err)
	}
	printf(w, "The panel is started. Sign in with the password it had when the backup was taken.\n")
	return nil
}

// checkRestoredNginx tests the restored nginx files on a host that already has a
// build, and puts the previous files back when nginx refuses them. A fresh host
// has no nginx yet, so there is nothing to test with.
func checkRestoredNginx(ctx context.Context, w io.Writer, layout install.Layout, res *backup.Restored, run osdep.Runner) {
	p := nginx.Paths{Root: filepath.ToSlash(layout.Root)}
	bin := filepath.FromSlash(p.Binary())
	if _, err := os.Stat(bin); errors.Is(err, fs.ErrNotExist) {
		printf(w, "nginx is not installed yet; install it from the Store to serve the restored sites.\n")
		return
	}
	if err := run.Run(ctx, bin, "-t", "-c", p.ConfPath()); err != nil {
		printf(w, "nginx refuses the restored configuration: %v\n", err)
		if err := res.RevertNginx(); err != nil {
			printf(w, "Putting the previous nginx files back failed: %v\n", err)
			return
		}
		printf(w, "The previous nginx files are back in place; the rest stays restored.\n")
		return
	}
	// Not running is not a failure: the panel starts it.
	if run.Run(ctx, "systemctl", "is-active", "--quiet", nginx.UnitName) == nil {
		if err := run.Run(ctx, "systemctl", "reload", nginx.UnitName); err != nil {
			printf(w, "nginx did not reload: %v\n", err)
		}
	}
}
