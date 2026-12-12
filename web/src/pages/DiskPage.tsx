import { useState } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { ErrorState } from "@/components/ErrorState"
import { Panel } from "@/components/Panel"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { SkeletonRows } from "@/components/ui/skeleton"
import { ApiError } from "@/lib/api"
import {
  baseName,
  formatBytes,
  formatUnix,
  mountUsePct,
  percentOf,
  useDiskCleanups,
  useDiskGrowth,
  useDiskMounts,
  useDiskOwners,
  useDiskScans,
  useDiskTree,
  useRunDiskCleanup,
  useStartDiskScan,
  type DiskMountRow,
  type DiskNode,
  type DiskPreview,
  type DiskScan,
} from "@/lib/disk"

/** The server's sentence for a failed call, or the fallback. */
function messageOf(error: unknown, fallback: string): string {
  return error instanceof ApiError ? error.detail || fallback : fallback
}

/** The disk explorer: what fills each mount, folder by folder, and the cleanups. */
export function DiskPage() {
  const mounts = useDiskMounts()
  const scans = useDiskScans()
  const cleanups = useDiskCleanups()
  const [picked, setPicked] = useState<string | null>(null)

  if (mounts.isPending) {
    return <SkeletonRows label="Loading disks…" />
  }
  if (mounts.error) {
    return <ErrorState error={mounts.error} fallback="The disks could not be loaded." onRetry={() => void mounts.refetch()} />
  }
  const list = mounts.data ?? []
  const active: DiskMountRow | undefined = list.find((m) => m.path === picked) ?? list[0]

  return (
    <div className="flex flex-col gap-4">
      <p className="text-fu-muted text-sm">
        Sizes are what the disk holds (allocated blocks), counted once per file, on this filesystem only. Docker is
        measured by the Engine. Scans run in the background at low I/O priority.
      </p>

      <Panel title="Disks" note={`${list.length} mounted`}>
        <div className="grid gap-3 p-4 sm:grid-cols-2 xl:grid-cols-3">
          {list.map((m) => (
            <MountCard key={m.path} mount={m} selected={m.path === active?.path} onSelect={() => setPicked(m.path)} />
          ))}
          {list.length === 0 && <p className="text-fu-muted text-sm">No disks are mounted that the explorer can size.</p>}
        </div>
      </Panel>

      {active && <MountDetail mountPath={active.path} scans={scans.data ?? []} scansError={scans.error} />}

      <CleanupPanel
        previews={cleanups.data ?? []}
        pending={cleanups.isPending}
        error={cleanups.error}
        onRetry={() => void cleanups.refetch()}
      />
    </div>
  )
}

function MountCard({ mount, selected, onSelect }: { mount: DiskMountRow; selected: boolean; onSelect: () => void }) {
  const start = useStartDiskScan()
  const pct = mountUsePct(mount)
  return (
    <div
      className={`bg-fu-surface border-fu-line flex flex-col gap-2 rounded-fu-lg border p-3 ${selected ? "ring-fu-accent ring-2" : ""}`}
    >
      <button type="button" onClick={onSelect} className="text-left" aria-pressed={selected}>
        <div className="flex items-center justify-between gap-2">
          <span className="text-fu-ink truncate font-mono text-sm font-semibold">{mount.path}</span>
          <Badge variant="secondary">{mount.type}</Badge>
        </div>
        <div className="bg-fu-sunken mt-2 h-2 overflow-hidden rounded-full" role="img" aria-label={`${pct}% used`}>
          <div className="bg-fu-accent h-full" style={{ width: `${pct}%` }} />
        </div>
        <p className="text-fu-muted mt-1 text-xs tabular-nums">
          {formatBytes(mount.used)} of {formatBytes(mount.total)} used, {formatBytes(mount.free)} free ({pct}%)
        </p>
        <p className="text-fu-muted text-xs">
          {mount.last_scan ? `Last scan ${formatUnix(Date.parse(mount.last_scan.started_at) / 1000)}` : "Never scanned"}
        </p>
      </button>
      <div>
        <Button size="sm" variant="outline" disabled={start.isPending} onClick={() => start.mutate(mount.path)}>
          <Icon name="refresh" className="size-4" />
          Scan now
        </Button>
      </div>
    </div>
  )
}

function MountDetail({
  mountPath,
  scans,
  scansError,
}: {
  mountPath: string
  scans: DiskScan[]
  scansError: unknown
}) {
  // The newest finished scan of this mount is the one shown.
  const latest = scans.find((s) => s.mount === mountPath && s.status === "done") ?? null
  const [trail, setTrail] = useState<string[]>([])
  const [trailFor, setTrailFor] = useState(mountPath)
  // Each mount keeps its own drill-down; switching mounts starts at the root.
  if (trailFor !== mountPath) {
    setTrailFor(mountPath)
    setTrail([])
  }
  const here = trail.length ? trail[trail.length - 1] : (latest?.root ?? "")
  const tree = useDiskTree(latest?.id ?? null, here)
  const owners = useDiskOwners(latest?.id ?? null)
  const growth = useDiskGrowth(mountPath)

  if (scansError) {
    return <ErrorState error={scansError} fallback="The scan history could not be loaded." />
  }
  if (!latest) {
    return (
      <Panel title="Folders">
        <p className="text-fu-muted p-4 text-sm">
          {mountPath} has no finished scan yet. Scan it to see which folders use the space.
        </p>
      </Panel>
    )
  }

  const node = tree.data?.node
  const total = latest.bytes
  const kids = [...(node?.children ?? [])].sort((a, b) => b.bytes - a.bytes)
  const kidsBytes = kids.reduce((sum, k) => sum + k.bytes, 0)
  const other = node ? Math.max(0, node.bytes - kidsBytes) : 0

  return (
    <div className="grid gap-4 xl:grid-cols-2">
      <Panel
        title="Folders"
        note={`scan of ${formatUnix(Date.parse(latest.started_at) / 1000)}, ${formatBytes(total)}`}
        className="xl:col-span-2"
        bodyClassName="p-0"
      >
        <nav aria-label="Folder path" className="text-fu-muted flex flex-wrap items-center gap-1 px-4 py-2 text-sm">
          <button type="button" className="hover:text-fu-ink underline-offset-4 hover:underline" onClick={() => setTrail([])}>
            {latest.root}
          </button>
          {trail.map((p, i) => (
            <span key={p} className="flex items-center gap-1">
              <span aria-hidden="true">/</span>
              <button
                type="button"
                className="hover:text-fu-ink underline-offset-4 hover:underline"
                onClick={() => setTrail(trail.slice(0, i + 1))}
              >
                {baseName(p)}
              </button>
            </span>
          ))}
        </nav>
        {tree.error ? (
          <ErrorState error={tree.error} fallback="This folder could not be read from the scan." onRetry={() => void tree.refetch()} />
        ) : !node ? (
          <SkeletonRows label="Loading folders…" />
        ) : (
          <table className="w-full text-sm">
            <caption className="sr-only">Folders under {here}, largest first</caption>
            <thead className="text-fu-muted bg-fu-sunken text-left text-xs">
              <tr>
                <th scope="col" className="px-4 py-2 font-medium">Folder</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Size</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Of this folder</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Files</th>
                <th scope="col" className="px-4 py-2 font-medium">Last change</th>
              </tr>
            </thead>
            <tbody>
              {kids.map((k) => (
                <FolderRow key={k.path} node={k} parent={node} onOpen={() => setTrail([...trail, k.path])} />
              ))}
              {other > 0 && (
                <tr className="border-fu-line border-t">
                  <td className="text-fu-muted px-4 py-2 italic">Files here and small folders</td>
                  <td className="px-4 py-2 text-right tabular-nums">{formatBytes(other)}</td>
                  <td className="text-fu-muted px-4 py-2 text-right tabular-nums">{percentOf(other, node.bytes)}%</td>
                  <td colSpan={2} />
                </tr>
              )}
              {kids.length === 0 && other === 0 && (
                <tr>
                  <td colSpan={5} className="text-fu-muted px-4 py-3">This folder is empty.</td>
                </tr>
              )}
            </tbody>
          </table>
        )}
      </Panel>

      <Panel title="By owner" note="sites, the panel, Docker and the system" bodyClassName="p-0">
        {owners.error ? (
          <ErrorState error={owners.error} fallback="The owners could not be loaded." onRetry={() => void owners.refetch()} />
        ) : (
          <table className="w-full text-sm">
            <caption className="sr-only">Space used per owner</caption>
            <thead className="text-fu-muted bg-fu-sunken text-left text-xs">
              <tr>
                <th scope="col" className="px-4 py-2 font-medium">Owner</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Size</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Share</th>
              </tr>
            </thead>
            <tbody>
              {(owners.data?.owners ?? []).map((o) => (
                <tr key={o.owner} className="border-fu-line border-t">
                  <td className="px-4 py-2">{o.owner}</td>
                  <td className="px-4 py-2 text-right tabular-nums">{formatBytes(o.bytes)}</td>
                  <td className="text-fu-muted px-4 py-2 text-right tabular-nums">{percentOf(o.bytes, total)}%</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      <Panel title="Growth" note="between the last two scans" bodyClassName="p-0">
        {growth.error ? (
          <p className="text-fu-muted p-4 text-sm">{messageOf(growth.error, "Growth needs two finished scans of this disk.")}</p>
        ) : (
          <ul className="divide-fu-line divide-y">
            {(growth.data?.growth ?? []).slice(0, 20).map((g) => (
              <li key={g.path} className="flex items-center justify-between gap-3 px-4 py-2 text-sm">
                <span className="truncate font-mono">{g.path}</span>
                <span className="text-fu-warn shrink-0 tabular-nums">+{formatBytes(g.delta)}</span>
              </li>
            ))}
            {growth.data && growth.data.growth.length === 0 && (
              <li className="text-fu-muted px-4 py-3 text-sm">Nothing grew between the last two scans.</li>
            )}
          </ul>
        )}
      </Panel>
    </div>
  )
}

function FolderRow({ node, parent, onOpen }: { node: DiskNode; parent: DiskNode; onOpen: () => void }) {
  const hasKids = (node.children?.length ?? 0) > 0 || node.dirs > 1
  return (
    <tr className="border-fu-line border-t">
      <td className="px-4 py-2">
        {hasKids ? (
          <button type="button" className="hover:text-fu-accent-text text-left font-medium" onClick={onOpen}>
            {node.name}
          </button>
        ) : (
          <span>{node.name}</span>
        )}
        {node.owner && node.owner !== "other" && <span className="text-fu-muted ml-2 text-xs">{node.owner}</span>}
      </td>
      <td className="px-4 py-2 text-right tabular-nums">{formatBytes(node.bytes)}</td>
      <td className="text-fu-muted px-4 py-2 text-right tabular-nums">{percentOf(node.bytes, parent.bytes)}%</td>
      <td className="text-fu-muted px-4 py-2 text-right tabular-nums">{node.files}</td>
      <td className="text-fu-muted px-4 py-2 text-xs">{formatUnix(node.newest)}</td>
    </tr>
  )
}

function CleanupPanel({
  previews,
  pending,
  error,
  onRetry,
}: {
  previews: DiskPreview[]
  pending: boolean
  error: unknown
  onRetry: () => void
}) {
  const [review, setReview] = useState<DiskPreview | null>(null)
  const [typed, setTyped] = useState("")
  const [runError, setRunError] = useState<string | null>(null)
  const run = useRunDiskCleanup()

  if (pending) {
    return <SkeletonRows label="Looking at what can be cleaned…" />
  }
  if (error) {
    return <ErrorState error={error} fallback="The cleanups could not be previewed." onRetry={onRetry} />
  }

  const close = (open: boolean) => {
    if (!open) {
      setReview(null)
      setTyped("")
      setRunError(null)
    }
  }
  const confirm = () => {
    if (!review) return
    setRunError(null)
    run.mutate(
      {
        action: review.id,
        body: {
          expect_count: review.count,
          expect_bytes: review.bytes,
          confirm: review.confirm ? typed : undefined,
        },
      },
      {
        onSuccess: () => close(false),
        onError: (e) => setRunError(messageOf(e, "The cleanup could not be started.")),
      },
    )
  }

  return (
    <Panel title="Cleanups" note="each one shows what it removes before it runs" bodyClassName="p-0">
      <ul className="divide-fu-line divide-y">
        {previews.map((p) => (
          <li key={p.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <div className="min-w-0">
              <p className="text-fu-ink text-sm font-semibold">{p.title}</p>
              <p className="text-fu-muted text-xs">{p.description}</p>
              {!p.available && <p className="text-fu-warn text-xs">{p.reason || "Not available on this host."}</p>}
            </div>
            <div className="flex items-center gap-3">
              {p.available && (
                <span className="text-fu-muted text-sm tabular-nums">
                  {p.exact ? "" : "about "}
                  {formatBytes(p.bytes)}
                  {p.exact ? `, ${p.count} items` : ""}
                </span>
              )}
              <Button size="sm" variant="outline" disabled={!p.available || p.count === 0} onClick={() => setReview(p)}>
                <Icon name="search" className="size-4" />
                Review
              </Button>
            </div>
          </li>
        ))}
        {previews.length === 0 && <li className="text-fu-muted px-4 py-3 text-sm">Nothing to clean up on this host.</li>}
      </ul>

      <ConfirmDialog
        open={review !== null}
        onOpenChange={close}
        title={review ? `Run: ${review.title}` : "Run cleanup"}
        confirmLabel="Remove"
        pendingLabel="Starting…"
        pending={run.isPending}
        destructive
        error={runError ?? undefined}
        onConfirm={confirm}
      >
        {review && (
          <div className="flex flex-col gap-3 text-sm">
            <p>
              This removes {review.count} item{review.count === 1 ? "" : "s"}, about {formatBytes(review.bytes)}. It cannot be
              undone.
            </p>
            {review.items.length > 0 && (
              <ul className="bg-fu-sunken max-h-48 overflow-auto rounded-fu-md p-2 font-mono text-xs">
                {review.items.slice(0, 200).map((it) => (
                  <li key={it} className="truncate">
                    {it}
                  </li>
                ))}
                {review.more_items > 0 && <li className="text-fu-muted">and {review.more_items} more</li>}
              </ul>
            )}
            {review.confirm && (
              <label className="flex flex-col gap-1">
                <span className="text-fu-muted text-xs">Type {review.confirm} to confirm</span>
                <Input value={typed} onChange={(e) => setTyped(e.target.value)} aria-label="Confirmation" />
              </label>
            )}
          </div>
        )}
      </ConfirmDialog>
    </Panel>
  )
}
