#!/bin/sh
# Smoke 14: the security checks against a VM the panel is installed on. Plan:
# docs/design/security-checks-plan.md §6.
#
#   SMOKE_HOST=root@10.0.0.5 sh scripts/smoke/14-security.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/14-security.sh   # print the plan only
#
# By default it changes nothing lasting on the host: a scan, the pending package
# count against apt-get's own, a listener it starts and stops, an accepted risk
# that expires, and a panel restart. The package index is refreshed by the scan.
#
# Two parts change the host and are off unless asked for:
#   SMOKE_SECURITY_SITE=domain  takes a baseline of that PHP site (replacing any
#                               it has), adds, edits and removes files under it.
#   SMOKE_SECURITY_APPLY=1      installs the pending security updates.
#
# The SSH fixes are deliberately not scripted: a wrong answer locks you out, and
# plan §6 item 4 needs a second session held open by a person. Unattended
# upgrades, the scheduled scan and the reboot (items 3, 8, 9) are by hand too.
#
# Environment:
#   SMOKE_HOST          user@host of the VM; the user must be root
#   SMOKE_PASSWORD      admin password. When unset the script runs
#                       `panel reset-password` on the VM.
#   SMOKE_USER          admin username (default admin)
#   SMOKE_SSH_OPTS      extra ssh options
#   SMOKE_SECURITY_PORT port for the test listener (default 8099); it must be
#                       closed to the internet or briefly exposed is acceptable
#   SMOKE_SECURITY_WAIT seconds to wait for a job (default 600)
#
# Needs python3 on the workstation and on the VM.

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
SMOKE_SECURITY_PORT=${SMOKE_SECURITY_PORT:-8099}
SMOKE_SECURITY_WAIT=${SMOKE_SECURITY_WAIT:-600}
SMOKE_SECURITY_SITE=${SMOKE_SECURITY_SITE:-}
SMOKE_SECURITY_APPLY=${SMOKE_SECURITY_APPLY:-0}
PANEL=/www/panel/bin/pbp

smoke_init
host=$(vm_host)
port=
pass=

# jsonpy EXPR: evaluate a python expression over the last API answer, as `d`.
jsonpy() {
	python3 -c "import json,sys; d=json.load(open(sys.argv[1])); print($1)" "$SMOKE_TMP/last.json" 2>/dev/null
}

overview() { api_call GET "$host" "$port" /api/security >/dev/null; }

# finding CHECK TEXT FIELD: a field of the first open finding of CHECK whose
# target, title or evidence holds TEXT. Empty when there is none.
finding() {
	jsonpy "next((f.get('$3','') for f in d['findings'] if f['check']=='$1' and '$2' in ' '.join([f['target'],f['title']]+(f['evidence'] or []))), '')"
}

job_done() {
	api_call GET "$host" "$port" /api/jobs >/dev/null
	state=$(jsonpy "next((j['state'] for j in (d['jobs'] if isinstance(d, dict) else d) if j['id']=='$1'), '')")
	case $state in succeeded | failed | canceled | interrupted) return 0 ;; *) return 1 ;; esac
}

# run_job DESCRIPTION METHOD PATH BODY: start a job and wait for it to succeed.
run_job() {
	assert_http "$1 starts" 202 "$(api_call "$2" "$host" "$port" "$3" "$4")"
	job=$(jsonpy "d['job']['id']")
	state=
	wait_until "$SMOKE_SECURITY_WAIT" "$1" job_done "$job"
	assert_equal "$1 succeeds" succeeded "$state"
}

scan() { run_job "scan of $1" POST /api/security/scan "{\"families\":[\"$1\"]}"; }

panel_up() { [ "$(api_login "$host" "$port" "$SMOKE_USER" "$pass")" = 200 ]; }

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

# --- 1. a fresh scan ----------------------------------------------------------
step 1 "scan: every family runs, and the package counts match apt-get"
run_job "a full scan" POST /api/security/scan '{}'
overview
assert_not_equal "a score is shown" None "$(jsonpy "d['score']")"
assert_equal "no family reports an error" "" "$(jsonpy "' '.join(f['family']+':'+f['error'] for f in d['families'] if f.get('error'))")"
# Phased updates are "kept back" by apt, so they are in neither count.
want=$(vm "apt-get -s -o Debug::NoLocking=1 upgrade --with-new-pkgs 2>/dev/null | grep -c '^Inst '")
assert_http "GET /api/security/updates" 200 "$(api_call GET "$host" "$port" /api/security/updates)"
assert_equal "pending packages match apt-get -s" "$want" "$(jsonpy "len(d['packages'] or [])")"

# --- 2. exposure --------------------------------------------------------------
step 2 "exposure: a new listener is found, and resolves when it stops"
p=$SMOKE_SECURITY_PORT
vm "systemd-run --quiet --unit=smoke-security-listener python3 -m http.server $p --bind 0.0.0.0 --directory /var/empty 2>/dev/null || systemd-run --quiet --unit=smoke-security-listener python3 -m http.server $p --bind 0.0.0.0 --directory /run/systemd/empty"
wait_until 15 "the listener" vm "ss -ltn | grep -q ':$p '"
scan exposure
overview
id=$(finding exposure.public_listener "$p" id)
assert_not_equal "a public listener on $p is reported" "" "$id"
assert_contains "it names the program" python "$(finding exposure.public_listener "$p" evidence)$(finding exposure.public_listener "$p" title)"

# --- 3. accepting a risk ------------------------------------------------------
step 3 "accept: an accepted finding leaves the score until it expires"
before=$(jsonpy "d['score']")
weight=$(jsonpy "{'critical':25,'high':10,'medium':4,'low':1,'info':0}.get('$(finding exposure.public_listener "$p" severity)', 0)")
expires=$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(seconds=75)).strftime("%Y-%m-%dT%H:%M:%SZ"))')
assert_http "accept without a reason is refused" 400 \
	"$(api_call POST "$host" "$port" "/api/security/findings/$id/accept" '{"reason":""}')"
assert_http "accept with a reason and expiry" 200 \
	"$(api_call POST "$host" "$port" "/api/security/findings/$id/accept" "{\"reason\":\"smoke\",\"expires_at\":\"$expires\"}")"
overview
assert_equal "it is listed as accepted" smoke "$(jsonpy "next((f['accepted']['reason'] for f in d['findings'] if f['id']==$id and f.get('accepted')), '')")"
# The score is capped at 0, so the difference shows only above it.
if [ "$SMOKE_DRY_RUN" != 1 ] && [ "${before:-0}" -gt 0 ]; then
	assert_equal "the score no longer counts it" "$((before + weight))" "$(jsonpy "d['score']")"
fi
[ "$SMOKE_DRY_RUN" = 1 ] || sleep 80
overview
assert_equal "the acceptance has expired" "" "$(jsonpy "next((f['accepted']['reason'] for f in d['findings'] if f['id']==$id and f.get('accepted')), '')")"

vm "systemctl stop smoke-security-listener"
scan exposure
overview
assert_equal "the listener's finding is resolved" "" "$(finding exposure.public_listener "$p" id)"

# --- 4. file integrity (opt in) -----------------------------------------------
if [ -n "$SMOKE_SECURITY_SITE" ]; then
	site=$SMOKE_SECURITY_SITE
	step 4 "integrity: changed, new and world-writable files of $site"
	assert_http "GET /api/security/integrity" 200 "$(api_call GET "$host" "$port" /api/security/integrity)"
	root=$(jsonpy "next((s['root'] for s in d['sites'] if s['site']=='$site'), '')")
	assert_not_equal "the site has a web root" "" "$root"
	up=$root/wp-content/uploads
	vm "test ! -e $root/smoke-sec.php && printf '<?php\n' > $root/smoke-sec.php && chown --reference=$root $root/smoke-sec.php && chmod 644 $root/smoke-sec.php"
	run_job "baseline" POST "/api/security/integrity/$site/baseline" '{}'
	made_uploads=$(vm "test -d $root/wp-content || echo yes")
	vm "mkdir -p $up && printf '<?php\n' > $up/smoke-sec.php && printf '// changed\n' >> $root/smoke-sec.php && printf 'x\n' > $root/smoke-sec.txt && chmod 666 $root/smoke-sec.txt && ln -s /etc/shadow $root/smoke-sec-link.php"
	scan integrity
	overview
	assert_not_equal "the edited script is reported" "" "$(finding integrity.php_changed smoke-sec.php id)"
	assert_not_equal "a script in uploads is reported" "" "$(finding integrity.php_in_uploads uploads/smoke-sec.php id)"
	assert_equal "the link to /etc/shadow is not read" "" "$(finding integrity.php_new smoke-sec-link.php id)"
	fix=$(finding integrity.world_writable smoke-sec.txt id)
	assert_not_equal "the world-writable file is reported" "" "$fix"
	assert_http "fix world write" 200 "$(api_call POST "$host" "$port" "/api/security/findings/$fix/fix" '{}')"
	assert_equal "its mode is now 664" 664 "$(vm "stat -c %a $root/smoke-sec.txt")"
	vm "rm -f $root/smoke-sec.php $root/smoke-sec.txt $root/smoke-sec-link.php $up/smoke-sec.php"
	[ "$made_uploads" = yes ] && vm "rmdir $up $root/wp-content"
	run_job "baseline after cleanup" POST "/api/security/integrity/$site/baseline" '{}'
else
	step 4 "integrity: skipped (set SMOKE_SECURITY_SITE=domain)"
fi

# --- 5. security updates (opt in) ---------------------------------------------
if [ "$SMOKE_SECURITY_APPLY" = 1 ]; then
	step 5 "updates: apply security updates; the panel stays up"
	run_job "security updates" POST /api/security/updates/apply '{"security_only":true}'
	assert_equal "panel.service is still active" active "$(vm 'systemctl is-active panel')"
	scan updates
	overview
	assert_equal "no security update is left" "" "$(finding updates.security '' id)"
else
	step 5 "updates: skipped (set SMOKE_SECURITY_APPLY=1)"
fi

# --- 6. restart ---------------------------------------------------------------
step 6 "restart: findings and the score survive"
overview
count=$(jsonpy "len(d['findings'])")
vm 'systemctl restart panel'
if wait_until 60 "the panel to come back" panel_up; then
	_pass "login after the restart"
else
	_fail "login after the restart" "the panel did not accept it within 60s"
fi
overview
assert_equal "the same number of findings is open" "$count" "$(jsonpy "len(d['findings'])")"
assert_equal "no SSH change is left pending" None "$(jsonpy "d['ssh_pending']")"

smoke_finish
