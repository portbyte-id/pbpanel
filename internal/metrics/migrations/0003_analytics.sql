-- Traffic analytics (docs/design/traffic-analytics-plan.md §4.1). Aggregates and
-- HyperLogLog sketches only: no IP address, no user agent string, no query string
-- is stored here (roadmap X3). Visitor ids are hashed with a daily salt, and the
-- salt row is deleted when its day closes.

-- One row per site, day, dimension and value. dim 'total' has value '' for the
-- human total and value 'bot' for all bot requests. The '(other)' value holds the
-- tail beyond analytics.top_values. hll is NULL where no sketch is kept.
CREATE TABLE an_day (
    day      TEXT    NOT NULL,      -- YYYY-MM-DD in the panel time zone
    site     INTEGER NOT NULL,      -- series_keys.id
    dim      TEXT    NOT NULL,      -- total|page|referrer|country|browser|os|device|status|bot
    value    TEXT    NOT NULL,
    views    INTEGER NOT NULL,
    requests INTEGER NOT NULL,
    bytes    INTEGER NOT NULL,
    hll      BLOB,
    PRIMARY KEY (site, day, dim, value)
) WITHOUT ROWID;

-- Hourly totals for the chart of the last two days.
CREATE TABLE an_hour (
    hour     INTEGER NOT NULL,      -- unix seconds at the start of the hour
    site     INTEGER NOT NULL,
    views    INTEGER NOT NULL,
    requests INTEGER NOT NULL,
    bytes    INTEGER NOT NULL,
    hll      BLOB,
    PRIMARY KEY (site, hour)
) WITHOUT ROWID;

-- The random salt of each open day, per site. Deleted when the day closes.
CREATE TABLE an_salt (
    site INTEGER NOT NULL,
    day  TEXT    NOT NULL,
    salt BLOB    NOT NULL,
    PRIMARY KEY (site, day)
) WITHOUT ROWID;

-- The newest access-log line time counted per site (restart safety, plan D11).
CREATE TABLE an_watermark (
    site      INTEGER PRIMARY KEY,
    line_time REAL NOT NULL
) WITHOUT ROWID;
