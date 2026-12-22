-- Panel configuration backups (docs/design/backups-plan.md §4.3).

-- One age identity per passphrase ever set. The secret is sealed with secretbox
-- so verification runs unattended; `keyring` is the same secret encrypted with
-- the operator's passphrase, written beside the archives so a fresh host can
-- open them.
CREATE TABLE backup_keys (
    id              TEXT PRIMARY KEY,
    recipient       TEXT NOT NULL,
    identity_sealed TEXT NOT NULL,
    keyring         BLOB NOT NULL,
    current         INTEGER NOT NULL DEFAULT 0 CHECK (current IN (0,1)),
    created_at      TEXT NOT NULL
);

-- One row: the panel has one backup plan.
CREATE TABLE backup_plans (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    schedule     TEXT NOT NULL DEFAULT '40 2 * * *',
    keep_daily   INTEGER NOT NULL DEFAULT 7,
    keep_weekly  INTEGER NOT NULL DEFAULT 4,
    keep_monthly INTEGER NOT NULL DEFAULT 6,
    enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_run_at  TEXT,
    updated_at   TEXT NOT NULL
);
INSERT INTO backup_plans (id, updated_at) VALUES (1, strftime('%Y-%m-%dT%H:%M:%SZ','now'));

-- A cache of what is in the backup directory; a rescan reconciles the two.
CREATE TABLE backup_archives (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    object_name   TEXT NOT NULL UNIQUE,
    key_id        TEXT NOT NULL,
    size          INTEGER NOT NULL DEFAULT 0,
    sha256        TEXT NOT NULL DEFAULT '',
    entries       INTEGER NOT NULL DEFAULT 0,
    status        TEXT NOT NULL CHECK (status IN ('running','ok','warnings','failed','pruned','missing')),
    error         TEXT NOT NULL DEFAULT '',
    job_id        TEXT NOT NULL DEFAULT '',
    verified_at   TEXT,
    verify_result TEXT NOT NULL DEFAULT '' CHECK (verify_result IN ('','ok','failed')),
    verify_error  TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);
