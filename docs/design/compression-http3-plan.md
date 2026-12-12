# Brotli and zstd compression, and HTTP/3 that browsers actually use: plan

Status: **built on the branch, not run on a host.** Steps 1–5 are committed (`65e53f8`, `2d4d3f7`,
`dc40874`, `657520b`, and the smoke commit). Unproven: the builder image compile, a real HTTP/3
request (`curl --http3`), the zstd soak, and the host gate `scripts/smoke/19-compression-http3.sh`
(dry-run only). Not built: per-site compression off (D7), HTTPS DNS hint (D11), capability reporting
to the form. Decisions remain unratified. No migration (settings live in the existing
`nginx_settings` JSON and in the per-site cache/headers rows).

Written after reading the nginx build (`internal/nginx/builder.Dockerfile`, `builder.go`,
`prebuilt.go` `RecipeID`, `docs/design/prebuilt-runtimes.md`), the module loaders
(`internal/waf/render.go` `ModuleFile`, `internal/waf/openappsec.go`, `Paths.WAFMainDir`,
`panel-main.conf`), the HTTP settings form (`internal/nginx/settings.go` `HTTPSettings`,
`httpIncludeTemplate`), the TLS include (`tlsIncludeTemplate`) and the firewall's web ports
(`internal/firewall/render.go:148`).

## 1. Goal

Two halves, both about the bytes on the wire:

**A. Compression.** Serve Brotli to browsers that accept it (all current ones), zstd to the ones
that ask for it (current Chrome and Firefox), and gzip to the rest, with sensible levels and
types, and serve precompressed `.br` / `.gz` / `.zst` files next to static assets when a build
step produced them.

**B. HTTP/3.** Make the HTTP/3 the panel already turns on reachable: browsers learn about it from
an `Alt-Svc` header, which the panel never sends. Add the QUIC tuning that matters, and a way to
check that a site really answers over HTTP/3.

## 2. Current state

- **Compression is gzip only**: `gzip on|off` from the Nginx settings form, `gzip_min_length
  1024`, a fixed `gzip_types` list, level not set (nginx default 1). `--with-http_gzip_static_module`
  is built, but `gzip_static` is not turned on anywhere.
- **No Brotli or zstd module** in the build. `libbrotli-dev` is already installed in the builder
  image (the open-appsec attachment links it), so the Brotli module adds no new build package.
  zstd needs `libzstd-dev`.
- **Dynamic modules** already exist as a pattern: ModSecurity and the open-appsec attachment are
  `--add-dynamic-module` / installed into `modules/`, loaded by `load_module` lines that the WAF
  writes into files under `WAFMainDir`, included from `panel-main.conf`. A build with
  `--with-compat` keeps module ABI checks sane.
- **HTTP/3 is on but invisible.** `tls.conf` has `listen 443 quic`, `listen [::]:443 quic`,
  `http3 on`, and the firewall opens `udp/443` (`webPorts`). But **no `Alt-Svc` header** is sent
  anywhere (`grep -rn Alt-Svc internal` is empty). A browser only tries HTTP/3 after an
  `Alt-Svc: h3=":443"` response (or an HTTPS DNS record, which the panel does not manage), so in
  practice every visitor uses HTTP/2 today.
- **No `reuseport`** on the QUIC listeners, on purpose (the comment in `tlsIncludeTemplate`: nginx
  allows it on one `listen` per address:port in the whole config). Without it, QUIC packets for
  one connection can reach a worker that does not own it when there is more than one worker;
  nginx handles this with its own packet routing (eBPF on Linux when `quic_bpf on` is set).
- **The recipe ID** (`RecipeID`) changes when the build recipe changes, so adding modules means a
  new build for every host and a new prebuilt package from CI.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Brotli module | **google/ngx_brotli** as two dynamic modules (`ngx_http_brotli_filter_module.so`, `ngx_http_brotli_static_module.so`), pinned to a commit, linked against the system libbrotli. It is the de-facto standard |
| D2 | zstd module | **tokers/zstd-nginx-module**, dynamic, pinned to a tag, **off by default** behind its own switch. It is less widely deployed than Brotli; step 0 runs a short soak before it becomes default-on. Built either way, so turning it on needs no rebuild |
| D3 | Loading | A new file `<nginx>/modules.conf` with the `load_module` lines, rendered from the settings (only modules that are on), included from `panel-main.conf` like the WAF loader. A build without the module files (old build) renders no line and the form says "needs a newer nginx build" |
| D4 | Levels | Dynamic compression: **Brotli 4, zstd 3, gzip 5**. These are the usual CPU/size sweet spots for on-the-fly compression; levels above 6 (Brotli) cost a lot of CPU for little gain on dynamic responses. Each is a field (1–11 / 1–19 / 1–9) |
| D5 | Types | One shared list for all three, editable, default: the current `gzip_types` plus `application/manifest+json`, `application/wasm`, `font/ttf`, `font/otf`, `image/x-icon`, `application/vnd.ms-fontobject`. Already compressed types (images, woff2, video, zip) are never added |
| D5b | Preference order | When a client accepts several, nginx's filters run in module order. Load order decides it; step 0 confirms which one wins and pins the order to **zstd > br > gzip** (zstd only if on) by the order of the `load_module` lines |
| D6 | Precompressed files | `gzip_static on`, `brotli_static on`, `zstd_static on` (when on) as one switch "serve precompressed files" in the form, default **on**: it costs one `stat` per request for a file that does not exist, and saves CPU for sites with a build step |
| D7 | Per site | Global settings by default; a per-site **off** switch for compression (needed for some streaming/SSE proxies that buffer badly) in the headers section's form. No per-site levels in v1 |
| D8 | Alt-Svc | `add_header Alt-Svc 'h3=":443"; ma=86400' always;` **in `tls.conf`**, so every site with a certificate advertises it; a global switch to turn HTTP/3 off removes the quic listens and the header together. Note the headers plan's inheritance trap: `tls.conf` is server level, so locations with their own `add_header` (challenge page) do not send it, which is harmless |
| D9 | QUIC tuning | `quic_retry on` (address validation, protects against spoofed-source amplification) behind a switch default **off** until step 0 measures its cost; `quic_gso on` (fewer syscalls, needs kernel support, measured in step 0); `quic_bpf on` in `panel-main.conf` when `worker_processes` is not 1 (Linux only, needs CAP_BPF/root master, which it has). `ssl_early_data` (0-RTT) **stays off**: replay risk for non-idempotent requests |
| D10 | Checking HTTP/3 | The panel cannot use curl's HTTP/3 (not guaranteed to be built with it). Add a small QUIC probe to the "check" endpoint from the headers plan using `quic-go` (`http3.RoundTripper`) against `127.0.0.1:443` with the site's SNI. If adding quic-go as a dependency is refused, the check reports Alt-Svc presence and UDP 443 reachability only |
| D11 | HTTPS DNS record | Out of scope (the panel does not manage DNS), but the TLS section shows the record an operator can add: `HTTPS 1 . alpn="h3,h2"` |

## 4. Design

### 4.1 Build (`internal/nginx/builder.Dockerfile`, `builder.go`)

- Fetch ngx_brotli at a pinned commit with submodules **disabled** (use the system libbrotli via
  its `config` that honours `NGX_BROTLI_STATIC_MODULE_ONLY`/system lib; step 0 confirms the
  flags), and zstd-nginx-module at a pinned tag; add `libzstd-dev` to the apt line.
- `--add-dynamic-module=/build/ngx_brotli --add-dynamic-module=/build/zstd-nginx-module`.
- Post-build checks next to the existing ones (`test -f "$P/modules/…so"` for each, and
  `nginx -t` with all `load_module` lines on in a scratch config).
- The new module files are part of the build directory, so swap/rollback keep working unchanged.
- `RecipeID` changes; CI's prebuilt workflow picks this up with no code change.

### 4.2 Settings (`internal/nginx/settings.go`)

`HTTPSettings` gains `Compression{GzipLevel, Brotli bool, BrotliLevel, Zstd bool, ZstdLevel,
Types []string, Static bool}` and `HTTP3{Enabled, Retry, GSO bool}`, with defaults from D4–D9 and
`Validate` covering ranges and MIME syntax. The existing `Gzip` bool stays and keeps meaning
"gzip on". The stored JSON gains fields; missing fields take defaults, so no migration.

### 4.3 Rendering

- `panel-main.conf`: `include <nginx>/modules.conf;` and `quic_bpf on;` when it applies.
- `panel-http.conf`: the three compression blocks from the settings.
- `tls.conf`: listens and `http3 on` only when HTTP/3 is enabled; `Alt-Svc`; `quic_retry`,
  `quic_gso`. Changing these re-renders every site's `pb:tls` block in one apply (the TLS
  manager already knows how to re-render all sites).
- Per-site compression off: `gzip off; brotli off; zstd off;` in the site's `pb:headers` block
  (headers plan) or, if that plan is not built yet, a small `pb:compress` block.

### 4.4 API and UI

No new routes: `GET/PUT /api/nginx/settings` carries the new fields. The Nginx page's settings
form gets a **Compression** card (three algorithms, levels, types, precompressed switch) and an
**HTTP/3** card (switch, retry, GSO, and a per-site status list: certificate yes/no, Alt-Svc
sent, probe result). The site TLS section shows the HTTPS DNS record hint. Ingot components,
`audit_ui`.

## 5. Steps

### Step 0: spike on the sandbox
Build nginx with both modules by hand in the builder image; confirm the build flags against
system libbrotli; check which encoding wins for `Accept-Encoding: gzip, br, zstd`; measure CPU per
request and size for a 200 KB HTML page at the chosen levels (wrk); confirm Alt-Svc makes Chrome
switch to h3 (DevTools protocol column) and that `curl --http3` from a client with it works;
measure `quic_retry` handshake cost and `quic_gso` support on the sandbox kernel; run 30 minutes
of mixed traffic with zstd on and check the error log.

### Step 1: build recipe + checks; local build on the sandbox succeeds; RecipeID changes

### Step 2: settings fields, validation, render, golden tests (`testdata/panel-http-*.golden`,
`tls-*.golden`)

### Step 3: modules.conf loader with the old-build fallback

### Step 4: UI cards and the probe (D10)

### Step 5: host gate and docs

## 6. Host gate (`scripts/smoke/19-compression-http3.sh`)

1. `curl -H 'Accept-Encoding: br' -I` → `Content-Encoding: br`; `zstd` (switch on) → `zstd`;
   `gzip` → `gzip`; none → identity.
2. A `style.css` with `style.css.br` next to it → served precompressed (check `Content-Length`
   equals the `.br` file size).
3. An image → not compressed.
4. A site with a certificate sends `Alt-Svc`; `curl --http3` (from the gate's client build) gets
   200; the panel's probe says OK.
5. HTTP/3 switched off → no quic listen in `ss -ulnp`, no Alt-Svc.
6. Rollback to the previous nginx build (without modules) → `modules.conf` renders empty, nginx
   starts, the form says a newer build is needed.
7. Per-site compression off → no `Content-Encoding` for that site only.

## 7. Risks

- **R1 zstd module maturity.** Off by default (D2); the soak in step 0 decides whether that
  changes.
- **R2 CPU.** Brotli at high levels on dynamic responses can triple CPU per request. Defaults
  are conservative; the form shows the trade-off.
- **R3 BREACH.** Compressing responses that mix secrets and attacker-controlled input over TLS is
  the BREACH class. It is not new (gzip is already on) and not made worse by Brotli; mitigations
  are in the app. Mention in the docs, no product change.
- **R4 UDP blocked upstream.** Some networks drop UDP/443; browsers fall back to h2 by themselves.
  The probe runs on loopback, so it proves nginx, not the path from the internet; the UI says so.
- **R5 Module pin drift.** Third-party modules must be re-checked on every nginx version bump;
  the post-build `nginx -t` with all modules loaded is the guard.

## 8. Out of scope

- HTTPS/SVCB DNS record management.
- Brotli/zstd for proxied responses that are already compressed by the backend (nginx passes them
  through as is).
- A build-time precompression step for sites (that is the site's own build).
- HTTP/3 for the panel's own listener.
