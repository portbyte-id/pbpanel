#!/bin/sh
# Smoke 21: traffic analytics, end to end, against a VM the panel is installed on.
# Plan: docs/design/traffic-analytics-plan.md section 6.
#
#   SMOKE_HOST=root@10.10.11.106 SMOKE_DOMAIN=smoke21.example.test \
#     SMOKE_PASSWORD=... sh scripts/smoke/21-analytics.sh
#   SMOKE_DRY_RUN=1 sh scripts/smoke/21-analytics.sh   # print the plan only
#
# It needs an existing site (SMOKE_DOMAIN) on the VM. It appends a fixture to that
# site's live access log (500 page views from 120 visitors, 3 referrer hosts, 40 bot
# hits, 200 static assets), writes two rotated logs with older days for the backfill,
# then checks: the totals after the next flush; that bots and assets stay out of the
# page views; the country breakdown; that a backfill fills the older days once and a
# second run adds nothing; that a daemon restart does not double count; that no fixture
# IP is in the database or its WAL; that closed days keep no salt; and that the CSV
# export matches the API.
#
# The aggregator flushes every five minutes, so the run waits up to SMOKE_FLUSH_WAIT
# seconds (default 420) for the fixture to show up. DISRUPTIVE: the panel service is
# restarted once. Use a disposable VM; the fixture lines stay in the live log.
#
# Environment:
#   SMOKE_HOST          user@host of the VM; the user must be root
#   SMOKE_DOMAIN        an existing site's domain on the VM (required)
#   SMOKE_PASSWORD      admin password (required unless SMOKE_DRY_RUN=1)
#   SMOKE_PORT          panel HTTPS port (default 8443)
#   SMOKE_USER          admin username (default admin)
#   SMOKE_SSH_OPTS      extra ssh options
#   SMOKE_EXPECT_COUNTRY  country code the fixture IPs resolve to in the GeoIP
#                       database installed on the VM (optional; checked when set)
#   SMOKE_FLUSH_WAIT    seconds to wait for the first flush (default 420)
#
# Needs python3 on the workstation (fixture and JSON reads).

set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

SMOKE_USER=${SMOKE_USER:-admin}
SMOKE_PORT=${SMOKE_PORT:-8443}
SMOKE_DOMAIN=${SMOKE_DOMAIN:-}
SMOKE_EXPECT_COUNTRY=${SMOKE_EXPECT_COUNTRY:-}
SMOKE_FLUSH_WAIT=${SMOKE_FLUSH_WAIT:-420}
LOGDIR=/www/panel/logs/sites
DATADB=/www/panel/data/metrics.db
PANEL_SERVICE=panel
FIXTURE=$SMOKE_TMP/fixture.log
OLD1=$SMOKE_TMP/old1.log
OLD2=$SMOKE_TMP/old2.log.gz
CLEANED=0

smoke_init
host=${SMOKE_HOST:-}
port=$SMOKE_PORT

if [ "$SMOKE_DRY_RUN" != 1 ] && [ -z "$SMOKE_DOMAIN" ]; then
	log "SMOKE_DOMAIN is required (an existing site on the VM)"
	exit 2
fi

cleanup() {
	[ "$CLEANED" = 1 ] && return
	CLEANED=1
	vm "rm -f $LOGDIR/$SMOKE_DOMAIN.access.log.1 $LOGDIR/$SMOKE_DOMAIN.access.log.2.gz; true" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

# pyjson EXPR: evaluate a Python expression over the last API answer, as `d`.
pyjson() {
	python3 -c "import json,sys; d=json.load(open(sys.argv[1])); print($1)" "$SMOKE_TMP/last.json" 2>/dev/null
}

# The range the checks read: the last 30 days, in the panel's day format.
RANGE=$(python3 -c "import datetime as d; t=d.date.today(); print('from=%s&to=%s' % (t-d.timedelta(days=30), t))")

# summary_*: one field of the summary for the range (page views are human only).
summary_views() {
	api_call GET "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/summary?$RANGE" >/dev/null
	pyjson "d['current']['views']"
}
summary_visitors() {
	api_call GET "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/summary?$RANGE" >/dev/null
	pyjson "d['current']['visitors']"
}
summary_bots() {
	api_call GET "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/summary?$RANGE" >/dev/null
	pyjson "d['current']['bot_requests']"
}

# make_fixtures: the live-log fixture and the two rotated logs with older days.
make_fixtures() {
	python3 - "$FIXTURE" "$OLD1" "$OLD2" <<'PY'
import gzip, sys, time, datetime
live, old1, old2 = sys.argv[1], sys.argv[2], sys.argv[3]
UA_CHROME = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36"
UA_FIREFOX = "Mozilla/5.0 (X11; Linux x86_64; rv:126.0) Gecko/20100101 Firefox/126.0"
UA_SAFARI = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1"
UA_BOT = "Googlebot/2.1 (+http://www.google.com/bot.html)"
REFS = ["https://search.example.org/?q=panel", "https://news.example.net/story", "https://social.example.com/post/1"]
MON = ["Jan","Feb","Mar","Apr","May","Jun","Jul","Aug","Sep","Oct","Nov","Dec"]

def stamp(t):
    return "%02d/%s/%04d:%02d:%02d:%02d +0000" % (t.day, MON[t.month-1], t.year, t.hour, t.minute, t.second)

def line(ip, t, method, path, status, size, ref, ua):
    return '%s - - [%s] "%s %s HTTP/1.1" %d %d "%s" "%s"\n' % (ip, stamp(t), method, path, status, size, ref, ua)

now = datetime.datetime.utcnow().replace(microsecond=0)
ua_for = [UA_CHROME, UA_FIREFOX, UA_SAFARI]
pairs = [("203.0.113.%d" % (i + 1), ua_for[i % 3]) for i in range(120)]
pages = ["/", "/about", "/blog/post-1", "/blog/post-2", "/pricing", "/docs/start"]
out = []
# 500 page views: every pair once, then the rest round-robin.
for n in range(500):
    ip, ua = pairs[n % 120]
    ref = REFS[n % 3] if n % 4 == 0 else "-"
    out.append(line(ip, now - datetime.timedelta(seconds=500 - n), "GET", pages[n % len(pages)], 200, 4096, ref, ua))
# 40 bot hits.
for n in range(40):
    out.append(line("198.51.100.%d" % (n + 1), now - datetime.timedelta(seconds=n), "GET", "/sitemap.xml", 200, 812, "-", UA_BOT))
# 200 static assets from human visitors (never page views).
for n in range(200):
    ip, ua = pairs[n % 120]
    out.append(line(ip, now - datetime.timedelta(seconds=n), "GET", "/static/app-%d.css" % (n % 5), 200, 2048, "-", ua))
open(live, "w").write("".join(out))

# Rotated logs: a day two days back in plain text, a day three days back gzipped.
def day_lines(days_back, count):
    t0 = now - datetime.timedelta(days=days_back)
    res = []
    for n in range(count):
        ip, ua = pairs[n % 20]
        res.append(line(ip, t0.replace(hour=10) + datetime.timedelta(seconds=n), "GET", "/", 200, 1024, "-", ua))
    return "".join(res)
open(old1, "w").write(day_lines(2, 30))
with gzip.open(old2, "wt") as g:
    g.write(day_lines(3, 20))
PY
}

if [ "$SMOKE_DRY_RUN" = 1 ]; then
	log "[dry-run] fixture: 500 page views / 120 visitors / 3 referrers / 40 bots / 200 assets"
	log "[dry-run] rotated logs: $SMOKE_DOMAIN.access.log.1 (30 hits, 2 days back), .log.2.gz (20 hits, 3 days back)"
fi

step 1 "login and site"
if [ "$SMOKE_DRY_RUN" != 1 ]; then
	[ -n "${SMOKE_PASSWORD:-}" ] || { log "SMOKE_PASSWORD is required"; exit 2; }
	make_fixtures || { log "could not build the fixture"; exit 2; }
fi
status=$(api_login "$host" "$port" "$SMOKE_USER" "${SMOKE_PASSWORD:-}")
assert_equal "login status" "$status" "200"

step 2 "append the fixture to the live log and wait for the flush"
vm "cat >> $LOGDIR/$SMOKE_DOMAIN.access.log" < "$FIXTURE"
vm_copy "$OLD1" "$LOGDIR/$SMOKE_DOMAIN.access.log.1" >/dev/null 2>&1
vm_copy "$OLD2" "$LOGDIR/$SMOKE_DOMAIN.access.log.2.gz" >/dev/null 2>&1
fixture_flushed() { [ "$(summary_views)" -ge 500 ]; }
wait_until "$SMOKE_FLUSH_WAIT" "the fixture's page views" fixture_flushed

step 3 "counts after the flush"
views=$(summary_views)
visitors=$(summary_visitors)
assert_equal "page views" "$views" "500"
python3 -c "import sys; sys.exit(0 if abs(float(sys.argv[1]) - 120) <= 3.6 else 1)" "$visitors" \
	&& _pass "visitors within 3% of 120 (got $visitors)" || _fail "visitors within 3% of 120 (got $visitors)"
assert_equal "bot requests, kept out of page views" "$(summary_bots)" "40"

step 4 "countries"
if [ -n "$SMOKE_EXPECT_COUNTRY" ]; then
	api_call GET "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/top?dim=country&$RANGE" >/dev/null
	top=$(pyjson "d['rows'][0]['value'] if d['rows'] else ''")
	assert_equal "top country" "$top" "$SMOKE_EXPECT_COUNTRY"
else
	log "  skip  set SMOKE_EXPECT_COUNTRY to check the GeoIP answer"
fi

step 5 "backfill from rotated logs, twice"
before=$(summary_views)
api_call POST "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/backfill" >/dev/null
backfill_done() { [ "$(summary_views)" -ge $((before + 50)) ]; }
wait_until 300 "the backfilled days" backfill_done
after_one=$(summary_views)
api_call POST "$host" "$port" "/api/analytics/sites/$SMOKE_DOMAIN/backfill" >/dev/null
[ "$SMOKE_DRY_RUN" = 1 ] || sleep 20
after_two=$(summary_views)
assert_equal "second backfill adds nothing" "$after_two" "$after_one"

step 6 "restart mid-day: no double counting"
vm "systemctl restart $PANEL_SERVICE" >/dev/null 2>&1
panel_up() { [ "$(api_login "$host" "$port" "$SMOKE_USER" "$SMOKE_PASSWORD")" = 200 ]; }
wait_until 120 "the panel after restart" panel_up
# One full flush interval, so the restarted daemon writes the open day again.
[ "$SMOKE_DRY_RUN" = 1 ] || sleep 330
assert_equal "views after restart" "$(summary_views)" "$after_two"

step 7 "no fixture IP in the database or its WAL"
for ip in 203.0.113. 198.51.100.; do
	count=$(vm "sqlite3 $DATADB .dump 2>/dev/null; cat $DATADB-wal 2>/dev/null" | grep -c "$ip" || true)
	assert_equal "IP prefix $ip in metrics.db" "$count" "0"
done

step 8 "salts of closed days are gone"
salts=$(vm "sqlite3 $DATADB \"SELECT count(*) FROM an_salt WHERE day < date('now')\"" | tr -d ' \r')
assert_equal "salt rows for closed days" "$salts" "0"

step 9 "CSV export matches the API"
csv=$(curl -sk --max-time 30 -b "$COOKIE_JAR" "https://$host:$port/api/analytics/sites/$SMOKE_DOMAIN/export.csv?$RANGE" 2>/dev/null)
csv_views=$(printf '%s\n' "$csv" | python3 -c "import csv,sys; r=list(csv.DictReader(sys.stdin)); print(sum(int(x['page_views']) for x in r))")
assert_equal "CSV page views equal the summary" "$csv_views" "$(summary_views)"

smoke_finish
