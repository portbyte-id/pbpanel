#!/bin/sh
# Smoke 18: the page cache, against a VM the panel is installed on. Plan:
# docs/design/caching-plan.md section 6.
#
#   SMOKE_DRY_RUN=1 sh scripts/smoke/18-cache.sh   # print the plan only
#
# Only the dry run is implemented. The live checks are not automated yet: without
# SMOKE_DRY_RUN=1 the script refuses to run, and the ten items below are run by
# hand on a disposable VM and recorded in the plan. Nothing here has been run
# against a host.
#
# The ten items, in the order of the plan's host gate:
#   1. WordPress preset on a PHP site whose script prints a timestamp: the second
#      GET returns the same timestamp with X-Cache: HIT.
#   2. The same with a wordpress_logged_in_x cookie: a fresh timestamp, BYPASS.
#   3. A script that sets a cookie is never cached.
#   4. A POST is never cached.
#   5. Purge a URL: the next GET is MISS and other URLs stay HIT; purge a prefix and
#      the whole site likewise.
#   6. Microcache of 2 s under wrk for 20 s: PHP-FPM sees about one request per 2 s
#      per URL.
#   7. Maintenance on: 503, not the cached 200.
#   8. A proxy route to a test backend is cached; a route that opted out is not.
#   9. Deleting the site removes its zone directory.
#  10. Redis from the Store: socket exists, redis-cli -s works, TCP 6379 not listening.
#      (Redis is out of scope for this build: item 10 is not runnable yet.)
#
# Environment:
#   SMOKE_DRY_RUN   1 prints the plan and touches nothing (required for now)
#   SMOKE_SITE      the PHP site's domain the plan names (default example.test)
#   SMOKE_HOST      user@host of the VM, used by a live run (not implemented yet)

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_DRY_RUN=${SMOKE_DRY_RUN:-0}
SMOKE_SITE=${SMOKE_SITE:-example.test}

if [ "$SMOKE_DRY_RUN" != 1 ]; then
	log "smoke 18 has no live checks yet. Run the ten items of the plan's section 6 by hand"
	log "on a disposable VM, or set SMOKE_DRY_RUN=1 to print the plan."
	exit 2
fi

smoke_init

step 1 "WordPress preset: second GET is a HIT with the same timestamp ($SMOKE_SITE)"
log "  PUT  /api/sites/$SMOKE_SITE/cache  preset=wordpress"
log "  curl -s http://$SMOKE_SITE/time.php twice -> same body, second has X-Cache: HIT"
log "  expect: site-http/$SMOKE_SITE.conf has the fcgi zone; site file pb:cache has fastcgi_cache"

step 2 "logged-in cookie bypasses the cache"
log "  curl -s -H 'Cookie: wordpress_logged_in_x=1' http://$SMOKE_SITE/time.php -> fresh timestamp, X-Cache: BYPASS"

step 3 "a response that sets a cookie is never cached"
log "  GET a script that sends Set-Cookie twice -> no HIT on the second request"

step 4 "POST is never cached"
log "  POST http://$SMOKE_SITE/time.php twice -> each reaches PHP-FPM"

step 5 "purge: URL, prefix and site"
log "  POST /api/sites/$SMOKE_SITE/cache/purge  {scope:url, value:/time.php} (job)"
log "  next GET -> MISS; GET of another URL -> still HIT"
log "  POST ... {scope:prefix, value:/} and {scope:site} -> next GET MISS"

step 6 "microcache under load"
log "  PUT  /api/sites/$SMOKE_SITE/cache  preset=microcache ttl_seconds=2"
log "  wrk -t2 -c20 -d20s http://$SMOKE_SITE/time.php -> FPM log shows about 10 requests"

step 7 "maintenance returns 503, not the cached page"
log "  warm the cache, enable maintenance (maintenance plan), GET -> 503"

step 8 "proxy routes: cached, and an opted-out route is not"
log "  site with a proxy route to a test backend; GET twice -> second is HIT"
log "  the route with cache opted out -> never HIT"

step 9 "delete removes the zone directory"
log "  DELETE /api/sites/$SMOKE_SITE -> <cache root>/sites/$SMOKE_SITE is gone"

step 10 "Redis from the Store (out of scope in this build)"
log "  not runnable: the Redis runtime (plan step 6) is not built"

log ""
log "dry run only: nothing was run against a host"
