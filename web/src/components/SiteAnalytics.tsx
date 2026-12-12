import { useMutation } from "@tanstack/react-query"
import { useMemo, useState } from "react"

import { Bar, ChartDefs, GridLines, TipCard, soft, useChartIds } from "@/components/ingot/chart-kit"
import { KpiCard } from "@/components/ingot/kpi-card"
import { Badge } from "@/components/ui/badge"
import { Button, buttonVariants } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { SkeletonRows } from "@/components/ui/skeleton"
import {
  ANALYTICS_RANGES,
  analyticsExportPath,
  botSharePercent,
  changeFraction,
  rangeDays,
  startAnalyticsBackfill,
  TOP_DIMENSIONS,
  useAnalyticsConfig,
  useAnalyticsSeries,
  useAnalyticsSummary,
  useAnalyticsTop,
  useSaveAnalyticsConfig,
  visitorsText,
  type AnalyticsRange,
  type TopDimension,
} from "@/lib/analytics"
import { formatBytes } from "@/lib/sysinfo"
import { compactCount } from "@/lib/waf"

const CHART_COLOR = "var(--fu-accent)"
const CHART_W = 560
const CHART_H = 180

export const ANALYTICS_PRIVACY_TEXT =
  "Counted from this site's access logs. No IP address or full user agent is stored; visitors are estimates from hashes that change every day. No script runs on the site and no cookie is set."

export const DB_IP_CREDIT = "IP Geolocation by DB-IP"

/** Traffic of one site over a range: headline cards, views per day, top lists, and the analytics settings. */
export function SiteAnalytics({ domain }: { domain: string }) {
  const [range, setRange] = useState<AnalyticsRange>("30d")
  const [dim, setDim] = useState<TopDimension>("page")
  const [bots, setBots] = useState(false)
  const days = ANALYTICS_RANGES.find((r) => r.id === range)?.days ?? 30
  const { from, to } = useMemo(() => rangeDays(days), [days])

  const summary = useAnalyticsSummary(domain, from, to, bots)
  const series = useAnalyticsSeries(domain, from, to, bots)
  const top = useAnalyticsTop(domain, dim, from, to)
  const config = useAnalyticsConfig(domain)
  const saveConfig = useSaveAnalyticsConfig(domain)
  const backfill = useMutation({ mutationFn: () => startAnalyticsBackfill(domain) })

  if (summary.isPending) return <SkeletonRows label="Loading analytics…" />
  if (summary.isError || !summary.data) {
    return <p className="text-sm text-fu-negative-text">The analytics could not be loaded. Try again in a moment.</p>
  }
  const s = summary.data
  const cur = s.current
  const prev = s.previous
  const empty = cur.requests === 0 && prev.requests === 0

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap gap-1.5" role="group" aria-label="Range">
          {ANALYTICS_RANGES.map((r) => (
            <Button key={r.id} size="sm" variant={range === r.id ? "default" : "outline"} aria-pressed={range === r.id} onClick={() => setRange(r.id)}>
              {r.label}
            </Button>
          ))}
          <Button size="sm" variant={bots ? "default" : "outline"} aria-pressed={bots} onClick={() => setBots((v) => !v)}>
            {bots ? "Bots included" : "Bots excluded"}
          </Button>
        </div>
        <a className={buttonVariants({ variant: "outline", size: "sm" })} href={analyticsExportPath(domain, from, to)} download>
          Export CSV
        </a>
      </div>

      {empty ? (
        <Card>
          <CardContent className="flex flex-col items-start gap-3 py-6">
            <p className="text-sm text-fu-body">No traffic counted for this site in the last {days} days yet.</p>
            <p className="text-xs text-fu-muted">
              Counting starts with the next request. The logs already on disk can be imported too, so the page has history on day one.
            </p>
            <BackfillButton state={backfill} onStart={() => backfill.mutate()} />
          </CardContent>
        </Card>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <KpiCard label="Visitors" value={compactCount(cur.visitors)} delta={changeFraction(cur.visitors, prev.visitors)} deltaCaption="vs previous period" icon="globe" tone="accent" />
            <KpiCard label="Page views" value={compactCount(cur.views)} delta={changeFraction(cur.views, prev.views)} deltaCaption="vs previous period" icon="chart-capsule" tone="accent" />
            <KpiCard label="Bandwidth" value={formatBytes(cur.bytes)} delta={changeFraction(cur.bytes, prev.bytes)} deltaCaption="vs previous period" icon="arrow-up-right" tone="neutral" />
            <KpiCard label="Bot share" value={botSharePercent(s.bot_share)} icon="shield" tone="neutral" />
          </div>
          <p className="text-xs text-fu-muted">Visitors are estimates. Over several days each day is counted once, so a returning visitor is counted on each day.</p>

          <ViewsChart points={series.data?.points ?? []} />

          <Card>
            <CardHeader>
              <CardTitle>Breakdown</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-wrap gap-1.5" role="tablist" aria-label="Dimension">
                {TOP_DIMENSIONS.map((d) => (
                  <Button key={d.id} size="sm" variant={dim === d.id ? "default" : "ghost"} role="tab" aria-selected={dim === d.id} onClick={() => setDim(d.id)}>
                    {d.label}
                  </Button>
                ))}
              </div>
              {top.isPending ? <SkeletonRows label="Loading…" /> : <TopTable rows={top.data?.rows ?? []} dim={dim} />}
              {dim === "country" && (
                <p className="text-xs text-fu-muted">
                  Countries: {DB_IP_CREDIT} (
                  <a className="underline" href="https://db-ip.com" target="_blank" rel="noreferrer">
                    db-ip.com
                  </a>
                  ), licensed under CC BY 4.0. Visitors with no country answer are listed as ZZ.
                </p>
              )}
            </CardContent>
          </Card>
        </>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Counting</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <p className="text-xs text-fu-muted">{ANALYTICS_PRIVACY_TEXT}</p>
          {config.data && (
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm text-fu-body">Page views are:</span>
              <Button size="sm" variant={config.data.rule === "pages" ? "default" : "outline"} aria-pressed={config.data.rule === "pages"} onClick={() => saveConfig.mutate({ ...config.data, rule: "pages" })}>
                GET pages (default)
              </Button>
              <Button size="sm" variant={config.data.rule === "all" ? "default" : "outline"} aria-pressed={config.data.rule === "all"} onClick={() => saveConfig.mutate({ ...config.data, rule: "all" })}>
                Every request (API sites)
              </Button>
              <Button size="sm" variant={config.data.bots ? "default" : "outline"} aria-pressed={config.data.bots} onClick={() => saveConfig.mutate({ ...config.data, bots: !config.data.bots })}>
                Bots in totals: {config.data.bots ? "on" : "off"}
              </Button>
              {saveConfig.isError && <Badge variant="destructive">Not saved</Badge>}
            </div>
          )}
          {s.oldest && <p className="text-xs text-fu-muted">Counted since {s.oldest}. Days before that are not in the page.</p>}
          {!empty && <BackfillButton state={backfill} onStart={() => backfill.mutate()} />}
        </CardContent>
      </Card>
    </div>
  )
}

function BackfillButton({ state, onStart }: { state: { isPending: boolean; isSuccess: boolean; isError: boolean }; onStart: () => void }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button size="sm" variant="outline" disabled={state.isPending} onClick={onStart}>
        Import history from logs
      </Button>
      {state.isSuccess && <span className="text-xs text-fu-muted">Import started. It appears as a job and fills the older days.</span>}
      {state.isError && <span className="text-xs text-fu-negative-text">The import could not start.</span>}
    </div>
  )
}

function ViewsChart({ points }: { points: { time: string; views: number; visitors: number }[] }) {
  const ids = useChartIds()
  const [sel, setSel] = useState<number | null>(null)
  if (points.length === 0) {
    return <p className="text-sm text-fu-muted">No page views in this range.</p>
  }
  const max = Math.max(1, ...points.map((p) => p.views)) * 1.12
  const gap = 4
  const w = Math.max(2, (CHART_W - gap * (points.length - 1)) / points.length)
  const hovered = sel !== null ? points[sel] : null
  return (
    <div className="relative w-full">
      <svg viewBox={`0 0 ${CHART_W} ${CHART_H + 22}`} className="w-full overflow-visible" role="img" aria-label="Page views per day">
        <ChartDefs ids={ids} colors={{ a: CHART_COLOR }} />
        <GridLines width={CHART_W} height={CHART_H} rows={4} />
        {points.map((p, i) => {
          const x = i * (w + gap)
          const h = (p.views / max) * CHART_H
          return (
            <g key={p.time} onMouseEnter={() => setSel(i)} onMouseLeave={() => setSel(null)}>
              {sel === i && <rect x={x - gap / 2} y={0} width={w + gap} height={CHART_H} style={{ fill: "var(--fu-band)" }} opacity={0.035} rx={4} />}
              <Bar x={x} y={CHART_H - h} w={w} h={h} r={3} color={CHART_COLOR} ids={ids} gradKey="a" />
              <rect x={x} y={CHART_H - (p.visitors / max) * CHART_H} width={w} height={2} style={{ fill: soft(CHART_COLOR, 0.5) }} />
            </g>
          )
        })}
        {points.length > 1 && (
          <>
            <text x={0} y={CHART_H + 16} fontSize="11" style={{ fill: "var(--fu-axis)" }}>
              {points[0].time}
            </text>
            <text x={CHART_W} y={CHART_H + 16} textAnchor="end" fontSize="11" style={{ fill: "var(--fu-axis)" }}>
              {points[points.length - 1].time}
            </text>
          </>
        )}
      </svg>
      {hovered && (
        <TipCard
          className="absolute left-2 top-2"
          title={hovered.time}
          rows={[
            { label: "Page views", value: compactCount(hovered.views), color: CHART_COLOR },
            { label: "Visitors (about)", value: compactCount(hovered.visitors), color: soft(CHART_COLOR, 0.7) },
          ]}
        />
      )}
    </div>
  )
}

function TopTable({ rows, dim }: { rows: { value: string; views: number; visitors: number; has_visitors: boolean; views_share: number }[]; dim: TopDimension }) {
  if (rows.length === 0) return <p className="text-sm text-fu-muted">Nothing counted for this breakdown.</p>
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left text-sm">
        <thead className="text-xs text-fu-muted">
          <tr>
            <th className="py-1.5 pr-3 font-medium">{dim === "page" ? "Page" : "Value"}</th>
            <th className="py-1.5 pr-3 text-right font-medium">Views</th>
            <th className="py-1.5 pr-3 text-right font-medium">Visitors</th>
            <th className="py-1.5 font-medium">Share</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.value} className="border-t border-fu-line">
              <td className="max-w-[28rem] truncate py-1.5 pr-3 font-mono text-xs text-fu-ink" title={r.value}>
                {r.value}
              </td>
              <td className="py-1.5 pr-3 text-right tabular-nums">{r.views.toLocaleString()}</td>
              <td className="py-1.5 pr-3 text-right tabular-nums text-fu-muted">{visitorsText(r.visitors, r.has_visitors)}</td>
              <td className="py-1.5">
                <div className="flex items-center gap-2">
                  <div className="h-1.5 w-28 overflow-hidden rounded-full bg-fu-hover">
                    <div className="h-full rounded-full" style={{ width: `${Math.min(100, r.views_share * 100)}%`, background: CHART_COLOR }} />
                  </div>
                  <span className="text-xs tabular-nums text-fu-muted">{Math.round(r.views_share * 1000) / 10}%</span>
                </div>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
