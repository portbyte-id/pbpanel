-- Automatic IP bans (docs/design/auto-ban-plan.md). fw_bans is the truth; the
-- kernel sets panel-ban4 and panel-ban6 are a cache rebuilt from it.
CREATE TABLE fw_bans (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    addr        TEXT    NOT NULL,
    family      INTEGER NOT NULL CHECK (family IN (4, 6)),
    jail        TEXT    NOT NULL,
    reason      TEXT    NOT NULL,
    evidence    TEXT    NOT NULL DEFAULT '[]',
    events      INTEGER NOT NULL,
    offense     INTEGER NOT NULL DEFAULT 1,
    created_at  TEXT    NOT NULL,
    expires_at  TEXT,
    lifted_at   TEXT,
    lifted_by   TEXT    NOT NULL DEFAULT '',
    reported_at TEXT,
    abuse_score INTEGER
);
CREATE UNIQUE INDEX fw_bans_one_active ON fw_bans (addr) WHERE lifted_at IS NULL;
CREATE INDEX fw_bans_addr_created ON fw_bans (addr, created_at);
CREATE INDEX fw_bans_expires ON fw_bans (expires_at) WHERE lifted_at IS NULL;

CREATE TABLE fw_jails (
    name            TEXT    PRIMARY KEY,
    enabled         INTEGER NOT NULL,
    threshold       INTEGER NOT NULL CHECK (threshold BETWEEN 1 AND 10000),
    window_s        INTEGER NOT NULL CHECK (window_s BETWEEN 10 AND 86400),
    ban_s           INTEGER NOT NULL CHECK (ban_s BETWEEN 60 AND 31536000),
    factor          REAL    NOT NULL CHECK (factor BETWEEN 1 AND 10),
    max_ban_s       INTEGER NOT NULL,
    permanent_after INTEGER NOT NULL DEFAULT 0,
    options         TEXT    NOT NULL DEFAULT '{}'
);

-- For abuseipdb the threshold is the confidence score that bans.
INSERT INTO fw_jails (name, enabled, threshold, window_s, ban_s, factor, max_ban_s, permanent_after, options) VALUES
    ('sshd',        1,   5,   600,  3600, 4,  604800, 0, '{}'),
    ('panel_login', 1,  10,   900,  3600, 4,  604800, 0, '{}'),
    ('waf',         1,   5,   600,  3600, 4,  604800, 0, '{}'),
    ('http_4xx',    0, 200,    60,   900, 2,   86400, 0, '{"statuses":[400,401,403,404,405,444]}'),
    ('scanner',     0,   3,   600, 86400, 4, 2592000, 0, '{"paths":["/.env","/.git/","/.aws/","/phpmyadmin","/cgi-bin/","/vendor/phpunit/","/boaform","/HNAP1"]}'),
    ('abuseipdb',   0,  90, 86400, 86400, 2, 2592000, 0, '{}');

CREATE TABLE fw_abuse_cache (
    addr       TEXT PRIMARY KEY,
    score      INTEGER NOT NULL,
    checked_at TEXT    NOT NULL
);
