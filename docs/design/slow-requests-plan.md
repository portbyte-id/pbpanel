# Slow-request view per site: plan

Status: **built on `claude/finish-slow-requests-8e159e`; host gate not run.** See "Build status" below.
Decisions were recorded as unratified; the build followed the recommendations, with the deviations listed there.

Original plan header: No main-database migration; adds
`internal/metrics/migrations/0002_routes.sql` (see `site-features-roadmap.md` §2: the
analytics plan adds `0003`). Shares the request-observer seam with the analytics and auto-ban
plans (`site-features-roadmap.md` X2).

Written after reading the traffic monitor (`internal/wafmon/collector.go`: 10 s buckets kept one
hour, `RingSize` 2000, `keysPerBucket` 48; `parse.go` `Request` with `MS` and `URT`; `minute.go`
`Minute` and the drain into the metrics history), the metrics store (`internal/metrics/sites.go`
watermark and `INSERT OR IGNORE`, `retention.go`, `0001_init.sql` `site_1m`/`site_15m` with
20-bin `hist.H` histograms), the PHP pool template (`internal/php/settings.go` `poolTemplate`: no
slowlog, no status path), the PHP unit (`internal/php/runtime.go`: `ProtectSystem=strict`,
`ReadWritePaths`), and `docs/design/metrics-history-plan.md` §8 (request-level storage and
per-pool FPM metrics were left out there).

## 1. Goal

Answer "what is slow on this site, since when, and why" from data the panel already reads:

- **Slowest routes**: per site, the URLs (grouped into routes: `/product/123` and `/product/456`
  are one route `/product/:id`) ranked by total time, p95, or count over slow threshold, for the
  last hour, day, 7 days or 30 days. Each with count, p50/p95/p99, max, 5xx share, and **app time
  vs total time** (upstream time vs request time: an app that is fast but a client that reads
  slowly looks different from a slow app).
- **Slowest individual requests**: the worst N requests per site per day, with time, method,
  path (no query string by default), status, request id, upstream time, and a link to the log
  line and any WAF event with the same request id.
- **Why, for PHP**: the PHP-FPM **slow log** (a stack trace of the PHP script at the moment it
  passed the threshold) per site, and a warning when the pool hit `pm.max_children` (requests then
  queue, and everything looks slow).
- A route's trend over time (sparkline), so "slow since the deploy on Tuesday" is visible.

## 2. Current state

- **The data is parsed but not kept.** wafmon parses every access line with `rt=` (request time)
  and `urt=` (upstream time). It keeps 10 s buckets for one hour with at most 48 paths per bucket
  (count and errors only, no time per path), and the last 2000 requests in a ring. After an hour,
  nothing per path survives.
- **The history keeps per-site minutes, not per-path.** `site_1m` / `site_15m` hold counts and
  two 20-bin histograms (request time, upstream time) per site. p95 per site works today; p95 per
  route does not exist.
- **Restart safety** already exists for site minutes: a persisted watermark plus `INSERT OR
  IGNORE` means the 1 MiB backfill after a restart does not double count (`sites.go:44`). Route
  aggregation must reuse the same idea.
- **PHP-FPM**: the pool template sets neither `request_slowlog_timeout`/`slowlog` nor
  `pm.status_path`. FPM writes "server reached pm.max_children setting" warnings to its global
  error log (`Paths` `php-<ver>-fpm.log`), which nothing reads.
- **No observer hook in wafmon.** The auto-ban plan (D10) proposes `OnRequest`/`OnEvent` funcs
  called after the collector's lock is released. Nothing is built yet.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Intake | **The wafmon observer seam** (`site-features-roadmap.md` X2): `Collector.Observe(func(Request))`, called for each parsed access line outside the lock, from the poll goroutine. A new `internal/routestat` aggregator subscribes. One parse feeds the live view, the history, auto-ban, slow requests and analytics |
| D2 | Route grouping | Strip the query; lowercase nothing (paths are case-sensitive); replace segments that are all digits → `:n`, UUIDs → `:uuid`, hex ≥ 16 chars → `:hex`, base64-ish ≥ 20 chars → `:tok`; collapse more than 6 segments into `/…`; cap the result at 200 bytes. A per-site list of operator-written patterns (`/blog/*` → `/blog/:slug`) runs first. Static assets (by extension) group per extension (`*.css`) so they do not crowd out pages |
| D3 | Storage | metrics.db, **hourly** rows per (site, route): `count, slow, s5xx, rt_hist, urt_hist, rt_sum, urt_sum, rt_max`. Hourly, not per minute: the slow view needs hours to weeks, and per-minute route rows would be 60× the size. 30 days retention (`metrics.routes_retention`) |
| D4 | Bounding the routes | At most **300 routes per site per hour**, kept with the space-saving heavy-hitters method on total time (so a rare but very slow route still makes the list). Everything else is summed into one `(other)` row, so totals stay right. Worst case per site: 300 × 24 × 30 = 216 000 rows; at 20 active sites about 4.3 M small rows. Step 0 measures the actual size |
| D5 | Slowest requests | A per-site, per-day **top 50 by request time** min-heap in memory, flushed hourly (merged with the stored day). Stored fields: time, method, route, path **without query** (`metrics.slow_keep_query` to keep it, off: queries hold tokens and emails), status, rt, urt, bytes, request id, and the client IP **truncated** (/24, /48) unless the operator turns full IPs on. 7 days retention |
| D6 | Slow threshold | Per site, default 1000 ms total time; used for the `slow` counter and for "slow share" |
| D7 | PHP slow log | Pool template gains `request_slowlog_timeout = <s>` (default 5 s, per-site field, 0 = off) and `slowlog = <logs>/php-slow-<pool>.log`, created owned by `www` like the site's PHP error log. The view parses the log into entries (time, pid, script, stack frames) for the last N entries. The log is rotated by the existing rotator (it lives under the logs root) |
| D8 | Pool saturation | Tail the FPM global error log for `server reached pm.max_children` and `seems busy` warnings, count them per pool per hour into the same route table's sibling `pool_1h`, show a banner on the site's slow view with a link to the pool settings, and raise `php.pool_saturated` (notify, resolves after an hour without one) |
| D9 | Restart safety | The aggregator keeps a persisted per-site watermark (last hour fully written) and writes with `INSERT OR IGNORE` for closed hours, like `site_1m`; the open hour is kept in memory and its partial row is upserted every 5 minutes, so a crash loses at most 5 minutes of route detail |
| D10 | Memory bound | Open-hour state: 300 routes × (2 × 20-bin hist + counters) ≈ 300 × 400 B = 120 KB per site, plus the top-50 heap. 50 sites ≈ 6 MB. Stated in the plan so the step-0 measurement has a target |

## 4. Design

### 4.1 Data (`internal/metrics/migrations/0002_routes.sql`)

```sql
CREATE TABLE route_key (
    id    INTEGER PRIMARY KEY,
    site  INTEGER NOT NULL,   -- series_keys.id of the site (kind 'site')
    route TEXT    NOT NULL,
    UNIQUE (site, route)
);
CREATE TABLE route_1h (
    ts       INTEGER NOT NULL,       -- hour start, unix
    route    INTEGER NOT NULL,       -- route_key.id
    count    INTEGER NOT NULL,
    slow     INTEGER NOT NULL,
    s5xx     INTEGER NOT NULL,
    rt_sum   REAL    NOT NULL,
    urt_sum  REAL    NOT NULL,
    rt_max   REAL    NOT NULL,
    rt_hist  BLOB,
    urt_hist BLOB,
    PRIMARY KEY (ts, route)
) WITHOUT ROWID;
CREATE TABLE slow_req (
    site INTEGER NOT NULL, ts REAL NOT NULL, method TEXT, route TEXT, path TEXT,
    status INTEGER, rt REAL, urt REAL, bytes INTEGER, rid TEXT, ip TEXT,
    PRIMARY KEY (site, ts, rid)
) WITHOUT ROWID;
CREATE TABLE pool_1h (
    ts INTEGER NOT NULL, pool TEXT NOT NULL, max_children_hits INTEGER NOT NULL, busy_warnings INTEGER NOT NULL,
    PRIMARY KEY (ts, pool)
) WITHOUT ROWID;
```

Retention classes added to `retention.go`.

### 4.2 Packages

- `internal/wafmon`: `Observe(fn)`; tests that the callback sees every parsed line once and is
  never called under the lock.
- `internal/routestat`: `Grouper` (D2), `Hour` aggregator with space-saving (D4), `TopN` heap
  (D5), `Flush(ctx, store)`. Pure Go, table tests with recorded log lines.
- `internal/php`: pool template fields, `SlowLog(pool) ([]SlowEntry, error)` parser,
  `FPMWatcher` for D8.
- `internal/metrics`: `Routes(site, from, to, sort, limit)`, `RouteSeries(site, route, from, to)`,
  `SlowRequests(site, day)`.

### 4.3 API

| Method | Path | |
|---|---|---|
| GET | `/api/metrics/sites/{domain}/routes?range=1h|24h|7d|30d&sort=total|p95|slow|count` | ranked routes with percentiles from the merged histograms |
| GET | `/api/metrics/sites/{domain}/routes/series?route=…` | per-hour count/p95 for one route |
| GET | `/api/metrics/sites/{domain}/slow-requests?day=` | top 50 |
| GET | `/api/sites/{domain}/php/slowlog?limit=` | parsed slow-log entries |
| GET/PUT | `/api/sites/{domain}/perf` | slow threshold, route patterns, slowlog timeout |

### 4.4 Settings keys (group `Metrics`)

`metrics.routes_retention` (30d), `metrics.routes_per_site` (300), `metrics.slow_keep_query`
(false), `metrics.slow_full_ip` (false).

### 4.5 UI

A **Performance** tab inside the site's existing **Metrics** section (`SiteMetrics.tsx`): a range
picker (the existing `RangePicker`), the routes table (route, count, p50, p95, p99, max, slow %,
app vs total bar), a route drawer with its sparkline (`TimeSeriesChart`), the slowest-requests
table with request-id links into the Logs page, the PHP slow-log list with collapsible stacks, and
the saturation banner. Charts via the Ingot chart components (`get_chart`), not a new library.

## 5. Steps

### Step 0: measure
Replay a real access log (a busy site's day) through a prototype grouper and aggregator: route
cardinality before and after grouping, rows per hour, DB growth per day, aggregator CPU per
10 000 lines. Turn on the FPM slowlog by hand on the sandbox and confirm it works under the
panel's PHP unit (`ptrace` from the FPM master to its workers; Ubuntu's `kernel.yama.ptrace_scope
= 1` allows a parent to trace its children) and that the file is writable under
`ProtectSystem=strict`.

### Step 1: wafmon observer seam (shared with auto-ban and analytics; build once)

### Step 2: `internal/routestat` with tests

### Step 3: metrics migration, flush, restart watermark, retention, queries

### Step 4: PHP slowlog in the pool template + parser; FPM error-log watcher + notify kind

### Step 5: API, settings

### Step 6: UI

### Step 7: host gate and docs

## Build status

Commits on `claude/finish-slow-requests-8e159e`:

- `c312736` routestat (grouping, bounded route table, slow top-50) and `0002_routes.sql`
- `bce0d63` route history flush, watermark, retention and queries on the wafmon observer
- `e81b520` FPM slowlog in the pool template, slow-log parser, FPM error-log saturation watcher
- `e238a77` API routes, settings keys, wiring in `cmd/panel`
- `1485f52` route retention can change while the daemon runs
- `ba9b4ae` per-site Performance view (routes, slow requests, saturation banner, PHP slow log)
- smoke 20 dry run and this section: see the commit that adds `scripts/smoke/20-slow-requests.sh`

Verified: Go tests for httpapi, metrics, php, routestat, settings and wafmon pass in WSL; golangci-lint
clean with `--max-same-issues=0`; web typecheck, 605 vitest tests and the build pass; `audit_ui`
clean on every touched UI file.

Left or changed from the plan:

- The slow threshold is one global key (`metrics.slow_threshold_ms`), not per site (D6).
- Route patterns per site (D2 operator patterns) are in routestat but not exposed in settings or API.
- `PUT /api/sites/{domain}/perf` (§4.3) is not implemented.
- The saturation watcher covers only `php.DefaultVersions` (8.3, 8.4, 8.5), not the installed list.
- The `php.pool_saturated` notify kind (D8) is not implemented; the banner is the only signal.
- The slow-log timeout is 0 (off) for existing pools until their settings are saved.
- `metrics.routes_per_site`, `metrics.slow_keep_query` and `metrics.slow_full_ip` apply after restart.
- The slow-request table has no link into the Logs page (request-id links).
- `web/dist` is not rebuilt in the commits; only the tracked `index.html` is in git.

Unproven (host not reachable from the sandbox during this build):

- The §6 host gate (smoke 20 is a dry run only and exits 2 without `SMOKE_DRY_RUN=1`).
- The FPM slowlog under the panel's PHP unit, including ptrace behaviour under `ProtectSystem=strict`.
- The saturation banner on a real pool at `max_children = 1`.
- Restart behaviour (no double count) on a live daemon.
- EL9 behaviour.

## 6. Host gate (`scripts/smoke/20-slow-requests.sh`)

1. A PHP site with `/fast.php` and `/slow.php?id=N` (sleeps 1.5 s). Send 200 fast and 20 slow
   requests with different ids. After the hour flush (the gate forces a flush through a debug
   flag or a short hour in test mode): one route `/slow.php` with count 20, p95 ≈ 1500 ms, slow
   20; `/fast.php` below.
2. Requests to `/item/1` … `/item/500` group into `/item/:n`.
3. The slowest-requests list has the 20 slow ones without query strings.
4. Restart the daemon mid-hour: no double counting after the next flush.
5. Slowlog timeout 1 s: `/slow.php` appears in the slow log view with a stack that names
   `sleep`.
6. Pool `max_children = 1` and 5 parallel slow requests: saturation banner and a
   `php.pool_saturated` notification.

## 7. Risks

- **R1 Cardinality** from APIs with free-form paths. D2 and D4 bound it; step 0 measures.
- **R2 Personal data.** Paths can contain emails or tokens (`/reset/<token>`); query strings more
  so. D2's `:tok` rule and D5's no-query default cover the common cases; full IPs are off by
  default. The docs say what is stored.
- **R3 Hourly granularity** hides a 5-minute spike. Per-site minutes (`site_1m`) still show the
  spike; the route table explains it afterwards.
- **R4 Slowlog overhead.** It only acts on requests over the timeout; the ptrace stop is short.
  Default 5 s keeps it rare.

## 8. Out of scope

- Distributed tracing, APM, database query timing.
- Per-pool FPM status page metrics (active/idle workers) beyond the saturation warnings.
- Alert rules per route (site p95 alerts exist in the metrics alerts).
- Slow-request capture for proxied apps beyond upstream time (no stack for non-PHP backends).
