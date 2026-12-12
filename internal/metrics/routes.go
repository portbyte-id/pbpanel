package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/portbyte-id/server-panel/internal/routestat"
	"github.com/portbyte-id/server-panel/internal/wafmon"
)

// Route history timing. The open hour is upserted every routeFlushEvery so a
// crash loses at most that much detail; closed hours are written once.
const (
	routeFlushEvery = 5 * time.Minute
	routeSweepEvery = time.Hour
	routeChunk      = 5000
)

// RouteRetention is how long route rows and slow requests are kept. Zero keeps
// them forever.
type RouteRetention struct {
	Routes time.Duration // route_1h
	Slow   time.Duration // slow_req
}

// DefaultRouteRetention is 30 days of routes and 7 days of slow requests
// (metrics.routes_retention, plan D3 and D5).
func DefaultRouteRetention() RouteRetention {
	return RouteRetention{Routes: 30 * 24 * time.Hour, Slow: 7 * 24 * time.Hour}
}

// RouteOptions configure a RouteStore. The zero value is usable.
type RouteOptions struct {
	Routes    int  // routes per site per hour; 0 means the routestat default
	SlowKeep  int  // slowest requests per site per day; 0 means the routestat default
	KeepQuery bool // store query strings
	FullIP    bool // store full client addresses
	// Threshold and Patterns are per site; nil means the defaults.
	Threshold func(site string) float64
	Patterns  func(site string) []routestat.Pattern
	Retention RouteRetention
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// OnError hears about a failed flush or sweep. Nil drops it.
	OnError func(error)
}

// RouteStore keeps per-route hourly totals and the slowest requests per day in
// metrics.db. Attach subscribes it to the access-log collector; Flush writes
// what it holds; Run flushes periodically and Close flushes once at shutdown.
type RouteStore struct {
	db      *DB
	agg     *routestat.Aggregator
	o       RouteOptions
	flushMu sync.Mutex
	sweepAt time.Time

	poolMu sync.Mutex
	pools  map[poolKey]*poolDelta // warnings not yet written

	retMu sync.Mutex // guards o.Retention, which SetRetention changes
}

type poolKey struct {
	hour int64
	pool string
}

type poolDelta struct {
	maxChildren, busy int64
}

// PoolWarning counts one saturation warning from PHP-FPM's error log for a pool
// (plan D8). It is written with the next flush, added to what is stored.
func (s *RouteStore) PoolWarning(pool string, at time.Time, maxChildren, busy bool) {
	if pool == "" || at.IsZero() || (!maxChildren && !busy) {
		return
	}
	k := poolKey{at.Unix() / hourSecs * hourSecs, pool}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	if s.pools == nil {
		s.pools = map[poolKey]*poolDelta{}
	}
	d := s.pools[k]
	if d == nil {
		d = &poolDelta{}
		s.pools[k] = d
	}
	if maxChildren {
		d.maxChildren++
	}
	if busy {
		d.busy++
	}
}

// hourSecs is one hour in seconds; route and pool rows are hourly.
const hourSecs = 3600

// flushPools adds the pending pool warnings to pool_1h. The counts are taken out
// of memory first and put back if the write fails, so nothing is lost or counted
// twice.
func (s *RouteStore) flushPools(ctx context.Context) error {
	s.poolMu.Lock()
	taken := s.pools
	s.pools = nil
	s.poolMu.Unlock()
	if len(taken) == 0 {
		return nil
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		for k, d := range taken {
			if _, err := tx.ExecContext(ctx, `INSERT INTO pool_1h (ts, pool, max_children_hits, busy_warnings) VALUES (?,?,?,?)
				ON CONFLICT(ts, pool) DO UPDATE SET
				max_children_hits = max_children_hits + excluded.max_children_hits,
				busy_warnings = busy_warnings + excluded.busy_warnings`,
				k.hour, k.pool, d.maxChildren, d.busy); err != nil {
				return fmt.Errorf("metrics: write pool warnings: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		s.poolMu.Lock()
		if s.pools == nil {
			s.pools = map[poolKey]*poolDelta{}
		}
		for k, d := range taken {
			cur := s.pools[k]
			if cur == nil {
				cur = &poolDelta{}
				s.pools[k] = cur
			}
			cur.maxChildren += d.maxChildren
			cur.busy += d.busy
		}
		s.poolMu.Unlock()
	}
	return err
}

// PoolHour is one pool's saturation warnings for one hour.
type PoolHour struct {
	Ts          int64  `json:"ts"`
	Pool        string `json:"pool"`
	MaxChildren int64  `json:"max_children_hits"`
	Busy        int64  `json:"busy_warnings"`
}

// PoolWarnings returns a pool's saturation warnings over [from, to).
func (d *DB) PoolWarnings(ctx context.Context, pool string, from, to time.Time) ([]PoolHour, error) {
	rows, err := d.st.DB().QueryContext(ctx, `SELECT ts, pool, max_children_hits, busy_warnings FROM pool_1h
		WHERE pool = ? AND ts >= ? AND ts < ? ORDER BY ts`, pool, from.Unix(), to.Unix())
	if err != nil {
		return nil, fmt.Errorf("metrics: read pool warnings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []PoolHour{}
	for rows.Next() {
		var p PoolHour
		if err := rows.Scan(&p.Ts, &p.Pool, &p.MaxChildren, &p.Busy); err != nil {
			return nil, fmt.Errorf("metrics: read pool warnings: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// NewRouteStore builds a RouteStore on db.
func NewRouteStore(db *DB, o RouteOptions) *RouteStore {
	s := &RouteStore{db: db, o: o}
	s.agg = routestat.New(routestat.Options{
		Routes:    o.Routes,
		SlowKeep:  o.SlowKeep,
		KeepQuery: o.KeepQuery,
		FullIP:    o.FullIP,
		Threshold: o.Threshold,
		Patterns:  o.Patterns,
		Watermark: func(site string) int64 { return s.watermark(site) },
		SeedSlow:  func(site string, day int64) []routestat.SlowRequest { return s.seedSlow(site, day) },
	})
	return s
}

// Attach subscribes the store to the access-log collector. Every parsed request
// reaches Observe once, on the subscriber's own goroutine.
func (s *RouteStore) Attach(c interface{ Observe(func(wafmon.Request)) }) {
	c.Observe(s.Observe)
}

// Observe folds one access-log request in. It never touches the database except
// once per site for its watermark and once per site and day for its seed.
func (s *RouteStore) Observe(r wafmon.Request) {
	if r.Site == "" || r.Time.IsZero() {
		return
	}
	s.agg.Add(routestat.Sample{
		Site: r.Site, Time: r.Time, Method: r.Method, Path: r.Path, Status: r.Status,
		Bytes: r.Bytes, RID: r.RequestID, IP: r.IP,
		RTMS: r.MS, HasRT: r.HasTime(), URTMS: r.URT, HasURT: r.HasUpstream(),
	})
}

func (s *RouteStore) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return time.Now()
}

func (s *RouteStore) fail(err error) {
	if err != nil && s.o.OnError != nil {
		s.o.OnError(err)
	}
}

func routeWMKey(site string) string { return "routes_wm:" + site }

// watermark is the newest closed hour already stored for a site. Hours at or
// before it were written by an earlier run; the log backfill replays them and
// they must not be counted twice.
func (s *RouteStore) watermark(site string) int64 {
	v, ok := s.db.getMeta(context.Background(), routeWMKey(site))
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// siteKey finds a site's series id without creating it.
func (d *DB) siteKey(ctx context.Context, site string) (int64, bool, error) {
	var id int64
	err := d.st.DB().QueryRowContext(ctx, `SELECT id FROM series_keys WHERE kind = ? AND name = ?`, KindSite, site).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("metrics: read site key: %w", err)
	}
	return id, true, nil
}

// seedSlow returns what is already stored for a site and day, so a restart
// merges into it rather than replacing it.
func (s *RouteStore) seedSlow(site string, day int64) []routestat.SlowRequest {
	ctx := context.Background()
	id, ok, err := s.db.siteKey(ctx, site)
	if err != nil || !ok {
		s.fail(err)
		return nil
	}
	limit := s.o.SlowKeep
	if limit <= 0 {
		limit = routestat.DefaultSlowKeep
	}
	rows, err := s.db.st.DB().QueryContext(ctx, `SELECT ts, rid, path, method, route, status, rt, urt, bytes, ip
		FROM slow_req WHERE site = ? AND ts >= ? AND ts < ? ORDER BY rt DESC LIMIT ?`, id, day, day+86400, limit)
	if err != nil {
		s.fail(fmt.Errorf("metrics: seed slow requests: %w", err))
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []routestat.SlowRequest
	for rows.Next() {
		var it routestat.SlowRequest
		var urt sql.NullFloat64
		if err := rows.Scan(&it.Time, &it.RID, &it.Path, &it.Method, &it.Route, &it.Status, &it.RTMS, &urt, &it.Bytes, &it.IP); err != nil {
			s.fail(fmt.Errorf("metrics: seed slow requests: %w", err))
			return out
		}
		it.Site = site
		it.URTMS, it.HasURT = urt.Float64, urt.Valid
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		s.fail(fmt.Errorf("metrics: seed slow requests: %w", err))
	}
	return out
}

// Flush writes what the aggregator holds: closed hours once (after the
// watermark check), open hours as a replace, and each day's slow list. A failed
// write keeps everything in memory for the next flush.
func (s *RouteStore) Flush(ctx context.Context, now time.Time) error {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	if err := s.flushPools(ctx); err != nil {
		return err
	}
	b := s.agg.Snapshot(now)
	if len(b.Hours) == 0 && len(b.Slow) == 0 {
		return nil
	}
	// Read every id and watermark before the write transaction opens.
	siteIDs := map[string]int64{}
	wms := map[string]int64{}
	need := func(site string) error {
		if _, ok := siteIDs[site]; ok {
			return nil
		}
		id, err := s.db.KeyID(ctx, KindSite, site)
		if err != nil {
			return err
		}
		siteIDs[site] = id
		wms[site] = s.watermark(site)
		return nil
	}
	for _, h := range b.Hours {
		if err := need(h.Site); err != nil {
			return err
		}
	}
	for _, d := range b.Slow {
		if err := need(d.Site); err != nil {
			return err
		}
	}

	wrote := map[string]int64{}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, h := range b.Hours {
			if h.Closed && h.Start <= wms[h.Site] {
				continue
			}
			if err := writeRouteHour(ctx, tx, siteIDs[h.Site], h); err != nil {
				return err
			}
			if h.Closed && h.Start > wrote[h.Site] {
				wrote[h.Site] = h.Start
			}
		}
		for _, d := range b.Slow {
			if err := writeSlowDay(ctx, tx, siteIDs[d.Site], d); err != nil {
				return err
			}
		}
		for site, w := range wrote {
			if err := setMeta(ctx, tx, routeWMKey(site), strconv.FormatInt(w, 10)); err != nil {
				return fmt.Errorf("metrics: save route watermark: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.agg.Commit(b, wrote)
	return nil
}

func writeRouteHour(ctx context.Context, tx *sql.Tx, site int64, h routestat.HourSnap) error {
	// Replace, never add: an open hour is written again on every flush, and a
	// route evicted from memory in the meantime is folded into (other).
	if _, err := tx.ExecContext(ctx, `DELETE FROM route_1h WHERE ts = ? AND route IN (SELECT id FROM route_key WHERE site = ?)`, h.Start, site); err != nil {
		return fmt.Errorf("metrics: clear route hour: %w", err)
	}
	for name, r := range h.Rows {
		rk, err := routeKeyID(ctx, tx, site, name)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO route_1h
			(ts, route, count, slow, s5xx, rt_sum, urt_sum, rt_max, rt_hist, urt_hist) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			h.Start, rk, r.Count, r.Slow, r.S5xx, r.RTSum, r.URTSum, r.RTMax, r.RT.Encode(), r.URT.Encode()); err != nil {
			return fmt.Errorf("metrics: insert route hour: %w", err)
		}
	}
	return nil
}

func routeKeyID(ctx context.Context, tx *sql.Tx, site int64, route string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO route_key (site, route) VALUES (?, ?)`, site, route); err != nil {
		return 0, fmt.Errorf("metrics: create route key: %w", err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM route_key WHERE site = ? AND route = ?`, site, route).Scan(&id); err != nil {
		return 0, fmt.Errorf("metrics: read route key: %w", err)
	}
	return id, nil
}

func writeSlowDay(ctx context.Context, tx *sql.Tx, site int64, d routestat.SlowSnap) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM slow_req WHERE site = ? AND ts >= ? AND ts < ?`, site, d.Day, d.Day+86400); err != nil {
		return fmt.Errorf("metrics: clear slow day: %w", err)
	}
	for _, it := range d.Items {
		var urt sql.NullFloat64
		if it.HasURT {
			urt = sql.NullFloat64{Float64: it.URTMS, Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO slow_req
			(site, ts, rid, path, method, route, status, rt, urt, bytes, ip) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			site, it.Time, it.RID, it.Path, it.Method, it.Route, it.Status, it.RTMS, urt, it.Bytes, it.IP); err != nil {
			return fmt.Errorf("metrics: insert slow request: %w", err)
		}
	}
	return nil
}

// SetRetention changes how long routes and slow requests are kept. It applies at
// the next sweep.
func (s *RouteStore) SetRetention(ret RouteRetention) {
	s.retMu.Lock()
	s.o.Retention = ret
	s.retMu.Unlock()
}

// Sweep deletes route rows and slow requests older than the retention, in
// chunks, like the other tiers.
func (s *RouteStore) Sweep(ctx context.Context, now time.Time) error {
	s.retMu.Lock()
	ret := s.o.Retention
	s.retMu.Unlock()
	if ret.Routes > 0 {
		if err := s.sweepChunks(ctx, `DELETE FROM route_1h WHERE (ts, route) IN (SELECT ts, route FROM route_1h WHERE ts < ? LIMIT %d)`, now.Add(-ret.Routes).Unix()); err != nil {
			return err
		}
	}
	if ret.Slow > 0 {
		if err := s.sweepChunks(ctx, `DELETE FROM slow_req WHERE (site, ts, rid, path) IN (SELECT site, ts, rid, path FROM slow_req WHERE ts < ? LIMIT %d)`, now.Add(-ret.Slow).Unix()); err != nil {
			return err
		}
	}
	return nil
}

func (s *RouteStore) sweepChunks(ctx context.Context, q string, cutoff int64) error {
	stmt := fmt.Sprintf(q, routeChunk)
	for {
		var n int64
		err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, stmt, cutoff)
			if err != nil {
				return fmt.Errorf("metrics: sweep routes: %w", err)
			}
			n, err = res.RowsAffected()
			return err
		})
		if err != nil {
			return err
		}
		if n < routeChunk {
			return nil
		}
	}
}

// Run flushes every routeFlushEvery and sweeps hourly until ctx ends.
func (s *RouteStore) Run(ctx context.Context) {
	t := time.NewTicker(routeFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := s.now()
			s.fail(s.Flush(ctx, now))
			if s.sweepAt.IsZero() || now.Sub(s.sweepAt) >= routeSweepEvery {
				if err := s.Sweep(ctx, now); err != nil {
					s.fail(err)
				} else {
					s.sweepAt = now
				}
			}
		}
	}
}

// Close writes whatever is in memory, open hours included. The daemon calls it
// once after the collector has stopped.
func (s *RouteStore) Close(ctx context.Context) error {
	return s.Flush(ctx, s.now())
}
