# Panel configuration backups: plan

Status: **built 2026-12-22 (branch `panel-backups`); the smoke script passed on an arm64 host; §6 is not complete.** §10 lists
where the code differs from this plan and what the 2026-12-22 run covered. **Plan rewritten 2026-11-25 for panel scope only. Site data is backed up by zerobyte, a separate
service, and is out of scope here.** Ratified 2026-11-25: X1 (age), the `VACUUM INTO` copy and scrypt
logN 17. Deferred 2026-11-25: S3 targets. Other decisions unratified. Migration number reserved:
`0023`. Ubuntu first; EL (Rocky/RHEL) stays in **M9**.

Written after reading `internal/store` (`store.go`, `migrate.go`, `migrations/0001`-`0021`),
`internal/secretbox`, `internal/tls`, `internal/sites` (`manager.go`, `files.go`, `reconcile.go`),
`internal/nginx/paths.go`, `internal/install` (`layout.go`, `unit.go`), `internal/firewall`
(`render.go`, `service.go`, `apply.go`), `internal/cron`, `internal/jobs`, `internal/settings/keys.go`,
and the step 0 measurements on the sandbox. Claims marked **(verified)** were checked in code or on
the sandbox.

## 1. Goal

The operator can take, keep and restore byte-exact backups of the **panel's configuration**, enough to
rebuild the panel on a fresh host. The archive holds:

- `db/panel.db`: a `VACUUM INTO` copy of the whole database. It holds the site, alias, proxy route, WAF,
  PHP pool and certificate rows, DNS providers, cron and app definitions, settings, users and sealed
  secrets. `VACUUM INTO` is a consistent snapshot; step 0 chose it over SQLite's backup API (§5).
- `secret.key`, so sealed secrets open after a restore.
- The configuration files the database does not regenerate: `nginx/sites/`, `nginx/includes/` (raw,
  operator-editable) and `ssl/` (certificates and keys, including uploaded certificates that have no ACME
  source).

**Site data is out of scope.** Web roots, application working directories, cron scripts and user
databases are backed up by **zerobyte**, a separate service. This plan does not read or restore them.

The rest is as before: encryption of every archive, a disk-space preflight, retention (keep N daily,
weekly, monthly), a periodic test restore (`verify`), jobs with SSE output, a weekly and a per-plan
schedule through a cron built-in, failures to `notify.Emitter` (`docs/design/notifications-plan.md`),
and one **Backups** page.

What does not change: the confedit pipeline (restored nginx files are applied through one confedit
change, so a failing `nginx -t` rolls back), the "database first" rule (`docs/plan.md` §2), secretbox's
format, the cron table, and the nginx and PHP runtimes (rebuilt from the Store, never backed up).

**Backups vs the config-as-code export** (sibling plan): the export is YAML of *definitions*, secret-free
and meant to be read and re-applied. A backup is an encrypted, byte-exact copy of *state*. The backup
does not use the export format for its rows, so a change to the export never breaks old archives.

## 2. Current state

| Area | What exists | Path |
|---|---|---|
| Backups | **Nothing.** Only a row in the cross-cutting table ("`panel.db` online backup ... with retention") and a runbook note. No code, no `backups` dir | `docs/development-plan.md:850`, `docs/RUNBOOK.md:89-92` |
| SQLite | `modernc.org/sqlite v1.62.0`, WAL, 4-conn pool. `store.Open` runs forward migrations. Live `panel.db` on the sandbox: 15.7 MB, schema 21 (verified) | `internal/store/store.go`, `migrate.go` |
| Secrets | `data/secret.key` (32 B, 0600) feeds secretbox: AES-256-GCM, value `v1:<keyid>:<b64>`, aad `table.column:rowkey`. The aad names rows, not hosts, so **panel.db + the same secret.key open on any host** | `internal/secretbox`, `internal/install/layout.go:96`, `internal/tls/store.go:272` |
| Sealed columns | `acme_accounts.key_sealed`, `.registration_sealed`, `dns_providers.credentials_sealed` | `migrations/0012_tls.sql` |
| Plaintext secrets in db | `Secret` settings (`waf.turnstile.secret`, ACME EAB HMAC key) are masked in the UI only; no sealing call in `internal/settings` (**verified**; X2) | `internal/settings/keys.go:398,437` |
| Site rows | `sites`, `site_aliases`, `site_proxy_routes`, `site_waf`, `php_pools`, `certs` (`provider` names a `dns_providers` row). No foreign keys | `migrations/0007-0020` |
| Site files on disk | `/www/panel/nginx/sites/<domain>.conf` and `nginx/includes/<domain>/`, operator-editable raw, so the disk is not derivable from rows (`ErrDetached`) | `internal/nginx/paths.go:98-110`, `sites/files.go:44` |
| Certificates | `/www/panel/ssl/sites/<domain>/{fullchain,privkey}.pem` (key 0600 plaintext), and the panel's own certificate | `internal/tls/paths.go`, `files.go` |
| Cron | `cron_jobs` has no site column; built-ins are a name → `BuiltinFunc` map seeded from `defaultJobs`; `Schedule.Next` exists | `internal/cron/builtin.go:18,32,42`, `schedule.go:185` |
| Jobs | `Manager.Start(ctx, kind, fn)` with progress and SSE output | `internal/jobs/jobs.go:201` |
| Disk space | `unix.Statfs` already used | `internal/fm/fs_linux.go:353` |
| Dependencies | lego, `x/crypto`, `x/net`, `x/sys`, sqlite. No zstd or age yet | `go.mod` |
| Firewall at boot | `panel-firewall.service` (`internal/install/unit.go:22-37`) runs `panel firewall restore` before `network-pre.target`, replaying the **confirmed** ruleset in `fw_state` (`migrations/0010_firewall.sql`, `firewall/service.go:443`). The 60 s confirm timer covers only pending applies; the boot replay has no timer (**verified**) | same |
| www account | Fixed UID/GID 1500 on every host | `internal/install/layout.go:37` |

## 3. Decisions (unratified unless marked)

Numbers follow the earlier draft so the sibling plans' cross-references still resolve. Retired numbers are
listed at the end.

| # | Decision | Recommendation |
|---|---|---|
| D1 | Archive engine | **Full `tar` + zstd per run, GFS retention.** The panel's configuration is small (the database is about 16 MB), so dedup is not needed |
| D2 | Compression | **`github.com/klauspost/compress/zstd`**. gzip is the fallback: ~13% larger and ~6x slower to compress (§5) |
| D3 | S3 targets | **Deferred 2026-11-25 by the operator (§8).** Design kept for later |
| D4 | Encryption | **Every archive is encrypted, local ones too, with `filippo.io/age`** (X1, ratified). Encrypted to the keyring's public recipient (X25519). Unattended runs need only the public key |
| D5 | Backup identity and `secret.key` | **An age X25519 identity, random, never derived from `secret.key`.** Its secret is sealed (secretbox) in `backup_keys`, so verification runs unattended. Each identity is also written to the backup directory as a keyring file encrypted with an operator passphrase (age scrypt, **work factor logN 17**, ratified). A fresh host needs only the passphrase. The passphrase is never stored. Archives **include `secret.key` inside the encryption**. No backups run until a passphrase is set |
| D6 | Passphrase change | **Keyring, not re-encryption.** A change adds an identity and makes it current; old identities stay sealed, so old archives still open here. Keyring files are never rewritten; the object name carries the key ID |
| D7 | Database copy | **`VACUUM INTO` of the whole `panel.db`** (ratified). No trimming: the earlier per-site trim is retired with site restore. Restore runs the panel's own forward migrations and refuses an archive from a newer schema |
| D8 | Schedules | **One plan row** (`backup_plans`, `id = 1`). One built-in `backup.scheduler` (job `backups`, every 15 min) runs the plan when `cron.Schedule.Next` after `last_run_at` is due. One built-in `backup.verify` runs weekly on the newest `ok` archive |
| D11 | Restore path | **CLI only, daemon stopped**: `pbp restore panel <file>` on a host after `pbp install`. Swapping `panel.db` under the running daemon is not safe. The UI has no restore |
| D13 | Consistency | `panel.db` is consistent (`VACUUM INTO`). Each config file is read once; a file whose size or mtime changed during the read is recorded as `changed` and the run ends `succeeded with warnings` |
| D14 | Scope (new) | **Panel configuration only**: `panel.db`, `secret.key`, `nginx/sites/`, `nginx/includes/`, `ssl/`. Excluded: site web roots, app working directories, cron scripts, logs, `history/`, `trash/`, `uploads/`, cache, runtimes, Docker volumes |
| D15 | Handoff to zerobyte (new) | Archives and keyring files go to `backup.local_dir` (default `/www/panel/data/backups`). **zerobyte, configured by the operator, copies that directory off the host.** The panel does not configure zerobyte and cannot confirm the copy happened (R10) |

**Retired with site scope:** the earlier D9 (cron and apps tied to a site), D10 (restore a site that
exists), and D12 (the encrypted `.idx` sidecar for browsing). The panel archive is small enough to
verify whole, so no sidecar is written.

## 4. Design

### 4.1 Package layout

`internal/backup` (Linux-only parts behind `_linux.go`):

- `backup.go`: `Service`: the plan, runs, retention, one-run-at-a-time mutex, `notify.Emitter`.
- `format/`: age wrapping, zstd, tar writer and reader, manifest types.
- `keys.go`: age identities; the secret sealed with secretbox (aad `backup_keys.identity:<id>`); keyring
  files (age scrypt, logN 17).
- `panel.go`: the four parts (§4.6).
- `retention.go`, `verify.go`, `preflight_linux.go`, `restore_linux.go`.

### 4.2 Archive format

```
age file: one X25519 stanza per recipient (the keyring's public key)
  payload = age STREAM (64 KiB authenticated chunks) over zstd(tar)
```

age supplies the magic, the header MAC and the chunk authentication, so the format has no version of
its own. Tar members, manifest first so verification can stream:

| Member | Content |
|---|---|
| `manifest.json` | kind `panel`, created, panel version, schema version, host, and per entry: path, mode, uid, gid, size, mtime, sha256, `changed` |
| `db/panel.db` | the `VACUUM INTO` copy |
| `secret.key` | 0600 in the archive |
| `nginx/sites/*`, `nginx/includes/**` | as they are on disk |
| `ssl/**` | as they are on disk |

Object names: `panel-<UTC yyyymmddThhmmssZ>-<key_id>-<rand4>.pbk`. The key ID is a public hash of the
recipient, so a fresh host knows which keyring file to unlock. Keyring files: `keyring/<key_id>.age`, in
the same directory.

### 4.3 Data model: `migrations/0023_backups.sql`

```sql
CREATE TABLE backup_keys (                 -- D5/D6 keyring
    id               TEXT PRIMARY KEY,     -- short hash of the recipient (public)
    recipient        TEXT NOT NULL,        -- age1... public key
    identity_sealed  TEXT NOT NULL,        -- age secret key, secretbox, aad backup_keys.identity:<id>
    current          INTEGER NOT NULL DEFAULT 0 CHECK (current IN (0,1)),
    created_at       TEXT NOT NULL
);
CREATE TABLE backup_plans (                -- one row: the panel plan
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    schedule      TEXT NOT NULL DEFAULT '40 2 * * *',
    keep_daily    INTEGER NOT NULL DEFAULT 7,
    keep_weekly   INTEGER NOT NULL DEFAULT 4,
    keep_monthly  INTEGER NOT NULL DEFAULT 6,
    enabled       INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1)),
    last_run_at   TEXT,
    updated_at    TEXT NOT NULL
);
INSERT INTO backup_plans (id, updated_at) VALUES (1, strftime('%Y-%m-%dT%H:%M:%SZ','now'));
CREATE TABLE backup_archives (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    object_name    TEXT NOT NULL UNIQUE,   -- file name in backup.local_dir
    key_id         TEXT NOT NULL,
    size           INTEGER NOT NULL DEFAULT 0,
    sha256         TEXT NOT NULL DEFAULT '',   -- of the encrypted file
    entries        INTEGER NOT NULL DEFAULT 0,
    status         TEXT NOT NULL CHECK (status IN ('running','ok','warnings','failed','pruned','missing')),
    error          TEXT NOT NULL DEFAULT '',
    job_id         TEXT NOT NULL DEFAULT '',
    verified_at    TEXT,
    verify_result  TEXT NOT NULL DEFAULT '' CHECK (verify_result IN ('','ok','failed')),
    verify_error   TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL
);
```

The archive table caches what is in the directory. A **rescan** reconciles it: a file without a row gets
one (key ID from its name), and a row whose file is gone becomes `missing`. There is no target table.

### 4.4 Settings keys (group `Backups`, `internal/settings/keys.go`)

| Key | Type | Default | Notes |
|---|---|---|---|
| `backup.local_dir` | path | `/www/panel/data/backups` | archives, keyring files and staging (`.staging/`); created 0700 (D15) |
| `backup.min_free_percent` | int 1-50 | `10` | preflight floor on the staging filesystem |
| `backup.zstd_level` | int 1-19 | `3` | |
| `backup.verify_sample` | int 0-100 | `100` | percent of entries whose sha256 a verify recomputes |

Keys, plan and archives are rows, not settings.

### 4.5 API (`internal/httpapi/handlers_backup.go`; `docs/API.md`)

```
GET    /api/backups/key                 status: set?, current id, created
PUT    /api/backups/key                 {passphrase, confirm} -> new current identity
GET    /api/backups/plan                schedule, retention, enabled, last run
PUT    /api/backups/plan                update schedule, retention, enabled
POST   /api/backups/run                 job backup.run -> {job}
GET    /api/backups/archives            list (rescans the directory first)
POST   /api/backups/archives/{id}/verify    job backup.verify
GET    /api/backups/archives/{id}/download  the encrypted .pbk, streamed
DELETE /api/backups/archives/{id}       removes the file
POST   /api/backups/rescan              job backup.rescan
```

No restore route (D11). Every unsafe route goes through the audit middleware (`httpapi/auditmw.go`), and
the route-enumeration audit test covers them.

CLI (`cmd/panel`): `pbp backup panel` (manual, e.g. before an upgrade) and `pbp restore panel <file>`
(prompts for the passphrase on the tty; refuses while `panel.service` is active).

### 4.6 Parts

```go
type Part interface {
    Name() string                                              // "paneldb", "secretkey", "nginx", "ssl"
    Estimate(ctx context.Context) (int64, error)               // bytes, for the preflight
    Write(ctx context.Context, tw *format.TarWriter, m *format.Manifest) error
    Restore(ctx context.Context, tr *format.TarReader, dst Roots) error
}
```

Parts: `paneldb` (VACUUM INTO into staging, then streamed), `secretkey`, `nginx` (`nginx/sites`,
`nginx/includes`), `ssl`. `Roots` names the five scope paths; a restore writes only beneath them.
Databases other than panel.db are out of scope: a future DB feature adds a part without a format change.

### 4.7 Flows

**Backup run** (`backup.run`): preflight (`Estimate` × 1.1 must fit on staging with `min_free_percent`
left) → `VACUUM INTO` to staging → stream the four parts into `format` → write `.staging/<name>.pbk` →
rename into `backup.local_dir` → row `ok` (or `warnings` if a file was `changed`) → retention prune (GFS:
newest per day, ISO week and month; never the newest `ok`) → `notify` success (Resolved on key
`backup:panel`) or `backup.failed` (critical). Staging is removed on every exit path.

**Panel restore on a fresh host** (CLI, daemon stopped): `pbp install` → copy the `.pbk` and its keyring
file to the host → `pbp restore panel <file>` (passphrase) → verify the age header and manifest → refuse a
newer schema → write `panel.db` to a new file, then rename → write `secret.key` 0600 → write the
nginx and ssl files beneath their roots → reset the host-specific settings (`panel.bind`, `panel.domain`)
and clear the confirmed firewall ruleset in `fw_state` (R8), **unless** `--keep-network` → print what was
reset → `systemctl start panel`. The first start validates the restored nginx files through confedit
(`nginx -t`, with rollback). Sites that need a runtime wait for the Store to install it.

**Verify** (`backup.verify`): decrypt → stream the tar, recompute sha256 of `verify_sample`% of entries
against the manifest → open the `panel.db` copy in a temp dir, run `PRAGMA integrity_check` and the
forward migration → check `secret.key` opens a sealed value from that copy. Nothing touches live files.
Result on the row; `backup.verify_failed` (critical) on failure, resolved on the next pass.

## 5. Steps

Each step ends green on the gate (`go test ./cmd/... ./internal/...` in WSL, CI golangci-lint on changed
code, vitest for UI steps) and is committed on its own.

### Step 0: spike on the sandbox `.106` (done 2026-11-25, no product code)

Run read-only against the live panel; scratch work in `/root/spike` on the box. Measured with the sqlite3
CLI, the zstd and gzip CLIs and the Go age library. The product uses the Go SQLite driver and
`klauspost/compress`, so the ordering should hold but the numbers will differ. The age CLI (1.2.1) cannot
read a passphrase from the environment, so the scrypt numbers come from the library.

| Item | Measured | Effect on the plan |
|---|---|---|
| Live `panel.db` copy (15.7 MB, WAL, schema 21) | `.backup` 0.10 s, integrity ok | none |
| 70 MB db, no writer | `.backup` 0.24 s | none |
| 70 MB db, writer inserting 4 KB every 50 ms | `.backup` **12.7 s** (restarts on each source write); `VACUUM INTO` **0.39 s**, integrity ok, 12,200 rows | **Copy is `VACUUM INTO`** (D7, ratified) |
| Trim of the live db to one site (informational) | 15.7 MB → 0.30 MB; integrity ok | not used: panel scope copies the whole db |
| Compression, 147 MB tree (`/usr/share`) | zstd -3: 40.8 MB, 0.69 s compress, 0.17 s decompress. gzip -6: 46.2 MB, 4.15 s, 0.39 s | **D2 confirmed**; gzip fallback ~13% larger, ~6× slower to compress |
| age X25519 on the 40.8 MB payload | encrypt 0.04 s, decrypt 0.05 s, +10 KB, round trip identical | **D4 confirmed** |
| age scrypt, Go library, logN 16 / 17 / 18 | encrypt + decrypt 0.19 + 0.18 s / 0.37 + 0.47 s / 0.96 + 0.90 s; process peak RSS 135 / 266 / 528 MB | **D5: logN 17** (ratified). One derivation uses 128·N·r bytes, so 128 MiB at 2^17 |
| Firewall replay (R8) | Not run live: `fw_state` on `.106` is empty (`1|0|||`). Code: the ruleset writes the SSH ports read at apply time as ACCEPT rules (`render.go:153`, `service.go:161`) | **R8 stands** |
| Boot with a restored `panel.db` and no nginx | Not run: `.106` has nginx and the live edge | **Open**: needs a host without nginx |
| Live R8 replay on a host with another SSH port | Not run: no safe way to apply a foreign ruleset over the only SSH session | **Open** |

### Step 1: container format and keys

- `internal/backup/format`: age writer and reader (recipient and identity wrapping), zstd, tar wrapper,
  manifest types. `internal/backup/keys.go`: identity generation, keyring files (age scrypt logN 17),
  seal and open of the identity via secretbox.
- Migration `0023_backups.sql` (§4.3) + migration test (applies on a fresh db and on one at 0021).
- Tests: round trip; truncated, tampered and reordered ciphertext, wrong identity and wrong passphrase
  fail closed; a two-recipient archive opens with either identity; keyring round trip; fuzz the tar reader.
- Done when a 1 GiB synthetic stream round-trips at bounded memory (<64 MiB).

### Step 2: local directory and panel backup

- `local` storage: atomic rename, 0600 files, 0700 directories, `Free` via Statfs, rescan.
- Parts `paneldb`, `secretkey`, `nginx`, `ssl`; `backup.run` (job) with preflight, staging, `changed`
  detection, retention (`retention.go`).
- `pbp backup panel` CLI.
- Tests: backup during concurrent writes yields an `integrity_check`-clean copy; `secret.key` appears
  only inside the encrypted body (grep the file for its bytes); retention keeps exactly the GFS set on
  synthetic timelines (DST, month ends); a `changed` file ends the run `warnings`.

### Step 3: restore and verify

- `pbp restore panel`: daemon-stopped check, network-settings guard, the firewall clear step (R8), refusal
  of a newer schema, path confinement to the five `Roots`.
- `backup.verify` (job) and the weekly built-in.
- Tests: restore into a temp root reproduces every sha256, mode and uid/gid; hostile archive (escape,
  `..`, absolute path, link) rejected; verify flags a corrupted archive; a restored detached nginx site
  file survives the first reconcile byte-for-byte (**open question**: confirm how `reconcile` treats
  detached files before this test is written).

### Step 4: scheduling, notifications, HTTP

- Built-ins `backup.scheduler` and `backup.verify` added to `cron.defaultJobs` and registered next to
  `tls.renew` (`cmd/panel/tls.go:123`); wiring in `cmd/panel/serve.go`.
- `notify.Emitter` dependency (no-op until the sibling lands): `backup.failed` critical,
  `backup.succeeded` info, `backup.verify_failed` critical; keys `backup:panel` and `backup-verify:panel`.
- `handlers_backup.go`, `docs/API.md`; audit-route test green.
- Tests: the scheduler runs the plan once per due slot, skips while one runs, catches up one missed slot
  after downtime; handler tests show secrets are never echoed.

### Step 5: UI

- `web/src/pages/BackupsPage.tsx`: key card (set or change, recovery warning, "verify passphrase"),
  plan (schedule, retention, enabled, Run now), archives table (status, size, verified, Verify,
  Download, Delete), and the directory path with a note that zerobyte must copy it off the host (D15).
- Job output through the existing jobs SSE view.
- vitest for the page; a delete confirm names the file.

## 6. Host gate: `scripts/smoke/11-backups.sh`

On the Ubuntu sandbox (re-confirm the IP), with the existing test sites on the box:

1. Set a passphrase; run a manual `pbp backup panel`; `ok`; the archive and its keyring file exist in
   `backup.local_dir`.
2. The plaintext of `secret.key` and of a `privkey.pem` does not appear in the archive (grep).
3. Change state: edit a site's nginx include, change a WAF rule, add an uploaded certificate. Run the
   plan. Then change the state again (delete the certificate, edit the include back).
4. `pbp restore panel` onto the same host (daemon stopped): the include, the WAF rule and the certificate
   come back; `curl` serves the old content; `nginx -t` passes.
5. A crafted archive whose nginx file fails `nginx -t`: the first start rolls it back and the site keeps
   serving.
6. Corrupt one byte in an archive: verify fails and `backup.verify_failed` is recorded; a fresh run passes.
7. Fill the disk to below the floor: the run is refused by the preflight with a clear message.
8. Retention: run ten times with a test-only clock hook and check the kept set.
9. **Fresh host** (a newly provisioned Ubuntu VM): `pbp install` → copy the archive and keyring →
   `pbp restore panel` with the passphrase → start → log in with the **old** password → the ACME account
   and DNS provider open (no `ErrUnknownKey`) → install nginx and PHP from the Store → the sites come back
   from the rows, and their nginx files are applied. Site data is restored separately from zerobyte and
   is not part of this gate.
10. Reboot the restored host: everything comes back, and SSH stays reachable after the firewall unit runs
    at boot (R8).

Deferred: S3 (one run against R2 or B2). EL: M9.

## 7. Risks

- **R1 Size.** Small now: the database is about 16 MB and the configuration files are kilobytes to
  megabytes. Revisit only if `job_output` and `audit_log` grow (they are in `panel.db`, §5 step 0).
- **R2 Lost passphrase = lost backups.** By design. Mitigated by the one-time warning, a "verify
  passphrase" action, and a printable recovery sheet (key ID and date, never the key).
- **R3 Sealed key and `secret.key` in one archive.** Both sit inside the passphrase encryption; anyone
  with the passphrase gets everything. Accepted: the passphrase is the root of trust for backups.
- **R4 Restore writes as root under `/www/panel`.** Only beneath the five `Roots`, with validated member
  names, into new files and then renamed. Security review of step 3 before merge.
- **R5 Schema drift.** Old archives rely on migrations staying replayable; a golden archive from each
  release in `testdata/` keeps it honest.
- **R6 S3 (deferred).** Provider quirks surface late; revisit with D3.
- **R7 Config read during a run.** A file written during the read is recorded as `changed` (D13). Warned,
  not prevented.
- **R8 Host-specific state in `panel.db`** (bind address, panel domain, firewall rules naming the old SSH
  port, panel certificate for the old IP). The CLI resets the network-binding settings by default. The
  60 s confirm timer does **not** cover the firewall at boot: `panel-firewall.service` replays the last
  *confirmed* ruleset with no timer (§2, *Firewall at boot*). A ruleset written for the old host's SSH port
  could cut SSH on the restored host, so the restore CLI clears the confirmed ruleset unless
  `--keep-network` is passed. The operator re-applies from the Firewall page under the timer.
- **R9 Memory.** Streaming throughout; no member is buffered whole.
- **R10 Off-host copy is zerobyte's job.** Until zerobyte copies `backup.local_dir`, the archives share a
  disk with the panel and do not protect against disk loss. The panel cannot confirm that zerobyte ran.
  The Backups page shows the newest archive's age so a stale copy is visible.

## 8. Out of scope

- **Site data**: web roots, application working directories, cron scripts, user databases. zerobyte backs
  these up. The panel does not read or restore them.
- S3-compatible targets (vendored SigV4, MinIO, R2, B2, AWS): deferred by the operator on 2026-11-25.
- Database dumps for user databases (no DB feature exists; the `paneldb` part is the only database).
- Dedup and incremental repositories, snapshots (LVM, btrfs, ZFS), block-level backups.
- The nginx and PHP runtimes, Docker images and volumes, `history/`, logs, trash.
- Restore into another domain; partial row restores; cross-panel migration of sites between live panels.
- Other remote kinds (SFTP, WebDAV, Google Drive).
- EL (Rocky/RHEL) host gate: M9.

## 9. Ratification and revision log

Before step 1 starts, ratify:

1. **Scope (D14)**: is `nginx/sites`, `nginx/includes` and `ssl/` (which includes site certificates and
   keys) panel configuration, or site data for zerobyte? This draft says panel.
2. **Handoff (D15)**: zerobyte is configured to copy `backup.local_dir` (`/www/panel/data/backups`). Confirm
   the directory, or name another.
3. **R8**: an operator OK for the restore CLI to clear the confirmed firewall ruleset (`--keep-network`
   opts out).
4. **X2** (plain-text secret settings): the roadmap puts it first. Backups do not depend on it for safety.
5. **Open step 0 items**: the boot check with no nginx and the live R8 replay both need a host other than
   `.106`.

Already ratified 2026-11-25: X1 (age), the `VACUUM INTO` copy, scrypt logN 17.

Revision log:

- 2026-11-25: rewritten for panel scope. Site backup, site restore, paths restore, the site trim and the
  table classification (§4.8 of the earlier draft) are removed. Retired: D9, D10, D12. Added D14 and D15.
- 2026-11-25: S3 deferred (D3, §8). Step 0 run on `.106`; results in §5.
- 2026-11-25: age per X1; argon2id and the custom STREAM format removed (`1079a4b` keeps the old draft).
- 2026-11-25: closed the `(assumed)` claims: no sealing call in `internal/settings`; reconcile records a
  missing nginx build and keeps serving (`sites/reconcile.go:79-101`).
- 2026-11-25: R8 corrected: the firewall boot replay has no confirm timer.

## 10. As built (2026-12-22)

The three open choices of §9 were taken as recommended, not ratified by the operator: the D14 scope,
`/www/panel/data/backups` as the directory (D15), and the restore clearing the confirmed firewall
ruleset unless `--keep-network` (R8).

Differences from the plan above:

- **Scope** also holds `nginx/nginx.conf`, `panel-main.conf` and `panel-http.conf`.
- **Manifest last, not first**, so no plaintext copy of `secret.key` is staged to hash it beforehand.
- **`backup_keys.keyring`** column added, so a lost keyring file is written again.
- **Staging** is `data/.backup-staging`, not inside the backup directory, which leaves the host.
- **`backup.verify_sample` dropped:** a verify always checks every entry.
- **No `POST /api/backups/rescan`:** listing the archives rescans the directory.
- **Restore** runs `nginx -t` itself and reverts the nginx files on failure, instead of relying on the
  first start through confedit. It keeps what it replaced in `data/pre-restore-<time>/` and ends every
  session.
- **Code layout:** no `Part` interface and no `format/` package; `internal/backup` holds flat files.
- **Smoke script** covers §6 items 1-4 and 6, using a marker file under `nginx/includes/` rather than a
  real site change. Item 8 (retention) has Go tests. Item 7 (preflight refusal) has no test. Item 5: the
  revert of the nginx files has a Go test, the `nginx -t` failure that triggers it in the CLI does not.
  Items 9 and 10 are by hand.

**Host run 2026-12-22:** `11-backups.sh` passed 28 of 28 on an arm64 Ubuntu 26.04 lab host with four
sites and two apps, upgraded in place from schema 27 (migration `0023` applied among the later ones).
The restore was on the same host with `--keep-network`. A fresh host, a reboot and the firewall reset
remain untested on a host.
