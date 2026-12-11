# Site features roadmap: eight plans and how they fit

Status: **plans written 2026-12-12, none started; all decisions unratified.**

Eight features, each with its own plan in this folder. This note fixes what they share, the
order to build them, and the decisions that cross plan boundaries. Each plan's §3 lists its own
decisions.

| # | Feature | Plan | Main package | Main DB migration | metrics.db migration | Smoke script |
|---|---|---|---|---|---|---|
| 1 | Maintenance mode | `maintenance-mode-plan.md` | `internal/sites` (`maint.go`) | 0028 | none | `16-maintenance.sh` |
| 2 | Redirects and headers | `redirects-headers-plan.md` | `internal/nginx`, `internal/sites` | 0029 | none | `17-redirects-headers.sh` |
| 3 | Caching | `caching-plan.md` | `internal/cache` | 0030 | adds cache hit columns | `18-cache.sh` |
| 4 | Brotli/zstd + HTTP/3 | `compression-http3-plan.md` | `internal/nginx` (build + settings) | none | none | `19-compression-http3.sh` |
| 5 | Slow requests | `slow-requests-plan.md` | `internal/routestat` | none | 0002 | `20-slow-requests.sh` |
| 6 | Traffic analytics | `traffic-analytics-plan.md` | `internal/analytics` | none | 0003 | `21-analytics.sh` |
| 7 | Disk usage | `disk-usage-plan.md` | `internal/du` | 0031 | none | `22-disk-usage.sh` |
| 8 | Site isolation | `site-isolation-plan.md` | `internal/sites`, `internal/php`, `internal/osdep` | 0032 | none | `23-isolation.sh` |

## 1. What the plans share

- **Managed blocks in the site file.** Plans 1, 2 and 3 each add a block (`pb:maint`,
  `pb:redirects`, `pb:headers`, `pb:cache`), inserted into old site files with `InsertBlock`,
  each with the usual "detached" handling. Fixed order inside the server block:
  `pb:waf` → `pb:maint` → `pb:redirects` → `pb:headers` → `pb:cache`. The WAF wins over
  everything; maintenance wins over redirects; headers and cache are passive. Add the block names
  to `InsertBlock`'s anchor list in that order.
- **One per-site http-level file** (`<nginx>/site-http/<domain>.conf`, one glob include in
  `panel-http.conf`) for the maps and cache zones of plans 2 and 3. Plan 1 keeps its own
  directory for its geo file (it is written on every toggle); folding it in is fine if the
  implementer prefers one file.
- **The wafmon observer seam** (X2) feeds plans 5 and 6, and auto-ban from the ops roadmap.
- **metrics.db** gets the route and analytics tables; both reuse the site-minute pattern for
  restart safety (persisted watermark, `INSERT OR IGNORE` for closed periods).
- **The `cs=` log field** from plan 3 is read by wafmon; plans 5 and 6 can show cache status per
  route/page once it exists.

## 2. Migration numbers

The main DB is at `0027_cert_key_type.sql`. **The ops roadmap's reserved numbers are stale**:
it reserved 0023 (backups), 0025 (auto-ban) and 0026 (security checks), but 0025 and 0026 have
since been used by `site_disabled` and `site_disabled_page`. The plans here take **0028–0032** in
the build order below. Before the first of any of these (or the ops plans) lands, renumber
whatever is left so numbers follow the order things actually merge. metrics.db is at `0001`;
plan 5 takes `0002` and plan 6 `0003`, and plan 3's hit columns take the next free one.

## 3. Build order

1. **Compression + HTTP/3, the Alt-Svc part first** (plan 4, D8). One header in `tls.conf` turns
   the HTTP/3 the panel already configures into HTTP/3 browsers actually use. Small, high value,
   no dependency. The module build follows.
2. **Maintenance mode** (plan 1). Small, self-contained, and it fixes a real pain: toggling the
   disabled page re-renders the whole site file today.
3. **Redirects and headers** (plan 2). Introduces the per-site http file that caching reuses.
4. **Caching** (plan 3).
5. **wafmon observer seam**, then **slow requests** (plan 5), then **analytics** (plan 6).
6. **Disk usage** (plan 7). Independent; can run in parallel with anything above.
7. **Site isolation** (plan 8). The most invasive. It is last in the queue for risk, not for
   value: it closes the largest security gap of the eight (all PHP sites share one user today).
   If security matters more than features right now, start its step 0 spike early; nothing
   else blocks it.

Parallel work: plans 4, 7 and 8 touch separate packages and can go to separate workers. Plans 1,
2 and 3 all edit `internal/nginx/render.go`, `InsertBlock` and `internal/sites`; build them one
after another or merge carefully. Shared hot spots: `cmd/panel` wiring,
`internal/settings/keys.go`, `internal/cron/builtin.go`, the site menu (`siteSectionList`), and
`panel-http.conf`.

## 4. Decisions that cross plans (ratify these first)

| # | Decision | Recommendation |
|---|---|---|
| X1 | **Real client IP behind a CDN or proxy.** Maintenance (allow-list), redirects (scheme), analytics (visitors, countries), slow requests (IPs) and auto-ban all see the proxy's address today: there is no `set_real_ip_from`/`real_ip_header`. | A small separate change before plans 1 and 6: a global list of trusted proxy CIDRs (with a Cloudflare preset that the operator refreshes), `real_ip_header X-Forwarded-For` / `CF-Connecting-IP`, `real_ip_recursive on`, and a `$pb_scheme` map from `X-Forwarded-Proto` for trusted sources only. The realip module is already built (`--with-http_realip_module`) |
| X2 | **One observer seam in wafmon.** Auto-ban (ops roadmap), slow requests and analytics all need every parsed request. | Build `Collector.Observe(func(Request))` once, called outside the lock, with a buffered hand-off per subscriber and a dropped-lines counter, before any of the three |
| X3 | **Personal data in metrics.db.** Slow requests keep truncated IPs and paths; analytics keeps no IPs. | Agree the rule once: no full IPs and no query strings stored by default anywhere; operator switches to turn them on per feature; the docs list what each table holds |
| X4 | **Per-site http file.** | Plans 2 and 3 share `<nginx>/site-http/<domain>.conf`; whoever lands first creates it and its `Paths` helper |
| X5 | **New dependencies.** zstd/Brotli nginx modules (plan 4), possibly `quic-go` for the HTTP/3 probe (plan 4 D10), possibly an HLL library (plan 6). | Accept the nginx modules (pinned). Decide `quic-go` at plan 4 step 4; the probe degrades to "Alt-Svc present + UDP reachable" without it. Prefer an in-house HLL (small, testable) |
