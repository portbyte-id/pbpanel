# Runbook

<!-- AUTO-GENERATED from install.sh, cmd/panel/commands.go, internal/install (unit names), handlers_health.go and the design docs. Regenerate with /ecc:update-docs rather than editing by hand. -->

Operations for a PB Panel host. The panel is a single static Go binary running as root under a
hardened systemd unit; nginx and PHP-FPM run natively under their own units, and Docker is used only
to compile them.

## Deploy

### Install (first time)

```sh
export GITHUB_TOKEN=<token with read access>
sudo -E sh install.sh
```

The installer copies the `pbp` binary into `/www/panel/bin/` and runs `pbp install`, which creates
the `/www` tree, the `www` user, `secret.key`, the SQLite database, a self-signed panel certificate,
and the systemd units, then starts the panel. Re-running it repairs an existing install and never
overwrites the database or password.

| Command | Effect |
|---------|--------|
| `sudo -E sh install.sh` | Install or upgrade to the latest release |
| `sudo -E sh install.sh --version v0.2.0` | Install a specific release |
| `sudo -E sh install.sh --source --ref main` | Build a branch, tag or commit on the host |
| `sudo -E sh install.sh --force` | Reinstall even when already current |

### Upgrade

```sh
sudo -E sh install.sh              # fetches the new release and runs `pbp upgrade`
```

`pbp upgrade` verifies the new binary before it touches the installed one. A release is checked
against its `SHA256SUMS`; `pbp upgrade --local --sha256 <digest>` checks a hand-copied binary against
a digest the operator supplies. The verified binary must then answer `pbp schema-version` with a
schema the database can open: a release older than the installed database is refused before any swap
(`that release is older than the installed panel`). After that it
copies the binary beside the old, checks migrations, atomically renames, restarts the unit, and rolls
the binary back if the health check does not pass within 30 s.

### Release

Pushing a `v*` tag runs the release workflow, which builds the binaries and the `SHA256SUMS` that
`install.sh` downloads.

## Health checks and monitoring

| Check | How |
|-------|-----|
| Panel serving | `GET /api/health` → `{"status":"ok"}`, plus `version` when asked from the server itself. No session needed; this is what `pbp upgrade` polls. |
| Daemon state | `systemctl status panel` |
| Unit names | `panel.service`, `panel-supervisord.service` (apps), `panel-firewall.service` (ruleset at boot), and `panel-nginx.service` / `panel-php-<ver>.service` for the native runtimes. |
| nginx | `/www/panel/nginx/current/sbin/nginx -t -c /www/panel/nginx/nginx.conf`; log `/www/panel/logs/nginx-error.log`; `readlink /www/panel/nginx/current`. |
| PHP-FPM | `PHP_INI_SCAN_DIR=:/www/panel/php/<ver>/conf.d /www/panel/php/<ver>/current/sbin/php-fpm -t -y /www/panel/php/<ver>/php-fpm.conf -c /www/panel/php/<ver>/php.ini`; log `/www/panel/logs/php-<ver>-fpm.log`; unit `panel-php-<ver>.service`. |
| Dashboard | The panel's own Dashboard page: CPU, load, memory, disk, service grid with controls, alerts (cert renewal failures, detached features, firewall pending/disabled, failed jobs). |
| Logs | The panel's Log viewer (panel, audit, per-site, per-app, per-cron). On disk under `/www/panel/logs/`. |
| Audit | `/www/panel/logs/audit.log`, and `GET /api/audit`. |

## Recovery

The same binary is the console tool. It works while the daemon runs (SQLite WAL) and when stopped.

| Task | Command |
|------|---------|
| Show port, URL, version, DB path | `pbp info` |
| Reset the admin password (revokes all sessions) | `pbp reset-password` |
| Clear failed-login lockouts on the running panel | `pbp unlock-login` |
| Change one setting through the registry validators | `pbp set <key> <value>` |
| Restore the saved firewall ruleset at boot | `pbp firewall restore` |
| Unhook and flush the panel chains from a console (firewall lock-out) | `pbp firewall disable` |
| Clear the panel domain binding from a console (domain lock-out) | `pbp domain-binding remove` |
| Print the build version | `pbp version` |

### Roll back a runtime build by hand

nginx:

```sh
ln -sfn versions/<older-id> /www/panel/nginx/current && systemctl restart panel-nginx
```

PHP 8.3:

```sh
ln -sfn versions/<older-id> /www/panel/php/8.3/current && systemctl restart panel-php-8.3
```

Rolling back the whole panel binary (from a native-runtime upgrade): restore the previous binary and
restart the daemon.

### Back up and restore panel state

A backup holds `panel.db`, `secret.key`, `nginx.conf` and `panel-*.conf`, `nginx/sites/`,
`nginx/includes/` and `ssl/`. It does not hold site files or databases. Every archive is encrypted.

**Set it up.** Open **Backups** in the panel and set a passphrase. It is not stored: without it a new
server cannot open the archives. Archives go to `/www/panel/data/backups/` (setting `backup.local_dir`),
with one keyring file per passphrase in `keyring/`. **Copy that whole directory off the server.** The
panel does not do this and cannot tell whether it was done.

A run can also be taken by hand, for example before an upgrade:

```sh
/www/panel/bin/pbp backup panel
```

Retention keeps only the newest archive of each day, so the next run on the same day removes this
one. To keep it, copy it (and `keyring/`) out of the backup directory.

**Restore on the same server.** The daemon must be stopped; the command refuses otherwise.

```sh
systemctl stop panel
/www/panel/bin/pbp restore panel /www/panel/data/backups/panel-<time>-<key>-<id>.pbk
```

**Restore on a new server.** Run `install.sh`, copy the `.pbk` and `keyring/<key>.age` (same folder, or
pass `--keyring <file>`) to the host, then stop the panel and restore as above. Afterwards sign in with
the password the panel had when the backup was taken, install nginx and PHP from the Store, and restore
site files and databases from their own backup.

What a restore does:

- Checks the whole archive first. A wrong passphrase, a damaged file or an archive from a newer panel
  changes nothing.
- Moves what it replaces to `/www/panel/data/pre-restore-<time>/`. Delete it once the restored panel
  is confirmed good: it holds the old `secret.key` and private keys.
- Signs everyone out.
- Resets `panel.bind` and `panel.domain`, and turns the firewall off, because rules written for another
  host's SSH port could lock you out. Apply the firewall again from its page. `--keep-network` keeps all
  three.
- Runs `nginx -t` when nginx is installed. If nginx refuses the restored files, the previous nginx files
  go back and everything else stays restored.
- Starts the panel.

### Per-site isolation

A PHP site can run as its own system user (`s_<pool>`, uid and gid 20000-29999). Settings:
`sites.isolate_new` (default off) isolates each new PHP site at creation; existing sites are
isolated one at a time from their **Isolation** section.

- **The state.** The site shows `Isolating`, `Isolated`, or `Removing isolation`. A site stuck in
  `Isolating` or `Removing isolation` means a job was interrupted. Open the site's Isolation section
  and choose **Remove isolation**: it finishes or rolls back the change from the journal.
- **The journal.** While a job runs, its owner journal is `<panel dir>/isolation/<domain>.journal`
  (mode 0700 directory). It is removed on success and on rollback. If it is still there after the
  job reported failure, the rollback did not finish: run **Remove isolation** again before anything
  else. Do not delete the journal by hand while the site is in a half-changed state.
- **A refused isolation.** A file with a second name (hard link) stops the job and is named in its
  output. Replace that file with a copy (`cp --preserve=all file tmp && mv tmp file`) and retry. A
  site that already fails its health check before the change is refused, not isolated.
- **Ownership drift.** An upload that bypassed the file manager can leave root-owned files in an
  isolated tree. **Fix ownership** runs the job that gives the tree back to the site's user; it can
  be run again safely.
- **Cron jobs and apps.** A job attached to a site runs as the site's account at run time. After an
  isolation change, attached apps are rewritten and restarted by supervisord. Deleting a site
  detaches its jobs and apps: each attached cron job is disabled, each attached app is stopped, and
  both lose the site and run as `www` (never as the removed account). The delete result lists them
  in its warnings; re-enable or restart them by hand once you have chosen their new site.
- **Hardened preset.** Off by default. Turning it on disables `exec`, `system`, `shell_exec`,
  `passthru`, `proc_open`, `popen` and `pcntl_exec` for that site's PHP.

## Rollback

1. **Binary.** `pbp upgrade` rolls back automatically when the health check fails. To roll back by
   hand, put the previous `pbp` back in `/www/panel/bin/` and `systemctl restart panel`.
2. **Config.** Every managed write goes through `confedit`, which snapshots first and restores on a
   failed validate/reload/health. History is under `/www/panel/history/` and in the database; a
   restore is just another apply. The Config editor shows a diff before a restore.
3. **Firewall.** Every apply has a 60 s confirm-or-rollback timer. Never confirming reverts it. From
   a console with no network, `pbp firewall disable` flushes the panel chains.
4. **Runtime images.** Activate the previous build from the PHP page or the nginx Image card.

## Site maintenance

A site in maintenance answers `503` with `Retry-After` and a maintenance page. Its
own `pb:maint` block and two panel files change; the rest of the site file is not
re-rendered, so hand edits stay.

- **Turn on or off:** Sites → the site → Maintenance. Turning on makes a new bypass
  link. Addresses listed under "Addresses that still see the site" and the bypass
  link still reach the real site.
- **Schedule:** set "Starts at" and "Ends at" and choose "Schedule the window". The
  `site-maint` cron job (every minute) switches it on and off, so each change can be
  up to a minute late. Turning off cancels any schedule.
- **Many sites:** tick sites on the list and use "Put in maintenance" or "Take out of
  maintenance". One nginx test and one reload apply it to all of them; if one site
  cannot take the change, none does.
- **Disabled as well:** a disabled site shows its disabled page; maintenance returns
  when the site is enabled.
- **Detached:** if the `pb:maint` markers were removed by hand, the switch reports the
  site as detached and stays off. Put the two marker lines back inside the server
  block, or regenerate the site file.
- **Check it:** `curl -i https://<domain>/` should show `503` and `Retry-After`; using
  the bypass link should give `302`, then the real site.

## Common issues

| Symptom | Likely cause and fix |
|---------|----------------------|
| Locked out of the panel port | You changed `panel.port`. The listener binds the new port before closing the old after a grace period; a bind that fails is refused and the old port keeps serving. Use `pbp info` to see the live port. |
| Firewall locked you out | SSH/panel port rules are built in and undeletable. From a console, `pbp firewall disable`. A daemon restart before a pending apply is confirmed reverts the ruleset. |
| Panel answers "This panel does not answer on this name." (HTTP 421) | The domain binding (Settings → Panel → Panel domain) is set and the request came in on another name or an IP address. Open the panel at the bound name (`pbp info` shows it), or clear the binding from a console with `pbp domain-binding remove`. The change applies at once, no restart. |
| Sign-in says the name "is also a PHP or proxy site on this server" (HTTP 409) | The panel and a hosted site share a host name, so the site would receive your session cookie. Open the panel at the server's IP address or another name. If the panel is bound to that name, run `pbp domain-binding remove` first. |
| Panel up but sites do not serve | Check `systemctl status panel-nginx` and `nginx -t`. The boot reconcile re-renders panel-owned files, ensures the container/service, and reloads once. |
| A site feature is greyed out | The include line it owns was removed from the raw site file; the feature is "detached". Confirm "Regenerate site file" to reattach. |
| ACME order fails | The default CA is Let's Encrypt **staging** (untrusted certs). Choose a production directory in Settings → TLS. HTTP-01 needs port 80 reachable; a pre-flight never calls the CA on failure. |
| PHP version has no image / is `absent` | Pull or build it from the PHP page. A version with no site stays stopped until a site uses it again. |
| `php.ini` change has no effect | `php-fpm -t` exits 0 on a broken ini; the panel runs a start-up check too. Check the form and restart the version's FPM unit. |
| Test fails on Windows only | Mode/owner assertions are vacuous on Windows. Use a `*_unix_test.go` test and run it on Linux. |

## Escalation

Open an issue at https://github.com/portbyte-id/server-panel/issues. Include `pbp info`, the output
of the failing validator (`nginx -t`, `php-fpm -t`, or the API `detail`/`output` field), and the
relevant lines from `/www/panel/logs/`.
