-- Per-site isolation (docs/design/site-isolation-plan.md, decision D1/D2/D9).
--
-- site_users holds the system user and group that one PHP site runs as, once the
-- site is isolated. A row exists from the moment the isolate job starts until
-- the user is removed, so a half-isolated site is always visible and its user
-- number is never handed to another site while the row lives. The uid and gid
-- are the same number (one group per user, named after it). No cascade: the
-- job deletes the row itself, after the user is gone from the host.
--
-- state: 'isolating' while the job runs (or after a crash, until the job is
-- rolled back), 'isolated' once every step and the health check passed, and
-- 'reverting' while isolation is being removed.
--
-- hardened: 1 adds the disable_functions preset to the site's pool (D5).
CREATE TABLE site_users (
    domain     TEXT PRIMARY KEY REFERENCES sites (domain),
    name       TEXT NOT NULL UNIQUE,
    uid        INTEGER NOT NULL UNIQUE CHECK (uid BETWEEN 20000 AND 29999),
    gid        INTEGER NOT NULL UNIQUE CHECK (gid BETWEEN 20000 AND 29999),
    state      TEXT NOT NULL CHECK (state IN ('isolating', 'isolated', 'reverting')),
    hardened   INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

-- A cron job or app attached to a site (D9) runs as the site's user while the
-- site is isolated, and as www while it is not. An empty site means unattached:
-- the job keeps the user it was given.
ALTER TABLE cron_jobs ADD COLUMN site TEXT NOT NULL DEFAULT '';
ALTER TABLE apps ADD COLUMN site TEXT NOT NULL DEFAULT '';
