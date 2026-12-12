package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/portbyte-id/server-panel/internal/hist"
	"github.com/portbyte-id/server-panel/internal/routestat"
)

// Sort orders for Routes.
const (
	RouteSortTotal = "total" // total request time, the default
	RouteSortP95   = "p95"
	RouteSortSlow  = "slow" // requests over the slow threshold
	RouteSortCount = "count"
)

// RouteSummary is one route over a time range. Times are milliseconds.
type RouteSummary struct {
	Route    string  `json:"route"`
	Count    int64   `json:"count"`
	Slow     int64   `json:"slow"`
	S5xx     int64   `json:"s5xx"`
	P50MS    float64 `json:"p50_ms"`
	P95MS    float64 `json:"p95_ms"`
	P99MS    float64 `json:"p99_ms"`
	MaxMS    float64 `json:"max_ms"`
	AvgMS    float64 `json:"avg_ms"`
	TotalMS  float64 `json:"total_ms"`
	AvgURTMS float64 `json:"avg_urt_ms"`
	// UpstreamShare is the part of the request time spent waiting on the
	// upstream, 0 to 1. A low value with a high AvgMS means the client or the
	// network, not the application, is slow.
	UpstreamShare float64 `json:"upstream_share"`
}

// SeriesPoint is one hour of one route.
type SeriesPoint struct {
	Ts    int64   `json:"ts"`
	Count int64   `json:"count"`
	P95MS float64 `json:"p95_ms"`
}

type routeAcc struct {
	count, slow, s5xx int64
	rtSum, urtSum     float64
	rtMax             float64
	rt, urt           hist.H
}

func (a *routeAcc) add(count, slow, s5xx int64, rtSum, urtSum, rtMax float64, rt, urt hist.H) {
	a.count += count
	a.slow += slow
	a.s5xx += s5xx
	a.rtSum += rtSum
	a.urtSum += urtSum
	a.rtMax = max(a.rtMax, rtMax)
	a.rt.Merge(rt)
	a.urt.Merge(urt)
}

func quantileMS(h hist.H, q float64) float64 {
	s, ok := h.Quantile(q)
	if !ok {
		return 0
	}
	return s * 1000
}

// Routes ranks a site's routes over [from, to). Percentiles come from the merged
// histograms, so they are exact to the histogram's bins, not averages of hours.
func (d *DB) Routes(ctx context.Context, site string, from, to time.Time, sortBy string, limit int) ([]RouteSummary, error) {
	id, ok, err := d.siteKey(ctx, site)
	if err != nil || !ok {
		return []RouteSummary{}, err
	}
	rows, err := d.st.DB().QueryContext(ctx, `SELECT k.route, r.count, r.slow, r.s5xx, r.rt_sum, r.urt_sum, r.rt_max, r.rt_hist, r.urt_hist
		FROM route_1h r JOIN route_key k ON k.id = r.route
		WHERE k.site = ? AND r.ts >= ? AND r.ts < ?`, id, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("metrics: read routes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	acc := map[string]*routeAcc{}
	for rows.Next() {
		var route string
		var count, slow, s5xx int64
		var rtSum, urtSum, rtMax float64
		var rtB, urtB []byte
		if err := rows.Scan(&route, &count, &slow, &s5xx, &rtSum, &urtSum, &rtMax, &rtB, &urtB); err != nil {
			return nil, fmt.Errorf("metrics: read routes: %w", err)
		}
		rt, err1 := hist.Decode(rtB)
		urt, err2 := hist.Decode(urtB)
		if err1 != nil || err2 != nil {
			rt, urt = hist.H{}, hist.H{} // a damaged histogram costs percentiles, not totals
		}
		a := acc[route]
		if a == nil {
			a = &routeAcc{}
			acc[route] = a
		}
		a.add(count, slow, s5xx, rtSum, urtSum, rtMax, rt, urt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("metrics: read routes: %w", err)
	}

	out := make([]RouteSummary, 0, len(acc))
	for route, a := range acc {
		s := RouteSummary{
			Route: route, Count: a.count, Slow: a.slow, S5xx: a.s5xx,
			P50MS: quantileMS(a.rt, 0.50), P95MS: quantileMS(a.rt, 0.95), P99MS: quantileMS(a.rt, 0.99),
			MaxMS: a.rtMax, TotalMS: a.rtSum,
		}
		if a.count > 0 {
			s.AvgMS = a.rtSum / float64(a.count)
		}
		if a.rtSum > 0 {
			s.UpstreamShare = a.urtSum / a.rtSum
			if s.UpstreamShare > 1 {
				s.UpstreamShare = 1
			}
		}
		if n := a.urt.Total(); n > 0 {
			s.AvgURTMS = a.urtSum / float64(n)
		}
		out = append(out, s)
	}
	sortRoutes(out, sortBy)
	if limit <= 0 {
		limit = 100
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func sortRoutes(rs []RouteSummary, by string) {
	less := func(i, j int) bool { return rs[i].TotalMS > rs[j].TotalMS }
	switch by {
	case RouteSortP95:
		less = func(i, j int) bool { return rs[i].P95MS > rs[j].P95MS }
	case RouteSortSlow:
		less = func(i, j int) bool { return rs[i].Slow > rs[j].Slow }
	case RouteSortCount:
		less = func(i, j int) bool { return rs[i].Count > rs[j].Count }
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if less(i, j) != less(j, i) {
			return less(i, j)
		}
		return rs[i].Route < rs[j].Route
	})
}

// RouteSeries is one route hour by hour over [from, to), for its sparkline.
func (d *DB) RouteSeries(ctx context.Context, site, route string, from, to time.Time) ([]SeriesPoint, error) {
	id, ok, err := d.siteKey(ctx, site)
	if err != nil || !ok {
		return []SeriesPoint{}, err
	}
	rows, err := d.st.DB().QueryContext(ctx, `SELECT r.ts, r.count, r.rt_hist
		FROM route_1h r JOIN route_key k ON k.id = r.route
		WHERE k.site = ? AND k.route = ? AND r.ts >= ? AND r.ts < ? ORDER BY r.ts`, id, route, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("metrics: read route series: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []SeriesPoint{}
	for rows.Next() {
		var p SeriesPoint
		var b []byte
		if err := rows.Scan(&p.Ts, &p.Count, &b); err != nil {
			return nil, fmt.Errorf("metrics: read route series: %w", err)
		}
		if h, err := hist.Decode(b); err == nil {
			p.P95MS = quantileMS(h, 0.95)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SlowRequests returns the slowest stored requests of a site in [from, to), the
// slowest first. Query strings are not stored unless the operator kept them.
func (d *DB) SlowRequests(ctx context.Context, site string, from, to time.Time, limit int) ([]routestat.SlowRequest, error) {
	id, ok, err := d.siteKey(ctx, site)
	if err != nil || !ok {
		return []routestat.SlowRequest{}, err
	}
	if limit <= 0 {
		limit = routestat.DefaultSlowKeep
	}
	rows, err := d.st.DB().QueryContext(ctx, `SELECT ts, rid, path, method, route, status, rt, urt, bytes, ip
		FROM slow_req WHERE site = ? AND ts >= ? AND ts < ? ORDER BY rt DESC LIMIT ?`, id, from.Unix(), to.Unix(), limit)
	if err != nil {
		return nil, fmt.Errorf("metrics: read slow requests: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []routestat.SlowRequest{}
	for rows.Next() {
		var it routestat.SlowRequest
		var urt sql.NullFloat64
		if err := rows.Scan(&it.Time, &it.RID, &it.Path, &it.Method, &it.Route, &it.Status, &it.RTMS, &urt, &it.Bytes, &it.IP); err != nil {
			return nil, fmt.Errorf("metrics: read slow requests: %w", err)
		}
		it.Site = site
		it.URTMS, it.HasURT = urt.Float64, urt.Valid
		out = append(out, it)
	}
	return out, rows.Err()
}
