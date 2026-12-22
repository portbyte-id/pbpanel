/**
 * Types, calls and query hooks for the security checks. The shapes mirror
 * internal/security and internal/httpapi/handlers_security.go.
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api, ApiError } from "@/lib/api"

export type Severity = "critical" | "high" | "medium" | "low" | "info"
export type Family = "updates" | "ssh" | "exposure" | "integrity" | "panel"
export type Fix =
  | "updates.all"
  | "updates.security"
  | "unattended"
  | "ssh"
  | "chmod"
  | "chown"
  | "baseline"
  | "accept_file"

export const SEVERITIES: Severity[] = ["critical", "high", "medium", "low", "info"]

export const FAMILY_LABELS: Record<Family, string> = {
  updates: "Updates",
  ssh: "SSH",
  exposure: "Exposure",
  integrity: "File integrity",
  panel: "Panel",
}

export interface Acceptance {
  reason: string
  accepted_at: string
  expires_at?: string
  whole: boolean
}

export interface Finding {
  id: number
  check: string
  target: string
  family: Family
  severity: Severity
  status: "open" | "resolved"
  title: string
  evidence: string[] | null
  first_seen: string
  last_seen: string
  resolved_at?: string
  fix?: Fix
  link?: string
  accepted?: Acceptance
}

export interface FindingEvent {
  at: string
  kind: string
  detail?: string
}

export interface FamilySummary {
  family: Family
  counts: Partial<Record<Severity, number>> | null
  scanned_at?: string
  error?: string
}

export interface SSHPending {
  token: string
  started_at: string
  deadline: string
}

export interface SecurityOverview {
  score: number | null
  families: FamilySummary[]
  findings: Finding[]
  scanning: boolean
  ssh_pending: SSHPending | null
}

export interface SecurityPackage {
  name: string
  from: string
  to: string
  security: boolean
}

export interface SecurityPackages {
  scanned_at?: string
  packages: SecurityPackage[] | null
  phased: number
  auto: { installed: boolean; enabled: boolean }
  reboot_required: boolean
}

export interface SiteBaseline {
  site: string
  root: string
  baselined_at?: string
  files: number
  truncated: boolean
}

/** What a fix started: a job to follow, or an SSH change waiting to be confirmed. */
export interface FixResult {
  job?: { id: string }
  pending?: SSHPending
  warnings?: string[]
}

export interface AcceptInput {
  id: number
  reason: string
  expires_at?: string
  whole: boolean
}

const root = ["security"] as const

/** The server's sentence for a failed call, or the fallback. */
export function messageOf(error: unknown, fallback: string): string | null {
  if (!error) return null
  return error instanceof ApiError ? error.detail || fallback : fallback
}

export function formatTime(at: string | undefined): string {
  if (!at) return "never"
  const date = new Date(at)
  return Number.isNaN(date.getTime()) ? at : date.toLocaleString()
}

/** `watching` polls while a job is open, so its result appears without a reload. */
export function useSecurity(watching: boolean) {
  return useQuery({
    queryKey: [...root, "overview"],
    queryFn: () => api.request<SecurityOverview>("/api/security"),
    refetchInterval: (query) =>
      watching || query.state.data?.scanning || query.state.data?.ssh_pending ? 3000 : false,
  })
}

export function useResolvedFindings(enabled: boolean) {
  return useQuery({
    queryKey: [...root, "resolved"],
    queryFn: async () =>
      (await api.request<{ findings: Finding[] | null }>("/api/security/findings?status=resolved")).findings ?? [],
    enabled,
  })
}

export function useFindingHistory(id: number) {
  return useQuery({
    queryKey: [...root, "history", id],
    queryFn: async () =>
      (await api.request<{ events: FindingEvent[] | null }>(`/api/security/findings/${id}/history`)).events ?? [],
  })
}

export function useSecurityPackages(watching: boolean) {
  return useQuery({
    queryKey: [...root, "updates"],
    queryFn: () => api.request<SecurityPackages>("/api/security/updates"),
    refetchInterval: watching ? 3000 : false,
  })
}

export function useSiteBaselines(watching: boolean) {
  return useQuery({
    queryKey: [...root, "integrity"],
    queryFn: async () =>
      (await api.request<{ sites: SiteBaseline[] | null }>("/api/security/integrity")).sites ?? [],
    refetchInterval: watching ? 3000 : false,
  })
}

/** Refetches everything on the page. */
export function useRefreshSecurity() {
  const client = useQueryClient()
  return () => client.invalidateQueries({ queryKey: root })
}

function useSecurityMutation<V, R>(fn: (v: V) => Promise<R>) {
  const refresh = useRefreshSecurity()
  return useMutation({ mutationFn: fn, onSettled: refresh })
}

const send = <R>(path: string, method: string, body: unknown = {}) =>
  api.request<R>(path, { method, body: JSON.stringify(body) })

/** An empty list scans every family. */
export function useScan() {
  return useSecurityMutation((families: Family[]) => send<FixResult>("/api/security/scan", "POST", { families }))
}

export function useFixFinding() {
  return useSecurityMutation(({ id, value }: { id: number; value?: string }) =>
    send<FixResult>(`/api/security/findings/${id}/fix`, "POST", { value }),
  )
}

export function useAcceptFinding() {
  return useSecurityMutation(({ id, ...body }: AcceptInput) =>
    send<Finding>(`/api/security/findings/${id}/accept`, "POST", body),
  )
}

export function useUnacceptFinding() {
  return useSecurityMutation((id: number) =>
    api.request<Finding>(`/api/security/findings/${id}/accept`, { method: "DELETE" }),
  )
}

export function useApplyUpdates() {
  return useSecurityMutation((securityOnly: boolean) =>
    send<FixResult>("/api/security/updates/apply", "POST", { security_only: securityOnly }),
  )
}

export function useSetUnattended() {
  return useSecurityMutation((enabled: boolean) => send<FixResult>("/api/security/unattended", "PUT", { enabled }))
}

export function useConfirmSSH() {
  return useSecurityMutation((token: string) => send<FixResult>("/api/security/ssh/confirm", "POST", { token }))
}

export function useRevertSSH() {
  return useSecurityMutation(() => send<FixResult>("/api/security/ssh/revert", "POST"))
}

export function useBaselineSite() {
  return useSecurityMutation((site: string) =>
    send<FixResult>(`/api/security/integrity/${encodeURIComponent(site)}/baseline`, "POST"),
  )
}
