import { SkeletonRows } from "@/components/ui/skeleton"
import { Link } from "@tanstack/react-router"
import { useMemo, useState, type ReactNode } from "react"

import { Icon, type IconName } from "@/components/ingot/icons"
import { PillMeter } from "@/components/ingot/pill-meter"
import { ApplyError } from "@/components/ApplyError"
import { ConfirmDialog } from "@/components/ConfirmDialog"
import { OpenAlertsCard } from "@/components/OpenAlerts"
import { ServiceTrend } from "@/components/ServiceTrend"
import { Sparkline } from "@/components/Sparkline"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { deriveAlerts, type AlertLink, type DashboardAlert } from "@/lib/alerts"
import { ApiError } from "@/lib/api"
import { describeError } from "@/lib/errors"
import { useServicesHistory, type ServicesHistory } from "@/lib/metrics"
import {
  useAudit,
  useControlService,
  useCronJobs,
  useFirewall,
  useServices,
  useSiteDetails,
  useSysinfoLive,
  useTLSCerts,
} from "@/lib/queries"
import {
  formatBytes,
  formatPercent,
  formatRate,
  formatUptime,
  ratioPercent,
  type ServiceAction,
  type ServiceRow,
  type Snapshot,
  type SysinfoStreamStatus,
} from "@/lib/sysinfo"
import { cn } from "@/lib/utils"

function errorText(error: unknown, fallback: string): string {
  return describeError(error, fallback)
}

/** Warning from 75%, a problem from 90%: the point where an operator should look. */
function levelText(percent: number): string {
  if (percent >= 90) return "text-fu-negative-text"
  if (percent >= 75) return "text-fu-warning-text"
  return ""
}

/** The same thresholds as levelText, as the tone of a pill meter. */
function levelTone(percent: number): "accent" | "warning" | "negative" {
  if (percent >= 90) return "negative"
  if (percent >= 75) return "warning"
  return "accent"
}

type LiveSysinfo = ReturnType<typeof useSysinfoLive>

/** Control room: a status band, the machine's KPIs and resources, then what needs attention and the services. */
export function DashboardPage() {
  // One stream for the whole page: the status band and the tiles read the same samples.
  const live = useSysinfoLive()
  const health = useDashboardAlerts()

  return (
    <div className="flex flex-col gap-4">
      <HealthBar alerts={health.alerts} unchecked={health.unchecked} checking={health.checking} live={live} />
      <MetricsSection live={live} />
      <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,1fr)_26rem]">
        <ServicesSection limit={8} />
        <div className="flex min-w-0 flex-col gap-4">
          <AlertsPanel alerts={health.alerts} unchecked={health.unchecked} checking={health.checking} />
          <OpenAlertsCard />
          {live.latest && <DisksPanel disks={live.latest.disks} />}
        </div>
      </div>
    </div>
  )
}

/* --- Section card ------------------------------------------------------- */

/** A bordered card with a header row, the unit of grouping on this page. */
function Section({
  title,
  note,
  action,
  children,
}: {
  title: string
  note?: ReactNode
  action?: ReactNode
  children: ReactNode
}) {
  return (
    <section
      aria-label={title}
      className="flex min-w-0 flex-col overflow-hidden rounded-fu-lg border border-fu-line bg-fu-surface shadow-fu-card"
    >
      <header className="flex min-h-11 items-center justify-between gap-3 border-b border-fu-line px-4 py-2.5">
        <div className="flex min-w-0 items-baseline gap-2">
          <h2 className="text-[15px] font-semibold text-fu-ink">{title}</h2>
          {note && <p className="truncate text-xs text-fu-muted">{note}</p>}
        </div>
        {action}
      </header>
      <div className="min-h-0 flex-1">{children}</div>
    </section>
  )
}

/* --- Status band -------------------------------------------------------- */

function streamNote(status: SysinfoStreamStatus, seconds: number): string {
  if (status === "live") return "Live."
  if (status === "polling") return `Live stream unavailable. Refreshing every ${seconds} seconds.`
  return "Connecting…"
}

type BandTone = "ok" | "warn" | "error" | "idle"

const BAND: Record<BandTone, { box: string; glyph: IconName; glyphClass: string }> = {
  ok: { box: "bg-fu-positive-soft", glyph: "check", glyphClass: "text-fu-positive-text" },
  warn: { box: "bg-fu-warning-soft", glyph: "alert", glyphClass: "text-fu-warning-text" },
  error: { box: "bg-fu-negative-soft", glyph: "alert", glyphClass: "text-fu-negative-text" },
  idle: { box: "bg-fu-surface", glyph: "refresh", glyphClass: "text-fu-muted" },
}

function HealthBar({
  alerts,
  unchecked,
  checking,
  live,
}: {
  alerts: DashboardAlert[]
  /** Sources that could not be read: "normal" must not be claimed over them. */
  unchecked: string[]
  checking: boolean
  live: LiveSysinfo
}) {
  const errors = alerts.filter((a) => a.severity === "error").length
  const warnings = alerts.length - errors

  let tone: BandTone = "ok"
  let text = "All systems normal"
  if (errors > 0) {
    tone = "error"
    text = `${errors} ${errors === 1 ? "problem" : "problems"}${warnings > 0 ? `, ${warnings} ${warnings === 1 ? "warning" : "warnings"}` : ""}`
  } else if (warnings > 0) {
    tone = "warn"
    text = `${warnings} ${warnings === 1 ? "warning" : "warnings"}`
  } else if (unchecked.length > 0) {
    tone = "warn"
    text = `${unchecked.length} ${unchecked.length === 1 ? "check" : "checks"} could not run`
  } else if (checking) {
    tone = "idle"
    text = "Checking…"
  }
  const band = BAND[tone]

  return (
    <div
      className={cn(
        "flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5 rounded-fu-lg border border-fu-line p-4 shadow-fu-card",
        band.box,
      )}
    >
      <div className="flex min-w-0 items-center gap-4">
        <span className="flex size-10 shrink-0 items-center justify-center rounded-fu-md bg-fu-surface shadow-fu-card">
          <Icon name={band.glyph} size={20} className={band.glyphClass} />
        </span>
        <div className="flex min-w-0 flex-col gap-0.5">
          <p className="text-xs font-medium text-fu-muted">Server status</p>
          <p role="status" className="text-xl leading-7 font-semibold tracking-tight text-fu-ink">
            {text}
          </p>
        </div>
      </div>
      <p className="text-xs text-fu-muted" aria-live="polite">
        {streamNote(live.status, live.intervalSeconds)}
      </p>
    </div>
  )
}

/* --- Alerts ------------------------------------------------------------- */

function AlertLinkView({ link }: { link: AlertLink }) {
  const cls = "shrink-0 text-xs font-medium text-fu-accent-text underline-offset-2 hover:underline"
  switch (link.kind) {
    case "tls":
      return (
        <Link to="/tls" className={cls}>
          Open TLS
        </Link>
      )
    case "firewall":
      return (
        <Link to="/firewall" className={cls}>
          Open the firewall
        </Link>
      )
    case "site":
      return (
        <Link to="/sites/$domain" params={{ domain: link.domain }} className={cls}>
          Open {link.domain}
        </Link>
      )
    case "cron":
      return (
        <Link to="/cron" className={cls}>
          Open cron
        </Link>
      )
    case "audit":
      return (
        <Link to="/audit" className={cls}>
          Open the audit log
        </Link>
      )
  }
}

/** The alert list, without the queries behind it. `unchecked` names sources that could not be read. */
export function AlertsPanel({
  alerts,
  unchecked,
  checking,
}: {
  alerts: DashboardAlert[]
  unchecked: string[]
  checking: boolean
}) {
  return (
    <Section title="Needs attention" note={alerts.length > 0 ? `${alerts.length}` : undefined}>
      {alerts.length === 0 ? (
        <p className="flex items-center gap-3 px-4 py-4 text-sm text-fu-muted" role="status">
          {!checking && unchecked.length === 0 && (
            <Icon name="check" size={18} className="shrink-0 text-fu-positive-text" />
          )}
          {checking
            ? "Checking certificates, sites, firewall and cron…"
            : unchecked.length > 0
              ? "No problems found in the sources that could be read."
              : "Nothing needs attention."}
        </p>
      ) : (
        <ul className="divide-y divide-fu-line">
          {alerts.map((a) => (
            <li
              key={a.id}
              data-severity={a.severity}
              className={cn(
                "flex items-start justify-between gap-3 px-4 py-3",
                a.severity === "error" && "bg-fu-negative-soft/50",
              )}
            >
              <div className="flex min-w-0 gap-3">
                <Icon
                  name="alert"
                  size={18}
                  className={cn(
                    "mt-0.5 shrink-0",
                    a.severity === "error" ? "text-fu-negative-text" : "text-fu-warning-text",
                  )}
                />
                <div className="flex min-w-0 flex-col gap-0.5">
                  <p className="text-sm font-medium text-fu-ink">
                    <span className="sr-only">{a.severity === "error" ? "Problem: " : "Warning: "}</span>
                    {a.title}
                  </p>
                  {a.detail && <p className="text-xs break-words text-fu-muted">{a.detail}</p>}
                  <p className="text-xs text-fu-faint">{a.source}</p>
                </div>
              </div>
              {a.link && <AlertLinkView link={a.link} />}
            </li>
          ))}
        </ul>
      )}

      {unchecked.length > 0 && (
        <p role="alert" className="border-t border-fu-line px-4 py-3 text-xs text-fu-negative-text">
          Could not read: {unchecked.join(", ")}. Alerts from these are missing.
        </p>
      )}
      <p className="border-t border-fu-line px-4 py-3 text-xs leading-5 text-fu-muted">
        Failed background jobs are not listed here; the Jobs page shows them. Failed cron runs and
        failed actions in the audit log are.
      </p>
    </Section>
  )
}

/** The alert sources, read once so the status band and the list agree. */
function useDashboardAlerts() {
  const certs = useTLSCerts()
  const firewall = useFirewall()
  const sites = useSiteDetails()
  const cron = useCronJobs()
  const audit = useAudit(100)
  const services = useServices()

  const unchecked: string[] = []
  if (certs.error) unchecked.push("certificates")
  if (firewall.error) unchecked.push("firewall")
  if (sites.sites.error || sites.failed) unchecked.push("site files")
  if (cron.error) unchecked.push("cron jobs")
  if (audit.error) unchecked.push("audit log")

  const alerts = deriveAlerts({
    certs: certs.data,
    firewall: firewall.data,
    siteDetails: sites.details,
    cron: cron.data,
    audit: audit.data?.entries,
    services: services.data,
  })

  const checking =
    certs.isPending || firewall.isPending || sites.sites.isPending || cron.isPending || audit.isPending

  return { alerts, unchecked, checking }
}

/* --- Metrics ------------------------------------------------------------ */

interface Series {
  values: number[]
  format: (n: number) => string
  /** Fixed top of the scale (100 for a percentage). */
  ceiling?: number
}

function Tile({
  label,
  icon,
  value,
  valueClass,
  note,
  noteTitle,
  series,
  sparkLabel,
}: {
  label: string
  icon?: IconName
  value: ReactNode
  valueClass?: string
  note?: ReactNode
  noteTitle?: string
  /** When present the tile opens a detail dialog with a larger chart. */
  series?: Series
  sparkLabel?: string
}) {
  const [open, setOpen] = useState(false)
  const detail = series && series.values.length >= 2 ? series : undefined

  return (
    <section
      aria-label={label}
      className="relative flex min-w-0 flex-col gap-2.5 rounded-fu-lg border border-fu-line bg-fu-surface p-3 shadow-fu-card"
    >
      <div className="flex items-center gap-2 text-[13px] font-medium text-fu-body">
        {icon && (
          <span className="flex size-6 shrink-0 items-center justify-center rounded-fu-xs bg-fu-hover text-fu-muted">
            <Icon name={icon} size={15} />
          </span>
        )}
        <h3 className="truncate">{label}</h3>
      </div>
      <div className="flex min-w-0 flex-col gap-1">
        <p
          className={cn("text-2xl leading-7 font-medium tracking-[-0.02em] tabular-nums", valueClass || "text-fu-ink")}
          data-testid={`tile-${label}`}
        >
          {value}
        </p>
        {note && (
          <p className="truncate text-xs text-fu-muted" title={noteTitle}>
            {note}
          </p>
        )}
      </div>
      {series && sparkLabel && (
        <Sparkline
          className="mt-auto h-8 w-full text-fu-accent"
          values={series.values}
          ceiling={series.ceiling}
          label={sparkLabel}
        />
      )}

      {detail && (
        <>
          <button
            type="button"
            onClick={() => setOpen(true)}
            aria-label={`${label} details`}
            className="absolute inset-0 rounded-fu-lg outline-none hover:bg-fu-hover/40 focus-visible:ring-2 focus-visible:ring-ring/50"
          />
          <Dialog open={open} onOpenChange={setOpen}>
            <DialogContent>
              <DialogHeader>
                <DialogTitle>{label}</DialogTitle>
                <DialogDescription>The last {detail.values.length} samples, oldest on the left.</DialogDescription>
              </DialogHeader>
              <Sparkline
                area
                className="h-44 w-full rounded-fu-sm bg-fu-sunken text-fu-accent"
                values={detail.values}
                ceiling={detail.ceiling}
                label={`${label} detail chart`}
              />
              <SeriesStats series={detail} />
            </DialogContent>
          </Dialog>
        </>
      )}
    </section>
  )
}

function SeriesStats({ series }: { series: Series }) {
  const { values, format } = series
  const now = values[values.length - 1]
  const avg = values.reduce((a, b) => a + b, 0) / values.length
  const stats: [string, number][] = [
    ["Now", now],
    ["Average", avg],
    ["Peak", Math.max(...values)],
    ["Low", Math.min(...values)],
  ]
  return (
    <dl className="grid grid-cols-4 gap-2">
      {stats.map(([name, v]) => (
        <div key={name} className="rounded-fu-xs bg-fu-sunken px-2 py-2 text-center">
          <dt className="text-xs text-fu-muted">{name}</dt>
          <dd className="text-sm font-semibold text-fu-ink tabular-nums">{format(v)}</dd>
        </div>
      ))}
    </dl>
  )
}

/** Interfaces that carry traffic. Loopback is left out of the sum and the list. */
function externalNics(s: Snapshot) {
  const real = s.net.filter((n) => n.iface !== "lo")
  return real.length > 0 ? real : s.net
}

/** The fullest mount: the one that runs out first. Undefined when no disk is mounted. */
function fullestDisk(disks: Snapshot["disks"]): Snapshot["disks"][number] | undefined {
  return disks.reduce<Snapshot["disks"][number] | undefined>(
    (best, d) => (best === undefined || d.used_percent > best.used_percent ? d : best),
    undefined,
  )
}

/** The disk rows. Free space is what runs out, so the bar is use and the text is what is left. */
export function DisksPanel({ disks }: { disks: Snapshot["disks"] }) {
  return (
    <Section title="Disks" note={disks.length > 0 ? `${disks.length}` : undefined}>
      {disks.length === 0 ? (
        <p className="px-4 py-4 text-sm text-fu-muted">No mounted disks were reported.</p>
      ) : (
        <ul className="divide-y divide-fu-line">
          {disks.map((d) => (
            <li key={d.mount} className="flex flex-col gap-2.5 px-4 py-3">
              <div className="flex items-baseline justify-between gap-2">
                <span className="font-mono text-xs break-all text-fu-ink">{d.mount}</span>
                <span className={cn("text-sm font-medium tabular-nums", levelText(d.used_percent) || "text-fu-ink")}>
                  {formatPercent(d.used_percent)}
                </span>
              </div>
              <div
                role="meter"
                aria-label={`Disk use of ${d.mount}`}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={Math.round(d.used_percent)}
                aria-valuetext={`${formatPercent(d.used_percent)} used`}
                className="h-2 overflow-hidden rounded-full bg-fu-hover"
              >
                <div
                  className={cn(
                    "h-full rounded-full",
                    d.used_percent >= 90 ? "bg-fu-negative" : d.used_percent >= 75 ? "bg-fu-warning" : "bg-fu-accent",
                  )}
                  style={{ width: `${Math.min(Math.max(d.used_percent, 0), 100)}%` }}
                />
              </div>
              <p className="text-xs text-fu-muted">
                {formatBytes(d.free_bytes)} free of {formatBytes(d.total_bytes)}, {d.fstype} on {d.device}
              </p>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

/** CPU, memory and swap as pill meters: the capacity panel of the control room. */
export function ResourcesPanel({ latest }: { latest: Snapshot }) {
  const mem = latest.memory
  const memPct = ratioPercent(mem.used_bytes, mem.total_bytes)
  const swapPct = ratioPercent(mem.swap_used_bytes, mem.swap_total_bytes)
  const cpu = Math.round(latest.cpu_percent)
  return (
    <Section title="Resources" note={latest.rates ? undefined : "Measuring…"}>
      <div className="flex flex-col gap-4 px-4 py-4">
        <PillMeter label="CPU" value={cpu} unit="%" tone={levelTone(latest.cpu_percent)} />
        <PillMeter label="Memory" value={Math.round(memPct)} unit="%" tone={levelTone(memPct)} />
        {mem.swap_total_bytes > 0 && (
          <PillMeter label="Swap" value={Math.round(swapPct)} unit="%" tone={levelTone(swapPct)} />
        )}
      </div>
    </Section>
  )
}

/** The metric strip for a series of snapshots. `latest` null means no sample yet. */
export function MetricTiles({
  latest,
  history,
  showDisks = true,
}: {
  latest: Snapshot | null
  history: Snapshot[]
  showDisks?: boolean
}) {
  if (latest === null) {
    return (
      <p className="text-sm text-fu-muted" role="status">
        Waiting for the first sample.
      </p>
    )
  }

  const measuring = !latest.rates
  const mem = latest.memory
  const memPct = ratioPercent(mem.used_bytes, mem.total_bytes)
  const swapPct = ratioPercent(mem.swap_used_bytes, mem.swap_total_bytes)
  const cores = latest.cpu_cores.length
  const nics = externalNics(latest)
  const fullest = fullestDisk(latest.disks)
  const rx = nics.reduce((sum, n) => sum + n.rx_bytes_per_sec, 0)
  const tx = nics.reduce((sum, n) => sum + n.tx_bytes_per_sec, 0)
  const n = history.length

  return (
    <div className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Tile
          label="CPU"
          icon="cpu"
          value={measuring ? "Measuring…" : formatPercent(latest.cpu_percent)}
          valueClass={measuring ? undefined : levelText(latest.cpu_percent)}
          note={`${cores} ${cores === 1 ? "core" : "cores"}`}
          series={{ values: history.map((s) => s.cpu_percent), format: formatPercent, ceiling: 100 }}
          sparkLabel={`CPU use over the last ${n} samples`}
        />

        <Tile
          label="Load"
          icon="activity"
          value={latest.load.one.toFixed(2)}
          note={`5m ${latest.load.five.toFixed(2)}, 15m ${latest.load.fifteen.toFixed(2)}`}
          noteTitle={`${latest.load.running} of ${latest.load.total} running`}
          series={{ values: history.map((s) => s.load.one), format: (v) => v.toFixed(2) }}
          sparkLabel={`One-minute load over the last ${n} samples`}
        />

        <Tile
          label="Memory"
          icon="database"
          value={formatPercent(memPct)}
          valueClass={levelText(memPct)}
          note={`${formatBytes(mem.used_bytes)} of ${formatBytes(mem.total_bytes)}`}
          noteTitle={`${formatBytes(mem.available_bytes)} available`}
          series={{
            values: history.map((s) => ratioPercent(s.memory.used_bytes, s.memory.total_bytes)),
            format: formatPercent,
            ceiling: 100,
          }}
          sparkLabel={`Memory use over the last ${n} samples`}
        />

        <Tile
          label="Swap"
          icon="layers"
          value={mem.swap_total_bytes === 0 ? "No swap" : formatPercent(swapPct)}
          valueClass={mem.swap_total_bytes === 0 ? "text-fu-muted" : levelText(swapPct)}
          note={
            mem.swap_total_bytes === 0
              ? "None configured"
              : `${formatBytes(mem.swap_used_bytes)} of ${formatBytes(mem.swap_total_bytes)}`
          }
        />

        <Tile
          label="Network"
          icon="globe"
          value={measuring ? "Measuring…" : `↓ ${formatRate(rx)}`}
          note={
            measuring ? undefined : (
              <>
                ↑ {formatRate(tx)}
                {nics.length > 0 && <>, {nics.map((nic) => nic.iface).join(", ")}</>}
              </>
            )
          }
          series={{
            values: history.map((s) =>
              externalNics(s).reduce((sum, nic) => sum + nic.rx_bytes_per_sec + nic.tx_bytes_per_sec, 0),
            ),
            format: formatRate,
          }}
          sparkLabel={`Network traffic over the last ${n} samples`}
        />

        <Tile
          label="Disk"
          icon="folder"
          value={fullest ? formatPercent(fullest.used_percent) : "–"}
          valueClass={fullest ? levelText(fullest.used_percent) : "text-fu-faint"}
          note={fullest ? `${fullest.mount}, ${formatBytes(fullest.free_bytes)} free` : "No mounted disks"}
          noteTitle={latest.disks.map((d) => `${d.mount}: ${formatPercent(d.used_percent)} used`).join("\n") || undefined}
          series={{
            values: history.map((s) => fullestDisk(s.disks)?.used_percent ?? 0),
            format: formatPercent,
            ceiling: 100,
          }}
          sparkLabel={`Fullest disk use over the last ${n} samples`}
        />

        <Tile label="Uptime" icon="clock" value={formatUptime(latest.uptime_seconds)} note="Since the last boot" />
      </div>

      {showDisks && <DisksPanel disks={latest.disks} />}
    </div>
  )
}

function MetricsSection({ live }: { live: LiveSysinfo }) {
  const { latest, history, isPending, error } = live

  if (isPending) {
    return <SkeletonRows label="Loading metrics…" />
  }
  // The same failure is reported by the Services card and the status band; a second
  // red line here repeated it, so the tiles simply stay out of the way.
  if (error && latest === null) {
    return null
  }
  return (
    <div className="flex flex-col gap-4">
      <MetricTiles latest={latest} history={history} showDisks={false} />
      {latest && <ResourcesPanel latest={latest} />}
    </div>
  )
}

/* --- Services ----------------------------------------------------------- */

const ACTION_ORDER: ServiceAction[] = ["start", "stop", "restart"]
const ACTION_LABEL: Record<ServiceAction, string> = { start: "Start", stop: "Stop", restart: "Restart" }
const KIND_LABEL: Record<ServiceRow["kind"], string> = {
  systemd: "System service",
  container: "Container",
  app: "App",
}

function stateIcon(state: ServiceRow["state"]): { name: IconName; className: string } {
  if (state === "failed") return { name: "alert", className: "text-fu-negative-text" }
  if (state === "running") return { name: "check", className: "text-fu-positive-text" }
  return { name: "clock", className: "text-fu-faint" }
}

/** Failed first, then anything not running, then running; by name within each. */
function bySeverity(a: ServiceRow, b: ServiceRow): number {
  const rank = (s: ServiceRow["state"]) => (s === "failed" ? 0 : s === "running" ? 2 : 1)
  return rank(a.state) - rank(b.state) || a.name.localeCompare(b.name)
}

function confirmCopy(row: ServiceRow, action: ServiceAction): ReactNode {
  if (action === "stop") {
    return (
      <p>
        {row.name} stops and stays stopped until you start it again. Anything that depends on it stops
        working meanwhile.
      </p>
    )
  }
  return (
    <>
      <p>{row.name} is unavailable for a few seconds while it restarts.</p>
      {row.name === "panel" && (
        <p>This page loses its connection to the panel for that time and may show errors.</p>
      )}
    </>
  )
}

/** A refusal with the command's own text, which is what tells the operator why. */
export function serviceErrorText(error: unknown, fallback: string): string | null {
  if (!error) return null
  if (error instanceof ApiError) {
    const base = error.detail || fallback
    return error.output ? `${base} ${error.output.trim()}` : base
  }
  return fallback
}

/** The service rows, without the queries behind them. */
export function ServiceGrid({
  services,
  busyName,
  onAct,
  trends,
}: {
  services: ServiceRow[]
  /** The row whose action is in flight; its buttons are disabled. */
  busyName: string | null
  onAct: (row: ServiceRow, action: ServiceAction) => void
  /** The last hour per service. Passing it adds the trend column; null while it loads or fails. */
  trends?: ServicesHistory | null
}) {
  const byName = new Map((trends?.services ?? []).map((s) => [s.name, s]))
  if (services.length === 0) {
    return <p className="px-4 py-4 text-sm text-fu-muted">No services are reported.</p>
  }
  return (
    <ul className="divide-y divide-fu-line">
      {services.map((row) => {
        const actions = ACTION_ORDER.filter((a) => row.actions.includes(a))
        const state = stateIcon(row.state)
        return (
          <li
            key={row.name}
            data-testid="service-card"
            data-service={row.name}
            className={cn(
              "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1 px-4 py-3 hover:bg-fu-hover/50",
              trends === undefined
                ? "md:grid-cols-[minmax(0,16.25rem)_minmax(0,1fr)_7rem_13.75rem]"
                : "md:grid-cols-[minmax(0,16.25rem)_minmax(0,1fr)_7rem_6rem_13.75rem]",
            )}
          >
            <div className="min-w-0">
              <p className="text-sm leading-5 font-medium break-all text-fu-ink">{row.name}</p>
              <p className="text-xs leading-4 text-fu-muted">{KIND_LABEL[row.kind] ?? row.kind}</p>
            </div>
            <p
              className="order-last col-span-2 min-w-0 truncate text-xs text-fu-muted md:order-none md:col-span-1"
              title={row.detail || undefined}
            >
              {row.detail}
            </p>
            <span className="flex items-center gap-1.5 justify-self-end text-xs text-fu-body md:justify-self-start">
              <Icon name={state.name} size={15} className={state.className} />
              {row.state}
            </span>
            {trends !== undefined && (
              <div className="hidden min-w-0 md:block" data-testid="service-trend">
                <ServiceTrend history={byName.get(row.name)} t={trends?.t ?? []} />
              </div>
            )}
            <div
              className={cn(
                "col-start-2 row-start-1 flex justify-end gap-1.5",
                trends === undefined ? "md:col-start-4" : "md:col-start-5",
              )}
            >
              {actions.map((a) => (
                <Button
                  key={a}
                  size="sm"
                  variant="outline"
                  className="h-7 px-2.5"
                  disabled={busyName === row.name}
                  aria-label={`${ACTION_LABEL[a]} ${row.name}`}
                  onClick={() => onAct(row, a)}
                >
                  {ACTION_LABEL[a]}
                </Button>
              ))}
            </div>
          </li>
        )
      })}
    </ul>
  )
}

type ServiceFilter = "all" | "problems" | "running"

/**
 * The services panel and its confirm dialog. On the dashboard `limit` shows the
 * most urgent few with a link to the full page; the page passes `filters`.
 */
export function ServicesSection({ limit, filters = false }: { limit?: number; filters?: boolean }) {
  const services = useServices()
  // One request for the whole grid: the last hour of every service.
  const trends = useServicesHistory("1h")
  const control = useControlService()
  const [confirming, setConfirming] = useState<{ row: ServiceRow; action: ServiceAction } | null>(null)
  const [query, setQuery] = useState("")
  const [filter, setFilter] = useState<ServiceFilter>("all")

  const all = useMemo(() => [...(services.data ?? [])].sort(bySeverity), [services.data])
  const running = all.filter((s) => s.state === "running").length

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase()
    let rows = all
    if (filter === "problems") rows = rows.filter((s) => s.state !== "running")
    if (filter === "running") rows = rows.filter((s) => s.state === "running")
    if (q !== "") rows = rows.filter((s) => `${s.name} ${s.detail ?? ""}`.toLowerCase().includes(q))
    return limit ? rows.slice(0, limit) : rows
  }, [all, query, filter, limit])

  const run = (row: ServiceRow, action: ServiceAction, after?: () => void) =>
    control.mutate({ name: row.name, action }, { onSuccess: after })

  const act = (row: ServiceRow, action: ServiceAction) => {
    control.reset()
    // Start changes nothing that is running; the others take something down.
    if (action === "start") run(row, action)
    else setConfirming({ row, action })
  }

  const filterButtons: { id: ServiceFilter; label: string }[] = [
    { id: "all", label: "All" },
    { id: "problems", label: "Not running" },
    { id: "running", label: "Running" },
  ]

  return (
    <Section
      title="Services"
      note={services.data ? `${running} of ${all.length} running` : undefined}
      action={
        limit && all.length > limit ? (
          <Link to="/services" className="flex items-center gap-1 text-xs font-medium text-fu-accent-text hover:underline">
            View all {all.length}
            <Icon name="chevron-right" size={14} />
          </Link>
        ) : undefined
      }
    >
      {filters && (
        <div className="flex flex-wrap items-center gap-3 border-b border-fu-line px-4 py-3">
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter by name or detail…"
            aria-label="Filter services"
            className="h-8 max-w-64"
          />
          <div role="group" aria-label="State" className="flex gap-0.5 rounded-fu-sm bg-fu-sunken p-0.5">
            {filterButtons.map((f) => (
              <button
                key={f.id}
                type="button"
                aria-pressed={filter === f.id}
                onClick={() => setFilter(f.id)}
                className={cn(
                  "h-7 rounded-fu-xs px-2.5 text-xs font-medium",
                  filter === f.id
                    ? "bg-fu-surface text-fu-ink shadow-fu-card"
                    : "text-fu-muted hover:text-fu-ink",
                )}
              >
                {f.label}
              </button>
            ))}
          </div>
        </div>
      )}

      {services.isPending ? (
        <div className="px-4 py-4"><SkeletonRows label="Loading services…" /></div>
      ) : services.error ? (
        <p role="alert" className="px-4 py-4 text-sm text-fu-negative-text">
          {errorText(services.error, "The services could not be loaded.")}
        </p>
      ) : (
        <ServiceGrid
          services={visible}
          busyName={control.isPending ? (control.variables?.name ?? null) : null}
          onAct={act}
          trends={trends.data ?? null}
        />
      )}

      {confirming === null && control.error && (
        <div className="px-4 pb-4">
          <ApplyError error={control.error} fallback="The action failed." />
        </div>
      )}

      <ConfirmDialog
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open) {
            setConfirming(null)
            control.reset()
          }
        }}
        title={confirming ? `${ACTION_LABEL[confirming.action]} ${confirming.row.name}?` : ""}
        confirmLabel={confirming ? ACTION_LABEL[confirming.action] : "Confirm"}
        pendingLabel={confirming?.action === "stop" ? "Stopping…" : "Restarting…"}
        pending={control.isPending}
        destructive={confirming?.action === "stop"}
        error={serviceErrorText(control.error, "The action failed.")}
        onConfirm={() => confirming && run(confirming.row, confirming.action, () => setConfirming(null))}
      >
        {confirming && confirmCopy(confirming.row, confirming.action)}
      </ConfirmDialog>
    </Section>
  )
}
