# Disk-usage explorer: plan

Status: **plan, not started; decisions unratified.** Migration number proposed: `0031`.

Written after reading the file manager (`internal/fm/fs_linux.go`: `Disks`, `treeSize`,
`walkAttr`, the descriptor-based walk with `openWalk` and `lstatAt`, the trash; `service_linux.go`
`treeSize` caller), the metrics disk recorder (`internal/sysinfo/source.go` `DiskUsage`,
`internal/metrics` `disk_10s` and the threshold alerts), the log rotator
(`internal/logs/rotate.go`), the Docker client (`internal/docker/manage.go`: images and volumes
lists and removal), the nginx and PHP path helpers (`internal/nginx/paths.go`,
`internal/php/paths.go`), and the jobs runner (`internal/jobs`).

## 1. Goal

When the disk fills up, the operator can see **what** fills it and fix it from the panel:

- A **treemap / sunburst and a sorted tree** of any mount, drilled down by folder, with sizes as
  they count against the disk (allocated blocks, not apparent size), file counts and the newest
  change in each folder.
- A **"by owner" view** in panel terms: each site (web root, logs, cache, certificates, PHP
  slowlog/error log), each app, the panel itself (database, metrics.db, backups, nginx/PHP builds,
  runtimes), Docker (images, containers, volumes, build cache), the system (journal, apt cache,
  `/tmp`, `/var/log`), and "other".
- **Cleanup actions with a preview**, each showing what it will remove and how much it frees:
  rotated logs older than N days, old nginx/PHP builds beyond the rollback ones, unused Docker
  images and build cache, the journal (`journalctl --vacuum-size`), apt cache, the file
  manager's trash, nginx cache zones (caching plan), stale uploads.
- **Largest files** list (top 100 on a mount), and **growth**: which folders grew most since the
  last scan.
- A daily background scan so the numbers are there when the disk alert fires.

## 2. Current state

- **The disk total is known, the parts are not.** The metrics history records used/free per
  mount every 10 s, and metrics alerts can fire on a threshold. Nothing says which folder grew.
- **The file manager can size one folder**: `treeSize` walks with descriptors, never follows
  links, and sums **apparent** sizes (`st.Size`). It runs on demand for one path. Sparse files
  (VM images, some databases) and many small files make apparent size differ from disk use.
- **`Disks()`** lists mounts from `/proc/self/mountinfo` with `statfs`.
- **Docker**: the client lists images and volumes and can remove them; there is no `/system/df`
  call, so image layer sharing, container writable layers and build cache are not measured.
- **Log rotation** exists with size/age/keep settings; there is no "clean now" with a preview.
- **nginx/PHP builds** keep versions under `versions/<id>`; rollback needs the previous one.
  Nothing prunes older builds.
- **Jobs** exist for long operations with progress, which a full scan needs.

## 3. Decisions (unratified recommendations)

| # | Decision | Recommendation |
|---|---|---|
| D1 | Scanner | A new `internal/du` package, reusing fm's safe walk primitives (move `openWalk`/`lstatAt` style helpers into a small shared internal package rather than copying). Counts `st.Blocks * 512` (disk use) and apparent size both; counts each inode once (hard links tracked by `(dev, ino)` for files with `nlink > 1`); **stays on one filesystem** (`st.Dev` check, like `walkAttr`'s `dev`); never follows symlinks |
| D2 | Result storage | A scan produces a **compact tree of folders** (not files) down to depth 12 or until a folder is < 0.1% of the mount, whichever comes first, stored as one zstd- or gzip-compressed JSON blob in a table (`du_scans`). Largest 100 files kept separately. Typical result: tens of thousands of folders, a few MB compressed at most. Two most recent full scans per mount are kept, so "growth" is a diff of two trees |
| D3 | Scheduling | A built-in cron job `du.scan` daily at a quiet hour, scanning mounts that the metrics show as > 50% used (setting). On-demand scan of a mount or a subtree from the UI as a job with progress (folders done, bytes seen). One scan at a time; IO priority lowered with `ioprio_set(IOPRIO_CLASS_IDLE)` on the scanning thread: `ioprio_set` is per thread, so the scan goroutine calls `runtime.LockOSThread` first and keeps the walk on that thread |
| D4 | Owners | A table of path → owner rules built from the panel's own path helpers at scan time (site roots from the sites table, `nginx.Paths`, `php.Paths`, apps' directories, `/var/lib/docker`, `/var/log/journal`, `/var/cache/apt`, …). Each folder in the tree is tagged with the most specific rule; the by-owner view sums tags. Docker is taken from the Docker API (D5) instead of the walk, and the walk **skips `/var/lib/docker`** to avoid counting overlay layers several times |
| D5 | Docker | Add `GET /system/df` to the client: images (shared and unique size), containers (writable layer), volumes, build cache. Cleanup uses the API's prune calls (`/images/prune` with `dangling=false` only for images unused by any container, `/build/prune`), never `docker system prune -a` semantics on volumes. **Panel-owned images and containers are never offered for removal** (the Docker page already locks them) |
| D6 | Cleanup actions | Each action is a Go type with `Preview(ctx) (items, bytes)` and `Run(ctx, progress)`, run as a job and audited. Files go to the **file-manager trash** where the action deletes user-visible files (rotated site logs); panel-internal artefacts (old builds, cache zones, journal, apt cache, Docker build cache) are removed directly. Every action states which in its preview |
| D7 | Old builds | Keep the current build, the rollback build, and any build a site pins; offer the rest. Same for PHP versions' builds. Never removes a running version |
| D8 | Journal | `journalctl --vacuum-size=<n>` / `--vacuum-time=<t>` with the current size from `journalctl --disk-usage` in the preview |
| D9 | Disk alert link | The metrics disk threshold notification gains a link to the explorer for that mount, and the scan runs immediately (rate-limited to one per hour) when that alert fires |
| D10 | Permissions | The daemon runs as root; the explorer is admin-only like the file manager. Paths in the result are shown, not their content |

## 4. Design

### 4.1 Data (`internal/store/migrations/0031_du.sql`)

```sql
CREATE TABLE du_scans (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mount       TEXT NOT NULL,
    root        TEXT NOT NULL,        -- the mount or a subtree
    started_at  TEXT NOT NULL,
    finished_at TEXT,
    status      TEXT NOT NULL,        -- running|done|failed|canceled
    bytes       INTEGER,
    files       INTEGER,
    tree        BLOB,                 -- compressed JSON folder tree with owner tags
    largest     BLOB,                 -- compressed JSON top-100 files
    error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX du_scans_mount ON du_scans (mount, started_at);
```

### 4.2 Packages

- `internal/du`: `Scan(ctx, root, opts, progress) (Tree, Largest, error)`, `Diff(a, b Tree)`,
  `Tag(tree, rules)`. Tests on a temp tree built by the test with hard links, sparse files,
  symlink loops and a bind mount, in `*_linux_test.go` files (links, sparse files and mounts
  cannot be tested on Windows).
- `internal/du/cleanup`: the actions from D6–D8 behind one interface.
- `internal/docker`: `SystemDF`, `PruneImages`, `PruneBuildCache`.

### 4.3 API

| Method | Path | |
|---|---|---|
| GET | `/api/disk/mounts` | mounts with use, last scan, owners summary |
| POST | `/api/disk/scans` | `{root}` → job |
| GET | `/api/disk/scans/{id}/tree?path=&depth=2` | a slice of the tree for the chart |
| GET | `/api/disk/scans/{id}/largest` | |
| GET | `/api/disk/growth?mount=` | diff of the last two scans, top 50 folders |
| GET | `/api/disk/owners?mount=` | by-owner sums incl. Docker |
| GET | `/api/disk/cleanup` | the actions with their previews (computed on request, cached 60 s) |
| POST | `/api/disk/cleanup/{action}` | → job |

### 4.4 Settings keys (group `Files`)

`du.schedule` ("23 4 * * *"), `du.min_used_pct` (50), `du.keep_scans` (2), `du.max_depth` (12).

### 4.5 UI

A **Disk** page under the System nav section: mount cards (use bar, last scan, scan button), a
treemap (Ingot chart component if one fits; otherwise `send_feedback` and a sorted bar list,
**not** a hand-rolled chart), a breadcrumb tree table with size, % of parent, files, last change
and a "show in file manager" link, the by-owner panel, the largest files, growth, and the cleanup
list with preview → confirm → job progress. `audit_ui` on every touched file.

## 5. Steps

### Step 0: measure
Scan the sandbox's root mount with a prototype: time, peak memory, tree size before/after
pruning by D2's rule, effect of the idle IO class on a parallel `fio` job. Check `/system/df`
timing on a host with many images (it can be slow).

### Step 1: shared walk helpers moved out of `internal/fm` (no behaviour change; fm tests green)

### Step 2: `internal/du` scan, tree, diff, tags; Linux tests

### Step 3: migration, scan job, built-in cron, alert trigger

### Step 4: Docker `SystemDF` and prune calls

### Step 5: cleanup actions with previews

### Step 6: API, settings, UI

### Step 7: host gate and docs

## 6. Host gate (`scripts/smoke/22-disk-usage.sh`)

1. Create a 1 GiB sparse file and 1 GiB of real data in a site root; scan: disk use counts the
   real GiB, apparent shows 2 GiB; the site's owner total is right.
2. A hard-linked file counted once.
3. A symlink loop does not hang the scan; a bind mount inside the tree is not entered.
4. Scan while `fio` runs: the scan finishes; fio throughput drop recorded in the gate output.
5. Grow a folder by 200 MB, scan again: it tops the growth list.
6. Cleanup "rotated logs older than 1 day" on fixture logs: preview count/bytes = actual; files
   are in the trash.
7. Old nginx builds: with three builds present, one is offered; the current and rollback are not.
8. Docker: an unused pulled image is offered; the panel-owned image is not.
9. Fill the disk over the alert threshold on a loop device: the alert links to the explorer and a
   scan starts.

## 7. Risks

- **R1 Scan cost** on huge trees (millions of files). Idle IO class, one scan at a time, the
  daily scan only on mounts that are filling, and cancel support.
- **R2 Deleting the wrong thing.** Every action has a preview with the exact list (first 1000
  items shown, total counted), a typed confirmation for anything over 10 GB, the trash where it
  applies, and the audit log.
- **R3 Docker numbers** differ from the walk's numbers for `/var/lib/docker`; D4 skips that tree
  in the walk and says so in the UI.
- **R4 Stale results.** Every view shows the scan time.

## 7a. Implementation record: Step 0 results, decisions, deviations

**Step 0 measured** (WSL Ubuntu-26.04, 16 cores, ext4 root):

- `/usr`: 10,314 dirs, 91,716 files, 4.8 s wall. Allocated 3,122,810,880 B against apparent 2,895,999,337 B (ratio 1.078). Heap after scan 3 MiB, total allocation 16 MiB. Three WSL 9p mounts were skipped. `du -s /usr` counts them (9.6 GB, of which 6.4 GB is under `/usr/lib/wsl`); the scanner does not. Per-child totals agree with `du` within about 1%.
- `/home`: 124,519 dirs, 838,838 files, 48 s wall. Allocated 24,863,641,600 B against apparent 22,497,340,085 B (ratio 1.105). Total allocation 225 MiB, heap after 33 MiB. Stored tree at the default prune: 18 nodes, 3,079 B JSON, 781 B gzip.
- Docker `/system/df` over the unix socket: 1.7 s, 19 images, Docker 29.10.1.
- Not measured: the effect of the idle I/O class against a parallel job (no fio run). Sandbox hosts `10.10.11.106` and `.107` were unreachable, so smoke 22 has only been dry-run.

**Decisions taken** (the recommended option of each, unratified):

- Walk: `internal/du` has its own descriptor-based walk (`openat`, `O_NOFOLLOW`, `fstatat` with no symlink follow). `internal/fm` is untouched, so the planned Step 1 (moving shared walk helpers out of `fm`) did not happen.
- Hard links are counted once by `(dev, ino)`. Mounts below the root are not entered. `/var/lib/docker` is skipped and accounted through the Engine.
- The idle I/O class is set on a goroutine locked to its OS thread that never unlocks, so the thread is destroyed at exit and the class cannot leak into other threads. Covered by a test on that thread.
- Rotated-log cleanup deletes directly, not through trash.
- The settings keys `du.schedule`, `du.min_used_pct`, `du.keep_scans` and `du.max_depth` are not registered. Constants are used instead: scan daily at 04:23 (cron built-in `du.scan`, seeded as job `disk-scan`), only mounts at least 50% used, keep two scans per mount, depth 12, typed confirm above 10 GiB.
- Migration `0031_du.sql` creates `du_scans`. The gzip JSON payload lives in `tree`; `largest` is unused and NULL.
- UI: a sorted folder table with drill-down, an owners table and a growth panel, in place of the planned treemap.

**Not built:** trash purge, nginx cache-zone and stale-upload cleanups, the disk-alert trigger (D9), the treemap.

**Verification:** convention lint passes. golangci-lint v2.15.0 with `--max-same-issues=0` reports 0 issues. `go vet` passes. `go test` is green for `internal/du`, `internal/docker`, `internal/cron`, `internal/osdep`, `cmd/panel` and `internal/httpapi`. `audit_ui` on `web/src/pages/DiskPage.tsx` reports 0 findings. `disk.ts` and `disk.tsx` have no UI markup to audit.

**Unproven:** smoke 22 on a real host (dry-run only); the I/O-class effect under load; EL9; Windows, by design never tested.

`internal/du/spike_linux_test.go` stays as a measurement tool. It is skipped unless `DU_SPIKE_ROOT` is set.

## 8. Out of scope

- Quotas per site (needs filesystem quota support; maybe with the isolation plan later).
- Scanning remote/network filesystems.
- Duplicate-file finding.
- Moving data to another disk.
