#!/bin/sh
# Smoke 17: redirect rules, response headers and the site HTTP check, against a VM
# the panel is installed on. Plan: docs/design/redirects-headers-plan.md section 6.
#
#   SMOKE_DRY_RUN=1 sh scripts/smoke/17-redirects-headers.sh   # print the plan only
#
# Only the dry run is implemented. The live checks are not automated yet: without
# SMOKE_DRY_RUN=1 the script refuses to run, and the eight items below are run by
# hand on a disposable VM and recorded in the plan. Nothing here has been run against
# a host.
#
# The eight items, in the order of the plan's host gate:
#   1. Three rules (exact, prefix, regex with a capture): the expected Location and
#      code, with the query kept and dropped.
#   2. Import a 5 000-line CSV; one bad line applies nothing and names its line; the
#      fixed file applies in one reload.
#   3. Alias redirect www to the apex, with the ACME path still answered on the alias.
#   4. Security preset on a PHP site whose script also sends X-Frame-Options: one copy.
#   5. A header limited to /api is present there and absent on /.
#   6. CORS preflight from an allowed origin and from a disallowed one.
#   7. add_header inside a hand-written location: the API lists the inheritance warning.
#   8. The check endpoint shows the chain for an aliased HTTP URL: 301, 301, 200.
#
# Environment:
#   SMOKE_DRY_RUN   1 prints the plan and touches nothing (required for now)
#   SMOKE_SITE      the site's domain the plan names (default example.test)
#   SMOKE_HOST      user@host of the VM, used by a live run (not implemented yet)

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_DRY_RUN=${SMOKE_DRY_RUN:-0}
SMOKE_SITE=${SMOKE_SITE:-example.test}

if [ "$SMOKE_DRY_RUN" != 1 ]; then
	log "smoke 17 has no live checks yet. Run the eight items of the plan's section 6 by hand"
	log "on a disposable VM, or set SMOKE_DRY_RUN=1 to print the plan."
	exit 2
fi

smoke_init

step 1 "rules: exact, prefix and regex with a capture ($SMOKE_SITE)"
log "  PUT  /api/sites/$SMOKE_SITE/redirects  (3 rules)"
log "  curl -sI http://$SMOKE_SITE/old -> 301 with the rule's Location"
log "  curl -sI 'http://$SMOKE_SITE/old?x=1' -> query kept or dropped as the rule says"
log "  expect: site file has pb:redirects block and site-http/$SMOKE_SITE.conf map lines"

step 2 "CSV import: 5 000 lines, one bad line, then the fixed file"
log "  POST /api/sites/$SMOKE_SITE/redirects/import?mode=replace  (5 000 rows, one bad)"
log "  expect: 422 with the bad line number; no rule applied, no reload"
log "  POST the fixed file: expect one reload and imported=5000"

step 3 "alias redirect: www to apex, ACME path still served"
log "  PUT  /api/sites/$SMOKE_SITE/headers  alias_redirect=www_to_apex"
log "  curl -sI http://www.$SMOKE_SITE/ -> 301 to the apex"
log "  curl -sI http://www.$SMOKE_SITE/.well-known/acme-challenge/x -> not redirected"

step 4 "security preset on a PHP site that also sends X-Frame-Options"
log "  PUT  /api/sites/$SMOKE_SITE/headers  security.enabled=true, frame=DENY"
log "  curl -sI https://$SMOKE_SITE/ -> exactly one X-Frame-Options line"

step 5 "custom header limited to /api"
log "  PUT  /api/sites/$SMOKE_SITE/headers  custom=[{name:X-Api, path:/api}]"
log "  curl -sI http://$SMOKE_SITE/api/x -> X-Api present; /  -> absent"

step 6 "CORS preflight: allowed and disallowed origins"
log "  PUT  /api/sites/$SMOKE_SITE/headers  cors.origins=[https://app.example]"
log "  OPTIONS with Origin https://app.example -> 204 and Access-Control-Allow-Origin"
log "  OPTIONS with Origin https://evil.example -> no Access-Control-Allow-Origin"

step 7 "inheritance warning for a hand-written location"
log "  add 'location /manual/ { add_header X-Test 1; }' to the site file by hand"
log "  GET  /api/sites/$SMOKE_SITE/headers -> inheritance lists the /manual/ location"

step 8 "check endpoint: aliased HTTP URL chain"
log "  POST /api/sites/$SMOKE_SITE/http-check  {path:/, via_https:false}"
log "  expect chain: 301 (alias) -> 301 (http to https) -> 200, stopped empty"

log ""
log "dry run only: nothing was run against a host"
