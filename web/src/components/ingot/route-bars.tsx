import { Bar, ChartDefs, GridLines, useChartIds } from "@/components/ingot/chart-kit"

/**
 * One bar per hour of a route's request count, on the Ingot bar finish. The
 * first and last labels sit under the ends; the full values are in the table.
 */
export function RouteBars({ values, labels, color, ariaLabel }: { values: number[]; labels: string[]; color: string; ariaLabel: string }) {
  const ids = useChartIds()
  const n = values.length
  if (n === 0) return null
  const W = 560
  const H = 120
  const gap = n > 60 ? 1 : 3
  const w = Math.max((W - gap * (n - 1)) / n, 1.5)
  const max = Math.max(...values, 1)
  return (
    <svg viewBox={`0 0 ${W} ${H + 18}`} className="w-full overflow-visible" role="img" aria-label={ariaLabel}>
      <ChartDefs ids={ids} colors={{ a: color }} />
      <GridLines width={W} height={H} rows={3} />
      {values.map((v, i) => {
        const h = (v / max) * H
        return <Bar key={i} x={i * (w + gap)} y={H - h} w={w} h={h} r={2} color={color} ids={ids} gradKey="a" />
      })}
      <text x={0} y={H + 14} fontSize="11" className="fill-muted-foreground">
        {labels[0]}
      </text>
      <text x={W} y={H + 14} fontSize="11" textAnchor="end" className="fill-muted-foreground">
        {labels[n - 1]}
      </text>
    </svg>
  )
}
