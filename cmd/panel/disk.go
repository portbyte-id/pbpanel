package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/cron"
	"github.com/portbyte-id/server-panel/internal/docker"
	"github.com/portbyte-id/server-panel/internal/du"
	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/store"
)

// newDisk wires the disk explorer over the panel store. It does not dial Docker:
// a host without Docker still gets the explorer, with the Docker owner and the
// Docker cleanups left out. trash and uploads are the file manager's bin and
// upload store; nil leaves their cleanups out. The scan's kept-scan count and
// stored depth are read from the settings on each scan.
func newDisk(st *store.Store, root string, sites siteLister, trash du.TrashCleaner, uploads du.UploadCleaner, reg *settings.Registry, logger *slog.Logger) *du.Service {
	cfg := du.Config{Repo: du.NewRepo(st), Layout: du.Layout{Root: root}, Trash: trash, Uploads: uploads}
	if reg != nil {
		cfg.Tuning = func(ctx context.Context) du.Tuning {
			var t du.Tuning
			if v, err := reg.Int(ctx, settings.KeyDUKeepScans); err == nil {
				t.KeepScans = v
			}
			if v, err := reg.Int(ctx, settings.KeyDUMaxDepth); err == nil {
				t.MaxDepth = v
			}
			return t
		}
	}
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
// above du.min_used_pct and writes one line per mount to the job's output. The
// threshold is read on each run.
func runDiskScan(svc *du.Service, reg *settings.Registry) cron.BuiltinFunc {
	return func(ctx context.Context, out io.Writer) error {
		minPct := settings.DefaultDUMinUsedPct
		if v, err := reg.Int(ctx, settings.KeyDUMinUsedPct); err == nil {
			minPct = v
		}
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
			if pct < int64(minPct) {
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

// applyDiskSchedule sets the disk-scan job's schedule to du.schedule. It runs
// after the default jobs exist. Only the schedule changes: the timeout, overlap,
// retention and enabled state the operator set are kept.
func applyDiskSchedule(ctx context.Context, svc *cron.Service, reg *settings.Registry) error {
	want, err := reg.Str(ctx, settings.KeyDUSchedule)
	if err != nil {
		return err
	}
	jobs, err := svc.List(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Kind != cron.KindBuiltin || j.Builtin != cron.BuiltinDiskScan || j.Schedule == want {
			continue
		}
		enabled := j.Enabled
		_, err := svc.Update(ctx, j.ID, cron.JobSpec{
			Schedule:       want,
			Overlap:        j.Overlap,
			TimeoutSeconds: j.TimeoutSeconds,
			Retention:      j.Retention,
			Enabled:        &enabled,
		})
		return err
	}
	return nil
}

// diskAlertInterval is the least time between two alert-driven disk scans.
const diskAlertInterval = time.Hour

// diskAlertHook returns the callback a disk threshold alert runs when it fires.
// It scans the mount that filled up, at most once an hour, so a flapping alert
// cannot start a scan storm. It returns nil when there is no explorer.
func diskAlertHook(ctx context.Context, svc *du.Service, logger *slog.Logger) func(context.Context, metrics.Rule, string) {
	if svc == nil {
		return nil
	}
	var (
		mu   sync.Mutex
		last time.Time
	)
	return func(_ context.Context, r metrics.Rule, mount string) {
		if r.Kind != metrics.RuleDiskPct {
			return
		}
		mu.Lock()
		if !last.IsZero() && time.Since(last) < diskAlertInterval {
			mu.Unlock()
			return
		}
		last = time.Now()
		mu.Unlock()
		go func() {
			if _, err := svc.Scan(ctx, mount, nil); err != nil && !errors.Is(err, du.ErrBusy) {
				logger.Warn("disk alert scan", "mount", mount, "error", err)
			}
		}()
	}
}
