import { cn } from "@/lib/utils"

export interface PillMeterProps {
  value: number
  max?: number
  pills?: number
  label: string
  /** Shown after the value, for example "%" or "GB". */
  unit?: string
  tone?: "accent" | "positive" | "negative" | "warning"
  className?: string
}

const FILL: Record<NonNullable<PillMeterProps["tone"]>, string> = {
  accent: "bg-fu-accent",
  positive: "bg-fu-positive",
  negative: "bg-fu-negative",
  warning: "bg-fu-warning",
}

/** Capacity or quota as a row of tall pills: filled pills in the tone colour, the rest a faint track. */
export function PillMeter({ value, max = 100, pills = 24, label, unit, tone = "accent", className }: PillMeterProps) {
  const ratio = Math.min(Math.max(value / max, 0), 1)
  const on = Math.round(ratio * pills)
  return (
    <div className={cn("w-full", className)}>
      <div className="mb-2 flex items-baseline justify-between gap-3">
        <span className="text-[13px] text-fu-muted">{label}</span>
        <span className="text-sm font-medium text-fu-ink tabular-nums">
          {value}
          {unit}
          <span className="text-fu-faint"> / {max}</span>
        </span>
      </div>
      <div className="flex h-6 gap-[3px]" role="meter" aria-label={label} aria-valuenow={value} aria-valuemin={0} aria-valuemax={max}>
        {Array.from({ length: pills }, (_, i) => (
          <span key={i} className={cn("flex-1 rounded-full", i < on ? FILL[tone] : "bg-fu-hover")} />
        ))}
      </div>
    </div>
  )
}
