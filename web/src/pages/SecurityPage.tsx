import { useState } from "react"

import { ErrorState } from "@/components/ErrorState"
import { JobsDrawer } from "@/components/JobsDrawer"
import { Panel } from "@/components/Panel"
import { FindingsPanel, SEVERITY_TONE } from "@/components/SecurityFindings"
import { IntegrityPanel } from "@/components/SecurityIntegrity"
import { UpdatesPanel } from "@/components/SecurityUpdates"
import { Icon } from "@/components/ingot/icons"
import { PillMeter } from "@/components/ingot/pill-meter"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { coarseSeconds, useCountdown } from "@/lib/countdown"
import {
  FAMILY_LABELS,
  SEVERITIES,
  formatTime,
  messageOf,
  useConfirmSSH,
  useRefreshSecurity,
  useRevertSSH,
  useScan,
  useSecurity,
  type Family,
  type FamilySummary,
  type FixResult,
  type SSHPending,
} from "@/lib/security"

/** What to fix first on this server: scan results, guarded fixes and file baselines. */
export function SecurityPage() {
  const [jobId, setJobId] = useState<string | null>(null)
  const [family, setFamily] = useState("all")
  const [tab, setTab] = useState("findings")
  const [warnings, setWarnings] = useState<string[]>([])
  const overview = useSecurity(jobId !== null)
  const scan = useScan()
  const refresh = useRefreshSecurity()

  if (overview.isPending) return <SkeletonRows label="Loading security checks…" />
  if (overview.error) {
    return (
      <ErrorState
        error={overview.error}
        fallback="Security checks could not be loaded."
        onRetry={() => void overview.refetch()}
      />
    )
  }

  const { score, families, findings, scanning, ssh_pending } = overview.data
  const busy = scanning || jobId !== null
  const started = (result: FixResult) => {
    if (result.job) setJobId(result.job.id)
    if (result.pending) setWarnings(result.warnings ?? [])
  }
  const start = (only: Family[]) => scan.mutate(only, { onSuccess: started })
  const scanError = messageOf(scan.error, "The scan could not be started.")
  const scanned = families.filter((f) => f.scanned_at)
  const lastScan = families
    .map((f) => f.scanned_at ?? "")
    .sort()
    .pop()

  return (
    <div className="flex flex-col gap-4">
      {ssh_pending && <SSHBanner key={ssh_pending.token} pending={ssh_pending} warnings={warnings} />}

      <Panel
        title="Score"
        note={scanned.length ? `last scan ${formatTime(lastScan)}` : "no scan yet"}
        bodyClassName="flex flex-col gap-3 p-4"
        action={
          <Button size="sm" disabled={busy || scan.isPending} onClick={() => start([])}>
            <Icon name="search" size={14} />
            {busy ? "Working…" : "Scan now"}
          </Button>
        }
      >
        {score === null ? (
          <p className="text-fu-muted text-sm">
            This server has not been scanned. A scan only reads: nothing changes until you press a fix.
          </p>
        ) : (
          <PillMeter
            value={score}
            label="Security score"
            tone={score >= 80 ? "positive" : score >= 50 ? "warning" : "negative"}
          />
        )}
        {scanError && (
          <p role="alert" className="text-destructive text-sm">
            {scanError}
          </p>
        )}
      </Panel>

      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-5">
        {families.map((f) => (
          <FamilyCard
            key={f.family}
            summary={f}
            busy={busy || scan.isPending}
            onShow={() => {
              setFamily(f.family)
              setTab("findings")
            }}
            onScan={() => start([f.family])}
          />
        ))}
      </div>

      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="findings">Findings</TabsTrigger>
          <TabsTrigger value="updates">Updates</TabsTrigger>
          <TabsTrigger value="integrity">File integrity</TabsTrigger>
        </TabsList>
        <TabsContent value="findings">
          <FindingsPanel findings={findings} family={family} onFamilyChange={setFamily} onFixed={started} />
        </TabsContent>
        <TabsContent value="updates">
          {tab === "updates" && <UpdatesPanel watching={busy} onStarted={started} />}
        </TabsContent>
        <TabsContent value="integrity">
          {tab === "integrity" && <IntegrityPanel watching={busy} onStarted={started} />}
        </TabsContent>
      </Tabs>

      <JobsDrawer
        jobId={jobId}
        onClose={() => {
          setJobId(null)
          void refresh()
        }}
      />
    </div>
  )
}

function FamilyCard({
  summary,
  busy,
  onShow,
  onScan,
}: {
  summary: FamilySummary
  busy: boolean
  onShow: () => void
  onScan: () => void
}) {
  const label = FAMILY_LABELS[summary.family]
  const counted = SEVERITIES.filter((s) => (summary.counts?.[s] ?? 0) > 0)
  return (
    <Panel
      title={label}
      bodyClassName="flex h-full flex-col gap-3 p-3"
      action={
        <Button size="icon-sm" variant="ghost" aria-label={`Scan ${label}`} disabled={busy} onClick={onScan}>
          <Icon name="refresh" size={14} />
        </Button>
      }
    >
      {summary.error ? (
        <p role="alert" className="text-destructive text-sm break-words">
          Could not check: {summary.error}
        </p>
      ) : !summary.scanned_at ? (
        <p className="text-fu-muted text-sm">Not scanned yet.</p>
      ) : counted.length === 0 ? (
        <p className="text-fu-positive-text text-sm">Nothing found.</p>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {counted.map((s) => (
            <Badge key={s} variant={SEVERITY_TONE[s]}>
              {summary.counts?.[s]} {s}
            </Badge>
          ))}
        </div>
      )}
      <Button size="sm" variant="outline" className="mt-auto" aria-label={`Show ${label} findings`} onClick={onShow}>
        <Icon name="filter" size={14} />
        Show
      </Button>
    </Panel>
  )
}

/** An SSH change waiting for proof that the operator can still get in. */
function SSHBanner({ pending, warnings }: { pending: SSHPending; warnings: string[] }) {
  const confirm = useConfirmSSH()
  const revert = useRevertSSH()
  const { seconds, expired } = useCountdown(pending.deadline)
  const error =
    messageOf(confirm.error, "The change could not be confirmed.") ??
    messageOf(revert.error, "The change could not be reverted.")

  return (
    <Callout tone="warning" className="flex flex-col gap-3">
      <h2 className="text-fu-ink text-sm font-semibold">SSH settings changed: check you can still log in</h2>
      {expired ? (
        <p className="text-sm">Time ran out. The panel is putting the old settings back.</p>
      ) : (
        <>
          <p className="text-sm">
            Open a new SSH session first, without closing the one you have. If you can log in, keep the change. Otherwise
            the old settings return in <span className="font-mono tabular-nums">{seconds}s</span>.
          </p>
          <p className="sr-only" role="status">
            About {coarseSeconds(seconds)} seconds left to confirm.
          </p>
        </>
      )}
      {warnings.map((w) => (
        <p key={w} className="text-sm">
          {w}
        </p>
      ))}
      {error && (
        <p role="alert" className="text-destructive text-sm">
          {error}
        </p>
      )}
      {!expired && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" disabled={confirm.isPending} onClick={() => confirm.mutate(pending.token)}>
            <Icon name="check" size={14} />
            Keep changes
          </Button>
          <Button size="sm" variant="outline" disabled={revert.isPending} onClick={() => revert.mutate()}>
            <Icon name="arrow-left" size={14} />
            Revert now
          </Button>
        </div>
      )}
    </Callout>
  )
}
