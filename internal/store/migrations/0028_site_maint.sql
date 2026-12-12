-- Maintenance mode per site (docs/design/maintenance-mode-plan.md, §4.1).
--
-- One row per site. The row survives turning maintenance off, so the next window
-- keeps the allow-list, the open paths and the page. active is the switch;
-- starts_at and ends_at are reserved for scheduled windows, which are not built
-- yet, and stay NULL. token is the bypass link's secret, new for each window.
-- allow and open_paths are JSON arrays.

CREATE TABLE site_maint (
    domain      TEXT PRIMARY KEY REFERENCES sites (domain) ON DELETE CASCADE,
    active      INTEGER NOT NULL DEFAULT 0 CHECK (active IN (0, 1)),
    starts_at   TEXT,
    ends_at     TEXT,
    page        TEXT NOT NULL DEFAULT '',
    allow       TEXT NOT NULL DEFAULT '[]',
    open_paths  TEXT NOT NULL DEFAULT '[]',
    token       TEXT NOT NULL DEFAULT '',
    updated_at  TEXT NOT NULL
);
