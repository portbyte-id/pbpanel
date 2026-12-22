import { useId, useState, type FormEvent } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { ErrorState } from "@/components/ErrorState"
import { JobsDrawer } from "@/components/JobsDrawer"
import { Panel } from "@/components/Panel"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { SkeletonRows } from "@/components/ui/skeleton"
import { ApiError } from "@/lib/api"
import {
  backupDownloadUrl,
  useBackupArchives,
  useBackupKey,
  useBackupPlan,
  useCheckBackupPassphrase,
  useDeleteBackup,
  useRunBackup,
  useSaveBackupPlan,
  useSetBackupPassphrase,
  useVerifyBackup,
  type BackupArchive,
  type BackupKeyStatus,
  type BackupPlan,
  type BackupPlanInput,
} from "@/lib/backup"
import { formatBytes } from "@/lib/disk"

const MIN_PASSPHRASE = 12

/** The server's sentence for a failed call, or the fallback. */
function messageOf(error: unknown, fallback: string): string | null {
  if (!error) return null
  return error instanceof ApiError ? error.detail || fallback : fallback
}

function formatTime(at: string | null): string {
  if (!at) return "never"
  const date = new Date(at)
  return Number.isNaN(date.getTime()) ? at : date.toLocaleString()
}

/**
 * Encrypted copies of the panel's own configuration. Restoring is a console
 * command with the panel stopped, so the page says how and offers no button.
 */
export function BackupsPage() {
  const key = useBackupKey()
  const plan = useBackupPlan()
  const [jobId, setJobId] = useState<string | null>(null)
  const archives = useBackupArchives(jobId !== null)

  if (key.isPending || plan.isPending) {
    return <SkeletonRows label="Loading backups…" />
  }
  if (key.error || plan.error) {
    return (
      <ErrorState
        error={key.error ?? plan.error}
        fallback="Backups could not be loaded."
        onRetry={() => {
          void key.refetch()
          void plan.refetch()
        }}
      />
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <p className="text-fu-muted text-sm">
        A backup holds the panel's configuration: its database, secret key, nginx files and certificates. Site files and
        databases are not included.
      </p>
      <Callout tone="warning">
        <p className="text-sm">
          Archives are written to <code className="font-mono">{plan.data.directory}</code>. Copy that directory off this
          server: a backup on the same disk is lost with the disk. To restore, stop the panel and run{" "}
          <code className="font-mono">pbp restore panel &lt;file&gt;</code>.
        </p>
      </Callout>

      <div className="grid gap-4 xl:grid-cols-2">
        <KeyPanel status={key.data} />
        <PlanPanel plan={plan.data.plan} hasKey={key.data.set} onJob={setJobId} />
      </div>

      <ArchivesPanel
        archives={archives.data ?? []}
        pending={archives.isPending}
        error={archives.error}
        onRetry={() => void archives.refetch()}
        onJob={setJobId}
      />

      <JobsDrawer jobId={jobId} onClose={() => setJobId(null)} />
    </div>
  )
}

function KeyPanel({ status }: { status: BackupKeyStatus }) {
  const set = useSetBackupPassphrase()
  const check = useCheckBackupPassphrase()
  const [passphrase, setPassphrase] = useState("")
  const [confirm, setConfirm] = useState("")
  const passId = useId()
  const confirmId = useId()

  const ready = passphrase.length >= MIN_PASSPHRASE && confirm === passphrase
  const save = (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    check.reset()
    set.mutate(
      { passphrase, confirm },
      {
        onSuccess: () => {
          setPassphrase("")
          setConfirm("")
        },
      },
    )
  }
  const error = messageOf(set.error, "The passphrase could not be saved.") ?? messageOf(check.error, "The check failed.")

  return (
    <Panel
      title="Passphrase"
      note={status.key ? `set ${formatTime(status.key.created_at)}` : "not set"}
      bodyClassName="p-4"
    >
      <form className="flex flex-col gap-3" onSubmit={save}>
        <p className="text-fu-muted text-sm">
          Backups are encrypted. The passphrase is not stored: without it, a new server cannot open them. Changing it
          keeps older archives under the passphrase they were made with.
        </p>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={passId}>{status.set ? "New passphrase" : "Passphrase"}</Label>
          <Input
            id={passId}
            type="password"
            autoComplete="new-password"
            value={passphrase}
            onChange={(e) => setPassphrase(e.target.value)}
          />
          <p className="text-fu-muted text-xs">At least {MIN_PASSPHRASE} characters.</p>
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={confirmId}>Repeat the passphrase</Label>
          <Input
            id={confirmId}
            type="password"
            autoComplete="new-password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
          />
        </div>
        {error && (
          <p role="alert" className="text-destructive text-sm">
            {error}
          </p>
        )}
        {check.isSuccess && (
          <p role="status" className="text-fu-positive-text text-sm">
            That passphrase opens the current key.
          </p>
        )}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={!ready || set.isPending}>
            <Icon name="key" className="size-4" />
            {status.set ? "Change passphrase" : "Set passphrase"}
          </Button>
          {status.set && (
            <Button
              type="button"
              variant="outline"
              disabled={passphrase === "" || check.isPending}
              onClick={() => check.mutate(passphrase)}
            >
              <Icon name="check" className="size-4" />
              Test what I typed
            </Button>
          )}
        </div>
      </form>
    </Panel>
  )
}

function PlanPanel({ plan, hasKey, onJob }: { plan: BackupPlan; hasKey: boolean; onJob: (id: string) => void }) {
  const save = useSaveBackupPlan()
  const run = useRunBackup()
  const [form, setForm] = useState<BackupPlanInput>({
    schedule: plan.schedule,
    keep_daily: plan.keep_daily,
    keep_weekly: plan.keep_weekly,
    keep_monthly: plan.keep_monthly,
    enabled: plan.enabled,
  })
  const scheduleId = useId()
  const error = messageOf(save.error, "The schedule could not be saved.") ?? messageOf(run.error, "The backup did not start.")
  const next = !plan.enabled ? "schedule off" : !hasKey ? "waiting for a passphrase" : `next ${formatTime(plan.next_run_at)}`

  return (
    <Panel title="Schedule" note={next} bodyClassName="p-4">
      <form
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate(form)
        }}
      >
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            className="accent-fu-accent size-4"
            checked={form.enabled}
            onChange={(e) => setForm({ ...form, enabled: e.target.checked })}
          />
          Back up automatically
        </label>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={scheduleId}>Cron schedule</Label>
          <Input
            id={scheduleId}
            className="font-mono"
            value={form.schedule}
            onChange={(e) => setForm({ ...form, schedule: e.target.value })}
          />
        </div>
        <div className="grid grid-cols-3 gap-3">
          <Keep label="Daily kept" value={form.keep_daily} onChange={(n) => setForm({ ...form, keep_daily: n })} />
          <Keep label="Weekly kept" value={form.keep_weekly} onChange={(n) => setForm({ ...form, keep_weekly: n })} />
          <Keep label="Monthly kept" value={form.keep_monthly} onChange={(n) => setForm({ ...form, keep_monthly: n })} />
        </div>
        {error && (
          <p role="alert" className="text-destructive text-sm">
            {error}
          </p>
        )}
        {save.isSuccess && (
          <p role="status" className="text-fu-positive-text text-sm">
            Schedule saved.
          </p>
        )}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={save.isPending}>
            Save schedule
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={!hasKey || run.isPending}
            onClick={() => run.mutate(undefined, { onSuccess: (job) => onJob(job.id) })}
          >
            <Icon name="play" className="size-4" />
            Back up now
          </Button>
        </div>
      </form>
    </Panel>
  )
}

function Keep({ label, value, onChange }: { label: string; value: number; onChange: (n: number) => void }) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type="number"
        min={0}
        max={366}
        value={value}
        onChange={(e) => onChange(Math.max(0, Math.trunc(Number(e.target.value) || 0)))}
      />
    </div>
  )
}

const STATUS: Record<string, "success" | "warning" | "destructive" | "info"> = {
  ok: "success",
  warnings: "warning",
  failed: "destructive",
  missing: "destructive",
  running: "info",
}

function ArchivesPanel({
  archives,
  pending,
  error,
  onRetry,
  onJob,
}: {
  archives: BackupArchive[]
  pending: boolean
  error: unknown
  onRetry: () => void
  onJob: (id: string) => void
}) {
  const verify = useVerifyBackup()
  const remove = useDeleteBackup()
  const [doomed, setDoomed] = useState<BackupArchive | null>(null)
  const newest = archives.find((a) => a.status === "ok" || a.status === "warnings")

  return (
    <Panel title="Archives" note={newest ? `newest ${formatTime(newest.created_at)}` : "none yet"}>
      {verify.error && (
        <p role="alert" className="text-destructive px-4 py-2 text-sm">
          {messageOf(verify.error, "The check did not start.")}
        </p>
      )}
      {error ? (
        <ErrorState error={error} fallback="The archives could not be listed." onRetry={onRetry} />
      ) : pending ? (
        <SkeletonRows label="Loading archives…" />
      ) : archives.length === 0 ? (
        <p className="text-fu-muted p-4 text-sm">No backup has been taken yet.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <caption className="sr-only">Backup archives, newest first</caption>
            <thead className="text-fu-muted bg-fu-sunken text-left text-xs">
              <tr>
                <th scope="col" className="px-4 py-2 font-medium">Taken</th>
                <th scope="col" className="px-4 py-2 font-medium">File</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Size</th>
                <th scope="col" className="px-4 py-2 font-medium">Status</th>
                <th scope="col" className="px-4 py-2 font-medium">Verified</th>
                <th scope="col" className="px-4 py-2 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-border divide-y">
              {archives.map((a) => {
                const usable = a.status === "ok" || a.status === "warnings"
                return (
                  <tr key={a.id} className="align-top">
                    <td className="px-4 py-2 whitespace-nowrap">{formatTime(a.created_at)}</td>
                    <td className="px-4 py-2 font-mono text-xs break-all">{a.name}</td>
                    <td className="px-4 py-2 text-right tabular-nums">{a.size ? formatBytes(a.size) : "—"}</td>
                    <td className="px-4 py-2">
                      <Badge variant={STATUS[a.status] ?? "info"}>{a.status}</Badge>
                      {a.error && <p className="text-fu-muted mt-1 text-xs">{a.error}</p>}
                    </td>
                    <td className="px-4 py-2 text-xs">
                      {a.verify_result === "ok" && <span>{formatTime(a.verified_at)}</span>}
                      {a.verify_result === "failed" && <span className="text-destructive">{a.verify_error}</span>}
                      {a.verify_result === "" && <span className="text-fu-muted">not yet</span>}
                    </td>
                    <td className="px-4 py-2">
                      <div className="flex justify-end gap-1">
                        {usable && (
                          <>
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`Verify ${a.name}`}
                              title="Verify"
                              disabled={verify.isPending}
                              onClick={() => verify.mutate(a.id, { onSuccess: (job) => onJob(job.id) })}
                            >
                              <Icon name="shield" className="size-4" />
                            </Button>
                            <Button asChild size="icon-sm" variant="ghost">
                              <a href={backupDownloadUrl(a.id)} download aria-label={`Download ${a.name}`} title="Download">
                                <Icon name="download" className="size-4" />
                              </a>
                            </Button>
                          </>
                        )}
                        {a.status !== "running" && (
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label={`Delete ${a.name}`}
                            title="Delete"
                            onClick={() => {
                              remove.reset()
                              setDoomed(a)
                            }}
                          >
                            <Icon name="trash" className="size-4" />
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmDialog
        open={doomed !== null}
        onOpenChange={(open) => !open && setDoomed(null)}
        title="Delete this backup?"
        confirmLabel="Delete backup"
        pendingLabel="Deleting…"
        pending={remove.isPending}
        error={messageOf(remove.error, "The backup could not be deleted.")}
        destructive
        onConfirm={() => doomed && remove.mutate(doomed.id, { onSuccess: () => setDoomed(null) })}
      >
        <p>
          <code className="font-mono break-all">{doomed?.name}</code> is removed from this server. It cannot be
          recovered unless you have a copy elsewhere.
        </p>
      </ConfirmDialog>
    </Panel>
  )
}
