// Package analytics builds the long-term traffic view of each site from its
// access log: visitors (estimated with HyperLogLog over daily-salted hashes),
// page views, referrers, countries, browsers, operating systems, devices, status
// codes, bandwidth and bots. It subscribes to the wafmon collector (roadmap X2),
// keeps the open day in memory, and writes aggregates to metrics.db. No IP address
// or user agent string is stored (roadmap X3). See
// docs/design/traffic-analytics-plan.md.
package analytics

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/analytics/hll"
	"github.com/portbyte-id/server-panel/internal/metrics"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

const (
	dayLayout = "2006-01-02"
	// hourRetention is how long the hourly rows are kept (plan D9: two days).
	hourRetention = 48 * time.Hour
	// defaultRetentionDays is analytics.retention when the setting is unset.
	defaultRetentionDays = 400
	// defaultTopValues is analytics.top_values when the setting is unset.
	defaultTopValues = 1000
	// flushEvery is how often the open day is written to metrics.db (plan D11).
	flushEvery = 5 * time.Minute
	saltBytes  = 16
)

// Options configures an Aggregator.
type Options struct {
	DB  *metrics.DB
	Geo Geo
	// Location cuts the days (plan D10). Nil means the process's time zone.
	Location *time.Location
	// Now defaults to time.Now.
	Now func() time.Time
	// Enabled reports analytics.enabled; nil means always on.
	Enabled func() bool
	// Retention reports analytics.retention in days; nil means the default.
	Retention func() int
	// TopValues reports analytics.top_values; nil means the default.
	TopValues func() int
	// OnError is told about a failed write or read; nil ignores them.
	OnError func(error)
	Logger  *slog.Logger
}

// Config is the per-site analytics setting (the page-view rule and the bots switch).
type Config struct {
	PageRule string `json:"rule"`
	Bots     bool   `json:"bots"`
}

// Aggregator is the live half of the analytics: it counts the requests the
// collector hands it and writes them out. Observe is called from the collector's
// goroutine; the flush and the day rollover run from Run.
type Aggregator struct {
	o   Options
	loc *time.Location

	mu   sync.Mutex
	day  string
	accs map[string]*dayAcc // domain -> the open day
	cfgs map[string]Config
}

// New returns an Aggregator. Nothing is read until the first request or Run.
func New(o Options) *Aggregator {
	if o.Now == nil {
		o.Now = time.Now
	}
	loc := o.Location
	if loc == nil {
		loc = time.Local
	}
	a := &Aggregator{o: o, loc: loc, accs: map[string]*dayAcc{}, cfgs: map[string]Config{}}
	a.day = o.Now().In(loc).Format(dayLayout)
	return a
}

func (a *Aggregator) enabled() bool { return a.o.Enabled == nil || a.o.Enabled() }

func (a *Aggregator) retentionDays() int {
	if a.o.Retention != nil {
		if n := a.o.Retention(); n > 0 {
			return n
		}
	}
	return defaultRetentionDays
}

func (a *Aggregator) top() int {
	if a.o.TopValues != nil {
		if n := a.o.TopValues(); n > 0 {
			return n
		}
	}
	return defaultTopValues
}

func (a *Aggregator) fail(err error) {
	if err != nil && a.o.OnError != nil {
		a.o.OnError(err)
	}
}

// Observe counts one request. It is the wafmon subscriber (roadmap X2), so it runs
// on the collector's fan-out goroutine and must not block for long: the database
// is touched only when a site is first seen on a day.
func (a *Aggregator) Observe(r wafmon.Request) {
	if !a.enabled() || !wafmon.ValidDomain(r.Site) || r.Time.IsZero() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	day := r.Time.In(a.loc).Format(dayLayout)
	if day < a.day {
		return // an old line: its day is closed (backfill covers it)
	}
	if day > a.day {
		a.rollLocked(context.Background(), day)
	}
	acc, err := a.accLocked(context.Background(), r.Site)
	if err != nil {
		a.fail(err)
		return
	}
	acc.add(a.rulesLocked(r.Site), r)
}

// Run flushes the open day every flushEvery, closes the day at midnight in the
// panel's zone, and deletes what the retention no longer keeps. It writes the open
// day once more when ctx ends.
func (a *Aggregator) Run(ctx context.Context) {
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()
	sweep := time.NewTicker(time.Hour)
	defer sweep.Stop()
	roll := time.NewTicker(time.Minute)
	defer roll.Stop()
	for {
		select {
		case <-ctx.Done():
			a.fail(a.Flush(context.Background()))
			return
		case <-roll.C:
			a.tick()
		case <-flush.C:
			a.fail(a.Flush(ctx))
		case <-sweep.C:
			a.fail(a.Retain(ctx))
		}
	}
}

// tick closes the day when the clock has moved past it, even when no request came.
func (a *Aggregator) tick() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if today := a.o.Now().In(a.loc).Format(dayLayout); today > a.day {
		a.rollLocked(context.Background(), today)
	}
}

// Flush writes the open day of every site to metrics.db: each row and hourly total,
// and the watermark, in one transaction per site.
func (a *Aggregator) Flush(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.flushLocked(ctx)
}

func (a *Aggregator) flushLocked(ctx context.Context) error {
	var firstErr error
	for domain, acc := range a.accs {
		if err := a.writeAcc(ctx, acc); err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("analytics: flush %s: %w", domain, err))
		}
	}
	return firstErr
}

// writeAcc upserts the accumulation. A row written for the open day is replaced
// with the current value, which is the whole day so far.
func (a *Aggregator) writeAcc(ctx context.Context, acc *dayAcc) error {
	return a.o.DB.Tx(ctx, func(tx *sql.Tx) error {
		for k, c := range acc.cells {
			var blob any
			if c.hll != nil {
				blob = c.hll.Marshal()
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO an_day
				(day, site, dim, value, views, requests, bytes, hll) VALUES (?,?,?,?,?,?,?,?)`,
				acc.day, acc.site, k.dim, k.value, c.views, c.requests, c.bytes, blob); err != nil {
				return err
			}
		}
		for h, c := range acc.hours {
			var blob any
			if c.hll != nil {
				blob = c.hll.Marshal()
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO an_hour
				(hour, site, views, requests, bytes, hll) VALUES (?,?,?,?,?,?)`,
				h, acc.site, c.views, c.requests, c.bytes, blob); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO an_watermark (site, line_time) VALUES (?, ?)`,
			acc.site, float64(acc.wm))
		return err
	})
}

// rollLocked closes the open day: it is written, its salts are deleted (so its
// visitor ids can never be recomputed), and the next day starts empty.
func (a *Aggregator) rollLocked(ctx context.Context, next string) {
	if err := a.flushLocked(ctx); err != nil {
		a.fail(err)
	}
	if _, err := a.o.DB.SQL().ExecContext(ctx, `DELETE FROM an_salt WHERE day <= ?`, a.day); err != nil {
		a.fail(fmt.Errorf("analytics: delete the salts of %s: %w", a.day, err))
	}
	a.accs = map[string]*dayAcc{}
	a.day = next
}

// accLocked returns the open day of a site, loading what was already written for
// it today (after a restart) or starting it with a fresh salt.
func (a *Aggregator) accLocked(ctx context.Context, domain string) (*dayAcc, error) {
	if acc, ok := a.accs[domain]; ok {
		return acc, nil
	}
	id, err := a.o.DB.KeyID(ctx, metrics.KindSite, domain)
	if err != nil {
		return nil, fmt.Errorf("analytics: site key: %w", err)
	}
	acc, err := a.loadDay(ctx, id)
	if err != nil {
		return nil, err
	}
	a.accs[domain] = acc
	return acc, nil
}

// loadDay reads what an earlier run wrote for today: the salt, the rows, the hourly
// totals and the watermark. A site with nothing yet starts empty with a new salt.
func (a *Aggregator) loadDay(ctx context.Context, id int64) (*dayAcc, error) {
	db := a.o.DB.SQL()
	var salt []byte
	err := db.QueryRowContext(ctx, `SELECT salt FROM an_salt WHERE site = ? AND day = ?`, id, a.day).Scan(&salt)
	if errors.Is(err, sql.ErrNoRows) {
		salt = make([]byte, saltBytes)
		if _, err := rand.Read(salt); err != nil {
			return nil, fmt.Errorf("analytics: salt: %w", err)
		}
		if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO an_salt (site, day, salt) VALUES (?, ?, ?)`,
			id, a.day, salt); err != nil {
			return nil, fmt.Errorf("analytics: save salt: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("analytics: read salt: %w", err)
	}
	acc := newDayAcc(id, a.day, salt)

	rows, err := db.QueryContext(ctx, `SELECT dim, value, views, requests, bytes, hll FROM an_day
		WHERE site = ? AND day = ?`, id, a.day)
	if err != nil {
		return nil, fmt.Errorf("analytics: read the day: %w", err)
	}
	for rows.Next() {
		var k rowKey
		var c cell
		var blob []byte
		if err := rows.Scan(&k.dim, &k.value, &c.views, &c.requests, &c.bytes, &blob); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("analytics: read the day: %w", err)
		}
		if blob != nil {
			if s, err := hll.Unmarshal(blob); err == nil {
				c.hll = s
			}
		}
		acc.cells[k] = &c
		if k.value != otherValue {
			acc.counts[k.dim]++
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("analytics: read the day: %w", err)
	}
	_ = rows.Close()

	dayStart := mustParseDay(a.day, a.loc).Unix()
	hrs, err := db.QueryContext(ctx, `SELECT hour, views, requests, bytes, hll FROM an_hour
		WHERE site = ? AND hour >= ?`, id, dayStart)
	if err != nil {
		return nil, fmt.Errorf("analytics: read the hours: %w", err)
	}
	for hrs.Next() {
		var h int64
		var c cell
		var blob []byte
		if err := hrs.Scan(&h, &c.views, &c.requests, &c.bytes, &blob); err != nil {
			_ = hrs.Close()
			return nil, fmt.Errorf("analytics: read the hours: %w", err)
		}
		if blob != nil {
			if s, err := hll.Unmarshal(blob); err == nil {
				c.hll = s
			}
		}
		acc.hours[h] = &c
	}
	if err := hrs.Err(); err != nil {
		_ = hrs.Close()
		return nil, fmt.Errorf("analytics: read the hours: %w", err)
	}
	_ = hrs.Close()

	var wm sql.NullFloat64
	if err := db.QueryRowContext(ctx, `SELECT line_time FROM an_watermark WHERE site = ?`, id).Scan(&wm); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("analytics: read the watermark: %w", err)
	}
	if wm.Valid {
		acc.wm = int64(wm.Float64)
	}
	return acc, nil
}

// mustParseDay is the unix start of a YYYY-MM-DD day in loc. The string is always
// one this package wrote, so a parse error is a bug and falls back to 0.
func mustParseDay(day string, loc *time.Location) time.Time {
	t, err := time.ParseInLocation(dayLayout, day, loc)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Retain deletes the daily rows older than analytics.retention, the hourly rows
// older than two days, and the salts of days that are no longer open.
func (a *Aggregator) Retain(ctx context.Context) error {
	now := a.o.Now().In(a.loc)
	cutoff := now.AddDate(0, 0, -a.retentionDays()).Format(dayLayout)
	db := a.o.DB.SQL()
	var firstErr error
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM an_day WHERE day < ?`, []any{cutoff}},
		{`DELETE FROM an_hour WHERE hour < ?`, []any{now.Add(-hourRetention).Unix()}},
		{`DELETE FROM an_salt WHERE day < ?`, []any{a.day}},
	}
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s.q, s.args...); err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("analytics: retention: %w", err))
		}
	}
	return firstErr
}

// rulesLocked returns the counting rules of a site. Caller holds a.mu.
func (a *Aggregator) rulesLocked(domain string) Rules {
	return Rules{Domain: domain, PageRule: a.configLocked(domain).PageRule, Top: a.top(), Geo: a.o.Geo}
}

// configLocked returns a site's setting, read from metrics.db on first use.
func (a *Aggregator) configLocked(domain string) Config {
	if c, ok := a.cfgs[domain]; ok {
		return c
	}
	c := Config{PageRule: RulePages}
	var v string
	if err := a.o.DB.SQL().QueryRow(`SELECT v FROM meta WHERE k = ?`, "an_cfg:"+domain).Scan(&v); err == nil {
		var stored Config
		if json.Unmarshal([]byte(v), &stored) == nil && (stored.PageRule == RulePages || stored.PageRule == RuleAll) {
			c = stored
		}
	}
	a.cfgs[domain] = c
	return c
}

// Config returns a site's analytics setting.
func (a *Aggregator) Config(domain string) Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.configLocked(domain)
}

// SetConfig stores a site's analytics setting. It applies from the next request.
func (a *Aggregator) SetConfig(ctx context.Context, domain string, c Config) error {
	if c.PageRule != RulePages && c.PageRule != RuleAll {
		return fmt.Errorf("analytics: unknown page-view rule %q", c.PageRule)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.o.DB.SQL().ExecContext(ctx, `INSERT INTO meta (k, v) VALUES (?, ?)
		ON CONFLICT(k) DO UPDATE SET v = excluded.v`, "an_cfg:"+domain, string(b)); err != nil {
		return fmt.Errorf("analytics: save the setting: %w", err)
	}
	a.cfgs[domain] = c
	return nil
}
