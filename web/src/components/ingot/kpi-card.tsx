import { useId } from "react"

import { cn } from "@/lib/utils"
import { DeltaChip } from "./delta-chip"
import { Icon, type IconName } from "./icons"

export interface KpiCardProps {
  label: string
  value: string
  /** Optional change vs the previous period. Omit when there is no comparison. */
  delta?: number
  deltaCaption?: string
  icon?: IconName
  /** Recent values for the sparkline. Omit or pass fewer than 2 points to hide it. */
  series?: number[]
  /** Tone of the sparkline and its fill. Defaults to the delta direction, else ink. */
  tone?: "positive" | "negative" | "accent" | "neutral"
  className?: string
}

/** Tones are the Loopo tokens, so the sparkline follows the active theme. */
const TONE_COLOR: Record<NonNullable<KpiCardProps["tone"]>, string> = {
  positive: "var(--fu-positive)",
  negative: "var(--fu-negative)",
  accent: "var(--fu-accent)",
  neutral: "var(--fu-muted)",
}

/** Metric card: label with icon, value, optional delta pill, and an inner well holding an area sparkline. */
export function KpiCard({ label, value, delta, deltaCaption, icon = "chart-capsule", series, tone, className }: KpiCardProps) {
  const uid = useId().replace(/[^a-zA-Z0-9]/g, "")
  const resolved = tone ?? (delta === undefined ? "neutral" : delta >= 0 ? "positive" : "negative")
  const color = TONE_COLOR[resolved]
  const hasSpark = series !== undefined && series.length > 1
  const W = 120
  const H = 36
  let path = ""
  let area = ""
  if (hasSpark) {
    const min = Math.min(...series)
    const max = Math.max(...series)
    const pts = series.map((v, i) => [(i / (series.length - 1)) * W, H - ((v - min) / (max - min || 1)) * (H - 4) - 2])
    path = pts.map((p, i) => (i ? "L" : "M") + p[0].toFixed(1) + " " + p[1].toFixed(1)).join(" ")
    area = path + " L" + W + " " + H + " L0 " + H + " Z"
  }

  return (
    <div className={cn("flex min-w-0 flex-col gap-3 rounded-fu-lg border border-fu-line bg-fu-surface p-3 shadow-fu-card", className)}>
      <div className="flex items-center gap-2 px-1 text-[13px] font-medium text-fu-body">
        <span className="flex size-6 items-center justify-center rounded-fu-xs bg-fu-hover text-fu-muted">
          <Icon name={icon} size={15} />
        </span>
        <span className="truncate">{label}</span>
      </div>
      <div className="flex items-end justify-between gap-3 rounded-fu-sm bg-fu-sunken p-3">
        <div className="flex min-w-0 flex-col gap-1.5">
          <span className="truncate text-xl font-medium tracking-[-0.02em] text-fu-ink tabular-nums">{value}</span>
          {delta !== undefined && (
            <span className="flex flex-wrap items-center gap-1.5 text-[11px] text-fu-muted">
              <DeltaChip value={delta} />
              {deltaCaption}
            </span>
          )}
        </div>
        {hasSpark && (
          <svg viewBox={`0 0 ${W} ${H}`} className="h-9 w-28 shrink-0" aria-hidden="true">
            <defs>
              <linearGradient id={`k${uid}`} x1="0" x2="0" y1="0" y2="1">
                <stop offset="0" style={{ stopColor: color }} stopOpacity="0.22" />
                <stop offset="1" style={{ stopColor: color }} stopOpacity="0" />
              </linearGradient>
            </defs>
            <path d={area} fill={`url(#k${uid})`} />
            <path d={path} fill="none" style={{ stroke: color }} strokeWidth="1.5" strokeLinejoin="round" />
          </svg>
        )}
      </div>
    </div>
  )
}
