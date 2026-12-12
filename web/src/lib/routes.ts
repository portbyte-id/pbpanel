// Slow-request view: per-route totals, the slowest requests, pool saturation
// warnings and the PHP-FPM slow log. Endpoints are documented in
// docs/design/slow-requests-plan.md §4.3.

import { keepPreviousData, useQuery } from "@tanstack/react-query"

import { api, type ApiClient } from "@/lib/api"
import type { MetricsRange } from "@/lib/metrics"

export const ROUTE_SORTS = ["total", "p95", "slow", "count"] as const
export type RouteSort = (typeof ROUTE_SORTS)[number]

export interface RouteRow {
  route: string
  count: number
  slow: number
  s5xx: number
  p50_ms: number
  p95_ms: number
  p99_ms: number
  max_ms: number
  avg_ms: number
  total_ms: number
  avg_urt_ms: number
  upstream_share: number
}

export interface RoutePoint {
  ts: number
  count: number
  p95_ms: number
}

export interface SlowRequest {
  time: number
  method: string
  route: string
  path: string
  status: number
  bytes: number
  request_id: string
  ip: string
  rt_ms: number
  urt_ms: number | null
}

export interface PoolHour {
  ts: number
  pool: string
  max_children_hits: number
  busy_warnings: number
}

export interface SlowlogEntry {
  at: string
  pool: string
  pid: number
  script: string
  frames: string[]
}

const base = (domain: string) => `/api/metrics/sites/${encodeURIComponent(domain)}`

export function listRoutes(domain: string, range: MetricsRange, sort: RouteSort, client: ApiClient = api) {
  return client.request<{ routes: RouteRow[]; sort: RouteSort }>(`${base(domain)}/routes?range=${range}&sort=${sort}`)
}

export function routeSeries(domain: string, route: string, range: MetricsRange, client: ApiClient = api) {
  return client.request<{ route: string; points: RoutePoint[] }>(
    `${base(domain)}/routes/series?range=${range}&route=${encodeURIComponent(route)}`,
  )
}

export function slowRequests(domain: string, client: ApiClient = api) {
  return client.request<{ day: string; requests: SlowRequest[] }>(`${base(domain)}/slow-requests`)
}

export function poolWarnings(domain: string, range: MetricsRange, client: ApiClient = api) {
  return client.request<{ pool: string; hours: PoolHour[] }>(`${base(domain)}/pool-warnings?range=${range}`)
}

export function phpSlowlog(domain: string, client: ApiClient = api) {
  return client.request<{ entries: SlowlogEntry[] }>(`/api/sites/${encodeURIComponent(domain)}/php/slowlog?limit=20`)
}

export const routeKeys = {
  all: ["routes"] as const,
  list: (domain: string, range: MetricsRange, sort: RouteSort) => ["routes", "list", domain, range, sort] as const,
  series: (domain: string, route: string, range: MetricsRange) => ["routes", "series", domain, route, range] as const,
  slow: (domain: string) => ["routes", "slow", domain] as const,
  pool: (domain: string, range: MetricsRange) => ["routes", "pool", domain, range] as const,
  slowlog: (domain: string) => ["routes", "slowlog", domain] as const,
}

const options = { retry: false, placeholderData: keepPreviousData } as const

export function useRoutes(domain: string, range: MetricsRange, sort: RouteSort) {
  return useQuery({ queryKey: routeKeys.list(domain, range, sort), queryFn: () => listRoutes(domain, range, sort), ...options })
}

export function useRouteSeries(domain: string, route: string | null, range: MetricsRange) {
  return useQuery({
    queryKey: routeKeys.series(domain, route ?? "", range),
    queryFn: () => routeSeries(domain, route ?? "", range),
    enabled: route !== null,
    ...options,
  })
}

export function useSlowRequests(domain: string) {
  return useQuery({ queryKey: routeKeys.slow(domain), queryFn: () => slowRequests(domain), ...options })
}

export function usePoolWarnings(domain: string, range: MetricsRange) {
  return useQuery({ queryKey: routeKeys.pool(domain, range), queryFn: () => poolWarnings(domain, range), ...options })
}

export function useSlowlog(domain: string) {
  return useQuery({ queryKey: routeKeys.slowlog(domain), queryFn: () => phpSlowlog(domain), ...options })
}

/** Milliseconds as a short label: 850 ms, 1.20 s. */
export function formatMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "0 ms"
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)} s`
}

/** The share of request time spent upstream, as a percentage label. */
export function formatShare(share: number): string {
  return `${Math.round(Math.min(Math.max(share, 0), 1) * 100)}%`
}

/** The share of requests over the slow threshold, as a percentage label. */
export function slowShare(row: Pick<RouteRow, "slow" | "count">): string {
  if (row.count === 0) return "0%"
  return `${Math.round((row.slow / row.count) * 100)}%`
}
