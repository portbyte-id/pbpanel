package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/php"
	"github.com/portbyte-id/server-panel/internal/routestat"
)

// RouteService is the slow-request view the route endpoints read. *metrics.DB
// provides it. A nil RouteService leaves these routes answering 503.
type RouteService interface {
	Routes(ctx context.Context, site string, from, to time.Time, sortBy string, limit int) ([]metrics.RouteSummary, error)
	RouteSeries(ctx context.Context, site, route string, from, to time.Time) ([]metrics.SeriesPoint, error)
	SlowRequests(ctx context.Context, site string, from, to time.Time, limit int) ([]routestat.SlowRequest, error)
	PoolWarnings(ctx context.Context, pool string, from, to time.Time) ([]metrics.PoolHour, error)
}

// SlowlogReader reads a site's PHP-FPM slow log, newest entries last. A nil one
// leaves /api/sites/{domain}/php/slowlog answering 503.
type SlowlogReader func(ctx context.Context, domain string, limit int) ([]php.SlowEntry, error)

const (
	routeDefaultLimit = 100
	routeMaxLimit     = 300
	slowDefaultLimit  = 50
	slowlogMaxLimit   = 100
	routeMaxNameBytes = 200
)

func (s *server) routeRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/metrics/sites/{domain}/routes", s.routeHandler(routesList))
	mux.Handle("GET /api/metrics/sites/{domain}/routes/series", s.routeHandler(routesSeries))
	mux.Handle("GET /api/metrics/sites/{domain}/slow-requests", s.routeHandler(slowRequestList))
	mux.Handle("GET /api/metrics/sites/{domain}/pool-warnings", s.routeHandler(poolWarningList))
	mux.Handle("GET /api/sites/{domain}/php/slowlog", s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.deps.PHPSlowlog == nil {
			writeError(w, http.StatusServiceUnavailable, errUnavailable, "the PHP slow log is not available; see the daemon log")
			return
		}
		limit, ok := routeLimit(w, r, 20, slowlogMaxLimit)
		if !ok {
			return
		}
		entries, err := s.deps.PHPSlowlog(r.Context(), r.PathValue("domain"), limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, errInternal, "the PHP slow log could not be read; see the daemon log")
			return
		}
		if entries == nil {
			entries = []php.SlowEntry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	})))
}

// routeHandler checks that the route table exists and that history recording is
// on, as the metrics history routes do, and then runs fn.
func (s *server) routeHandler(fn func(RouteService, http.ResponseWriter, *http.Request)) http.Handler {
	return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.deps.Routes == nil || s.deps.Metrics == nil {
			writeError(w, http.StatusServiceUnavailable, errUnavailable, "the slow-request history is not available; see the daemon log")
			return
		}
		if !s.deps.Metrics.Enabled() {
			writeError(w, http.StatusConflict, errConflict,
				"metrics history is turned off (metrics.enabled); turn it on in Settings to record and view it")
			return
		}
		fn(s.deps.Routes, w, r)
	}))
}

// routeLimit reads ?limit=, bounded by max, and answers 400 itself when it is bad.
func routeLimit(w http.ResponseWriter, r *http.Request, def, max int) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, errBadRequest, "limit must be a positive number")
		return 0, false
	}
	return min(n, max), true
}

func routesList(svc RouteService, w http.ResponseWriter, r *http.Request) {
	rng, ok := metricsRange(w, r)
	if !ok {
		return
	}
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	switch sortBy {
	case "":
		sortBy = metrics.RouteSortTotal
	case metrics.RouteSortTotal, metrics.RouteSortP95, metrics.RouteSortSlow, metrics.RouteSortCount:
	default:
		writeError(w, http.StatusBadRequest, errBadRequest, "sort must be one of total, p95, slow, count")
		return
	}
	limit, ok := routeLimit(w, r, routeDefaultLimit, routeMaxLimit)
	if !ok {
		return
	}
	out, err := svc.Routes(r.Context(), r.PathValue("domain"), time.Unix(rng.From, 0), time.Unix(rng.To, 0), sortBy, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, errInternal, "the route table could not be read; see the daemon log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routes": out, "sort": sortBy})
}

func routesSeries(svc RouteService, w http.ResponseWriter, r *http.Request) {
	rng, ok := metricsRange(w, r)
	if !ok {
		return
	}
	route := strings.TrimSpace(r.URL.Query().Get("route"))
	if route == "" || len(route) > routeMaxNameBytes {
		writeError(w, http.StatusBadRequest, errBadRequest, "route is required and at most 200 bytes")
		return
	}
	pts, err := svc.RouteSeries(r.Context(), r.PathValue("domain"), route, time.Unix(rng.From, 0), time.Unix(rng.To, 0))
	if err != nil {
		writeError(w, http.StatusInternalServerError, errInternal, "the route series could not be read; see the daemon log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"route": route, "points": pts})
}

// slowRequestJSON is one slowest-request row on the wire. URTMS is null for a
// request that never reached an upstream.
type slowRequestJSON struct {
	Time   int64    `json:"time"`
	Method string   `json:"method"`
	Route  string   `json:"route"`
	Path   string   `json:"path"`
	Status int      `json:"status"`
	Bytes  int64    `json:"bytes"`
	RID    string   `json:"request_id"`
	IP     string   `json:"ip"`
	RTMS   float64  `json:"rt_ms"`
	URTMS  *float64 `json:"urt_ms"`
}

func slowRequestList(svc RouteService, w http.ResponseWriter, r *http.Request) {
	day := time.Now().UTC().Truncate(24 * time.Hour)
	if raw := strings.TrimSpace(r.URL.Query().Get("day")); raw != "" {
		d, err := time.ParseInLocation("2006-01-02", raw, time.UTC)
		if err != nil {
			writeError(w, http.StatusBadRequest, errBadRequest, "day must be a date such as 2026-12-12")
			return
		}
		day = d
	}
	limit, ok := routeLimit(w, r, slowDefaultLimit, slowDefaultLimit)
	if !ok {
		return
	}
	list, err := svc.SlowRequests(r.Context(), r.PathValue("domain"), day, day.Add(24*time.Hour), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, errInternal, "the slow requests could not be read; see the daemon log")
		return
	}
	out := make([]slowRequestJSON, 0, len(list))
	for _, it := range list {
		row := slowRequestJSON{
			Time: it.Time, Method: it.Method, Route: it.Route, Path: it.Path, Status: it.Status,
			Bytes: it.Bytes, RID: it.RID, IP: it.IP, RTMS: it.RTMS,
		}
		if it.HasURT {
			v := it.URTMS
			row.URTMS = &v
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"day": day.Format("2006-01-02"), "requests": out})
}

func poolWarningList(svc RouteService, w http.ResponseWriter, r *http.Request) {
	rng, ok := metricsRange(w, r)
	if !ok {
		return
	}
	pool := php.PoolName(r.PathValue("domain"))
	hours, err := svc.PoolWarnings(r.Context(), pool, time.Unix(rng.From, 0), time.Unix(rng.To, 0))
	if err != nil {
		writeError(w, http.StatusInternalServerError, errInternal, "the pool warnings could not be read; see the daemon log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pool": pool, "hours": hours})
}
