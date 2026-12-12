-- metrics.db: per-route hourly totals and the slowest requests per site per day.
-- See docs/design/slow-requests-plan.md section 4.1. Routes are grouped by
-- internal/routestat before they reach this file.

CREATE TABLE route_key (
    id    INTEGER PRIMARY KEY,
    site  INTEGER NOT NULL,        -- series_keys.id of the site
    route TEXT    NOT NULL,
    UNIQUE (site, route)
);

CREATE TABLE route_1h (
    ts       INTEGER NOT NULL,     -- hour start, unix seconds
    route    INTEGER NOT NULL,     -- route_key.id
    count    INTEGER NOT NULL,
    slow     INTEGER NOT NULL,
    s5xx     INTEGER NOT NULL,
    rt_sum   REAL    NOT NULL,
    urt_sum  REAL    NOT NULL,
    rt_max   REAL    NOT NULL,
    rt_hist  BLOB,
    urt_hist BLOB,
    PRIMARY KEY (ts, route)
) WITHOUT ROWID;

CREATE TABLE slow_req (
    site   INTEGER NOT NULL,       -- series_keys.id of the site
    ts     INTEGER NOT NULL,       -- request time, unix seconds
    rid    TEXT    NOT NULL,       -- request id, '' when the log has none
    path   TEXT    NOT NULL,
    method TEXT    NOT NULL,
    route  TEXT    NOT NULL,
    status INTEGER NOT NULL,
    rt     REAL    NOT NULL,       -- ms
    urt    REAL,                   -- ms, NULL when no upstream
    bytes  INTEGER NOT NULL,
    ip     TEXT    NOT NULL,
    PRIMARY KEY (site, ts, rid, path)
) WITHOUT ROWID;
CREATE INDEX slow_req_ts ON slow_req (ts);

CREATE TABLE pool_1h (
    ts                 INTEGER NOT NULL,  -- hour start, unix seconds
    pool               TEXT    NOT NULL,  -- PHP pool name
    max_children_hits  INTEGER NOT NULL,
    busy_warnings      INTEGER NOT NULL,
    PRIMARY KEY (ts, pool)
) WITHOUT ROWID;
