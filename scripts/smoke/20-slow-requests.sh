#!/bin/sh
# Smoke 20: slow requests per route, end to end, against a VM the panel is installed on.
# Plan: docs/design/slow-requests-plan.md §6 (host gate).
#
#   SMOKE_DRY_RUN=1 sh scripts/smoke/20-slow-requests.sh   # print the plan only
#   SMOKE_HOST=user@host sh scripts/smoke/20-slow-requests.sh   # host run (not implemented yet)
#
# This change implements the dry run only. A host run needs the host steps below
# written first; until then the script refuses to run against a host and exits 3.
#
# Planned host steps (against a disposable VM):
#   1. A PHP site with /fast.php and /slow.php?id=N (sleeps 1.5 s). 200 fast and
#      20 slow requests. After a forced hour flush: route /slow.php count 20,
#      p95 about 1500 ms, slow 20; /fast.php below it.
#   2. Requests to /item/1 .. /item/500 group into the route /item/:n.
#   3. The slowest-requests list holds the 20 slow ones, without query strings.
#   4. Restart the daemon mid-hour: no double counting after the next flush.
#   5. Pool slowlog timeout 1 s: /slow.php appears in the PHP slow log with a
#      stack that names sleep().
#   6. Pool max_children = 1 and 5 parallel slow requests: pool-warnings reports
#      max-children hits for the pool, and the Performance banner shows.
#
# Environment:
#   SMOKE_DRY_RUN=1   print the plan, touch nothing (see lib.sh)
#   SMOKE_HOST        user@host of the VM (host run, not implemented yet)

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

smoke_init

if [ "$SMOKE_DRY_RUN" != 1 ]; then
	log "smoke 20: the host run is not implemented in this change; use SMOKE_DRY_RUN=1"
	exit 3
fi

# Dry run: print the plan only. No assertion runs, so nothing here reports a pass.
log "Smoke 20: slow requests (dry run, nothing is contacted)"
log "  1. route table: /slow.php count 20, p95 about 1500 ms; /fast.php below it"
log "  2. grouping: /item/1 .. /item/500 -> /item/:n"
log "  3. slowest requests: the 20 slow ones, query string dropped"
log "  4. restart mid-hour: no double count after the next flush"
log "  5. PHP slow log (timeout 1 s): /slow.php with a stack naming sleep()"
log "  6. pool saturation: max_children = 1, 5 parallel slow requests -> max-children hits and banner"
log "Host run: not implemented in this change (see docs/design/slow-requests-plan.md §6)."
exit 0
