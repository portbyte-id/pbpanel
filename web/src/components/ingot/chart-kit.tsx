/**
 * Ingot chart kit: the bar "finish" every chart shares (vertical gradient, a
 * barely visible inside stroke, a 1px top highlight, a tiny drop shadow), plus
 * the grid and the tooltip card. Taken from the Ingot chart set (get_chart).
 */
import { useId } from "react"

/** Colour `amount` (0..1) of the way from `c` toward `to`, as CSS. Colours are token references only. */
export function mix(c: string, amount: number, to = "var(--fu-surface)") {
  return "color-mix(in srgb, " + c + " " + Math.round((1 - amount) * 1000) / 10 + "%, " + to + ")"
}

/** Soft tint of a colour as CSS, fading toward the surface token. */
export function soft(c: string, amount: number) {
  return "color-mix(in srgb, " + c + ", var(--fu-surface) " + Math.round(amount * 1000) / 10 + "%)"
}

export function useChartIds() {
  const id = useId().replace(/[^a-zA-Z0-9]/g, "")
  return { grad: (k: string) => "g" + id + k, hatch: "h" + id, shadow: "s" + id, area: (k: string) => "a" + id + k }
}
export type ChartIds = ReturnType<typeof useChartIds>

export function ChartDefs({ ids, colors }: { ids: ChartIds; colors: Record<string, string> }) {
  return (
    <defs>
      {Object.entries(colors).map(([k, c]) => (
        <linearGradient key={k} id={ids.grad(k)} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={mix(c, 0.13)} />
          <stop offset="1" stopColor={c} />
        </linearGradient>
      ))}
      <filter id={ids.shadow} x="-20%" y="-20%" width="140%" height="160%">
        <feDropShadow dx="0" dy="1" stdDeviation="0.7" floodColor="var(--fu-ink)" floodOpacity="0.09" />
      </filter>
    </defs>
  )
}

export interface BarProps {
  x: number
  y: number
  w: number
  h: number
  r?: number
  color: string
  ids: ChartIds
  gradKey: string
  tint?: boolean
}

/** One finished bar. */
export function Bar({ x, y, w, h, r = 4, color, ids, gradKey, tint }: BarProps) {
  if (h <= 0 || w <= 0) return null
  const rr = Math.min(r, w / 2, h / 2)
  const stroke = tint ? mix(color, 0.05, "var(--fu-ink)") : mix(color, 0.22, "var(--fu-ink)")
  return (
    <g filter={"url(#" + ids.shadow + ")"}>
      <rect x={x} y={y} width={w} height={h} rx={rr} fill={tint ? undefined : "url(#" + ids.grad(gradKey) + ")"} style={tint ? { fill: soft(color, 0.78) } : undefined} />
      <rect x={x + 0.5} y={y + 0.5} width={w - 1} height={h - 1} rx={Math.max(rr - 0.5, 0)} fill="none" stroke={stroke} strokeOpacity={tint ? 0.2 : 0.38} />
    </g>
  )
}

export function GridLines({ width, height, rows, left = 0 }: { width: number; height: number; rows: number; left?: number }) {
  return (
    <g>
      {Array.from({ length: rows + 1 }, (_, i) => {
        const y = (height / rows) * i
        const base = i === rows
        return <line key={i} x1={left} x2={width} y1={y} y2={y} style={{ stroke: base ? "var(--fu-grid-base)" : "var(--fu-grid)" }} strokeDasharray={base ? undefined : "3 3"} />
      })}
    </g>
  )
}

export function TipCard({ title, rows, className = "" }: { title: string; rows: { label: string; value: string; color: string }[]; className?: string }) {
  return (
    <div className={"pointer-events-none min-w-40 rounded-[10px] border border-fu-tooltip-line bg-fu-tooltip px-3 py-2.5 shadow-(--fu-shadow-overlay) " + className}>
      <p className="text-[11px] text-fu-muted">{title}</p>
      <div className="mt-1.5 flex flex-col gap-1">
        {rows.map((r) => (
          <div key={r.label} className="flex items-center gap-2 text-xs">
            <span className="size-2 rounded-[3px]" style={{ background: r.color }} />
            <span className="flex-1 text-fu-muted">{r.label}</span>
            <span className="font-medium tabular-nums text-fu-ink">{r.value}</span>
          </div>
        ))}
      </div>
    </div>
  )
}
