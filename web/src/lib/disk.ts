/**
 * Types, formatting and query hooks for the disk explorer. The shapes mirror
 * internal/du (tree.go, store.go, cleanup.go) and internal/httpapi/handlers_disk.go.
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api } from "@/lib/api"

export interface DiskMount {
  path: string
  device: string
  type: string
  /** Bytes, from statfs. */
  total: number
  used: number
  free: number
}

export interface DiskScan {
  id: number
  mount: string
  root: string
  /** running | done | failed | canceled */
  status: string
  started_at: string
  finished_at?: string
  bytes: number
  files: number
  error?: string
}

export interface DiskMountRow extends DiskMount {
  last_scan?: DiskScan
}

/** One folder of a scan. `bytes` covers the whole subtree; `children` are the kept folders. */
export interface DiskNode {
  name: string
  path: string
  bytes: number
  apparent: number
  files: number
  dirs: number
  /** Unix seconds of the newest change in the subtree. */
  newest: number
  owner: string
  children?: DiskNode[]
}

export interface DiskTreeResponse {
  scan: DiskScan
  node: DiskNode
}

export interface DiskOwnerRow {
  owner: string
  kind: string
  bytes: number
  apparent: number
  files: number
}

export interface DiskOwnersResponse {
  scan: DiskScan
  owners: DiskOwnerRow[]
}

export interface DiskGrowthRow {
  path: string
  before: number
  after: number
  delta: number
}

export interface DiskGrowthResponse {
  scan: DiskScan
  growth: DiskGrowthRow[]
}

export interface DiskPreview {
  id: string
  title: string
  description: string
  available: boolean
  reason?: string
  count: number
  bytes: number
  /** When true, the count and bytes are exact and the run is refused if they changed. */
  exact: boolean
  /** Set for a large cleanup: the operator types this id to confirm. */
  confirm?: string
  items: string[]
  more_items: number
}

export interface DiskCleanupBody {
  expect_count: number
  expect_bytes: number
  confirm?: string
}

export interface JobStart {
  id: string
  kind: string
  state: string
}

const TB = 1024 ** 4
const GB = 1024 ** 3
const MB = 1024 ** 2
const KB = 1024

/** A byte count in the nearest unit. */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B"
  if (n >= TB) return `${(n / TB).toFixed(2)} TB`
  if (n >= GB) return `${(n / GB).toFixed(1)} GB`
  if (n >= MB) return `${(n / MB).toFixed(1)} MB`
  if (n >= KB) return `${(n / KB).toFixed(0)} KB`
  return `${Math.round(n)} B`
}

/** `part` as a percentage of `whole`, rounded; zero when there is no whole. */
export function percentOf(part: number, whole: number): number {
  if (whole <= 0) return 0
  return Math.round((part / whole) * 100)
}

/** The used share of a mount, 0 to 100. */
export function mountUsePct(m: DiskMount): number {
  return percentOf(m.used, m.total)
}

/** A unix-seconds time as a local date and time; empty for zero. */
export function formatUnix(sec: number): string {
  if (!sec) return ""
  return new Date(sec * 1000).toLocaleString()
}

/** The leaf name of a path for a breadcrumb or table row. */
export function baseName(p: string): string {
  if (p === "/") return "/"
  const i = p.lastIndexOf("/")
  return i < 0 ? p : p.slice(i + 1)
}

export const diskKeys = {
  mounts: ["disk", "mounts"] as const,
  scans: (root: string) => ["disk", "scans", root] as const,
  tree: (id: number, path: string) => ["disk", "tree", id, path] as const,
  owners: (id: number) => ["disk", "owners", id] as const,
  growth: (root: string) => ["disk", "growth", root] as const,
  cleanups: ["disk", "cleanups"] as const,
}

export function useDiskMounts() {
  return useQuery({
    queryKey: diskKeys.mounts,
    queryFn: () => api.diskMounts(),
    refetchInterval: 15_000,
  })
}

export function useDiskScans(root = "") {
  return useQuery({
    queryKey: diskKeys.scans(root),
    queryFn: () => api.diskScans(root),
  })
}

export function useDiskTree(id: number | null, path: string) {
  return useQuery({
    queryKey: diskKeys.tree(id ?? 0, path),
    queryFn: () => api.diskTree(id ?? 0, path, 1),
    enabled: id !== null,
  })
}

export function useDiskOwners(id: number | null) {
  return useQuery({
    queryKey: diskKeys.owners(id ?? 0),
    queryFn: () => api.diskOwners(id ?? 0),
    enabled: id !== null,
  })
}

export function useDiskGrowth(root: string | null) {
  return useQuery({
    queryKey: diskKeys.growth(root ?? ""),
    queryFn: () => api.diskGrowth(root ?? ""),
    enabled: root !== null,
    // Growth needs two finished scans; a 409 is an answer, not a failure to retry.
    retry: false,
  })
}

export function useDiskCleanups() {
  return useQuery({
    queryKey: diskKeys.cleanups,
    queryFn: () => api.diskCleanups(),
    refetchInterval: 60_000,
  })
}

export function useStartDiskScan() {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Disk scan started" },
    mutationFn: (root: string) => api.startDiskScan(root),
    onSettled: () => client.invalidateQueries({ queryKey: ["disk"] }),
  })
}

export function useRunDiskCleanup() {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Cleanup started" },
    mutationFn: ({ action, body }: { action: string; body: DiskCleanupBody }) => api.runDiskCleanup(action, body),
    onSettled: () => client.invalidateQueries({ queryKey: ["disk"] }),
  })
}
