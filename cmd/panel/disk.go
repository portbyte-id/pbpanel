package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/du"
	"github.com/portbyte-id/server-panel/internal/store"
)

// diskScanMinUsedPct is the use from which the scheduled scan sizes a mount.
// Mounts below it are reported and skipped; the explorer's manual scan still
// reaches every mount.
const diskScanMinUsedPct = 50

// newDisk wires the disk explorer over the panel store. It does not dial Docker:
// a host without Docker still gets the explorer, with the Docker owner and the
// Docker cleanups left out. trash and uploads are the file manager's bin and
// upload store; nil leaves their cleanups out.
func newDisk(st *store.Store, root string, sites siteLister, trash du.TrashCleaner, uploads du.UploadCleaner, logger *slog.Logger) *du.Service {
	cfg := du.Config{Repo: du.NewRepo(st), Layout: du.Layout{Root: root}, Trash: trash, Uploads: uploads}
	if dc, err := docker.New(docker.DefaultSocket); err == nil {
		cfg.Docker = dc
	} else {
		logger.Warn("disk explorer: Docker cleanups are not available", "error", err)
	}
	if sites != nil {
		cfg.SiteRules = func(ctx context.Context) ([]du.Rule, error) {
			list, err := sites.List(ctx)
			if err != nil {
				return nil, err
			}
			var rules []du.Rule
			for _, s := range list {
				if s.Root != "" {
					rules = append(rules, du.Rule{Prefix: s.Root, Owner: "site:" + s.Domain})
				}
			}
			return rules, nil
		}
	}
	return du.NewService(cfg)
}

// runDiskScan is the built-in behind the daily scan. It scans each mount at or
// above diskScanMinUsedPct and writes one line per mount to the job's output.
func runDiskScan(svc *du.Service) cron.BuiltinFunc {
	return func(ctx context.Context, out io.Writer) error {
		mounts, err := svc.Mounts()
		if err != nil {
			return err
		}
		var errs []error
		for _, m := range mounts {
			var pct int64
			if m.Total > 0 {
				pct = m.Used * 100 / m.Total
			}
			if pct < diskScanMinUsedPct {
				_, _ = fmt.Fprintf(out, "%s is %d%% used: not scanned\n", m.Path, pct)
				continue
			}
			_, _ = fmt.Fprintf(out, "scanning %s (%d%% used)\n", m.Path, pct)
			id, err := svc.Scan(ctx, m.Path, func(line string) { _, _ = fmt.Fprintln(out, line) })
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", m.Path, err))
				continue
			}
			_, _ = fmt.Fprintf(out, "scan %d stored for %s\n", id, m.Path)
		}
		return errors.Join(errs...)
	}
}
