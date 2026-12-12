package metrics

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/wafmon"
)

var routeBase = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// logRequest parses one pbpanel-format access line, the way the collector does,
// and names its site.
func logRequest(t *testing.T, site string, at time.Time, target string, rtSec float64, rid string) wafmon.Request {
	t.Helper()
	line := fmt.Sprintf(`203.0.113.9 - - [%s] "GET %s HTTP/1.1" 200 512 "-" "agent" rt=%.3f urt="%.3f" rid=%s`,
		at.UTC().Format("02/Jan/2006:15:04:05 -0700"), target, rtSec, rtSec*0.9, rid)
	r, ok := wafmon.ParseAccess(line)
	if !ok {
		t.Fatalf("parse failed: %s", line)
	}
	r.Site = site
	return r
}

func openRouteDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "metrics.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// feed runs a busy hour: 20 slow requests with distinct ids, 200 fast ones.
func feed(t *testing.T, s *RouteStore, site string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		s.Observe(logRequest(t, site, routeBase.Add(time.Duration(i)*time.Second),
			fmt.Sprintf("/slow.php?id=%d", i), 1.5, fmt.Sprintf("slow%02d", i)))
	}
	for i := 0; i < 200; i++ {
		s.Observe(logRequest(t, site, routeBase.Add(time.Duration(i)*time.Second/4),
			"/fast.php", 0.005, fmt.Sprintf("fast%03d", i)))
	}
}

func routeOf(t *testing.T, rs []RouteSummary, name string) RouteSummary {
	t.Helper()
	for _, r := range rs {
		if r.Route == name {
			return r
		}
	}
	t.Fatalf("route %s missing from %+v", name, rs)
	return RouteSummary{}
}

func TestFlushWritesClosedHourAndQueries(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{})
	feed(t, s, "example.test")
	if err := s.Flush(ctx, routeBase.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Routes(ctx, "example.test", routeBase, routeBase.Add(time.Hour), RouteSortTotal, 10)
	if err != nil {
		t.Fatal(err)
	}
	slow := routeOf(t, rs, "/slow.php")
	if slow.Count != 20 || slow.Slow != 20 {
		t.Fatalf("slow route = %+v", slow)
	}
	if slow.P95MS < 1000 || slow.P95MS > 2000 {
		t.Fatalf("p95 = %v ms, want about 1500", slow.P95MS)
	}
	if slow.UpstreamShare < 0.85 || slow.UpstreamShare > 0.95 {
		t.Fatalf("upstream share = %v, want about 0.9", slow.UpstreamShare)
	}
	fast := routeOf(t, rs, "/fast.php")
	if fast.Count != 200 || fast.Slow != 0 {
		t.Fatalf("fast route = %+v", fast)
	}
	if rs[0].Route != "/slow.php" {
		t.Fatalf("total-time sort should put /slow.php first, got %s", rs[0].Route)
	}
	list, err := db.SlowRequests(ctx, "example.test", routeBase, routeBase.Add(24*time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 20 || list[0].RTMS < 1499 {
		t.Fatalf("slow list head = %+v", list[:1])
	}
	for _, it := range list[:20] {
		if strings.Contains(it.Path, "?") || it.Route != "/slow.php" {
			t.Fatalf("slow entry kept its query or wrong route: %+v", it)
		}
	}
}

func TestOpenHourIsReplacedOnEveryFlush(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{})
	feed(t, s, "example.test")
	now := routeBase.Add(10 * time.Minute) // the hour is still open
	for i := 0; i < 3; i++ {
		if err := s.Flush(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Routes(ctx, "example.test", routeBase, routeBase.Add(time.Hour), RouteSortCount, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := routeOf(t, rs, "/slow.php").Count; got != 20 {
		t.Fatalf("open hour counted %d after three flushes, want 20", got)
	}
}

func TestRestartDoesNotDoubleCount(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{})
	feed(t, s, "example.test")
	if err := s.Flush(ctx, routeBase.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// The daemon restarts: a new store on the same file. The collector's backfill
	// replays the same lines, and the watermark must keep them out of the history.
	s2 := NewRouteStore(db, RouteOptions{})
	feed(t, s2, "example.test")
	if err := s2.Flush(ctx, routeBase.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Routes(ctx, "example.test", routeBase, routeBase.Add(time.Hour), RouteSortCount, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := routeOf(t, rs, "/slow.php").Count; got != 20 {
		t.Fatalf("after restart and replay the route counted %d, want 20", got)
	}
	list, err := db.SlowRequests(ctx, "example.test", routeBase, routeBase.Add(24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, it := range list {
		k := fmt.Sprintf("%d|%s|%s", it.Time, it.RID, it.Path)
		if seen[k] {
			t.Fatalf("slow list stores a request twice: %s", k)
		}
		seen[k] = true
	}
}

func TestSweepRemovesOldRows(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{Retention: RouteRetention{Routes: 24 * time.Hour, Slow: 24 * time.Hour}})
	feed(t, s, "example.test")
	if err := s.Flush(ctx, routeBase.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(ctx, routeBase.Add(10*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Routes(ctx, "example.test", routeBase, routeBase.Add(time.Hour), RouteSortCount, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 0 {
		t.Fatalf("rows older than retention survived: %+v", rs)
	}
	list, err := db.SlowRequests(ctx, "example.test", routeBase, routeBase.Add(24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("slow requests older than retention survived: %d", len(list))
	}
}

func TestRouteSeriesHourByHour(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{})
	feed(t, s, "example.test")
	if err := s.Flush(ctx, routeBase.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pts, err := db.RouteSeries(ctx, "example.test", "/slow.php", routeBase, routeBase.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 || pts[0].Count != 20 || pts[0].Ts != routeBase.Unix() {
		t.Fatalf("series = %+v", pts)
	}
}

func TestPoolWarningsAddUpAcrossFlushes(t *testing.T) {
	ctx := context.Background()
	db := openRouteDB(t)
	s := NewRouteStore(db, RouteOptions{})
	for i := 0; i < 3; i++ {
		s.PoolWarning("a_test", routeBase.Add(time.Duration(i)*time.Minute), true, false)
	}
	s.PoolWarning("a_test", routeBase, false, true)
	s.PoolWarning("a_test", routeBase, false, true)
	if err := s.Flush(ctx, routeBase.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.PoolWarning("a_test", routeBase.Add(20*time.Minute), true, false)
	if err := s.Flush(ctx, routeBase.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := db.PoolWarnings(ctx, "a_test", routeBase, routeBase.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MaxChildren != 4 || got[0].Busy != 2 {
		t.Fatalf("pool hour = %+v, want one row with 4 max-children and 2 busy", got)
	}
}
