#!/bin/sh
# Smoke 11: panel configuration backups and restore, end to end, against a VM
# the panel is installed on. Plan: docs/design/backups-plan.md §6.
#
#   SMOKE_HOST=root@10.0.0.5 sh scripts/smoke/11-backups.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/11-backups.sh   # print the plan only
#
# It checks, in order: a passphrase can be set; `pbp backup panel` writes an
# archive and its keyring file; neither secret.key nor a private key is readable
# in the archive; `pbp restore panel` is refused while the panel runs; with the
# panel stopped it puts a changed file back and drops a later one; a run started
# from the API succeeds; a damaged archive fails verification.
#
# THE VM MUST BE DISPOSABLE. The restore replaces the panel's database with the
# one in the archive the script has just taken, so anything changed in the panel
# between the two is lost, and everyone is signed out. It passes --keep-network,
# so the bind address and firewall stay as they are. Setting the passphrase adds
# a new current key; older archives keep the passphrase they were made with.
#
# Not covered here, to do by hand (plan §6, items 9 and 10): a restore onto a
# freshly provisioned host without --keep-network, and a reboot after it.
#
# Environment:
#   SMOKE_HOST                user@host of the VM; the user must be root
#   SMOKE_PASSWORD            admin password. When unset the script runs
#                             `panel reset-password` on the VM.
#   SMOKE_USER                admin username (default admin)
#   SMOKE_SSH_OPTS            extra ssh options
#   SMOKE_BACKUP_PASSPHRASE   passphrase to set; letters, digits and spaces only
#   SMOKE_BACKUP_WAIT         seconds to wait for a job (default 180)
#
# Needs python3 on the workstation and on the VM.

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
SMOKE_BACKUP_PASSPHRASE=${SMOKE_BACKUP_PASSPHRASE:-smoke backups passphrase}
SMOKE_BACKUP_WAIT=${SMOKE_BACKUP_WAIT:-180}
PANEL=/www/panel/bin/pbp
MARKDIR=/www/panel/nginx/includes/smoke-backups.test

smoke_init
host=$(vm_host)
port=
pass=

# jsonpy EXPR: evaluate a python expression over the last API answer, as `d`.
jsonpy() {
	python3 -c "import json,sys; d=json.load(open(sys.argv[1])); print($1)" "$SMOKE_TMP/last.json" 2>/dev/null
}

archives() { api_call GET "$host" "$port" /api/backups/archives >/dev/null; }

# archive_field NAME FIELD: one field of the archive with that file name.
archive_field() {
	jsonpy "next((a['$2'] for a in d['archives'] if a['name']=='$1'), '')"
}

verified() {
	archives
	[ -n "$(archive_field "$1" verify_result)" ]
}

# new_archive: exits 0 when a good archive not named in $known is listed.
new_archive() {
	archives
	fresh=$(jsonpy "next((a['name'] for a in d['archives'] if a['status'] in ('ok','warnings') and a['name'] not in '$known'.split()), '')")
	[ -n "$fresh" ]
}

panel_up() {
	[ "$(api_login "$host" "$port" "$SMOKE_USER" "$pass")" = 200 ]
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

# --- 1. passphrase and a first backup -----------------------------------------
step 1 "backup: set a passphrase, run pbp backup panel"
assert_http "PUT /api/backups/key" 200 "$(api_call PUT "$host" "$port" /api/backups/key \
	"{\"passphrase\":\"$SMOKE_BACKUP_PASSPHRASE\",\"confirm\":\"$SMOKE_BACKUP_PASSPHRASE\"}")"
key_id=$(jsonpy "d['key']['id']")
assert_not_equal "the key has an id" "" "$key_id"
vm "mkdir -p $MARKDIR && echo '# before' > $MARKDIR/marker.conf"
out=$(vm "$PANEL backup panel" 2>&1)
archive=$(printf '%s\n' "$out" | sed -n 's/^\(ok\|warnings\): \(.*\.pbk\)$/\2/p' | tail -n 1)
assert_not_equal "pbp backup panel reports an archive" "" "$archive"
dir=$(dirname "$archive")
name=$(basename "$archive")
assert_ok "the archive exists and is mode 0600" vm "test \"\$(stat -c %a $archive)\" = 600"
assert_ok "its keyring file exists" vm "test -s $dir/keyring/$key_id.age"

# --- 2. nothing secret is readable in the archive -----------------------------
step 2 "encryption: secret.key and a private key are not readable in the archive"
assert_equal "secret.key bytes are not in the archive" clean \
	"$(vm "python3 -c 'import sys; k=open(sys.argv[1],\"rb\").read(); print(\"leak\" if k in open(sys.argv[2],\"rb\").read() else \"clean\")' /www/panel/data/secret.key $archive")"
assert_equal "a private key line is not in the archive" clean \
	"$(vm "f=\$(grep -rl 'PRIVATE KEY' /www/panel/ssl | head -n 1); l=\$(sed -n 2p \"\$f\"); if [ -z \"\$l\" ]; then echo no-key; elif grep -qF -- \"\$l\" $archive; then echo leak; else echo clean; fi")"

# --- 3. restore ---------------------------------------------------------------
step 3 "restore: refused while running; with the panel stopped it puts files back"
vm "echo '# after' > $MARKDIR/marker.conf; echo '# later' > $MARKDIR/later.conf"
restore_cmd="printf '%s\n' '$SMOKE_BACKUP_PASSPHRASE' | $PANEL restore panel $archive --keep-network"
assert_contains "restore is refused while the panel runs" "the panel is running" "$(vm "$restore_cmd" 2>&1)"
assert_equal "the refused restore changed nothing" "# after" "$(vm "cat $MARKDIR/marker.conf")"
vm 'systemctl stop panel'
out=$(vm "$restore_cmd" 2>&1)
assert_contains "restore reports success" "The panel is started." "$out"
assert_equal "the changed file is back" "# before" "$(vm "cat $MARKDIR/marker.conf")"
assert_ok "the later file is gone" vm "test ! -e $MARKDIR/later.conf"
assert_ok "what was replaced is kept aside" vm \
	"test -f \$(ls -d /www/panel/data/pre-restore-* | tail -n 1)/nginx/includes/smoke-backups.test/later.conf"
assert_ok "nginx -t passes when nginx is installed" vm \
	"test ! -x /www/panel/nginx/current/sbin/nginx || /www/panel/nginx/current/sbin/nginx -t -c /www/panel/nginx/nginx.conf"
if wait_until 60 "the restored panel to accept the old password" panel_up; then
	_pass "login with the same password after the restore"
else
	_fail "login with the same password after the restore" "the panel did not accept it within 60s"
fi
archives
assert_equal "the archive restored from is still listed as good" ok "$(archive_field "$name" status)"

# --- 4. a run from the API ----------------------------------------------------
step 4 "run: POST /api/backups/run produces a new good archive"
known=$(jsonpy "' '.join(a['name'] for a in d['archives'])")
fresh=
assert_http "POST /api/backups/run" 202 "$(api_call POST "$host" "$port" /api/backups/run)"
if wait_until "$SMOKE_BACKUP_WAIT" "a new archive" new_archive; then
	_pass "a new good archive is listed"
else
	_fail "a new good archive is listed" "none within ${SMOKE_BACKUP_WAIT}s"
fi

# --- 5. a damaged archive fails verification ----------------------------------
step 5 "verify: a good archive passes; one flipped byte fails"
id=$(archive_field "$fresh" id)
assert_http "POST verify" 202 "$(api_call POST "$host" "$port" "/api/backups/archives/$id/verify")"
wait_until "$SMOKE_BACKUP_WAIT" "the check to finish" verified "$fresh"
archives
assert_equal "the fresh archive verifies" ok "$(archive_field "$fresh" verify_result)"

# The newest archive is the one damaged: the run in step 4 is the same day's
# newer one, so retention has already removed the archive of step 1.
verify_failed() {
	archives
	[ "$(archive_field "$1" verify_result)" = failed ]
}
vm "python3 -c 'import sys; p=sys.argv[1]; b=bytearray(open(p,\"rb\").read()); b[len(b)//2]^=1; open(p,\"wb\").write(b)' $dir/$fresh"
assert_http "POST verify of the damaged archive" 202 \
	"$(api_call POST "$host" "$port" "/api/backups/archives/$id/verify")"
wait_until "$SMOKE_BACKUP_WAIT" "the check to fail" verify_failed "$fresh"
archives
assert_equal "the damaged archive fails verification" failed "$(archive_field "$fresh" verify_result)"
assert_http "DELETE the damaged archive" 200 "$(api_call DELETE "$host" "$port" "/api/backups/archives/$id")"
assert_ok "its file is gone" vm "test ! -e $dir/$fresh"

vm "rm -rf $MARKDIR"
smoke_finish
