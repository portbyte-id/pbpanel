#!/bin/sh
# Smoke 22: the disk usage explorer, end to end, against a VM the panel is
# installed on. Plan: docs/design/disk-usage-plan.md.
#
#   SMOKE_HOST=root@10.0.0.5 sh scripts/smoke/22-disk-usage.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/22-disk-usage.sh   # print the plan only
#
# It checks, in order: the mount list; that a scan of SMOKE_DISK_ROOT runs as a
# job and finishes; that the stored tree's total matches `du -sx` on the VM (the
# independent oracle, allocated blocks, one filesystem); the owner table; that a
# second scan is needed before growth answers; the refusal of a relative root and
# of a virtual filesystem; that a cleanup with a stale preview is refused and
# removes nothing.
#
# It does NOT run any cleanup: a cleanup deletes files, and the preview-then-run
# path is covered by the Go tests. The only writes are two scans, which are
# stored in the panel's database and removed when the panel's history is trimmed.
#
# Environment:
#   SMOKE_HOST          user@host of the VM; the user must be root
#   SMOKE_PASSWORD      admin password. When unset the script runs
#                       `panel reset-password` on the VM, which signs everyone out.
#   SMOKE_USER          admin username (default admin)
#   SMOKE_SSH_OPTS      extra ssh options
#   SMOKE_DISK_ROOT     folder to scan (default /usr: one filesystem, a few seconds)
#   SMOKE_SCAN_WAIT     seconds to wait for a scan to finish (default 300)
#
# Needs python3 on the workstation, to read the JSON the panel answers.

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
SMOKE_DISK_ROOT=${SMOKE_DISK_ROOT:-/usr}
SMOKE_SCAN_WAIT=${SMOKE_SCAN_WAIT:-300}
PANEL=/www/panel/bin/pbp

smoke_init
host=$(vm_host)
port=
pass=

# jsonpy EXPR: evaluate a python expression over the last API answer, as `d`.
jsonpy() {
	python3 -c "import json,sys; d=json.load(open(sys.argv[1])); print($1)" "$SMOKE_TMP/last.json" 2>/dev/null
}

# scan_done: exits 0 when a finished scan of the root is listed.
scan_done() {
	api_call GET "$host" "$port" "/api/disk/scans?root=$SMOKE_DISK_ROOT" >/dev/null
	[ "$(jsonpy "len([s for s in d['scans'] if s['status']=='done' and s['root']=='$SMOKE_DISK_ROOT'])")" -ge 1 ]
}

# --- 0. preflight -------------------------------------------------------------
step 0 "preflight: panel up, login"
assert_equal "panel.service is active (systemctl)" active "$(vm 'systemctl is-active panel' 2>/dev/null)"
port=$(vm "$PANEL info" 2>/dev/null | sed -n 's/^ *port  *\([0-9][0-9]*\).*/\1/p' | head -n 1)
[ "$SMOKE_DRY_RUN" = 1 ] && port=8443
assert_not_equal "panel info reports a port" "" "$port"

pass=${SMOKE_PASSWORD:-}
if [ -z "$pass" ]; then
	reset_out=$(vm "$PANEL reset-password" 2>&1)
	[ "$SMOKE_DRY_RUN" = 1 ] && reset_out="    DRYRUNNEWPASSWORD"
	pass=$(printf '%s\n' "$reset_out" | sed -n 's/^ *\([A-Za-z0-9]\{12,\}\) *$/\1/p' | head -n 1)
fi
assert_not_equal "an admin password is available" "" "$pass"
assert_http "login" 200 "$(api_login "$host" "$port" "$SMOKE_USER" "$pass")"

# --- 1. mounts ----------------------------------------------------------------
step 1 "mounts: the root filesystem is listed with its use"
assert_http "GET /api/disk/mounts" 200 "$(api_call GET "$host" "$port" /api/disk/mounts)"
assert_equal "the root filesystem is listed" 1 \
	"$(jsonpy "len([m for m in d['mounts'] if m['path']=='/'])")"

# --- 2. a scan runs as a job and finishes -------------------------------------
step 2 "scan: $SMOKE_DISK_ROOT runs in the background and finishes"
assert_http "POST /api/disk/scans" 202 \
	"$(api_call POST "$host" "$port" /api/disk/scans "{\"root\":\"$SMOKE_DISK_ROOT\"}")"
assert_http "a relative root is refused" 422 \
	"$(api_call POST "$host" "$port" /api/disk/scans '{"root":"usr"}')"
assert_http "/proc is refused as a root" 422 \
	"$(api_call POST "$host" "$port" /api/disk/scans '{"root":"/proc"}')"
if wait_until "$SMOKE_SCAN_WAIT" "a finished scan of $SMOKE_DISK_ROOT" scan_done; then
	_pass "a finished scan of the root is listed"
else
	_fail "a finished scan of the root is listed" "no done scan of $SMOKE_DISK_ROOT within ${SMOKE_SCAN_WAIT}s"
fi
api_call GET "$host" "$port" "/api/disk/scans?root=$SMOKE_DISK_ROOT" >/dev/null
SCAN_ID=$(jsonpy "[s['id'] for s in d['scans'] if s['status']=='done' and s['root']=='$SMOKE_DISK_ROOT'][0]")
assert_not_equal "the finished scan has an id" "" "$SCAN_ID"

# --- 3. the stored total matches du on the VM ---------------------------------
step 3 "tree: the scan's total matches du -sx on the VM"
assert_http "GET /api/disk/scans/$SCAN_ID/tree" 200 \
	"$(api_call GET "$host" "$port" "/api/disk/scans/$SCAN_ID/tree?path=$SMOKE_DISK_ROOT&depth=1")"
got=$(jsonpy "d['node']['bytes']")
want=$(vm "du -sxB1 $SMOKE_DISK_ROOT 2>/dev/null | cut -f1" | tr -d ' \r')
within=$(python3 -c "import sys; g,w=float(sys.argv[1]),float(sys.argv[2]); print('yes' if w>0 and abs(g-w)/w<0.05 else 'no')" "$got" "$want" 2>/dev/null)
assert_equal "tree total is within 5% of du -sxB1 (got $got, du $want)" yes "$within"

# --- 4. owners ----------------------------------------------------------------
step 4 "owners: the owner table is served"
assert_http "GET /api/disk/scans/$SCAN_ID/owners" 200 \
	"$(api_call GET "$host" "$port" "/api/disk/scans/$SCAN_ID/owners")"
assert_not_equal "the owner table has rows" 0 "$(jsonpy "len(d['owners'])")"

# --- 5. growth needs two finished scans ---------------------------------------
step 5 "growth: a second finished scan is needed before growth answers"
assert_http "GET /api/disk/growth with one finished scan" 409 \
	"$(api_call GET "$host" "$port" "/api/disk/growth?root=$SMOKE_DISK_ROOT")"
assert_http "a relative growth root is refused" 422 \
	"$(api_call GET "$host" "$port" "/api/disk/growth?root=usr")"

# --- 6. cleanup previews and a stale refusal ----------------------------------
step 6 "cleanup: previews are listed; a stale preview is refused and removes nothing"
assert_http "GET /api/disk/cleanup" 200 "$(api_call GET "$host" "$port" /api/disk/cleanup)"
assert_http "a stale expected count is refused (409)" 409 \
	"$(api_call POST "$host" "$port" /api/disk/cleanup/rotated-logs '{"expect_count":999999999,"expect_bytes":0}')"
assert_http "an unknown cleanup is refused" 404 \
	"$(api_call POST "$host" "$port" /api/disk/cleanup/no-such-action '{"expect_count":0,"expect_bytes":0}')"

# --- 7. the panel is still up -------------------------------------------------
step 7 "after: the panel still serves"
assert_equal "panel.service is still active (systemctl)" active "$(vm 'systemctl is-active panel' 2>/dev/null)"
assert_http "GET /api/disk/mounts still answers" 200 "$(api_call GET "$host" "$port" /api/disk/mounts)"

smoke_finish
