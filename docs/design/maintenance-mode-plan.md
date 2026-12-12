# Maintenance mode per site: plan

Status: **partly built (2026-12-12); decisions still unratified.** Migration number proposed: `0028`
(see `site-features-roadmap.md` §2 for the numbering).

**Build status (2026-12-12).** Built and tested in WSL (`go test` and CI golangci-lint green for
`internal/nginx`, `internal/sites`, `internal/store`, `internal/httpapi`): migration `0028_site_maint.sql`,
`nginx.RenderMaint` and the path helpers, `sites.SetMaint` / `sites.Maint` with rollback and the detached
rule, the rebuild hook in `managedFiles`, and `GET`/`PUT /api/sites/{domain}/maintenance`.

Built since (2026-12-12): scheduled windows and the `site.maint` cron built-in (every minute), with the
notify kinds `site.maint_started` and `site.maint_ended` for scheduled windows only (D11); the bulk switch
(D9, `POST /api/sites/maintenance`, one apply); the site-page section, the list chip and the bulk action in
the UI; `GET /api/sites/maintenance` for the chips; the dry-run smoke script `scripts/smoke/16-maintenance.sh`;
and the `docs/API.md` and `docs/RUNBOOK.md` entries.

Not built yet: **the Step 0 spike and the live host gate.** The sandbox hosts are unreachable, so the block has
not run under real nginx, and smoke 16 is dry-run only. The section's "Add my address" button is not built:
the API has no endpoint that returns the caller's address.

Deviations from the sketch in §4.2, written down as they were made:
- Golden files are not used for the block. `internal/nginx/maint_test.go` asserts the directives instead,
  so the wording can change without a golden refresh.
- The open-path prefixes are restricted to `[A-Za-z0-9_-]` segments (no dots), so the regex needs no
  escaping. The root `/` cannot be left open.
- The bypass link redirects to `/` (the query is dropped), as the plan allowed.
- A rebuild of the site file (`managedFiles`, used at boot) keeps an active window from the stored row.
- Turning maintenance on for a site with no block inserts it after `pb:waf`; a site whose block was
  removed by hand while it had a stored row gets `ErrDetached`.
- Maintenance applies its files and the settings files in one confedit apply, with nginx as the only
  service.

Written after reading the site template and the disabled page (`internal/nginx/render.go`:
`siteTemplate`, `CheckDisabledPage`, `DisabledPage`, `RenderSiteFile`), the update path
(`internal/sites/includes.go` `Update`, `store`), the managed-block helpers (`HasBlock`,
`InsertBlock`, `ReplaceBlock`), how the WAF block is added to old site files
(`internal/sites/waf.go` `SetWAF`), the challenge page (`internal/guard/guard.go`,
`internal/waf/render.go` `writeChallengeBlock`), and the migrations `0025_site_disabled.sql` and
`0026_site_disabled_page.sql`.

## 1. Goal

An operator can put one site into maintenance with one switch, and get it out again just as
easily:

- Visitors get a **503 with `Retry-After`** and a maintenance page (built-in or custom HTML).
  Search engines read 503 + Retry-After as "come back later" and do not drop the pages.
- **Bypass**: the operator's own address, a list of CIDRs, and an optional secret link
  (`https://site/?pb_bypass=<token>` sets a cookie) still see the real site, so the work can be
  checked before the site reopens.
- **Paths that stay open**: ACME challenges always; optionally a list of prefixes (for example
  `/api/health` for a load balancer, or `/wp-admin` for the person doing the upgrade).
- **Scheduled windows**: start now or at a time, end by hand or at a time. The end time also
  drives `Retry-After`.
- Turning maintenance on or off **does not rewrite the operator's site file**. Only the panel's
  managed block changes.

What does **not** change: the disabled state (`sites.disabled`) and its page. Disabled means "this
site is switched off"; maintenance means "back soon". They stay separate controls. If both are on,
disabled wins and the UI says so.

## 2. Current state

- **Disabled is the nearest thing, and it is heavy.** `siteTemplate` renders `location / { return
  503 '<page>'; }` and leaves out the root, PHP and proxy parts. Because those parts are body
  text, not a managed block, `Update` re-renders the **whole file from the database** whenever
  `Disabled` or `DisabledPage` changes, or when the previous state was disabled
  (`includes.go:287`). That **discards the operator's own edits** to the site file. Maintenance
  must not work this way: it is toggled more often than disabled, and often on sites with
  hand-tuned files.
- **The page is inline.** `CheckDisabledPage` limits the page to 8 KiB with no `'`, `\`, `$` or
  line breaks, because it sits inside an nginx single-quoted `return` string. A real maintenance
  page (CSS, a logo as data URI) does not fit. The challenge page solves this differently: it is
  a file on disk (`Paths.GuardPage(domain)`), served with `error_page`.
- **Managed blocks** can be added to old site files: `InsertBlock` puts an empty block after the
  last known block. `SetWAF` uses it for `pb:waf` and tells the operator what to add by hand when
  the file has no blocks at all.
- **Real client IP**: no `set_real_ip_from` / `real_ip_header` anywhere. A site behind a CDN sees
  the CDN's address in `$remote_addr`, so an IP bypass would not work for it (see §7 R2).
- **Order inside the server block**: `pb:waf` (rate limits, IP rules, challenge) comes before the
  locations. A server-level `return`/`if` in a block placed after `pb:waf` runs after the WAF's
  server-level directives. That is the order we want: blocked addresses stay blocked during
  maintenance.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Mechanism | **A new managed block `pb:maint`**, server level: a `set`/`if` chain that ends in `return 503`, with `error_page 503 @pb_maint` and a named location that serves the page file. No change to the site template body, so no whole-file re-render. An empty block means "not in maintenance" |
| D2 | The page | **A file**, `Paths.MaintPage(domain)` = `<nginx>/maint/<domain>.html`, written by confedit like every other panel file. Limit 256 KiB, any HTML. Served from a named location so it cannot be fetched directly. The built-in page is a Go constant with the site name and the expected end time filled in at render time (escaped with `html/template`) |
| D3 | Bypass by address | `geo $pb_maint_<id> { default 1; <cidr> 0; … }` in an http-level file, `Paths.MaintHTTPFile(domain)` under `<nginx>/maint/http/`, included by one glob line in `panel-http.conf` (the WAF uses the same pattern with `WAFHTTPDir`). `<id>` is a short hash of the domain, because a domain is not a valid variable name. "Add my current address" in the UI fills the caller's IP from `clientIP` (TCP peer, the same function the login uses) |
| D4 | Bypass link | A random 128-bit token per maintenance window, stored in the row. `?pb_bypass=<token>` answers `302` to the same URL without the parameter and sets `pb_maint_<id>=<token>; HttpOnly; Secure; SameSite=Lax; Max-Age=86400`. nginx compares `$cookie_pb_maint_<id>` with the literal token, which is fine because the token is in the panel-owned file only. A new window gets a new token, so old links stop working |
| D5 | Open paths | ACME is always open (its `^~` location in `pb:acme` already wins, but the `if` chain clears the flag for it explicitly too, like `tls.conf` does for the redirect). Up to 20 extra prefixes, validated with `CheckProxyPath` rules |
| D6 | Schedule | `starts_at` / `ends_at` (nullable). A **cron built-in `site.maint`** every minute applies due starts and ends (the same pattern as `notify.sweep`). Precision is one minute; the UI says so |
| D7 | Retry-After | `ends_at − now` in seconds when an end is set, else 3600. Rendered as a literal, so it is re-rendered by the minute job only when the window changes, not every minute. Accept that it is approximate |
| D8 | Disabled and maintenance together | Disabled wins: the disabled template has no root/PHP/proxy parts, and the 503 from `pb:maint` would hide the disabled page. Render `pb:maint` empty while the site is disabled; keep the row so maintenance comes back if the site is re-enabled |
| D9 | Bulk | "Put all sites in maintenance" is one action over many sites, in **one confedit apply** with one `nginx -t` and one reload. Useful before a server move |
| D10 | Detached block | If the operator deleted the `pb:maint` markers, the switch is off with the usual detached message, like every other feature (`DetachedError`) |
| D11 | Notifications | `site.maint_started` / `site.maint_ended` (info) only for scheduled windows, so the operator learns that a window they set up last week has begun. Manual switches are not notified, they are audited |

## 4. Design

### 4.1 Data model (`internal/store/migrations/0028_site_maint.sql`)

```sql
CREATE TABLE site_maint (
    domain      TEXT PRIMARY KEY REFERENCES sites (domain) ON DELETE CASCADE,
    active      INTEGER NOT NULL DEFAULT 0 CHECK (active IN (0, 1)),
    starts_at   TEXT,                 -- NULL = when switched on
    ends_at     TEXT,                 -- NULL = until switched off
    page        TEXT NOT NULL DEFAULT '',        -- '' = built-in page
    allow       TEXT NOT NULL DEFAULT '[]',      -- JSON list of CIDRs
    open_paths  TEXT NOT NULL DEFAULT '[]',      -- JSON list of prefixes
    token       TEXT NOT NULL DEFAULT '',        -- bypass link, new per window
    updated_at  TEXT NOT NULL
);
```

The row survives turning maintenance off, so the next window keeps the allow-list and page.

### 4.2 Rendering (`internal/nginx`)

New block name `BlockMaint = "maint"`, added to `RenderSiteFile`'s list of empty blocks **after
`pb:waf`** and to `InsertBlock`'s anchor list. New `Paths`: `MaintDir()`, `MaintHTTPDir()`,
`MaintHTTPFile(domain)`, `MaintPage(domain)`. `panel-http.conf` gets
`include <MaintHTTPDir>/*.conf;` next to the WAF glob.

The block, when active (sketch; step 0 settles the exact form):

```nginx
set $pb_maint $pb_maint_3f9a1c;              # from the geo: 1, or 0 for an allowed address
if ($cookie_pb_maint_3f9a1c = "<token>") { set $pb_maint 0; }
if ($uri ~ ^/\.well-known/acme-challenge/) { set $pb_maint 0; }
if ($uri ~ ^/(api/health|wp-admin)(/|$)) { set $pb_maint 0; }   # open paths, escaped
if ($arg_pb_bypass = "<token>") { rewrite ^ /.pb-maint-bypass last; }
if ($pb_maint) { return 503; }
error_page 503 @pb_maint;
location @pb_maint {
    root <MaintDir>;
    try_files /<domain>.html =503;
    add_header Retry-After <n> always;
    add_header Cache-Control "no-store" always;
}
location = /.pb-maint-bypass {
    add_header Set-Cookie "pb_maint_3f9a1c=<token>; Path=/; Max-Age=86400; HttpOnly; Secure; SameSite=Lax" always;
    return 302 $scheme://$host$uri_without_bypass;   # placeholder: step 0 picks the form
}
```

Notes for the implementer:

- `error_page 503` at server level also catches a 503 from PHP-FPM or a backend. That is a
  **change of behaviour** for a site whose app returns its own 503 page. Scope it: set
  `$pb_maint_hit 1` before the `return`, and in the named location serve the maintenance page
  only when it is set, otherwise `return 503`. Verify on the host what the visitor then gets
  (step 0); if the app's body is lost, use R3's fallback.
- `add_header Set-Cookie` is not allowed in a server-level `if`, hence the rewrite into a
  dedicated location. Rebuilding the URL without `pb_bypass` needs a `map` on `$args`; step 0
  picks the simplest form that passes `nginx -t` and curl (redirecting to `/` is acceptable).
- The open-path regex is built from validated prefixes, each passed through `regexp.QuoteMeta`
  and checked again with `safeToken`.

### 4.3 Package and API

`internal/sites/maint.go`: `Manager.Maint(ctx, domain)`, `SetMaint(ctx, domain, MaintInput)`,
`SetMaintMany(ctx, domains, on bool)`, `DueMaint(ctx, now)` for the cron built-in. Each one builds
a confedit change of three files (the site file with `pb:maint` replaced, the http geo file, the
page file) and applies it with the nginx service, rolling the row back on failure like `Update`.

Routes (auth required, audited by `withAudit`):

| Method | Path | Body / result |
|---|---|---|
| GET | `/api/sites/{domain}/maintenance` | row + `attached` + `effective` (`off`, `scheduled`, `on`, `overridden_by_disabled`) + bypass URL |
| PUT | `/api/sites/{domain}/maintenance` | `{active, starts_at, ends_at, page, allow, open_paths, rotate_token}` |
| POST | `/api/sites/maintenance` | `{domains: [...], active: bool}` bulk switch |
| GET | `/api/sites/maintenance/page/default` | the built-in page, for the editor's "start from default" |

### 4.4 UI

A **Maintenance** section in the site menu (`siteSectionList`), icon from `search_icons`: the
switch, the schedule (two date-time fields), the allow-list with "Add my address", the open
paths, the page editor (the existing `ConfigEditor` in HTML mode, with a preview in a sandboxed
`iframe srcdoc`), and the bypass link with copy and "new link". The Sites list gets a status chip
for sites in maintenance and a bulk action. All from Ingot components; run `audit_ui` on every
touched file.

## 5. Steps

### Step 0: host spike (no product code)
On the Ubuntu sandbox, hand-write the block from §4.2 into a test site and check with curl:
503 + Retry-After for a normal visitor; real site for an allowed address; the bypass link sets
the cookie and then serves the real site; ACME path open; what an app's own 503 looks like; the
WAF's IP block still answers 403 during maintenance; HTTP/3 (`curl --http3`) behaves the same.
Record the final directive forms.

### Step 1: migration, paths, render
`0028_site_maint.sql`, the new `Paths`, `BlockMaint`, `RenderMaint(MaintConfig) (block, http,
page []byte, err)` with golden-file tests (`internal/nginx/testdata/maint-*.golden`).

### Step 2: sites manager
`maint.go` with insert-block for old files, detached handling, the disabled override, rollback on
a failed apply. Tests with the fake FS and fake apply like `waf_test.go`.

### Step 3: schedule
Built-in `site.maint` in `internal/cron/builtin.go`, `DueMaint`, notify events for scheduled
windows.

### Step 4: API

### Step 5: UI section, list chip, bulk action; vitest for the section.

### Step 6: host gate script and docs (`docs/API.md`, `docs/RUNBOOK.md`).

## 6. Host gate (`scripts/smoke/16-maintenance.sh`)

1. Create a PHP site, hand-edit a comment into its site file. Turn maintenance on. The comment is
   still there (no whole-file render). `curl -i` → 503, `Retry-After`, the page.
2. From the allowed address → 200 from PHP.
3. Bypass link → 302 with cookie → 200.
4. `/.well-known/acme-challenge/x` → the challenge location (404 from it, not 503).
5. A PHP script that returns its own 503 with a body: with maintenance off, its body comes back.
6. Schedule a window two minutes ahead; it starts within a minute of the time and ends by itself.
7. Disable the site while in maintenance: disabled page. Re-enable: maintenance again.
8. Bulk: three sites on in one apply (one reload in the nginx log).
9. Delete the `pb:maint` markers by hand: API says detached, the switch is off.

## 7. Risks

- **R1 `if` in nginx.** Server-level `if` with only `set`, `rewrite … last` and `return` is safe;
  the trap is `if` inside a location. Keep everything at server level except the two locations.
- **R2 CDN in front.** Without real-IP handling the allow-list sees the CDN's addresses. Point the
  operator to the bypass link for those sites, and say in the UI that the allow-list compares
  against the address nginx sees. Real-IP support is a separate change (it also matters to
  auto-ban and analytics; see `site-features-roadmap.md` X1).
- **R3 The app's own 503.** See §4.2. If step 0 shows the scoping does not work, fall back to no
  `error_page` and serve the page body with an inline `return 503 '<page>'` limited like the
  disabled page, with the file-based page as a later step.
- **R4 Caching.** A cached 200 from the FastCGI cache (caching plan) must not leak out. The
  `return 503` runs before any location, so the cache is never consulted. The caching plan's host
  gate checks it.

## 8. Out of scope

- Maintenance for the panel itself.
- Per-path maintenance (only parts of a site down).
- A countdown or status updates on the page beyond the expected end time.
- Real-IP (`set_real_ip_from`) configuration.
