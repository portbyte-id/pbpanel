-- Security checks (docs/design/security-checks-plan.md §4.2). The plan reserved
-- 0026; that number was taken before this was built.
CREATE TABLE security_runs (
  id          INTEGER PRIMARY KEY,
  trigger     TEXT NOT NULL,               -- manual | cron | fix
  families    TEXT NOT NULL,
  started_at  TEXT NOT NULL,
  finished_at TEXT NOT NULL DEFAULT '',
  score       INTEGER,
  errors      TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE security_findings (
  id          INTEGER PRIMARY KEY,
  check_id    TEXT NOT NULL,
  target      TEXT NOT NULL,
  family      TEXT NOT NULL,
  severity    TEXT NOT NULL,
  status      TEXT NOT NULL,               -- open | resolved
  title       TEXT NOT NULL,
  evidence    TEXT NOT NULL,               -- JSON array of lines
  first_seen  TEXT NOT NULL,
  last_seen   TEXT NOT NULL,
  resolved_at TEXT NOT NULL DEFAULT '',
  UNIQUE (check_id, target)
);

CREATE TABLE security_accepts (
  check_id    TEXT NOT NULL,
  target      TEXT NOT NULL,               -- '*' accepts the whole check
  reason      TEXT NOT NULL,
  accepted_at TEXT NOT NULL,
  expires_at  TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (check_id, target)
);

CREATE TABLE security_events (
  id       INTEGER PRIMARY KEY,
  check_id TEXT NOT NULL,
  target   TEXT NOT NULL,
  at       TEXT NOT NULL,
  kind     TEXT NOT NULL,                  -- opened|resolved|reopened|accepted|unaccepted|fixed|fix_failed
  detail   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX security_events_target ON security_events(check_id, target, at);

-- What the last scan learned that is not a finding (the package list).
CREATE TABLE security_state (
  name  TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE security_integrity_sites (
  site         TEXT PRIMARY KEY,
  root         TEXT NOT NULL,
  baselined_at TEXT NOT NULL,
  files        INTEGER NOT NULL,
  truncated    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE security_integrity_files (
  site   TEXT NOT NULL,
  path   TEXT NOT NULL,
  size   INTEGER NOT NULL,
  mtime  TEXT NOT NULL,
  sha256 TEXT NOT NULL,                    -- '' for files above the hash limit
  PRIMARY KEY (site, path)
) WITHOUT ROWID;

CREATE TABLE security_ssh_pending (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  token        TEXT NOT NULL,
  started_at   TEXT NOT NULL,
  deadline     TEXT NOT NULL,
  prev_present INTEGER NOT NULL,
  prev_body    TEXT NOT NULL
);
