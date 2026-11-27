import { cn } from "@/lib/utils"

export interface DeltaChipProps {
  /** Change in percent. Positive reads as up (green), negative as down (red). */
  value: number
  suffix?: string
  className?: string
}

/** Soft pill with a filled triangle for trend changes. */
export function DeltaChip({ value, suffix = "%", className }: DeltaChipProps) {
  const up = value >= 0
  return (
    <span
      className={cn(
        "inline-flex h-5 items-center gap-1 rounded-full px-1.5 text-[11px] font-medium tabular-nums",
        up ? "bg-fu-positive-soft text-fu-positive-text" : "bg-fu-negative-soft text-fu-negative-text",
        className,
      )}
    >
      <svg width="8" height="8" viewBox="0 0 8 8" aria-hidden="true" className={up ? undefined : "rotate-180"}>
        <path d="M4 1.2 L7.2 6.4 H0.8 Z" fill="currentColor" />
      </svg>
      {Math.abs(value).toFixed(1)}
      {suffix}
    </span>
  )
}
