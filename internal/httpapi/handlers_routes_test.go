package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/php"
	"github.com/portbyte-id/server-panel/internal/routestat"
)

// Behaviour: the slow-request routes in handlers_routes.go. The fake records the
// site, range and sort it was asked for, so the tests check the handler's
// translation of the query, not the store (metrics/routes_test.go covers that).
type fakeRoutes struct {
	site, sortBy, route, pool string
	from, to                  time.Time
	limit                     int
}

func (f *fakeRoutes) Routes(_ context.Context, site string, from, to time.Time, sortBy string, limit int) ([]metrics.RouteSummary, error) {
	f.site, f.from, f.to, f.sortBy, f.limit = site, from, to, sortBy, limit
	return []metrics.RouteSummary{{Route: "/slow.php", Count: 20, Slow: 20, P95MS: 1500}}, nil
}

func (f *fakeRoutes) RouteSeries(_ context.Context, site, route string, from, to time.Time) ([]metrics.SeriesPoint, error) {
	f.site, f.route, f.from, f.to = site, route, from, to
	return []metrics.SeriesPoint{{Ts: from.Unix(), Count: 20}}, nil
}

func (f *fakeRoutes) SlowRequests(_ context.Context, site string, from, to time.Time, limit int) ([]routestat.SlowRequest, error) {
	f.site, f.from, f.to, f.limit = site, from, to, limit
	return []routestat.SlowRequest{
		{Time: from.Unix() + 5, Method: "GET", Route: "/slow.php", Path: "/slow.php", Status: 200, RTMS: 1500, URTMS: 1400, HasURT: true, RID: "abc"},
		{Time: from.Unix() + 6, Method: "GET", Route: "/x", Path: "/x", Status: 200, RTMS: 1200, RID: "def"},
	}, nil
}

func (f *fakeRoutes) PoolWarnings(_ context.Context, pool string, from, to time.Time) ([]metrics.PoolHour, error) {
	f.pool, f.from, f.to = pool, from, to
	return []metrics.PoolHour{{Ts: from.Unix(), Pool: pool, MaxChildren: 2}}, nil
}

var routePaths = []string{
	"/api/metrics/sites/example.com/routes",
	"/api/metrics/sites/example.com/routes/series?route=/x",
	"/api/metrics/sites/example.com/slow-requests",
	"/api/metrics/sites/example.com/pool-warnings",
	"/api/sites/example.com/php/slowlog",
}

func TestRouteRoutesRequireSession(t *testing.T) {
	h := newHarness(t)
	for _, p := range routePaths {
		if rec := h.do(http.MethodGet, p, "", "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a session = %d, want 401", p, rec.Code)
		}
	}
}

func TestRouteRoutesAnswer503WithoutService(t *testing.T) {
	h := newHarness(t)
	s := h.login()
	for _, p := range routePaths {
		if rec := h.do(http.MethodGet, p, s.cookie, "", nil); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s = %d, want 503", p, rec.Code)
		}
	}
}

func TestRouteHistoryRefusesWhileMetricsOff(t *testing.T) {
	f := &fakeMetrics{enabled: false}
	fr := &fakeRoutes{}
	h, s := m7Harness(t, func(d *Deps) { d.Metrics = f; d.Routes = fr })
	for _, p := range routePaths[:4] {
		if rec := h.do(http.MethodGet, p, s.cookie, "", nil); rec.Code != http.StatusConflict {
			t.Errorf("GET %s while metrics is off = %d, want 409", p, rec.Code)
		}
	}
}

func TestRoutesListPassesQueryAndRejectsBadSort(t *testing.T) {
	f := &fakeMetrics{enabled: true}
	fr := &fakeRoutes{}
	h, s := m7Harness(t, func(d *Deps) { d.Metrics = f; d.Routes = fr })

	rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/routes?range=24h&sort=p95&limit=7", s.cookie, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("routes = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Routes []metrics.RouteSummary `json:"routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Routes) != 1 || body.Routes[0].Route != "/slow.php" {
		t.Fatalf("body = %s (%v)", rec.Body.String(), err)
	}
	if fr.site != "example.com" || fr.sortBy != metrics.RouteSortP95 || fr.limit != 7 {
		t.Fatalf("service got site=%q sort=%q limit=%d", fr.site, fr.sortBy, fr.limit)
	}
	if got := fr.to.Sub(fr.from); got != 24*time.Hour {
		t.Fatalf("range span = %v, want 24h", got)
	}

	if rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/routes?sort=bogus", s.cookie, "", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad sort = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/routes?limit=0", s.cookie, "", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("limit 0 = %d, want 400", rec.Code)
	}
}

func TestSlowRequestsMapFieldsAndNullUpstream(t *testing.T) {
	f := &fakeMetrics{enabled: true}
	fr := &fakeRoutes{}
	h, s := m7Harness(t, func(d *Deps) { d.Metrics = f; d.Routes = fr })

	rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/slow-requests?day=2026-12-12", s.cookie, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("slow-requests = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Day      string            `json:"day"`
		Requests []slowRequestJSON `json:"requests"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Day != "2026-12-12" || len(body.Requests) != 2 {
		t.Fatalf("body = %+v", body)
	}
	if body.Requests[0].URTMS == nil || *body.Requests[0].URTMS != 1400 {
		t.Errorf("first request upstream = %v, want 1400", body.Requests[0].URTMS)
	}
	if body.Requests[1].URTMS != nil {
		t.Errorf("request with no upstream must send null, got %v", *body.Requests[1].URTMS)
	}
	if rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/slow-requests?day=12-12-2026", s.cookie, "", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("bad day = %d, want 400", rec.Code)
	}
}

func TestPoolWarningsUseThePoolName(t *testing.T) {
	f := &fakeMetrics{enabled: true}
	fr := &fakeRoutes{}
	h, s := m7Harness(t, func(d *Deps) { d.Metrics = f; d.Routes = fr })
	if rec := h.do(http.MethodGet, "/api/metrics/sites/example.com/pool-warnings", s.cookie, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("pool-warnings = %d", rec.Code)
	}
	if fr.pool != php.PoolName("example.com") {
		t.Fatalf("pool = %q, want %q", fr.pool, php.PoolName("example.com"))
	}
}

func TestPHPSlowlogReadsThroughReader(t *testing.T) {
	var gotDomain string
	reader := SlowlogReader(func(_ context.Context, domain string, limit int) ([]php.SlowEntry, error) {
		gotDomain = domain
		return []php.SlowEntry{{Pool: "example_com", PID: 7, Script: "/www/slow.php"}}, nil
	})
	h, s := m7Harness(t, func(d *Deps) { d.PHPSlowlog = reader })
	rec := h.do(http.MethodGet, "/api/sites/example.com/php/slowlog?limit=5", s.cookie, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("slowlog = %d: %s", rec.Code, rec.Body.String())
	}
	if gotDomain != "example.com" {
		t.Fatalf("reader got domain %q", gotDomain)
	}
}
