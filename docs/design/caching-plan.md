# Caching controls per site: plan

Status: **built in part; decisions still unratified.** Migration `0030` is in. Shares the
per-site http file from `redirects-headers-plan.md` D7; the redirects work built it first.

## Build status

| Step | Commit | State |
|---|---|---|
| 1 `internal/cache` render and purger (cherry-pick of `8b60673`) | `142c453` | built, tested |
| 1 sites wiring: `pb:cache` block after `pb:headers`, zones in the site http file, zone dirs, rollback | `5d6d8a0` | built, tested (Go) |
| 2 API, settings, purge job (`cache.default_max_size`, `cache.zone_mb`) | `14ad2e1` | built, tested (Go) |
| 3 metrics.db `0004` hit and miss counts | — | **skipped**: the `wafmon` `Observe` seam is not on this branch |
| 4 UI: Cache section on the site page | `beb5a83` | built; web tests and typecheck pass; `audit_ui` clean on the new component |
| 5 smoke 18 dry run | this commit | dry run only; live checks not run |
| 6 Redis runtime | — | out of scope for this build |
| 7 host gate | — | not run: sandbox hosts unreachable |

Not verified: nginx behaviour on a host (cache keys, `Set-Cookie` bypass, zone rename under load,
HIT latency), the purge walk on a large zone, the hit ratio (needs step 3), and the Cache section in
a browser. The cache `Observe` counting needs the traffic-analytics seam to land first.

Written after reading the site and include templates (`internal/nginx/render.go`), the nginx
build (`internal/nginx/builder.Dockerfile`: no cache-purge module, `--http-proxy-temp-path` under
`@CACHE_DIR@`), the nginx unit and directories (`internal/nginx/service.go` `UnitText`,
`writeUnit`: no filesystem sandbox, workers run as `user www;`), `Paths.CacheDir()`, the PHP
extension catalogue (`internal/php/extensions.go`: `redis`, `memcached`, `apcu`, `opcache`), the
traffic log format (`LogFormat` in `render.go`, `internal/wafmon/parse.go`), and the Store/runtime
pages.

## 1. Goal

Make a site fast without the operator writing nginx cache configuration:

- **Page cache** for PHP sites (FastCGI cache) and for proxy routes (proxy cache), with presets:
  **Off**, **Microcache** (1–10 s, for busy dynamic sites), **Standard** (respect the app's
  `Cache-Control`, fall back to a TTL), and **WordPress** (Standard plus the WordPress
  logged-in/cart cookie and path bypasses).
- **Never cache a private page.** Bypass for non-GET/HEAD, for responses with `Set-Cookie`, for
  requests with a session/login cookie the preset names, and for operator-listed paths.
- **Static asset expiry**: `Cache-Control` for images, CSS, JS and fonts, one TTL field.
- **Purge**: the whole site, one URL, or a path prefix, from the UI and the API. A hook so other
  features (deploy, PHP switch, maintenance end) can purge.
- **Visibility**: an `X-Cache` response header (optional) and the hit ratio per site in the
  metrics.
- **Object cache**: a Redis (or Memcached) service the operator installs from the Store, bound to
  a Unix socket, and an easy way to give a PHP site the connection details.

What does **not** change: OPcache settings (the PHP plan owns them), the global gzip switch, and
anything in the operator's site file.

## 2. Current state

- **No caching at all.** No `fastcgi_cache_path`/`proxy_cache_path` anywhere. Every PHP request
  reaches FPM.
- **Directories.** `Paths.CacheDir()` (`<root>/panel/cache/nginx`) exists and holds nginx's temp
  paths (`proxy_temp` etc.); `writeUnit` creates it `0755` owned by root. Workers run as `www`, so
  a cache zone needs a subdirectory owned by `www`. The nginx unit has no `ProtectSystem` or
  `ReadWritePaths`, so no unit change is needed.
- **No purge module.** The build has no `ngx_cache_purge`. Purging must work from the outside: the
  panel (root) deletes cache files. nginx copes with files that vanish; it treats them as a miss.
- **Cache file layout** (prior knowledge, confirmed in step 0): with `levels=1:2` a key's file is
  `<dir>/<last 1 hex of md5>/<2 hex before that>/<md5 hex>`, and each file starts with a header
  containing a `KEY: <key>` line. That makes single-URL purge an md5 and prefix purge a directory
  walk.
- **The log** (`pbpanel` format) has no cache status. wafmon parses `rt=`, `rid=` and `urt=`; an
  extra field must be added in a way old lines still parse.
- **PHP clients** for Redis and Memcached exist as installable extensions; the servers do not
  exist as panel runtimes.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | One zone per site | `fastcgi_cache_path` / `proxy_cache_path` per site in the per-site http file: `<CacheDir>/sites/<domain>/{fcgi,proxy}`, `levels=1:2 keys_zone=pb_c_<id>:<n>m max_size=<size> inactive=<t> use_temp_path=off`. Per-site zones make "purge the site" an `rm -rf` of one directory, give per-site size limits, and keep one site from evicting another. Zone memory: 10 MB (about 80 000 keys) by default |
| D2 | Cache key | `$scheme$request_method$host$request_uri`. Including `$host` keeps aliases apart (they can differ once redirects exist); the method keeps HEAD from poisoning GET |
| D3 | What is never cached | Methods other than GET/HEAD; requests with `Authorization`; responses with `Set-Cookie` (nginx default, and the panel **never** adds `Set-Cookie` to `*_ignore_headers`); requests carrying a cookie whose name matches the preset's list (`map $http_cookie $pb_nc_<id>`); paths on the bypass list. Bypass is `*_cache_bypass` + `*_no_cache` together |
| D4 | Presets | **Microcache**: `valid 200 301 302 <1–10s>`, `ignore_headers Cache-Control Expires` (not `Set-Cookie`), `use_stale updating error timeout`, `background_update on`, `lock on`. **Standard**: honour `Cache-Control`/`Expires`, fallback `valid 200 301 10m`, same stale/lock. **WordPress**: Standard + cookies `wordpress_logged_in_`, `wp-postpass_`, `comment_author_`, `woocommerce_items_in_cart`, paths `/wp-admin`, `/wp-login.php`, `/cart`, `/checkout`, `/my-account`, `xmlrpc.php`, `wp-json` (unless the operator removes it). All presets expose the TTL, max size and bypass lists as fields |
| D5 | Where the directives go | Server-level in a new managed block `pb:cache`. `fastcgi_cache` and its friends are valid at server level and are inherited by the panel's `\.php$` location and the proxy route locations, so **no location changes**. A proxy route location gets `proxy_cache` from the same inheritance |
| D6 | Static asset expiry | `map $sent_http_content_type $pb_exp_<id> { default off; ~image/ 30d; text/css 30d; … }` and server-level `expires $pb_exp_<id>;`. Again no new location, so the `add_header` inheritance trap from the headers plan is not triggered |
| D7 | Purge | Done by the daemon, never by nginx: **site** = rename the zone dir aside and delete it in the background (nginx keeps working on a fresh empty dir); **URL** = md5 of the key for GET and HEAD and both schemes, delete those files; **prefix** = walk the zone, read the first 1 KiB of each file, match the `KEY:` line, delete. Prefix purge runs as a job with progress (a large zone has many files) |
| D8 | Cache status | Add `cs=$upstream_cache_status` to `LogFormat` (the parser takes it as optional, like `urt=`). wafmon counts HIT/MISS/BYPASS/EXPIRED/STALE per minute; the metrics `site_1m` gains `hits` and `misses` columns (the next free metrics.db migration; see `site-features-roadmap.md` §2). `X-Cache: $upstream_cache_status` header is a switch, off by default |
| D9 | Disk use | `max_size` defaults to 1 GiB per site, and the form shows free disk. The total over all sites is shown on the Nginx page. The disk-usage explorer plan lists cache dirs as purgeable |
| D10 | Object cache servers | **Redis first**, from the Store as a native systemd unit (distribution package, `osdep.InstallPackages`), `unixsocket <RunDir>/redis.sock`, `port 0` (no TCP), `maxmemory` from a field, `maxmemory-policy allkeys-lru`, socket group `www` so PHP pools can reach it. One shared instance; per-site isolation is a database number per site, written into the site's info panel. Memcached the same way later |
| D11 | Interaction with maintenance | Maintenance's `return 503` runs before any location, so the cache is not consulted (verified in the host gate) |

## 4. Design

### 4.1 Data model (`internal/store/migrations/0030_site_cache.sql`)

```sql
CREATE TABLE site_cache (
    domain TEXT PRIMARY KEY REFERENCES sites (domain) ON DELETE CASCADE,
    json   TEXT NOT NULL        -- CacheConfig
);
```

`CacheConfig`: `{preset, ttl_seconds, max_size, zone_mb, bypass_paths[], bypass_cookies[],
static_ttl, x_cache_header, proxy_routes: {"/api": false, …}}` (a proxy route can opt out).

### 4.2 Package `internal/cache`

- `Render(domain, CacheConfig, Paths) (httpPart, blockPart []byte, err error)`; golden tests per
  preset.
- `Purger` with `Site`, `URL`, `Prefix(ctx, progress)`; works on `fs.FS`-like seams so tests run
  on a temp dir with fake cache files written in the real header layout (captured in step 0).
- `Stats(domain)`: zone size on disk (walk, cached for 60 s).

`internal/sites/cache.go` wires it like `waf.go`: block insertion into old files, detached check,
directory creation (`<CacheDir>/sites/<domain>` owned `www:www 0750`), rollback on failed apply,
and removal of the zone directory when the site is deleted.

### 4.3 API

| Method | Path | |
|---|---|---|
| GET/PUT | `/api/sites/{domain}/cache` | config + size on disk + hit ratio (last hour) |
| POST | `/api/sites/{domain}/cache/purge` | `{scope: site|url|prefix, value}`; prefix returns a job |
| POST | `/api/cache/purge-all` | every site, one job |
| GET/PUT | `/api/runtimes/redis` | via the Store's existing runtime pattern |

### 4.4 Settings keys (group `Sites`)

`cache.default_max_size` (1g), `cache.zone_mb` (10). Live.

### 4.5 UI

A **Cache** section in the site menu: preset cards, TTL, bypass lists, static TTL, the
`X-Cache` switch, size on disk, hit ratio sparkline, and purge controls (site / URL / prefix).
Purge buttons in the Sites list row menu too. A Redis card on the Store page. Ingot components,
`audit_ui`.

## 5. Steps

### Step 0: host spike
On the sandbox: FastCGI cache at server level reaches the `\.php$` location; `Set-Cookie`
responses are not cached; cookie bypass via map works; `expires` with a map variable; confirm the
cache file layout and `KEY:` header with `levels=1:2`; delete files under a live nginx and
confirm a clean MISS; rename-aside of the zone dir under load (ab or wrk) gives no 5xx; HTTP/3
hits the same cache. Measure the hit path latency against FPM.

### Step 1: `internal/cache` render + purger with tests

### Step 2: sites wiring and the migration

### Step 3: log field `cs=`, wafmon counting, metrics columns (`internal/metrics/migrations/0002`)

### Step 4: API, settings, purge job

### Step 5: UI

### Step 6: Redis runtime in the Store (separate PR-sized step; can run after the rest ships)

### Step 7: host gate and docs

## 6. Host gate (`scripts/smoke/18-cache.sh`)

1. WordPress preset on a PHP site whose script prints a timestamp: second GET → same timestamp,
   `X-Cache: HIT`.
2. Same with a `wordpress_logged_in_x` cookie → fresh timestamp, `BYPASS`.
3. A script that sets a cookie → never cached.
4. POST → never cached.
5. Purge URL → next GET is MISS; other URLs stay HIT. Purge prefix and site likewise.
6. Microcache 2 s under `wrk` for 20 s: FPM sees about one request per 2 s per URL.
7. Maintenance on (maintenance plan) → 503, not the cached 200.
8. Proxy route to a test backend: cached; route opted out: not cached.
9. Delete the site → its zone directory is gone.
10. Redis from the Store: socket exists, `redis-cli -s` works, TCP 6379 not listening.

## 7. Risks

- **R1 Caching a private page** is the one failure that matters. D3 is the guard; the host gate
  tests each bypass. The Standard preset honours the app's `Cache-Control: private/no-store`.
  Microcache ignores it on purpose, so its card says "for pages that look the same to everyone".
- **R2 Laravel and other apps that set a session cookie on every response** never get cached
  (Set-Cookie). That is correct; the form says why the hit ratio stays at 0 and points to the
  microcache trade-off.
- **R3 Purge by walking** is slow on large zones; it is a job and the UI shows progress.
- **R4 Disk filling** with `max_size` across many sites. The cache manager process enforces it
  with a delay; the disk-usage plan and the metrics disk alert cover the rest.

## 8. Out of scope

- A CDN integration (Cloudflare purge API).
- Edge-side includes, per-user cache variants, cache warming/preloading.
- Caching for static-only sites (the OS page cache already does it).
- Memcached and per-site Redis instances (one shared Redis in v1).
