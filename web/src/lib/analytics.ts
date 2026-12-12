/**
 * The traffic analytics client (docs/design/traffic-analytics-plan.md §4.3): the
 * typed calls, the react-query hooks the site's Analytics section uses, and the
 * pure helpers the page needs. Counts are estimates where the response says so;
 * visitors over several days are the sum of each day's estimate.
 */

import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api } from "@/lib/api"

export const ANALYTICS_RANGES = [
  { id: "7d", label: "7 days", days: 7 },
  { id: "30d", label: "30 days", days: 30 },
  { id: "90d", label: "90 days", days: 90 },
] as const

export type AnalyticsRange = (typeof ANALYTICS_RANGES)[number]["id"]

export const TOP_DIMENSIONS = [
  { id: "page", label: "Top pages" },
  { id: "referrer", label: "Entry referrers" },
  { id: "country", label: "Countries" },
  { id: "browser", label: "Browsers" },
  { id: "os", label: "Operating systems" },
  { id: "device", label: "Devices" },
  { id: "status", label: "Status codes" },
  { id: "bot", label: "Bots" },
] as const

export type TopDimension = (typeof TOP_DIMENSIONS)[number]["id"]

export interface AnalyticsTotals {
  visitors: number
  views: number
  requests: number
  bytes: number
  bot_requests: number
}

export interface AnalyticsSummary {
  from: string
  to: string
  current: AnalyticsTotals
  previous: AnalyticsTotals
  bot_share: number
  bots: boolean
  oldest: string
}

export interface AnalyticsPoint {
  time: string
  views: number
  visitors: number
  requests: number
  bytes: number
}

export interface AnalyticsTopRow {
  value: string
  views: number
  requests: number
  bytes: number
  visitors: number
  has_visitors: boolean
  views_share: number
}

export interface AnalyticsConfig {
  /** "pages" counts GET page views only; "all" counts every request (API-only sites). */
  rule: "pages" | "all"
  bots: boolean
}

export interface AnalyticsBackfillJob {
  job: { id: string; kind: string; state: string }
}

/** The inclusive day range of the last `days` days, in the panel's zone. */
export function rangeDays(days: number, now: Date = new Date()): { from: string; to: string } {
  const to = dayString(now)
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1))
  return { from: dayString(start), to }
}

function dayString(d: Date): string {
  const m = String(d.getMonth() + 1).padStart(2, "0")
  const day = String(d.getDate()).padStart(2, "0")
  return `${d.getFullYear()}-${m}-${day}`
}

/** The query string of an analytics request. */
export function analyticsQuery(params: Record<string, string | number | boolean | undefined>): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === "" || v === false) continue
    sp.set(k, v === true ? "1" : String(v))
  }
  const s = sp.toString()
  return s ? `?${s}` : ""
}

function base(domain: string): string {
  return `/api/analytics/sites/${encodeURIComponent(domain)}`
}

export function analyticsSummary(domain: string, from: string, to: string, bots: boolean) {
  return api.request<AnalyticsSummary>(`${base(domain)}/summary${analyticsQuery({ from, to, bots })}`)
}

export function analyticsSeries(domain: string, from: string, to: string, bots: boolean) {
  return api.request<{ step: string; points: AnalyticsPoint[] }>(
    `${base(domain)}/series${analyticsQuery({ from, to, bots, step: "day" })}`,
  )
}

export function analyticsTop(domain: string, dim: TopDimension, from: string, to: string) {
  return api.request<{ dim: string; rows: AnalyticsTopRow[] }>(
    `${base(domain)}/top${analyticsQuery({ dim, from, to, limit: 20 })}`,
  )
}

export function analyticsExportPath(domain: string, from: string, to: string): string {
  return `${base(domain)}/export.csv${analyticsQuery({ from, to })}`
}

export function analyticsConfig(domain: string) {
  return api.request<AnalyticsConfig>(`${base(domain)}/settings`)
}

export function saveAnalyticsConfig(domain: string, c: AnalyticsConfig) {
  return api.request<AnalyticsConfig>(`${base(domain)}/settings`, { method: "PUT", body: JSON.stringify(c) })
}

export function startAnalyticsBackfill(domain: string) {
  return api.request<AnalyticsBackfillJob>(`${base(domain)}/backfill`, { method: "POST" })
}

export const analyticsKeys = {
  all: ["analytics"] as const,
  summary: (d: string, from: string, to: string, bots: boolean) => ["analytics", "summary", d, from, to, bots] as const,
  series: (d: string, from: string, to: string, bots: boolean) => ["analytics", "series", d, from, to, bots] as const,
  top: (d: string, dim: string, from: string, to: string) => ["analytics", "top", d, dim, from, to] as const,
  config: (d: string) => ["analytics", "config", d] as const,
}

export function useAnalyticsSummary(domain: string, from: string, to: string, bots: boolean) {
  return useQuery({
    queryKey: analyticsKeys.summary(domain, from, to, bots),
    queryFn: () => analyticsSummary(domain, from, to, bots),
    placeholderData: keepPreviousData,
  })
}

export function useAnalyticsSeries(domain: string, from: string, to: string, bots: boolean) {
  return useQuery({
    queryKey: analyticsKeys.series(domain, from, to, bots),
    queryFn: () => analyticsSeries(domain, from, to, bots),
    placeholderData: keepPreviousData,
  })
}

export function useAnalyticsTop(domain: string, dim: TopDimension, from: string, to: string) {
  return useQuery({
    queryKey: analyticsKeys.top(domain, dim, from, to),
    queryFn: () => analyticsTop(domain, dim, from, to),
    placeholderData: keepPreviousData,
  })
}

export function useAnalyticsConfig(domain: string) {
  return useQuery({ queryKey: analyticsKeys.config(domain), queryFn: () => analyticsConfig(domain) })
}

export function useSaveAnalyticsConfig(domain: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (c: AnalyticsConfig) => saveAnalyticsConfig(domain, c),
    onSuccess: () => qc.invalidateQueries({ queryKey: analyticsKeys.all }),
  })
}

/** Share of the period's requests that came from bots, as a percentage string. */
export function botSharePercent(share: number): string {
  if (!Number.isFinite(share) || share <= 0) return "0%"
  return `${Math.round(share * 1000) / 10}%`
}

/** A visitor estimate as text: "about 1 240", or "—" when the row has no estimate. */
export function visitorsText(n: number, has: boolean): string {
  if (!has) return "—"
  return `about ${Math.round(n).toLocaleString()}`
}

/** Change of a count against the previous period, as a fraction (undefined when there is nothing to compare). */
export function changeFraction(current: number, previous: number): number | undefined {
  if (previous <= 0) return undefined
  return (current - previous) / previous
}
