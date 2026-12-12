package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/portbyte-id/server-panel/internal/analytics"
	"github.com/portbyte-id/server-panel/internal/geoip"
	"github.com/portbyte-id/server-panel/internal/httpapi"
	"github.com/portbyte-id/server-panel/internal/install"
	"github.com/portbyte-id/server-panel/internal/nginx"
	"github.com/portbyte-id/server-panel/internal/settings"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// analyticsAdapter gives the HTTP routes the aggregator's queries and the
// backfill, which needs the log directory the aggregator does not know.
type analyticsAdapter struct {
	agg    *analytics.Aggregator
	logDir string
}

func (a analyticsAdapter) Summary(ctx context.Context, domain, from, to string, bots bool) (analytics.Summary, error) {
	return a.agg.Summary(ctx, domain, from, to, bots)
}

func (a analyticsAdapter) Series(ctx context.Context, domain, from, to, step string, bots bool) ([]analytics.Point, error) {
	return a.agg.Series(ctx, domain, from, to, step, bots)
}

func (a analyticsAdapter) Top(ctx context.Context, domain, dim, from, to string, limit int) ([]analytics.TopRow, error) {
	return a.agg.Top(ctx, domain, dim, from, to, limit)
}

func (a analyticsAdapter) ExportCSV(ctx context.Context, domain, from, to string, w io.Writer) error {
	return a.agg.ExportCSV(ctx, domain, from, to, w)
}

func (a analyticsAdapter) Config(domain string) analytics.Config { return a.agg.Config(domain) }

func (a analyticsAdapter) SetConfig(ctx context.Context, domain string, c analytics.Config) error {
	return a.agg.SetConfig(ctx, domain, c)
}

func (a analyticsAdapter) Backfill(ctx context.Context, domain string, progress func(done, total int)) (analytics.BackfillResult, error) {
	return a.agg.Backfill(ctx, domain, a.logDir, progress)
}

// newAnalytics starts the traffic analytics: an aggregator subscribed to the
// access-log collector (roadmap X2) and flushing to metrics.db. It returns nil when
// the history database is not available, and the analytics routes then answer 503.
// The collector must not be started before this subscribes, or the lines it reads
// first would never be counted.
func newAnalytics(ctx context.Context, m *metricsStack, reg *settings.Registry, geo *geoip.Store,
	waf *wafmon.Collector, layout install.Layout, logger *slog.Logger) httpapi.AnalyticsService {
	if m == nil || m.db == nil || waf == nil {
		return nil
	}
	var lastWarn atomic.Int64
	agg := analytics.New(analytics.Options{
		DB:       m.db,
		Geo:      geo,
		Location: time.Local,
		Enabled: func() bool {
			return boolSetting(ctx, reg, settings.KeyAnalyticsEnabled, true)
		},
		Retention: func() int {
			return intSetting(ctx, reg, settings.KeyAnalyticsRetention, 400)
		},
		TopValues: func() int {
			return intSetting(ctx, reg, settings.KeyAnalyticsTopValues, 1000)
		},
		OnError: func(err error) {
			// A failing disk would otherwise log on every request.
			if now := time.Now().Unix(); now-lastWarn.Load() >= 60 {
				lastWarn.Store(now)
				logger.Warn("traffic analytics could not be written", "error", err)
			}
		},
		Logger: logger,
	})
	waf.Observe(agg.Observe)
	go agg.Run(ctx)
	logDir := filepath.FromSlash(nginx.Paths{Root: filepath.ToSlash(layout.Root)}.SiteLogDir())
	return analyticsAdapter{agg: agg, logDir: logDir}
}
