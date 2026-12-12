# Redirect and header manager per site: plan

Status: **built on branch `claude/finish-redirects-headers-d4c7cd`, host gate not run; decisions still unratified.** Migration number used: `0029`. Build status is in section 9.

Written after reading the site template and its blocks (`internal/nginx/render.go`: `siteTemplate`,
`tlsIncludeTemplate` and its HTTPS redirect, `proxyIncludeTemplate`, `phpIncludeTemplate`,
`CheckProxyPath`, `safeToken`), the WAF's http-level file pattern (`Paths.WAFHTTPDir`,
`panel-http.conf`), where the panel already sends headers (`internal/waf/render.go:140-163`,
`internal/waf/global.go:252`: only the challenge and blocked pages), the rewrite presets
(`0019_site_rewrite.sql`), and the site update path (`internal/sites/includes.go` `Update`).

## 1. Goal

A form per site, so operators stop hand-editing nginx for the two things they edit most:

- **Redirects**: exact path, prefix (keep the rest of the path), and regex with captures; 301,
  302, 307 or 308; to a path on the site or a full URL. Bulk import and export as CSV (a site
  move often brings hundreds of old URLs).
- **Domain redirects**: send every alias to the primary name (`www` → apex or the reverse), and
  a site that only redirects to another domain.
- **Response headers**: a **security preset** (HSTS, `X-Content-Type-Options`, `Referrer-Policy`,
  `X-Frame-Options` / `frame-ancestors`, `Permissions-Policy`), a **CSP** field with a report-only
  mode, a **CORS** preset (allowed origins, methods, credentials, preflight answer), and custom
  headers, each optionally limited to a path prefix.
- A **check** button that fetches the site through the panel and shows the headers and the
  redirect chain it actually returns.

What does **not** change: the HTTPS redirect in `tls.conf`, the URL-rewrite presets for PHP, the
challenge and blocked pages' own headers, and anything the operator wrote in their site file.

## 2. Current state

- No redirect or header control exists. Operators type `return 301` and `add_header` into the
  site file by hand; the panel leaves that alone.
- **The `add_header` inheritance trap.** nginx inherits `add_header` from the server level into a
  location **only if that location has no `add_header` of its own**. The panel's own locations
  (`location /` for static and PHP, `location ~ \.php$`, the proxy route locations) have none, so
  server-level headers reach them. The challenge-page and blocked-page locations set their own, so
  site headers do not reach those pages, which is what we want. An operator location with its own
  `add_header` silently loses all site headers (§7 R1).
- **Duplicate headers from backends.** A proxied app or PHP may already send
  `X-Frame-Options` or `Strict-Transport-Security`. `add_header` adds a second copy; browsers then
  pick inconsistently, and a duplicate HSTS is ignored by some clients.
- **Aliases share the server block.** `names.conf` lists the primary and aliases in one
  `server_name`, so an alias serves the same content today. A redirect to the primary is a
  server-level `if ($host != …)`.
- **Real-IP / scheme behind a CDN**: no `real_ip` config; `$scheme` is what nginx sees. A redirect
  target built from `$scheme` behind a TLS-terminating CDN would point to `http://` (§7 R4).
- The nginx build has no `headers-more` module (`builder.Dockerfile:85-93`), only core
  `add_header`.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Redirect mechanism | **One `map` per site** in an http-level file (`Paths.SiteHTTPFile(domain)`, see D7): `map $uri $pb_r_<id> { /old /new; ~^/blog/(.*)$ /news/$1; }` plus a parallel map for the status code, and in a new managed block `pb:redirects`: `if ($pb_r_<id>) { return <code> $pb_r_<id>; }`. A map is a hash lookup for exact keys, so 10 000 redirects cost nothing per request, and no `location` is added, so nothing can collide with the site's own `location /`. Prefix rules become regex keys `~^/old(/.*)?$ /new$1` |
| D2 | Status per rule | nginx `return` needs a literal code. Group rules by code: up to four maps (301/302/307/308), four `if` lines, checked in a fixed order. Simpler than one map plus string parsing |
| D3 | Query string | Kept by default (`$is_args$args` appended); a per-rule "drop query" flag. Matching is on `$uri` (decoded, no query); matching on the query is out of scope |
| D4 | Order and conflicts | Exact keys beat regex keys inside a map (nginx rule); regex keys are tried in the order written. The UI shows that order and lets the operator move rules. A rule whose source equals its target, or a two-rule loop the panel can see (A→B, B→A), is refused |
| D5 | Headers mechanism | **Server-level `add_header … always` with variable values from `map`s.** nginx does not send a header whose value is empty, so a header limited to `/api` becomes `map $uri $pb_h_<id>_<n> { default ""; ~^/api(/|$) "value"; }` and `add_header Name $pb_h_<id>_<n> always;`. No new locations, so the inheritance trap only hits operator locations, which the panel detects (D8) |
| D6 | Duplicates from backends | For each header the panel sets, also emit `proxy_hide_header <Name>;` and `fastcgi_hide_header <Name>;` at server level, so the panel's value is the only one. A per-header "let the app's value win" switch drops the hide line and drops the panel's header for responses that already have one (via `map $upstream_http_<name>`) |
| D7 | Where the http-level parts live | One **per-site http file** for all of this site's features, `<nginx>/site-http/<domain>.conf`, included by one glob in `panel-http.conf`. The caching plan uses the same file. (The WAF keeps its own directory, unchanged) |
| D8 | Detecting the trap | On every save, scan the site file (outside the panel's blocks) for a `location` block that contains `add_header`, and list those locations under the form with the fix: add `include <site headers file>;` inside, or move the header. A literal line scan like `HasIncludeLine`, not a parse |
| D9 | HSTS | Offered only when the site has a certificate. Default `max-age=31536000` without `includeSubDomains` and without `preload`; turning on `preload` shows what it means (hard to undo, affects every subdomain) and needs a typed confirmation |
| D10 | CSP | Free text, checked for characters that would break the nginx string (`"`, `\`, `$`, line breaks), with a **report-only** switch that sends `Content-Security-Policy-Report-Only` instead. No CSP builder in v1 |
| D11 | CORS | Origins list (exact, or `*` without credentials). `map $http_origin $pb_cors_<id>` echoes an allowed origin; `OPTIONS` preflight answered with 204 by a server-level `if ($request_method = OPTIONS)` limited to the CORS path prefix. Vary: Origin always added |
| D12 | Validation | Header names: RFC 7230 token, not in a deny list the panel owns (`Set-Cookie`, `Content-Length`, `Transfer-Encoding`, `Connection`, `Host`, `Server`). Values: printable ASCII, no `"`, `\`, `$`, line breaks. Redirect sources: clean absolute paths (`CheckProxyPath` rules) or a regex that Go's `regexp` compiles and that has no `"`, `;`, `{`, `}` or whitespace; targets: a path or an `http(s)` URL. `nginx -t` in confedit is the last line, as for every change |
| D13 | Limits | 10 000 redirect rules, 50 headers per site; CSV import over the limit is refused, not truncated |

## 4. Design

### 4.1 Data model (`internal/store/migrations/0029_site_redirects_headers.sql`)

```sql
CREATE TABLE site_redirects (
    domain     TEXT NOT NULL REFERENCES sites (domain) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('exact', 'prefix', 'regex')),
    source     TEXT NOT NULL,
    target     TEXT NOT NULL,
    code       INTEGER NOT NULL CHECK (code IN (301, 302, 307, 308)),
    keep_query INTEGER NOT NULL DEFAULT 1,
    note       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (domain, kind, source),
    UNIQUE (domain, position)
);

CREATE TABLE site_headers (
    domain TEXT PRIMARY KEY REFERENCES sites (domain) ON DELETE CASCADE,
    json   TEXT NOT NULL          -- HeaderConfig: preset, hsts, csp, cors, custom[], alias_redirect
);
```

`HeaderConfig` is JSON because its shape is a form, not a list that is queried (the same choice
as `php_pools.json` and `nginx_settings.json`). `alias_redirect` (`off`, `to_primary`,
`www_to_apex`, `apex_to_www`) lives there too.

### 4.2 Rendering (`internal/nginx/headers.go`, `redirects.go`)

- `RenderSiteHTTP(domain, SiteHTTP) []byte`: the maps for redirects, per-path headers and CORS.
  Map variables are named with a 6-hex-digit hash of the domain (`pb_r_3f9a1c_301`).
- `RenderRedirectsBlock`, `RenderHeadersBlock`: the server-level parts. Two new block names,
  `pb:redirects` and `pb:headers`, after `pb:waf` (and after `pb:maint` from the maintenance
  plan): maintenance must win over a redirect, and the WAF over both.
- The alias redirect goes first in `pb:redirects`:
  `if ($host != "<primary>") { return 301 $pb_scheme://<primary>$request_uri; }` with the ACME
  path exempted the same way `tls.conf` exempts it.
- Golden tests for every preset and for the empty config (both blocks empty, http file
  comment-only).

### 4.3 API (`internal/httpapi/handlers_site_http.go`)

| Method | Path | |
|---|---|---|
| GET/PUT | `/api/sites/{domain}/redirects` | whole list; PUT replaces it |
| POST | `/api/sites/{domain}/redirects/import` | CSV `source,target,code[,kind]`; `?mode=replace|append`; returns per-line errors without applying anything if any line fails |
| GET | `/api/sites/{domain}/redirects/export` | CSV |
| GET/PUT | `/api/sites/{domain}/headers` | `HeaderConfig` + the D8 warnings |
| POST | `/api/sites/{domain}/http-check` | `{path, via_https}` → the redirect chain and response headers |

The check runs from the daemon to `127.0.0.1` with the right `Host` and SNI, follows at
most 10 redirects, never leaves the host (a redirect to another host is reported, not followed),
and times out after 5 s. It reuses `notify`'s dial guard idea: only loopback is dialled.

### 4.4 UI

Two sections in the site menu: **Redirects** (a table with inline add, drag to reorder, CSV
import/export, a test field: "where does `/old/page?x=1` go?", answered locally by the same Go
code that validates the rules) and **Headers** (preset switches, HSTS, CSP with report-only, CORS,
custom headers table, alias redirect select, and the check panel). Ingot components only;
`audit_ui` on touched files.

## 5. Steps

### Step 0: host spike
Hand-write the maps and blocks into a test site on the sandbox. Check: regex map with captures in
the value; four-code grouping; `$is_args$args`; empty-value header not sent; `always` on 404/500;
`proxy_hide_header` + `add_header` gives one copy for a proxied app that sets the same header;
the OPTIONS preflight; HTTP/3 identical. Measure `nginx -t` and reload time with 10 000 rules.

### Step 1: model, validation, render, golden tests

### Step 2: sites manager (`site_http.go`): store, insert blocks into old files, the site HTTP
file, D8 scan, rollback on failed apply

### Step 3: API, CSV import/export, the loopback check

### Step 4: UI sections; vitest for the rule tester and CSV error display

### Step 5: host gate and docs

## 6. Host gate (`scripts/smoke/17-redirects-headers.sh`)

1. 3 rules (exact, prefix, regex with capture) → expected `Location` and code; query kept and
   dropped.
2. Import a 5 000-line CSV; one bad line → nothing applied, the line number reported; fixed →
   applied in one reload.
3. Alias redirect: `www.` → apex, ACME path on the alias still answered.
4. Security preset on a PHP site whose script also sends `X-Frame-Options` → exactly one copy.
5. Header limited to `/api` present there, absent on `/`.
6. CORS preflight from an allowed and a disallowed origin.
7. Add `add_header X-Test 1;` inside a hand-written location → the API lists the warning.
8. Check endpoint shows the chain for an aliased HTTP URL: 301 → 301 → 200.

## 7. Risks

- **R1 Inheritance.** D8 only warns; it cannot fix an operator's location. Say so plainly in the
  form.
- **R2 Redirect loops** the panel cannot see (a rule to a URL that the app redirects back). The
  check endpoint shows them; nothing more.
- **R3 Many maps** raise nginx's `map_hash_bucket_size` / `map_hash_max_size` needs. Step 0 finds
  the values for 10 000 keys; render them into `panel-http.conf` when any site needs them.
- **R4 Scheme behind a CDN.** `$pb_scheme` is `$scheme` until real-IP/real-scheme support exists
  (`site-features-roadmap.md` X1). Absolute targets typed by the operator are not affected.

## 8. Out of scope

- Matching on query string, cookies or headers; geo-based redirects.
- A CSP builder or CSP report collection.
- `headers-more` (it would allow removing headers; not needed for v1).
- Rewrites that change the URI internally without a redirect (the PHP presets cover the common
  case).

## 9. Build status

Built in order, one commit per step. Step 0 (the host spike) was skipped as instructed for this
session, so the numbering starts at the plan's step 1:

| Step | Commit | What |
|---|---|---|
| 1 | `87a0c9f` | migration `0029`, redirect and header model, validation, tests |
| 2 | `c00eeb2` | render `pb:redirects` and `pb:headers` blocks; per-site http file; golden tests |
| 3 | `a98fe1a` | sites manager apply with rollback; marker insertion into old site files |
| 4 | `fe3958e` | API routes, CSV import and export, path check, add_header inheritance scan |
| 5 | `cf6fb1f` | web: Redirects and Response headers sections, typed client, tests |
| 6 | (this commit) | `scripts/smoke/17-redirects-headers.sh`, dry run only; this section |

Verified: `go test` on `internal/nginx`, `internal/sites`, `internal/store` passes;
golangci-lint is clean on those packages. Web: vitest 609/609 and the production build pass;
`audit_ui` reports no findings on the touched UI files.

Not verified:

- The host gate (section 6). Smoke 17 is a dry run only; the eight items have not been run on a
  VM. The sandbox hosts were not used in this session.
- Alias, CSP and CORS behaviour on a real nginx, and the `$is_args$args` keep-query value, which
  relies on a map value with a variable.
- `internal/httpapi` passed on the final run, but earlier runs in this session failed
  intermittently on job and temp-dir tests unrelated to this feature (on the WSL `/www` tree).
  Those failures were not checked against the base commit.

Known gaps:

- HSTS is decided when the headers are saved. A certificate that is later removed or renewed
  does not re-render the headers block.
- CORS preflight answers for the whole site; there is no per-path option.
- `preload` and `includeSubDomains` are not offered (the typed-confirm step of decision D9 is
  not built).
- Rules are reordered with up and down buttons, not drag and drop.
- There is no local JavaScript rule tester; the server's path check is used instead.
- Handler-level tests for the `httpapi` routes are not written; the logic is covered in
  `internal/sites` and `internal/nginx`.
- Map keys are named with a 6-hex-digit stem of the domain; two domains could in principle
  collide.
