# Isolation per site: plan

Status: **plan, not started; decisions unratified.** Migration number proposed: `0032`.
**This is the most invasive of the site-feature plans**: it changes file ownership on disk and
the identity PHP runs as. Its step 0 is a full spike, and every existing site moves over only by
an explicit per-site action.

Written after reading the PHP pool and FPM templates (`internal/php/settings.go`:
`poolTemplate` with `user = {{.User}}`, `listen.owner/group`, `listen.mode = 0660`;
`fpmConfTemplate`; `idlePool`), the PHP unit (`internal/php/runtime.go` `UnitText`: one FPM
master per **version**, root master, `ProtectSystem=strict`, `ProtectHome=read-only`,
`PrivateTmp=true`, `ReadWritePaths` = run dir, site logs, FPM log, sites root and allowed roots,
no `NoNewPrivileges` because of a setgid sendmail helper), the site manager's ownership code
(`internal/sites/manager.go:524` and `php.go:73`: web roots and PHP logs chowned to
`nginx.WWWUID/WWWGID`), the install user (`internal/install/steps.go` `ensureUser`,
`osdep.EnsureUser`), nginx's `user www;` (`render.go` `mainConfTemplate`), the file manager's
recursive chown with guardrails (`internal/fm/fs_linux.go` `Chown`, `CheckRecursive`), apps'
`user` field (`internal/apps/model.go`), and cron jobs' `user` field.

## 1. Goal

One compromised site cannot read or change another site:

- Each site gets **its own Unix user and group**. Its PHP pool runs as that user; its files are
  owned by it; other sites' PHP processes cannot read them.
- nginx can still **read** every site's static files and reach every pool's socket.
- PHP is confined to the site's own tree with `open_basedir`, and gets its **own temp directory,
  upload directory and session directory**, so sessions and temp files are not shared.
- Optionally, a site's processes **cannot see** other sites' processes.
- Cron jobs and apps that belong to a site run as the site's user.
- Files the operator uploads through the file manager into a site get the site's owner, so the
  site can still write where it needs to.
- Existing sites keep working untouched until the operator isolates them; new sites are isolated
  by default once the feature has passed its host gate.

## 2. Current state

- **Every PHP pool runs as `www`**, the same user nginx runs as. Every web root is
  `www:www`. So any PHP script on the host can read `wp-config.php` / `.env` of every other site,
  write into its files, and read its PHP error log.
- **One FPM master per PHP version**, with one `PrivateTmp`. All pools on that version share
  `/tmp`. PHP's default session store is files under the system temp dir when
  `session.save_path` is empty, so **sessions of all sites on a version likely sit in one
  directory, readable by all of them** (step 0 confirms with the panel's php.ini).
- **Sockets** are `www:www 0660`: fine for nginx, and nothing else needs them.
- **The unit's sandbox** limits writes to the sites root and allowed roots, but that is the same
  for all pools, so it does not separate sites from each other.
- **The file manager runs as root** and leaves new files owned by root unless the operator
  chowns them; the site manager chowns what it creates to `www`.
- **Users**: the installer creates `www` with fixed UID/GID (`WWWUID`/`WWWGID`) via
  `osdep.EnsureUser`. Nothing else creates users.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Identity | One system user + group per site: name `s_<pool name>` trimmed to 32 chars (pool names are already `[a-z0-9_]{1,48}` and unique), UID/GID from a reserved range **20000–29999** recorded in the DB (never reused while the row exists), home `/nonexistent`, shell `/usr/sbin/nologin`, no password. Created and removed through `osdep` (new `EnsureSystemUser`, `RemoveUser`) so EL support comes with osdep |
| D2 | File ownership | Web root and everything in it `s_x:s_x`, directories `0750`, files `0640`, writable paths the same (the owner writes). **nginx reads through group membership**: `www` is added to each site's group (`usermod -aG s_x www`). Other site users are in neither group, so they get nothing ("other" bits are 0) |
| D3 | nginx picking up new groups | nginx workers call `initgroups` when they start, so a **reload** (new workers) picks up a new supplementary group. Step 0 proves this on the sandbox; if it does not hold, the fallback is POSIX ACLs (`setfacl -m g:www:rX` with default ACLs on directories), which needs the `acl` package and a filesystem with ACLs on |
| D4 | Pool | `user = s_x`, `group = s_x`, `listen.owner = s_x`, `listen.group = www`, `listen.mode = 0660`. Plus `php_admin_value[open_basedir] = <root>:<data>/tmp:<data>/sessions:<data>/uploads`, `php_admin_value[upload_tmp_dir]`, `php_admin_value[session.save_path]`, `php_admin_value[sys_temp_dir]`, all under a per-site data dir **outside the web root**: `<root>/services/site-data/<domain>/` owned `s_x:s_x 0700`. `env[TMPDIR]` set to the same tmp |
| D5 | Hardening preset | Off by default, per site: `disable_functions = exec,passthru,shell_exec,system,proc_open,popen,pcntl_exec` and `allow_url_include = Off` (already default). Many apps (WP-CLI from PHP, image tools via exec) need exec, so it is a switch, not a default |
| D6 | Process visibility | `ProtectProc=invisible` in the PHP unit: processes then see only processes of their own UID (the root master still sees all). One unit setting covers every site on that version. Step 0 checks that FPM's slowlog (`ptrace` from the master) still works with it, since the slow-request plan relies on it |
| D7 | Separate masters | **Not in v1.** One FPM master per site (own unit, own `PrivateTmp`, own `ReadWritePaths`) is stronger but costs a master process per site and a unit per site. Reserved as a later "strict" mode for high-risk sites; the data model leaves room (`isolation.mode` = `user`, later `unit`) |
| D8 | File manager | When the file manager creates, uploads, extracts, copies or moves a file **into an isolated site's root**, it chowns the result to the site's UID/GID (directories 0750, files 0640) in the same descriptor-based operation. A path → owner lookup (longest-prefix match over isolated site roots) is passed into `fm` as an interface so `fm` does not import `sites`. A "Fix ownership" button per site runs the recursive chown as a job |
| D9 | Cron and apps | A cron job or app can be **attached to a site**; then its `user` is the site user and cannot be changed while attached. Unattached jobs keep their free `user` field |
| D10 | Moving a site over | "Isolate site" is a job: create user/group, add `www` to the group, create the data dir, render the pool and site files, **stop serving PHP for the site for the duration** (maintenance page if the maintenance plan exists, else a short window), `chown -R` and `chmod` with the fm guardrails (no crossing filesystems, no symlink following), reload nginx (new groups) and FPM, then a health check (HTTP GET of `/` through loopback compares status with the pre-move result). Any failure rolls back ownership from a recorded list (the job writes the previous owner/mode of every changed inode into a journal file first) |
| D11 | Reverse | "Remove isolation" is the same job in reverse, then the user and group are deleted. Deleting an isolated site deletes its user and group after the files |
| D12 | Default for new sites | A setting `sites.isolate_new` (default **false** until the host gate passes, then flipped to true in a later release). The UI shows the isolation state of every site and a warning banner while non-isolated PHP sites exist |
| D13 | Shared group-writable cases | Some apps need nginx to write (rare: nginx `client_body_temp` is elsewhere). Not supported in v1; static files stay read-only for nginx |
| D14 | SFTP | Out of scope here, but the site user is the natural owner for a future chrooted SFTP account (`ForceCommand internal-sftp`, `ChrootDirectory`); the plan avoids anything that would block that (no shell, home not used) |

## 4. Design

### 4.1 Data (`internal/store/migrations/0032_site_isolation.sql`)

```sql
CREATE TABLE site_users (
    domain     TEXT PRIMARY KEY REFERENCES sites (domain),   -- no cascade: the job removes it
    name       TEXT NOT NULL UNIQUE,
    uid        INTEGER NOT NULL UNIQUE CHECK (uid BETWEEN 20000 AND 29999),
    gid        INTEGER NOT NULL UNIQUE CHECK (gid BETWEEN 20000 AND 29999),
    mode       TEXT NOT NULL DEFAULT 'user' CHECK (mode IN ('user')),
    state      TEXT NOT NULL CHECK (state IN ('isolating', 'isolated', 'reverting')),
    hardened   INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);
ALTER TABLE cron_jobs ADD COLUMN site TEXT;      -- D9
ALTER TABLE apps ADD COLUMN site TEXT;           -- D9
```

### 4.2 Packages

- `internal/osdep`: `EnsureSystemUser(name, uid, gid)`, `AddToGroup(user, group)`,
  `RemoveUser(name)`, all with the same "probe, then act, refuse loudly on a human account" rules
  as `EnsureUser`.
- `internal/php`: `Pool` gains `User`, `ListenGroup`, `DataDir`, `Hardened`; the template uses
  them; with no isolation the values are today's (`www`), so non-isolated pools render
  byte-identical (golden test). The unit gains `ProtectProc=invisible` and the site-data root in
  `ReadWritePaths`.
- `internal/sites/isolation.go`: `Isolate(ctx, domain, progress)`, `Unisolate`, `Owner(path)`
  for fm, the health check, the ownership journal and rollback.
- `internal/fm`: an `OwnerFor(path) (uid, gid, ok)` hook used after create/upload/extract/
  copy/move.
- `internal/cron`, `internal/apps`: the `site` attachment.

### 4.3 API

| Method | Path | |
|---|---|---|
| GET | `/api/sites/{domain}/isolation` | state, user, uid, hardened, checks (`www` in group, root owner, stray files not owned by the site user, count) |
| POST | `/api/sites/{domain}/isolation` | `{action: isolate|remove}` → job |
| PUT | `/api/sites/{domain}/isolation` | `{hardened}` |
| POST | `/api/sites/{domain}/isolation/fix-ownership` | → job |
| GET | `/api/sites/isolation` | summary over all sites for the banner |

### 4.4 UI

An **Isolation** section in the site menu (under Security, next to Firewall): state, the user,
the checks, isolate/remove with a clear preview of what changes, the hardened switch with the
list of disabled functions, and the fix-ownership action. Sites list: a column or chip for
isolation. Dashboard/Sites banner while non-isolated PHP sites exist. Cron and app dialogs: a
"belongs to site" select. Ingot components; `audit_ui`.

## 5. Steps

### Step 0: spike on the Ubuntu sandbox (no product code)
By hand: two PHP sites with two users; prove that site A's PHP cannot read B's files or sessions;
nginx serves both sites' static files; a new group for `www` is picked up by `nginx -s reload`
(D3) or not; `ProtectProc=invisible` hides B's workers from A's `ps` and the FPM slowlog still
works; the panel's php.ini session path today (to confirm the shared-session finding);
`open_basedir` with the data dir does not break WordPress (install, upload media, update a
plugin) and Laravel (`storage/` writes, queue via cron as the site user). Measure `chown -R` time
for 100 000 files.

### Step 1: osdep user functions, migration, data dir layout

### Step 2: pool template and unit changes with byte-identical render for non-isolated pools

### Step 3: isolate / unisolate jobs with the ownership journal and rollback; health check

### Step 4: file-manager owner hook; fix-ownership job

### Step 5: cron and apps attachment

### Step 6: API, setting, UI, banner

### Step 7: host gate, runbook (how to recover a half-isolated site by hand), docs

## 6. Host gate (`scripts/smoke/23-isolation.sh`)

1. Two isolated PHP sites A and B. From A, `file_get_contents('<B root>/secret.php')` fails
   (open_basedir and permissions both: turn open_basedir off for the test to prove permissions
   alone hold).
2. A cannot read B's session files; `ls` of B's data dir from A fails.
3. `ps aux` from A (via a PHP `shell_exec` with hardened off) shows only A's processes.
4. nginx serves static files of both; PHP of both works; uploads work (WordPress media upload
   in A).
5. Upload a file into A through the file manager → owned by A's user.
6. Isolate a non-isolated site with 50 000 files: job finishes, health check passes, site serves.
   Kill the job midway → rollback leaves ownership as before (compare with a pre-run `find -printf
   '%u %g %m %p'` listing).
7. Remove isolation → files back to `www`, user and group gone.
8. A cron job attached to A runs as A's user.
9. Non-isolated sites: pool files and unit byte-identical to before (apart from the unit's
   `ProtectProc` and `ReadWritePaths` lines).

## 7. Risks

- **R1 Breaking a working site.** The move changes ownership of every file. D10's journal,
  rollback and health check are the guard; the host gate kills a job midway to prove rollback.
- **R2 Apps that write where they should not** (into the web root outside their upload dir)
  keep working, because the site user owns the whole root. Isolation is between sites, not
  inside one.
- **R3 Group membership changes need nginx workers to restart.** D3's fallback covers it if a
  reload is not enough.
- **R4 UID collisions** with users created outside the panel in the 20000–29999 range:
  `EnsureSystemUser` checks `/etc/passwd` and `/etc/group` and refuses; the allocator skips used
  ids.
- **R5 `ProtectProc=invisible`** may break a monitoring tool run from PHP; it is per unit, so a
  switch on the PHP version page can turn it off.
- **R6 open_basedir** has a small performance cost and breaks apps that read outside their
  tree (rare, sometimes `/usr/share/zoneinfo` or a CA bundle); the per-site field lets the
  operator add paths.

## 8. Out of scope

- One FPM master or container per site (D7, later "strict" mode).
- SFTP/SSH accounts per site (D14).
- Disk quotas per site user.
- Isolation for proxied apps that run in Docker (they are already separate containers).
- Isolating static-only sites (nothing executes there; they keep `www` ownership).

## Implementation status (2026-12-12)

Built on `claude/feat-site-isolation-dfed78`: the isolation backend (`internal/isolation`,
`internal/sites/isolation*.go`), the pool and unit changes (`internal/php`), the file-manager
owner hook (`internal/fm`), the `/api/sites/{domain}/isolation` routes, migration 0032 and
smoke script `scripts/smoke/23-isolation.sh`. Gate: `go test` green in WSL (the isolate
tests run as root); CI golangci-lint clean.

**Built since (2026-12-12, completion):**

- Cron jobs and apps attach to a site (`site` column, migration 0032). An attached job runs as the
  site's account, looked up at run time (`sites.AccountOf`); attached apps are rewritten when a site's
  account changes (`apps.ResyncSite`, called from the isolate and remove jobs).
- `sites.isolate_new` (D12, default off) isolates a new PHP site inside `Create`, under the same
  manager lock `Isolate` takes (`isolateLocked`). A failed isolation keeps the site and returns a
  warning on the create response.
- The UI: an Isolation section on PHP sites, a Shared/Own user chip and a warning banner on the sites
  list, and a "Belongs to site" select on the cron and app forms.
- The runbook has a per-site isolation section in `docs/RUNBOOK.md`.

**Gate (WSL):** `go test` green, including the isolation and sites tests run as root; golangci-lint
0 issues; web tsc, vite build and vitest 605/605 pass; `audit_ui` clean on the touched snippets.

**Not done / gaps:**

- Deleting a site detaches its cron jobs and apps (done): jobs are disabled, apps are stopped, both
  clear their `site` and run as `www`. Nothing is re-run as root. The delete result lists them. A
  delete whose detach fails returns an error saying the site is gone but its jobs were not detached.
- `audit_ui` ran on the new and changed snippets, not on every line of the large pre-existing files.


**Unproven:** Step 0's host spike, the host gate (smoke 23), and `sites.isolate_new` on a host. The sandbox hosts (`10.10.11.106`, `.107`) timed out on
port 22 when this work ran, so every host-level claim is code-level only. Smoke 23 has been
dry-run only.

### Findings from the code-level spike

- The PHP error log is created `www:www 0640` by `prepareLog` and written by the pool workers.
  Isolation has to give it to the site user too, or the workers lose their log. Added as
  `chownLog`; restored on removal. This was not in the plan.
- All pools of one PHP version share the unit's `PrivateTmp`, and the pool template set no
  `session.save_path`. The isolated pool sets its own session, tmp and upload paths.
- The unit's `ReadWritePaths` must include the site-data root, and that directory must exist
  before the unit is written. Added to `writeUnit` and `UnitText`.
- nginx workers read supplementary groups at start, so `www` needs a reload after joining the
  site group, before the chown. Done as an nginx apply in `runIsolate`.

### Decisions taken (deviations and choices)

- No maintenance window. PHP keeps serving during the chown: the old `www` pool reads through
  group membership, and writes the old pool makes during the window can fail. The health check
  after the change is the gate, and a failed check rolls back from the journal.
- Delete on an isolated site first dismantles the isolation (D11).
- Revert (`RemoveIsolation`) walks the tree back to `www` with mode 0755/0644, journaled. The
  journal is removed on success and on rollback.
- `FixOwnership` is journal-less: its target is the site owner, not a remembered state.
- `OwnerOf` for the file manager is a database lookup per call, over isolated sites only.
- `IsolationOf` reports two checks (nginx in the site group, web root owner). The "stray files"
  walk is not built.
- The health probe is `GET http://127.0.0.1:80/` with `Host: <domain>`, redirects not followed.
- `ProtectProc=invisible` is added to the PHP unit, so it changes the unit text for every pool.

### Hard links

All sites share `www` until they are isolated, so one site can put a hard link to another
site's file inside its own root, and a plain tree walk would hand that file over. A regular file
with more than one name is therefore changed only when this site's user already owns it, is left
alone when it already has the target owner, and otherwise fails the job with `ErrHardLink`
naming the path. Isolating a site with any hard-linked file fails and rolls back; replace the file
with a copy (`cp --preserve=all file tmp && mv tmp file`) and retry. Accepting links whose names
are all inside the tree was rejected: counting names races with renames during the walk.

### Rollback and symlinks

The site user may own its tree while the journal is replayed, so `OSOwners` opens every component
from the site root down without following symlinks. A path that was swapped for a symlink fails the
restore, which keeps the journal and the store row for a retry. It also restores setuid, setgid and
sticky bits, which the earlier `os.Chmod` call dropped.
