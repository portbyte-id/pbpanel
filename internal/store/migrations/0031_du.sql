-- Disk-usage scans (docs/design/disk-usage-plan.md, section 4.1).
--
-- One row per scan of a mount or a folder under it. tree is gzip compressed JSON:
-- the folder tree with owner tags, the per-owner totals and the largest files.
-- The scanner keeps the two most recent finished scans per mount; growth is the
-- difference between them.
CREATE TABLE du_scans (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mount       TEXT NOT NULL,
    root        TEXT NOT NULL,
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    status      TEXT NOT NULL,        -- running|done|failed|canceled
    bytes       INTEGER,
    files       INTEGER,
    tree        BLOB,
    largest     BLOB,
    error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX du_scans_mount ON du_scans (mount, started_at);
