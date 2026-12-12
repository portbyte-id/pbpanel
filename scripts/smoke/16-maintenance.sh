#!/bin/sh
# Smoke 16: the maintenance-mode host gate (docs/design/maintenance-mode-plan.md, section 6).
#
#   SMOKE_DRY_RUN=1 sh scripts/smoke/16-maintenance.sh     # print the plan only
#
# This script is dry-run only for now. A live run against a VM is not written:
# the steps below are the plan the live gate will follow, and running it without
# SMOKE_DRY_RUN=1 stops with an error. The sandbox hosts were unreachable when
# this was written, so the live gate has not run.
#
# What the live gate will check, once it is written:
#   1. A PHP site with a hand-added comment in its site file. Turning maintenance
#      on keeps the comment (no whole-file render). curl gives 503, Retry-After
#      and the maintenance page.
#   2. A request from an allowed address gets 200 from PHP.
#   3. The bypass link answers 302 with the cookie, and the next request is 200.
#   4. /.well-known/acme-challenge/x is not answered 503.
#   5. A PHP script that returns its own 503 with a body: with maintenance off,
#      its body comes back.
#   6. A window scheduled two minutes ahead starts within about a minute of its
#      time and ends by itself.
#   7. Disabling the site during maintenance shows the disabled page; enabling it
#      again brings maintenance back.
#   8. Three sites switched on in one bulk apply: one nginx reload in the log.
#   9. The pb:maint markers deleted by hand: the API says detached and the switch
#      is off.

set -u
set +x

here=${MAINT_SMOKE_DIR:-$(cd "$(dirname "$0")" && pwd)}
# shellcheck source=lib.sh
. "$here/lib.sh"

plan() {
	log "smoke 16: maintenance mode, host gate (dry run)"
	log ""
	log "  1  site file keeps a hand comment; on -> 503 + Retry-After + page"
	log "  2  allowed address -> 200 from PHP"
	log "  3  bypass link -> 302 + cookie -> 200"
	log "  4  acme challenge path is not answered 503"
	log "  5  app's own 503 body comes back when maintenance is off"
	log "  6  scheduled window starts and ends by itself (within a minute)"
	log "  7  disable during maintenance -> disabled page; enable -> maintenance again"
	log "  8  bulk on for three sites -> one nginx reload"
	log "  9  pb:maint markers removed by hand -> detached, switch off"
	log ""
	log "Live run: not written yet; see the header of this script."
}

if [ "${SMOKE_DRY_RUN:-}" != 1 ]; then
	log "smoke 16 is dry-run only: set SMOKE_DRY_RUN=1 to print the plan."
	log "The live maintenance gate is not written; see scripts/smoke/16-maintenance.sh."
	exit 2
fi

plan
exit 0
