import { useMemo, useState } from "react"

import { RouteBars } from "@/components/ingot/route-bars"
import { RangePicker } from "@/components/RangePicker"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { SkeletonRows } from "@/components/ui/skeleton"
import { useRangeParam } from "@/lib/metrics"
import {
  formatMs,
  formatShare,
  ROUTE_SORTS,
  slowShare,
  useRouteSeries,
  useRoutes,
  usePoolWarnings,
  useSlowlog,
  useSlowRequests,
  type RouteSort,
} from "@/lib/routes"
import { formatBytes } from "@/lib/sysinfo"

const SORT_LABELS: Record<RouteSort, string> = {
  total: "Total time",
  p95: "p95",
  slow: "Slow",
  count: "Requests",
}

/** The accent colour from the design tokens, read at run time: the chart kit mixes hex. */
function accentColor(): string {
  if (typeof document === "undefined") return ""
  return getComputedStyle(document.documentElement).getPropertyValue("--fu-accent").trim()
}

function clock(ts: number): string {
  return new Date(ts * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
}

/** Routes, the slowest requests, the PHP pool's saturation and its slow log for one site. */
export function SitePerformance({ domain }: { domain: string }) {
  const [range, setRange] = useRangeParam()
  const [sort, setSort] = useState<RouteSort>("total")
  const [selected, setSelected] = useState<string | null>(null)
  const routes = useRoutes(domain, range, sort)
  const series = useRouteSeries(domain, selected, range)
  const slow = useSlowRequests(domain)
  const pool = usePoolWarnings(domain, range)
  const slowlog = useSlowlog(domain)
  const accent = useMemo(accentColor, [])

  const saturated = (pool.data?.hours ?? []).reduce((n, h) => n + h.max_children_hits, 0)
  const busy = (pool.data?.hours ?? []).reduce((n, h) => n + h.busy_warnings, 0)
  const rows = routes.data?.routes ?? []

  return (
    <section aria-labelledby="site-performance" className="flex flex-col gap-5 border-t border-border pt-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 id="site-performance" className="text-base font-semibold">
            Performance
          </h2>
          <p className="text-muted-foreground text-sm">Which routes are slow, and why. Routes group /product/1 and /product/2 together.</p>
        </div>
        <RangePicker value={range} onChange={setRange} />
      </div>

      {saturated + busy > 0 && (
        <Callout tone="warning" role="status">
          <p className="text-sm">
            PHP-FPM hit its process limit {saturated} time{saturated === 1 ? "" : "s"} and warned that the pool seemed busy {busy} time
            {busy === 1 ? "" : "s"} in this range. Requests queued while it was full, so everything looked slower. Raise the pool&apos;s
            max children in the site&apos;s PHP settings.
          </p>
        </Callout>
      )}

      <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Sort routes by">
        <span className="text-muted-foreground text-sm">Sort by</span>
        {ROUTE_SORTS.map((s) => (
          <Button key={s} size="sm" variant={sort === s ? "default" : "outline"} aria-pressed={sort === s} onClick={() => setSort(s)}>
            {SORT_LABELS[s]}
          </Button>
        ))}
      </div>

      {routes.isPending ? (
        <SkeletonRows label="Loading routes…" />
      ) : routes.isError ? (
        <p role="alert" className="text-destructive text-sm">The route table could not be loaded.</p>
      ) : rows.length === 0 ? (
        <p role="status" className="text-muted-foreground text-sm">No routes in this range yet.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead>
              <tr className="text-muted-foreground text-left">
                <th scope="col" className="py-2 font-medium">Route</th>
                <th scope="col" className="py-2 text-right font-medium">Requests</th>
                <th scope="col" className="py-2 text-right font-medium">p50</th>
                <th scope="col" className="py-2 text-right font-medium">p95</th>
                <th scope="col" className="py-2 text-right font-medium">Max</th>
                <th scope="col" className="py-2 text-right font-medium">Slow</th>
                <th scope="col" className="py-2 text-right font-medium" title="Share of request time spent waiting on the application">Upstream</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr
                  key={r.route}
                  className={"cursor-pointer border-t border-border hover:bg-muted " + (selected === r.route ? "bg-muted" : "")}
                  onClick={() => setSelected(r.route)}
                  aria-selected={selected === r.route}
                >
                  <td className="py-2 font-mono text-xs break-all">{r.route}</td>
                  <td className="py-2 text-right tabular-nums">{r.count}</td>
                  <td className="py-2 text-right tabular-nums">{formatMs(r.p50_ms)}</td>
                  <td className="py-2 text-right tabular-nums">{formatMs(r.p95_ms)}</td>
                  <td className="py-2 text-right tabular-nums">{formatMs(r.max_ms)}</td>
                  <td className="py-2 text-right tabular-nums">{slowShare(r)}</td>
                  <td className="py-2 text-right tabular-nums">{formatShare(r.upstream_share)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {selected !== null && (
        <div className="flex flex-col gap-2">
          <h3 className="font-mono text-sm break-all">{selected}</h3>
          {series.isPending ? (
            <SkeletonRows label="Loading route history…" />
          ) : series.data && series.data.points.length > 0 && accent.startsWith("#") ? (
            <RouteBars
              ariaLabel={`Requests per hour for ${selected}`}
              color={accent}
              values={series.data.points.map((p) => p.count)}
              labels={series.data.points.map((p) => clock(p.ts))}
            />
          ) : (
            <p className="text-muted-foreground text-sm">No hourly history for this route in this range.</p>
          )}
        </div>
      )}

      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">Slowest requests today</h3>
        {slow.isPending ? (
          <SkeletonRows label="Loading slow requests…" />
        ) : (slow.data?.requests ?? []).length === 0 ? (
          <p className="text-muted-foreground text-sm">No requests recorded today.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead>
                <tr className="text-muted-foreground text-left">
                  <th scope="col" className="py-2 font-medium">Time</th>
                  <th scope="col" className="py-2 font-medium">Request</th>
                  <th scope="col" className="py-2 text-right font-medium">Status</th>
                  <th scope="col" className="py-2 text-right font-medium">Time</th>
                  <th scope="col" className="py-2 text-right font-medium">Upstream</th>
                  <th scope="col" className="py-2 text-right font-medium">Size</th>
                  <th scope="col" className="py-2 font-medium">Request id</th>
                </tr>
              </thead>
              <tbody>
                {slow.data?.requests.map((q) => (
                  <tr key={`${q.time}-${q.request_id}-${q.path}`} className="border-t border-border">
                    <td className="py-2 tabular-nums">{clock(q.time)}</td>
                    <td className="py-2 font-mono text-xs break-all">
                      {q.method} {q.path}
                    </td>
                    <td className="py-2 text-right tabular-nums">{q.status}</td>
                    <td className="py-2 text-right tabular-nums">{formatMs(q.rt_ms)}</td>
                    <td className="py-2 text-right tabular-nums">{q.urt_ms === null ? "—" : formatMs(q.urt_ms)}</td>
                    <td className="py-2 text-right tabular-nums">{formatBytes(q.bytes)}</td>
                    <td className="py-2 font-mono text-xs">{q.request_id || "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">PHP slow log</h3>
        <p className="text-muted-foreground text-sm">
          Requests that ran past the pool&apos;s slow-log timeout, with the PHP stack at the moment they were caught.
        </p>
        {slowlog.isPending ? (
          <SkeletonRows label="Loading the slow log…" />
        ) : (slowlog.data?.entries ?? []).length === 0 ? (
          <p className="text-muted-foreground text-sm">No slow PHP requests recorded.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {slowlog.data?.entries.map((e) => (
              <li key={`${e.at}-${e.pid}`}>
                <details className="rounded-fu-sm border border-border p-3">
                  <summary className="flex cursor-pointer flex-wrap items-baseline gap-x-3 text-sm">
                    <span className="text-muted-foreground">{e.at}</span>
                    <span className="font-mono text-xs break-all">{e.script}</span>
                  </summary>
                  <pre className="mt-2 overflow-x-auto font-mono text-xs whitespace-pre-wrap">{e.frames.join("\n") || "No stack captured."}</pre>
                </details>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}
