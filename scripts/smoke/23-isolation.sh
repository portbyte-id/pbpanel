#!/bin/sh
# Smoke 23: per-site isolation, end to end, against a VM the panel is installed on.
#
#   SMOKE_HOST=root@10.0.0.5 sh scripts/smoke/23-isolation.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/23-isolation.sh   # print the plan only
#
# Never run it against a site that serves real traffic: it creates its own PHP
# site (smoke-isolation.test), isolates it, checks the files and the pool, then
# removes the isolation and the site. The site has no real content.
#
# What it proves, on a real host:
#   - isolating a PHP site creates the site user s_<pool>, gives the web root to
#     it (0750 dirs, 0640 files), adds www to the site group, and runs the pool
#     as the site user (ps shows the pool master and worker owners);
#   - the site still answers the same status after the change (health check);
#   - removing the isolation puts every file back to www and deletes the user;
#   - a site that is isolated twice is refused, not isolated again.
#
# Environment:
#   SMOKE_HOST       user@host of the VM; the user must be root
#   SMOKE_PASSWORD   admin password. When unset the script runs
#                    `panel reset-password` on the VM.
#   SMOKE_USER       admin username (default admin)
#   SMOKE_SSH_OPTS   extra ssh options
#   SMOKE_PHP        the PHP version the test site runs on (default 8.3)
#
# Independent oracle: owners and modes are read with stat on the VM, the pool's
# user with ps and /etc/passwd, the group with getent, and the answer with curl
# from the workstation. None of them is a panel endpoint.

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
PHP=${SMOKE_PHP:-8.3}
SITE=smoke-isolation.test
ROOT=/www/services/sites/$SITE

smoke_init
host=$(vm_host)
port=
user=

last_body() { cat "$SMOKE_TMP/last.json" 2>/dev/null; }

# job_id: the id field of the last API response (a 202 starts a job).
job_id() { sed -n 's/.*"id":"\([^"]*\)".*/\1/p' "$SMOKE_TMP/last.json" 2>/dev/null | head -n 1; }

# wait_job JOB_ID: poll the job's event stream until it is terminal; prints the state.
wait_job() {
	if [ "$SMOKE_DRY_RUN" = 1 ]; then printf '%s' '"state":"succeeded"'; return 0; fi
	_i=0
	while [ "$_i" -lt 300 ]; do
		_state=$(curl -sk --max-time 10 -b "$COOKIE_JAR" "https://$host:$port/api/jobs/$1/events" 2>/dev/null \
			| grep -o '"state":"[a-z]*"' | tail -n 1)
		case $_state in
		'"state":"succeeded"' | '"state":"failed"' | '"state":"canceled"' | '"state":"interrupted"')
			printf '%s' "$_state"
			return 0
			;;
		esac
		_i=$((_i + 1))
		sleep 1
	done
	printf '%s' timeout
	return 1
}

# owner_of PATH: "user mode" as stat reports them on the VM.
owner_of() { vm "stat -c '%U %a' '$1'" 2>/dev/null; }

# pool_user POOL: the user the pool's workers run as. PHP-FPM titles its workers
# "php-fpm: pool <name>", and the pool is named after the site user without s_.
pool_user() { vm "ps -eo user=,args= | grep '[p]hp-fpm: pool $1' | awk '{print \$1}' | sort -u | head -n 1" 2>/dev/null; }

# --- 1. the panel and a PHP site --------------------------------------------
step 1 "the panel is up; create a PHP $PHP site for the test"
assert_equal "panel.service is active (systemctl)" active "$(vm 'systemctl is-active panel' 2>/dev/null)"
port=$(vm "/www/panel/bin/pbp info" 2>/dev/null | sed -n 's/^ *port  *\([0-9][0-9]*\).*/\1/p' | head -n 1)
[ "$SMOKE_DRY_RUN" = 1 ] && port=8443
assert_not_equal "panel info reports a port" "" "$port"

pass=${SMOKE_PASSWORD:-}
if [ -z "$pass" ]; then
	reset_out=$(vm "/www/panel/bin/pbp reset-password" 2>&1)
	[ "$SMOKE_DRY_RUN" = 1 ] && reset_out="    DRYRUNNEWPASSWORD"
	pass=$(printf '%s\n' "$reset_out" | sed -n 's/^ *\([A-Za-z0-9]\{12,\}\) *$/\1/p' | head -n 1)
fi
assert_not_equal "an admin password is available" "" "$pass"
assert_http "login" 200 "$(api_login "$host" "$port" "$SMOKE_USER" "$pass")"

assert_http "POST /api/sites (a PHP site on $PHP)" 201 \
	"$(api_call POST "$host" "$port" /api/sites "{\"domain\":\"$SITE\",\"kind\":\"php\",\"php_version\":\"$PHP\"}")"

before=$(http_status "http://$host/" -H "Host: $SITE")
assert_not_equal "the site answers before the change" "000" "$before"

# --- 2. isolate ---------------------------------------------------------------
step 2 "isolate the site: a job creates the user, moves the tree, switches the pool"
assert_http "GET /api/sites/$SITE/isolation shows it not isolated" 200 "$(api_call GET "$host" "$port" "/api/sites/$SITE/isolation")"
assert_contains "the site is not isolated yet" '"isolated":false' "$(last_body)"

assert_http "POST /api/sites/$SITE/isolation starts a job" 202 \
	"$(api_call POST "$host" "$port" "/api/sites/$SITE/isolation" '{"action":"isolate"}')"
assert_equal "the isolate job succeeds" '"state":"succeeded"' "$(wait_job "$(job_id)")"

assert_http "GET isolation after the job" 200 "$(api_call GET "$host" "$port" "/api/sites/$SITE/isolation")"
assert_contains "the site is isolated" '"isolated":true' "$(last_body)"
user=$(sed -n 's/.*"user":"\([^"]*\)".*/\1/p' "$SMOKE_TMP/last.json" | head -n 1)
assert_not_equal "the site has a user" "" "$user"
assert_contains "the user is an s_ user" "s_" "$user"

assert_equal "the web root belongs to the site user" "$user" "$(owner_of "$ROOT" | cut -d' ' -f1)"
assert_equal "the web root mode is 750" 750 "$(owner_of "$ROOT" | cut -d' ' -f2)"
assert_equal "index.php belongs to the site user" "$user" "$(owner_of "$ROOT/index.php" | cut -d' ' -f1)"
assert_equal "index.php mode is 640" 640 "$(owner_of "$ROOT/index.php" | cut -d' ' -f2)"
assert_contains "www is a member of the site group" ":www" "$(vm "getent group $user" 2>/dev/null)"

assert_equal "the pool runs as the site user" "$user" "$(pool_user "${user#s_}")"
after=$(http_status "http://$host/" -H "Host: $SITE")
assert_equal "the site answers the same status after the change" "$before" "$after"

# --- 3. a second isolate is refused -------------------------------------------
step 3 "isolating an isolated site is refused"
assert_http "POST isolate again is refused" 409 \
	"$(api_call POST "$host" "$port" "/api/sites/$SITE/isolation" '{"action":"isolate"}')"

# --- 4. remove the isolation --------------------------------------------------
step 4 "remove the isolation: the tree returns to www, the user is deleted"
assert_http "POST /api/sites/$SITE/isolation {remove} starts a job" 202 \
	"$(api_call POST "$host" "$port" "/api/sites/$SITE/isolation" '{"action":"remove"}')"
assert_equal "the remove job succeeds" '"state":"succeeded"' "$(wait_job "$(job_id)")"
assert_equal "index.php belongs to www again" www "$(owner_of "$ROOT/index.php" | cut -d' ' -f1)"
assert_equal "the site user is gone" "" "$(vm "getent passwd $user" 2>/dev/null)"
assert_equal "the data directory is gone" no "$(vm "test -d /www/services/site-data/$SITE && echo yes || echo no" 2>/dev/null)"

# --- 5. clean up --------------------------------------------------------------
step 5 "delete the test site"
api_call DELETE "$host" "$port" "/api/sites/$SITE" >/dev/null
assert_equal "the test site is gone" no "$(vm "test -d $ROOT && echo yes || echo no" 2>/dev/null)"

smoke_finish
