#!/bin/sh
# Smoke 19: compression (Brotli, zstd, gzip, precompressed files) and HTTP/3
# end to end, against a VM the panel is installed on. Plan: docs/design/compression-http3-plan.md section 6.
#
#   SMOKE_HOST=root@203.0.113.7 \
#   COMP_SMOKE_SITE=comp-smoke.example.com \
#   COMP_SMOKE_DOCROOT=/var/www/comp-smoke \
#   SMOKE_PASSWORD=... \
#   sh scripts/smoke/19-compression-http3.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/19-compression-http3.sh   # print the plan only
#
# Needs a site that already exists on the panel with a certificate (HTTPS on
# port 443), and whose document root is COMP_SMOKE_DOCROOT on the VM. The script
# writes a CSS file, its .gz/.br/.zst siblings and a PNG into that root, and
# removes them at the end. It changes the compression and HTTP/3 settings and
# puts the saved ones back.
#
# Environment (required):
#   SMOKE_HOST          user@host of the VM (unless SMOKE_DRY_RUN=1)
#   COMP_SMOKE_SITE     an HTTPS site on the panel, with a certificate
#   COMP_SMOKE_DOCROOT  that site's document root on the VM
# Environment (optional):
#   SMOKE_USER          admin username (default admin)
#   SMOKE_PASSWORD      admin password; when unset the script resets it on the VM
#   SMOKE_PANEL_PORT    panel port (default 8443)
#   SMOKE_PANEL_BIN     panel binary on the VM (default /usr/local/bin/pb-panel)
#   SMOKE_SSH_OPTS      extra ssh options, as in the other smokes
#   SMOKE_CURL_H3       a curl binary built with HTTP/3 (ngtcp2 or quiche). When
#                       unset, check 4 says the HTTP/3 request was not exercised.
#
# Independent oracle: what is served is read by curl from the workstation;
# what listens on UDP 443 is read by ss on the VM. The panel's own HTTP/3 status
# is compared with them, never trusted alone.
#
# Not proven by this script on its own: that a real browser negotiates h3 from
# the internet (the probe runs on loopback on the VM), and rollback to a build
# without the modules (check 6, by hand).

set -u
set +x
here=${COMP_SMOKE_DIR:-$(cd "$(dirname "$0")" && pwd)}
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
SMOKE_PASSWORD=${SMOKE_PASSWORD:-}
PORT=${SMOKE_PANEL_PORT:-8443}
SITE=${COMP_SMOKE_SITE:-}
DOCROOT=${COMP_SMOKE_DOCROOT:-}
PANEL=${SMOKE_PANEL_BIN:-/usr/local/bin/pb-panel}

if [ "$SMOKE_DRY_RUN" != 1 ] && { [ -z "$SITE" ] || [ -z "$DOCROOT" ]; }; then
	log "COMP_SMOKE_SITE and COMP_SMOKE_DOCROOT are required (or set SMOKE_DRY_RUN=1)"
	exit 2
fi
[ -z "$SITE" ] && SITE=comp-smoke.example.com
[ -z "$DOCROOT" ] && DOCROOT=/var/www/comp-smoke

smoke_init
host=$(vm_host)

last_body() { cat "$SMOKE_TMP/last.json" 2>/dev/null; }

# served_headers URL [curl args...]: the response headers, or nothing when the
# connection failed.
served_headers() {
	_u=$1
	shift
	if [ "$SMOKE_DRY_RUN" = 1 ]; then return 0; fi
	curl -sk -o /dev/null -D - --max-time 10 "$@" "$_u" 2>/dev/null | tr -d '\r'
}

# header_value NAME HEADERS: the value of one header line, case-insensitively.
header_value() {
	printf '%s\n' "$2" | sed -n "s/^$1:[[:space:]]*//Ip" | head -n 1
}

# udp443_count: how many sockets the VM has bound to UDP port 443.
udp443_count() {
	if [ "$SMOKE_DRY_RUN" = 1 ]; then printf '1'; return 0; fi
	vm "ss -uln | awk '\$5 ~ /:443\$/' | wc -l" 2>/dev/null | tr -d ' \r'
}

# ---- 0. prerequisites ---------------------------------------------------------
step 0 "prerequisites: the VM, the panel, the site, a login"
assert_ok "the site answers on HTTPS" curl -sk -o /dev/null --max-time 10 --resolve "$SITE:443:$host" "https://$SITE/"
if [ -z "$SMOKE_PASSWORD" ]; then
	reset_out=$(vm "$PANEL reset-password" 2>&1)
	[ "$SMOKE_DRY_RUN" = 1 ] && reset_out="    DRYRUNNEWPASSWORD"
	SMOKE_PASSWORD=$(printf '%s\n' "$reset_out" | sed -n 's/^ *\([A-Za-z0-9]\{12,\}\) *$/\1/p' | head -n 1)
fi
assert_not_equal "an admin password is available" "" "$SMOKE_PASSWORD"
assert_http "log in on the panel port" 200 "$(api_login "$host" "$PORT" "$SMOKE_USER" "$SMOKE_PASSWORD")"

# Fixtures: a 4 KB CSS file with gzip, brotli and zstd siblings, and a PNG.
vm "mkdir -p $DOCROOT && head -c 4000 /dev/zero | tr '\\0' 'a' > $DOCROOT/style.css && gzip -9 -k -f $DOCROOT/style.css && brotli -f -k $DOCROOT/style.css; zstd -q -f -k $DOCROOT/style.css; head -c 2048 /dev/urandom > $DOCROOT/pixel.png"

# The saved settings, to put back at the end.
ORIG_SETTINGS=$SMOKE_TMP/settings.orig.json
api_call GET "$host" "$PORT" /api/nginx/settings >/dev/null
cp "$SMOKE_TMP/last.json" "$ORIG_SETTINGS" 2>/dev/null || true

# ---- 1. Accept-Encoding negotiation -------------------------------------------
step 1 "gzip, br and identity are negotiated per request; zstd once switched on"
h_br=$(served_headers "https://$SITE/style.css" --resolve "$SITE:443:$host" -H 'Accept-Encoding: br')
assert_contains "Accept-Encoding: br gets br" "br" "$(header_value Content-Encoding "$h_br")"
h_gz=$(served_headers "https://$SITE/style.css" --resolve "$SITE:443:$host" -H 'Accept-Encoding: gzip')
assert_contains "Accept-Encoding: gzip gets gzip" "gzip" "$(header_value Content-Encoding "$h_gz")"
h_id=$(served_headers "https://$SITE/style.css" --resolve "$SITE:443:$host")
assert_equal "no Accept-Encoding gets identity" "" "$(header_value Content-Encoding "$h_id")"
# zstd is off by default (plan D2): switch it on for this check, then restore.
assert_http "settings save with zstd on" 200 "$(api_call PUT "$host" "$PORT" /api/nginx/settings "$(sed 's/"zstd":false/"zstd":true/' "$ORIG_SETTINGS")")"
h_zs=$(served_headers "https://$SITE/style.css" --resolve "$SITE:443:$host" -H 'Accept-Encoding: zstd')
assert_contains "Accept-Encoding: zstd gets zstd" "zstd" "$(header_value Content-Encoding "$h_zs")"

# ---- 2. precompressed files ---------------------------------------------------
step 2 "style.css with a style.css.br beside it is served precompressed"
h_pre=$(served_headers "https://$SITE/style.css" --resolve "$SITE:443:$host" -H 'Accept-Encoding: br')
want_len=$(vm "stat -c %s $DOCROOT/style.css.br" 2>/dev/null | tr -d ' \r')
assert_equal "Content-Length matches style.css.br" "$want_len" "$(header_value Content-Length "$h_pre" | tr -d ' ')"

# ---- 3. an image is not compressed --------------------------------------------
step 3 "an image is not compressed"
h_img=$(served_headers "https://$SITE/pixel.png" --resolve "$SITE:443:$host" -H 'Accept-Encoding: br, gzip, zstd')
assert_equal "image/png carries no Content-Encoding" "" "$(header_value Content-Encoding "$h_img")"

# ---- 4. Alt-Svc and HTTP/3 ----------------------------------------------------
step 4 "the site advertises HTTP/3 and UDP 443 is bound on the VM"
h_alt=$(served_headers "https://$SITE/" --resolve "$SITE:443:$host")
assert_contains "Alt-Svc advertises h3" 'h3=":443"' "$(header_value Alt-Svc "$h_alt")"
assert_not_equal "UDP 443 is bound on the VM" "0" "$(udp443_count)"
api_call GET "$host" "$PORT" /api/nginx/http3 >/dev/null
assert_contains "the panel's HTTP/3 status reports the site's Alt-Svc" 'h3=' "$(last_body)"
if [ -n "${SMOKE_CURL_H3:-}" ]; then
	h3_code=$("$SMOKE_CURL_H3" -sk -o /dev/null -w '%{http_code}' --http3-only --max-time 10 --resolve "$SITE:443:$host" "https://$SITE/" 2>/dev/null || true)
	assert_http "curl --http3 gets 200" 200 "$h3_code"
else
	log "  skip  curl --http3: SMOKE_CURL_H3 is not set, so the HTTP/3 request was not exercised"
fi

# ---- 5. global HTTP/3 switch --------------------------------------------------
step 5 "HTTP/3 off removes the QUIC listener and Alt-Svc together"
off_body=$(sed 's/"enabled":true/"enabled":false/' "$ORIG_SETTINGS")
assert_http "settings save with HTTP/3 off" 200 "$(api_call PUT "$host" "$PORT" /api/nginx/settings "$off_body")"
h_off=$(served_headers "https://$SITE/" --resolve "$SITE:443:$host")
assert_equal "no Alt-Svc with HTTP/3 off" "" "$(header_value Alt-Svc "$h_off")"
assert_equal "no UDP 443 listener with HTTP/3 off" "0" "$(udp443_count)"

# ---- 6. rollback without modules: by hand -------------------------------------
step 6 "rollback to a build without the modules"
log "  skip  needs a second nginx build kept on the VM; run it by hand (plan section 6, item 6)"

# ---- 7. per-site compression off: not built -----------------------------------
step 7 "per-site compression off"
log "  skip  not built yet (plan D7, listed as left in the report)"

# ---- restore and clean up -----------------------------------------------------
step 9 "restore the saved settings and remove the fixtures"
assert_http "settings restored" 200 "$(api_call PUT "$host" "$PORT" /api/nginx/settings "$(cat "$ORIG_SETTINGS" 2>/dev/null)")"
vm "rm -f $DOCROOT/style.css $DOCROOT/style.css.gz $DOCROOT/style.css.br $DOCROOT/style.css.zst $DOCROOT/pixel.png"

smoke_finish
