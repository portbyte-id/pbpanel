# Traffic analytics per site: plan

Status: **plan, not started; decisions unratified.** Adds `internal/metrics/migrations/0003_analytics.sql`
(after the slow-request plan's `0002`; renumber if the order changes). Depends on the wafmon
observer seam (`site-features-roadmap.md` X2), built once for this plan, slow requests and
auto-ban.

Written after reading the traffic monitor (`internal/wafmon/collector.go` buckets and top lists,
`parse.go` `Request` with `Referer` and `Agent`, `query.go` `Traffic`/`Summary`), the GeoIP store
(`internal/geoip`: DB-IP Lite country database, CC BY 4.0 with an attribution requirement,
`Store.Country`), the metrics store and its restart watermark (`internal/metrics/sites.go`), the
log rotator (`internal/logs/rotate.go`: rotated files `name.log.N` and `.gz`), and the existing
site Metrics section (`web/src/components/SiteMetrics.tsx`, `TrafficPanels.tsx`).

## 1. Goal

A per-site analytics page that answers the questions site owners ask, from the access logs, with
nothing sent anywhere and no script on the site:

- **Visitors and page views** per day/hour, with an estimate of unique visitors.
- **Top pages**, **entry referrers** (by host, and search engines grouped), **countries**,
  **browsers**, **operating systems**, **device class** (desktop/mobile/tablet), **status codes**,
  **bandwidth**.
- **Bots vs humans**: known crawlers named (Googlebot, Bingbot, …), generic bots and scripts
  counted separately, and excluded from the human numbers by default.
- Ranges: today, 7 days, 30 days, 12 months, custom; compare with the previous period.
- **Backfill** from the rotated logs already on disk, so the page is useful on day one.
- CSV export.

What does **not** change: the live one-hour traffic view and the WAF page stay as they are; this
is the long-term view.

## 2. Current state

- **Everything needed is parsed and thrown away.** wafmon parses IP, path, status, bytes,
  referrer and user agent for every line, keeps top lists per 10 s bucket for one hour (48 keys per
  bucket), and then drops them. The metrics history keeps per-site counts and timing per minute,
  nothing per path, referrer, country or agent (out of scope there, `metrics-history-plan.md` §8).
- **GeoIP** is country-level only (DB-IP Lite), downloaded monthly on request; the license needs
  an attribution line wherever the data is shown. `Store.Country` returns false when no database
  is installed.
- **Logs on disk**: `<logs>/sites/<domain>.access.log`, rotated to `.1`, `.2.gz`, … by size/age
  with `Keep` and `RetainAge`. How far back they go depends on the rotation settings.
- **Real client IP**: none configured; behind a CDN every visitor is the CDN's address and
  country (§7 R1).
- **Visitor identity**: nothing; the log has IP and user agent only.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Intake | The wafmon observer seam (X2). A new `internal/analytics` aggregator subscribes; it shares nothing with the live buckets |
| D2 | What is a page view | A request with method GET, status 2xx or 304, not a static asset (by extension list), and `Accept`-independent (not logged). For an API-only site the operator can switch to "count all requests". The page shows which rule is used |
| D3 | Unique visitors | **No raw IPs stored.** Visitor id = `SHA-256(daily_salt ‖ site ‖ ip ‖ user_agent)` truncated to 64 bits, fed into a **HyperLogLog** sketch (precision 14, about 0.8% error, 16 KiB) per site per day, plus one per hour for today. The daily salt is random, kept in memory and in metrics.db only until the day is closed, then deleted, so yesterday's ids cannot be recomputed. Ranges merge sketches (HLL union), so "unique visitors over 30 days" is a correct estimate, not a sum |
| D4 | Dimensions | `page` (path without query), `referrer` (host only; own hosts and aliases dropped; known search engines mapped to their name), `country` (GeoIP, `ZZ` when unknown), `browser`, `os`, `device`, `status` (class + exact for 4xx/5xx), `bot` (name or `generic`). Per site per **day** per dimension: `views`, `requests`, `bytes`, and a visitors HLL only for `page`, `country` and `referrer` (the rest show views) |
| D5 | Bounding | Per site per day per dimension: **top 1000 values** by views (space-saving), the rest in `(other)`; browser/os/device/country are naturally small. Month and year views roll daily rows up on read (cached), no separate tier |
| D6 | User-agent parsing | A small in-repo parser with a table of patterns for the ~20 browsers and ~10 OS families that matter, and a bot table (named crawlers + generic markers like `bot`, `crawl`, `spider`, `curl`, `python-requests`, `Go-http-client`, headless markers). Written in-house to avoid pulling a large UA database with an unclear license. Tests use a corpus of real UA strings checked into `testdata` |
| D7 | Bots | Counted, shown in their own panel, excluded from visitors/page views by default (a switch includes them). No reverse-DNS verification of claimed Googlebots in v1 (out of scope) |
| D8 | Backfill | A job "Import history from logs" per site: reads rotated access logs (plain and `.gz`) oldest first, feeds the same aggregator with a separate salt per historic day (generated and discarded the same way), writes days that have no row yet, never overwrites. Shows progress; resumable; limited to 400 days |
| D9 | Storage | metrics.db: `an_day (day, site, dim, value, views, requests, bytes, hll)` with `hll` NULL where D4 says no sketch, plus `an_hour` for today and yesterday (dropped after 48 h) for the hourly chart. Retention `analytics.retention` default 400 days |
| D10 | Time zone | Days are cut in the panel's configured time zone (the same one the dashboard uses), stored as `YYYY-MM-DD`. Changing the time zone affects new days only; the page says so |
| D11 | Restart safety | Same pattern as `site_1m`: closed days are written once (`INSERT OR IGNORE`); the open day is upserted every 5 minutes from memory; a persisted watermark per site skips lines already counted when the backfill window after a restart replays them |
| D12 | Privacy statement | A short text on the page and in the docs: what is stored (aggregates and sketches), what is not (IPs, full user agents, query strings), how long. No cookies, no script, no consent banner needed for the site owner. The DB-IP attribution line is shown under the country panel |

## 4. Design

### 4.1 Data (`internal/metrics/migrations/0003_analytics.sql`)

```sql
CREATE TABLE an_day (
    day      TEXT    NOT NULL,      -- YYYY-MM-DD in the panel time zone
    site     INTEGER NOT NULL,      -- series_keys.id
    dim      TEXT    NOT NULL,      -- page|referrer|country|browser|os|device|status|bot|total
    value    TEXT    NOT NULL,      -- '' for dim=total, '(other)' for the tail
    views    INTEGER NOT NULL,
    requests INTEGER NOT NULL,
    bytes    INTEGER NOT NULL,
    hll      BLOB,
    PRIMARY KEY (site, day, dim, value)
) WITHOUT ROWID;
CREATE TABLE an_hour (
    hour  INTEGER NOT NULL, site INTEGER NOT NULL, views INTEGER NOT NULL,
    requests INTEGER NOT NULL, bytes INTEGER NOT NULL, hll BLOB,
    PRIMARY KEY (site, hour)
) WITHOUT ROWID;
CREATE TABLE an_salt (site INTEGER NOT NULL, day TEXT NOT NULL, salt BLOB NOT NULL, PRIMARY KEY (site, day));
CREATE TABLE an_watermark (site INTEGER PRIMARY KEY, line_time REAL NOT NULL);
```

`an_salt` rows are deleted when the day closes. Size: a site with 1000 distinct pages a day
writes about 1 100 rows a day, and the sketches dominate the bytes. At precision 14 (16 KiB) a
sketch on each of 1000 page rows would be 16 MB a day, which is too much. **So page sketches use
precision 10 (1 KiB, ~3% error) and only on the top 100 pages; the site total, countries and
referrers use precision 14 with sparse encoding.** Step 0 checks that this stays under ~50 MB per
busy site per year.

### 4.2 Packages

- `internal/analytics/ua`: parser + bot table; corpus tests.
- `internal/analytics/hll`: HyperLogLog with sparse encoding for small sets, union, serialise.
  In-house (about 200 lines) or a small, permissively licensed dependency; decision at step 1.
- `internal/analytics`: `Aggregator` (observer), `Flush`, `Backfill(ctx, domain, progress)`,
  `Query(site, from, to, dim, limit)`, `Compare(...)`, `ExportCSV`.

### 4.3 API

| Method | Path | |
|---|---|---|
| GET | `/api/analytics/sites/{domain}/summary?from&to&bots=` | totals: visitors, views, bandwidth, bot share, and the same for the previous period |
| GET | `/api/analytics/sites/{domain}/series?from&to&step=hour|day` | views and visitors per step |
| GET | `/api/analytics/sites/{domain}/top?dim=&from&to&limit=` | top values of one dimension |
| GET | `/api/analytics/sites/{domain}/export.csv?from&to` | |
| POST | `/api/analytics/sites/{domain}/backfill` | job |
| GET/PUT | `/api/analytics/sites/{domain}/settings` | page-view rule, bots switch |

### 4.4 Settings keys (new group `Analytics`)

`analytics.enabled` (true), `analytics.retention` (400d), `analytics.top_values` (1000).

### 4.5 UI

An **Analytics** section in the site menu: range picker with compare, KPI cards (visitors, page
views, bandwidth, bot share) on the Ingot card surface, a views/visitors chart (Ingot chart
components via `get_chart`), top tables for pages, referrers, countries (with flag-free country
names and the DB-IP credit), browsers, OS, devices, status codes, and a bots panel. Empty state
with the backfill button. A small "Top sites by visitors" card on the dashboard. `audit_ui` on
every touched file.

## 5. Steps

### Step 0: measure
Run a prototype over a real 30-day log set: rows per day, DB growth, aggregator CPU per 10 000
lines, HLL error against exact counts, UA parser coverage (share of lines classified as unknown
browser; target < 2%), backfill speed for 1 GB of gzipped logs.

### Step 1: UA parser and HLL with tests

### Step 2: wafmon observer seam (if not already built by slow requests)

### Step 3: aggregator, metrics migration, flush, salts, watermark, retention

### Step 4: backfill job

### Step 5: API, settings

### Step 6: UI and dashboard card

### Step 7: host gate and docs

## 6. Host gate (`scripts/smoke/21-analytics.sh`)

1. Replay a fixture log with known counts (500 page views from 120 distinct IP+UA pairs, 3
   referrer hosts, 40 bot hits, 200 static assets) into a site's access log: after a flush,
   views = 500, visitors within 3% of 120, bots = 40 and not in views, assets not in views.
2. Countries match the GeoIP lookups of the fixture IPs (GeoIP installed in the gate).
3. Backfill from `.log.1` and `.log.2.gz` fills earlier days once; a second backfill adds nothing.
4. Restart mid-day: no double counting.
5. `sqlite3 metrics.db` contains no fixture IP anywhere (`grep` over a dump).
6. Day close deletes the salt row.
7. CSV export matches the API numbers.

## 6a. Build record (as built)

Status: steps 0–7 built on branch `claude/feat-traffic-analytics-1b9a6a`. Gate: `go build`, `go vet`,
`go test` on `internal/analytics/...`, `wafmon`, `metrics`, `settings`, `httpapi`, `cmd/panel` green in WSL;
golangci-lint v2.15.0 `--max-same-issues=0` 0 issues; SPA `tsc` + `vite build` + vitest 611/611 in WSL.
Not run on a host (see Unproven).

**Deviations from the decisions above (taken, not ratified):**

- **D3 visitors over several days: sum of daily estimates, not an HLL union.** The daily salt makes a
  visitor's id differ on each day, so a union would count returning visitors once per day anyway, and
  the sketch would hide that. Multi-day "visitors" is therefore the sum of day estimates. The page says
  so. A true unique count over a range needs a non-salted or weekly-salted id, which D3 forbids.
- **D5 top-N: eviction, not space-saving.** When a dimension passes `analytics.top_values` (default 1000)
  the least-viewed value is folded into `(other)`. Its views stay correct; its visitors are not kept.
- **D10 time zone: process `time.Local`.** No configured dashboard time zone exists in the settings
  registry; the plan's wording could not be followed. Changing the zone affects new days only.
- **D11 restart watermark:** the watermark is the newest counted second. Lines with the same second
  as the watermark can be counted twice after a restart (at most one second of lines).
- **D4 page sketches:** visitor sketches for `page` only for the first 100 pages of each day
  (`pagePrecision`), to bound memory. Pages past 100 show views only.
- **X2 seam:** built as `Collector.Observe(func(Request))` in `internal/wafmon/observe.go`, one
  goroutine and one buffered channel (4096) per subscriber, non-blocking emit, drop counter
  `ObserverDropped()`. `collector.go` only changed `ingest` to call `emit` after releasing the lock.
- **Backfill salt:** each historic day gets its own random salt, generated and discarded; historic
  days are written with `INSERT OR IGNORE`, so a second run adds nothing.

**Step 0 measurements (what was possible here):**

- HLL error (tests): 200 000 distinct at p14 within 2%; p10 within 10%; small-range linear counting.
- UA parser coverage: the in-repo corpus (`internal/analytics/ua/testdata/corpus.txt`, ~38 real
  strings) has under 2% unknown browsers among human lines. This is a corpus, not a production log.
- Rows and DB growth, aggregator CPU per 10 000 lines, backfill speed for 1 GB of gzipped logs:
  **not measured** — no 30-day log set was available. Unproven.

**Unproven:** host behaviour (smoke `scripts/smoke/21-analytics.sh` is written but was not run; the
sandbox was not contacted), GeoIP answers for the fixture, EL9, day-close salt deletion across a real
midnight, real-log CPU and disk numbers, and the browser UI (not viewed).

## 7. Risks

- **R1 CDN / reverse proxy in front.** Every visitor looks like a few addresses in one country;
  visitors collapse. Real-IP support (`site-features-roadmap.md` X1) is a prerequisite for those
  sites; until then the page shows a warning when one address makes most of the traffic.
- **R2 Estimates.** HLL is an estimate; the UI says "about". Page-level visitors are rougher
  (precision 10).
- **R3 Log format.** Older sites still log the plain `combined` format; it has referrer and agent,
  so analytics works for them too.
- **R4 Rotation settings** that keep only a few days limit the backfill. The page says how far
  back the logs go.

## 8. Out of scope

- JavaScript tracking, events, goals, funnels, sessions, bounce rate, time on page (all need a
  script or cookies).
- Reverse-DNS bot verification.
- City-level GeoIP.
- Analytics across sites or across servers.
