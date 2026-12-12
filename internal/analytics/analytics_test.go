package analytics

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

const (
	testDomain = "example.test"
	chromeUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	firefoxUA  = "Mozilla/5.0 (X11; Linux x86_64; rv:121.0) Gecko/20100101 Firefox/121.0"
	googleUA   = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

type fakeGeo map[string]string

func (g fakeGeo) Country(a netip.Addr) (string, bool) {
	c, ok := g[a.String()]
	return c, ok
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func openDB(t *testing.T) (*metrics.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metrics.db")
	db, err := metrics.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

func newAgg(t *testing.T, db *metrics.DB, c *clock, geo Geo) *Aggregator {
	t.Helper()
	var errs []error
	a := New(Options{
		DB: db, Geo: geo, Location: time.UTC, Now: c.now,
		TopValues: func() int { return 1000 },
		OnError:   func(err error) { errs = append(errs, err) },
	})
	t.Cleanup(func() {
		if len(errs) > 0 {
			t.Errorf("aggregator reported errors: %v", errs)
		}
	})
	return a
}

// req builds a request for the test site at time at.
func req(at time.Time, ip, agent, method, path string, status int, bytes int64, referer string) wafmon.Request {
	return wafmon.Request{
		Site: testDomain, Time: at, IP: ip, Agent: agent, Method: method,
		Path: path, Status: status, Bytes: bytes, Referer: referer,
	}
}

func day(c *clock) string { return c.t.Format(dayLayout) }

// fixture is plan §6 step 1 in miniature: 4 page views from 3 human visitors, a 404,
// two assets, two bot hits, and two referrers (one of them the site itself).
func fixture(at time.Time) []wafmon.Request {
	t := at
	return []wafmon.Request{
		req(t, "198.51.100.1", chromeUA, "GET", "/", 200, 1000, "https://search.example.org/?q=x"),
		req(t.Add(time.Second), "198.51.100.1", chromeUA, "GET", "/about?ref=1", 200, 1000, "https://example.test/"),
		req(t.Add(2*time.Second), "198.51.100.2", firefoxUA, "GET", "/", 200, 1000, ""),
		req(t.Add(3*time.Second), "198.51.100.3", chromeUA, "GET", "/blog/post", 200, 1000, "https://www.google.com/"),
		req(t.Add(4*time.Second), "198.51.100.3", chromeUA, "GET", "/missing", 404, 300, ""),
		req(t.Add(5*time.Second), "198.51.100.1", chromeUA, "GET", "/static/app.css", 200, 5000, ""),
		req(t.Add(6*time.Second), "198.51.100.2", firefoxUA, "GET", "/img/logo.png", 200, 4000, ""),
		req(t.Add(7*time.Second), "203.0.113.9", googleUA, "GET", "/", 200, 1000, ""),
		req(t.Add(8*time.Second), "203.0.113.9", googleUA, "GET", "/about", 200, 1000, ""),
	}
}

func TestCountsPageViewsVisitorsAndBots(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := newAgg(t, db, c, fakeGeo{"198.51.100.1": "DE", "198.51.100.2": "FR"})
	for _, r := range fixture(c.t) {
		a.Observe(r)
	}
	if err := a.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := a.Summary(ctx, testDomain, day(c), day(c), false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Current.Views != 4 {
		t.Errorf("views = %d, want 4", s.Current.Views)
	}
	if got := s.Current.Visitors; got < 2.9 || got > 3.1 {
		t.Errorf("visitors = %.2f, want about 3", got)
	}
	if s.Current.BotRequests != 2 {
		t.Errorf("bot requests = %d, want 2", s.Current.BotRequests)
	}
	if s.Current.Requests != 7 {
		t.Errorf("human requests = %d, want 7 (assets and the 404 count as requests)", s.Current.Requests)
	}
	withBots, err := a.Summary(ctx, testDomain, day(c), day(c), true)
	if err != nil {
		t.Fatal(err)
	}
	if withBots.Current.Views != 6 {
		t.Errorf("views with bots = %d, want 6", withBots.Current.Views)
	}
	if s.BotShare <= 0 || s.BotShare >= 1 {
		t.Errorf("bot share = %v", s.BotShare)
	}
}

func TestTopRowsCountryReferrerAndDevice(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := newAgg(t, db, c, fakeGeo{"198.51.100.1": "DE", "198.51.100.2": "FR"})
	for _, r := range fixture(c.t) {
		a.Observe(r)
	}
	_ = a.Flush(context.Background())
	ctx := context.Background()

	refs, err := a.Top(ctx, testDomain, dimReferrer, day(c), day(c), 10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int64{}
	for _, r := range refs {
		seen[r.Value] = r.Views
	}
	if seen["search.example.org"] != 1 || seen["Google"] != 1 || seen[directValue] != 1 {
		t.Errorf("referrers = %v", seen)
	}
	if _, own := seen["example.test"]; own {
		t.Error("a referrer on the site itself was counted")
	}

	countries, err := a.Top(ctx, testDomain, dimCountry, day(c), day(c), 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]TopRow{}
	for _, r := range countries {
		got[r.Value] = r
	}
	// DE: the two page views and the stylesheet of 198.51.100.1; FR: the two requests
	// of 198.51.100.2; ZZ: the page view and the 404 of 198.51.100.3 (no GeoIP answer).
	if got["DE"].Requests != 3 || got["FR"].Requests != 2 || got[unknownCountry].Requests != 2 {
		t.Errorf("countries = %+v", got)
	}
	if !got["DE"].HasVisitors {
		t.Error("country DE has no visitor estimate")
	}

	devices, err := a.Top(ctx, testDomain, dimDevice, day(c), day(c), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Value != "desktop" {
		t.Errorf("devices = %+v", devices)
	}
}

func TestTopKeepsTheTailInOther(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := New(Options{DB: db, Location: time.UTC, Now: c.now, TopValues: func() int { return 2 }})
	for i := range 6 {
		for j := 0; j <= i; j++ {
			a.Observe(req(c.t.Add(time.Duration(i*10+j)*time.Second), "198.51.100.5", chromeUA, "GET",
				fmt.Sprintf("/p%d", i), 200, 10, ""))
		}
	}
	_ = a.Flush(context.Background())
	rows, err := a.Top(context.Background(), testDomain, dimPage, day(c), day(c), 10)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	var other bool
	for _, r := range rows {
		total += r.Views
		other = other || r.Value == otherValue
	}
	// Every view is still counted, however many values were kept.
	if total != 1+2+3+4+5+6 {
		t.Fatalf("total views %d, want 21", total)
	}
	if !other {
		t.Fatalf("no (other) row with 2 kept values: %+v", rows)
	}
}

func TestRestartDoesNotDoubleCount(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	lines := fixture(c.t)
	a := newAgg(t, db, c, nil)
	for _, r := range lines {
		a.Observe(r)
	}
	_ = a.Flush(context.Background())

	// A new process after a restart reloads the flushed day, then the collector
	// replays the log from earlier, which includes lines already counted.
	b := newAgg(t, db, c, nil)
	for _, r := range lines {
		b.Observe(r)
	}
	b.Observe(req(c.t.Add(20*time.Second), "198.51.100.1", chromeUA, "GET", "/new", 200, 10, ""))
	_ = b.Flush(context.Background())

	s, err := b.Summary(context.Background(), testDomain, day(c), day(c), false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Current.Views != 5 {
		t.Fatalf("views after replay = %d, want 5 (4 from the fixture, 1 new)", s.Current.Views)
	}
}

func TestRolloverDeletesTheSalt(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 23, 59, 0, 0, time.UTC)}
	a := newAgg(t, db, c, nil)
	a.Observe(req(c.t, "198.51.100.1", chromeUA, "GET", "/", 200, 10, ""))

	var n int
	if err := db.SQL().QueryRow(`SELECT count(*) FROM an_salt WHERE day = '2026-12-10'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("salt rows for the open day = %d, %v", n, err)
	}
	c.t = time.Date(2026, 12, 11, 0, 1, 0, 0, time.UTC)
	a.Observe(req(c.t, "198.51.100.1", chromeUA, "GET", "/", 200, 10, ""))
	if err := db.SQL().QueryRow(`SELECT count(*) FROM an_salt WHERE day = '2026-12-10'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("salt of the closed day still stored: %d rows, %v", n, err)
	}
	// The closed day keeps its counts.
	var views int64
	if err := db.SQL().QueryRow(`SELECT views FROM an_day WHERE day = '2026-12-10' AND dim = 'total' AND value = ''`).Scan(&views); err != nil || views != 1 {
		t.Fatalf("closed day views = %d, %v", views, err)
	}
}

func TestNoIPAddressIsStored(t *testing.T) {
	db, path := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := newAgg(t, db, c, nil)
	for _, r := range fixture(c.t) {
		a.Observe(r)
	}
	_ = a.Flush(context.Background())
	_, _ = db.SQL().Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	for _, f := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "203.0.113.9"} {
			if bytes.Contains(b, []byte(ip)) {
				t.Errorf("%s contains the address %s", filepath.Base(f), ip)
			}
		}
		if bytes.Contains(b, []byte("Googlebot/2.1")) || bytes.Contains(b, []byte(chromeUA)) {
			t.Errorf("%s contains a full user agent", filepath.Base(f))
		}
	}
}

func TestCSVMatchesTheSummary(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := newAgg(t, db, c, nil)
	for _, r := range fixture(c.t) {
		a.Observe(r)
	}
	_ = a.Flush(context.Background())
	var buf bytes.Buffer
	if err := a.ExportCSV(context.Background(), testDomain, day(c), day(c), &buf); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("csv has %d lines: %q", len(lines), buf.String())
	}
	if !strings.HasPrefix(lines[0], "day,visitors_estimate,page_views,requests,bytes,bot_requests") {
		t.Fatalf("header %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "2026-12-10,") || !strings.Contains(lines[1], ",4,7,") || !strings.HasSuffix(lines[1], ",2") {
		t.Fatalf("row %q does not match the summary (4 views, 7 requests, 2 bot requests)", lines[1])
	}
}

func TestConfigRoundTripAndValidation(t *testing.T) {
	db, _ := openDB(t)
	c := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	a := newAgg(t, db, c, nil)
	if got := a.Config(testDomain); got.PageRule != RulePages || got.Bots {
		t.Fatalf("default config = %+v", got)
	}
	if err := a.SetConfig(context.Background(), testDomain, Config{PageRule: "bogus"}); err == nil {
		t.Fatal("unknown rule accepted")
	}
	if err := a.SetConfig(context.Background(), testDomain, Config{PageRule: RuleAll, Bots: true}); err != nil {
		t.Fatal(err)
	}
	b := newAgg(t, db, c, nil)
	if got := b.Config(testDomain); got.PageRule != RuleAll || !got.Bots {
		t.Fatalf("stored config = %+v", got)
	}
}

func TestQueryRangesAreChecked(t *testing.T) {
	db, _ := openDB(t)
	a := New(Options{DB: db, Location: time.UTC})
	ctx := context.Background()
	if _, err := a.Summary(ctx, testDomain, "2026-12-10", "2026-12-01", false); err == nil {
		t.Fatal("reversed range accepted")
	}
	if _, err := a.Summary(ctx, testDomain, "2026-1-1", "2026-12-01", false); err == nil {
		t.Fatal("malformed day accepted")
	}
	if _, err := a.Top(ctx, testDomain, "password", "2026-12-01", "2026-12-02", 5); err == nil {
		t.Fatal("unknown dimension accepted")
	}
	if _, err := a.Summary(ctx, "../etc", "2026-12-01", "2026-12-02", false); err == nil {
		t.Fatal("invalid domain accepted")
	}
}

// writeLog writes lines into a rotated log; gz compresses it.
func writeLog(t *testing.T, dir, name string, lines []string, gz bool) {
	t.Helper()
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	data := b.Bytes()
	if gz {
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		_, _ = w.Write(data)
		_ = w.Close()
		data = z.Bytes()
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// combinedLine is one access-log line in the pbpanel format.
func combinedLine(ip string, at time.Time, agent, path string) string {
	return fmt.Sprintf(`%s - - [%s] "GET %s HTTP/1.1" 200 1000 "https://search.example.org/" "%s" rt=0.010 rid=x`,
		ip, at.Format("02/Jan/2006:15:04:05 -0700"), path, agent)
}

func TestBackfillFillsHistoricDaysOnceAndNeverTheLiveDay(t *testing.T) {
	db, _ := openDB(t)
	dir := t.TempDir()
	today := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	c := &clock{t: today}
	a := newAgg(t, db, c, nil)

	// .log.2.gz holds two days (the oldest); .log.1 holds a later one and a line from
	// today, which the backfill must leave to the live collector.
	d1 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	var old []string
	for i := range 4 {
		old = append(old, combinedLine(fmt.Sprintf("192.0.2.%d", i+1), d1.Add(time.Duration(i)*time.Minute), chromeUA, "/a"))
	}
	old = append(old, combinedLine("192.0.2.9", d2, firefoxUA, "/b"))
	writeLog(t, dir, "example.test.access.log.2.gz", old, true)
	newer := []string{
		combinedLine("192.0.2.20", d2.Add(time.Hour), chromeUA, "/c"),
		combinedLine("192.0.2.21", today, chromeUA, "/today"),
	}
	writeLog(t, dir, "example.test.access.log.1", newer, false)

	ctx := context.Background()
	res, err := a.Backfill(ctx, testDomain, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Days != 2 || res.Files != 2 {
		t.Fatalf("backfill result %+v, want 2 days from 2 files", res)
	}
	s, err := a.Summary(ctx, testDomain, "2026-12-09", "2026-12-10", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Current.Views != 4+2 {
		t.Fatalf("backfilled views = %d, want 6", s.Current.Views)
	}
	var n int
	_ = db.SQL().QueryRow(`SELECT count(*) FROM an_day WHERE day = '2026-12-12'`).Scan(&n)
	if n != 0 {
		t.Fatalf("backfill wrote the live day (%d rows)", n)
	}

	// A second run adds nothing: the days exist.
	again, err := a.Backfill(ctx, testDomain, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Days != 0 {
		t.Fatalf("second backfill wrote %d days", again.Days)
	}
	s2, _ := a.Summary(ctx, testDomain, "2026-12-09", "2026-12-10", false)
	if s2.Current.Views != s.Current.Views {
		t.Fatalf("second backfill changed the views: %d -> %d", s.Current.Views, s2.Current.Views)
	}
}

func TestRotatedLogsOrderOldestFirstAndPreferPlain(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"x.access.log.1", "x.access.log.3.gz", "x.access.log.2", "x.access.log.2.gz", "x.access.log", "other.access.log.9"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := rotatedLogs(dir, "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 3 || logs[0].n != 3 || logs[1].n != 2 || logs[2].n != 1 {
		t.Fatalf("order = %+v", logs)
	}
	if logs[1].gz {
		t.Fatal("the plain copy of log 2 did not win over the gzipped one")
	}
}
