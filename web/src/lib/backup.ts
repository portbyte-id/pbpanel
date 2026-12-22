/**
 * Types, calls and query hooks for panel configuration backups. The shapes
 * mirror internal/backup and internal/httpapi/handlers_backup.go.
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api } from "@/lib/api"

export interface BackupKey {
  id: string
  recipient: string
  created_at: string
}

export interface BackupKeyStatus {
  set: boolean
  key?: BackupKey
}

export interface BackupPlan {
  schedule: string
  keep_daily: number
  keep_weekly: number
  keep_monthly: number
  enabled: boolean
  last_run_at: string | null
  next_run_at: string | null
}

export type BackupPlanInput = Omit<BackupPlan, "last_run_at" | "next_run_at">

export interface BackupPlanResponse {
  plan: BackupPlan
  directory: string
}

export interface BackupArchive {
  id: number
  name: string
  key_id: string
  size: number
  entries: number
  /** running | ok | warnings | failed | missing */
  status: string
  error: string
  verified_at: string | null
  /** "" | ok | failed */
  verify_result: string
  verify_error: string
  created_at: string
}

interface JobStart {
  id: string
}

const root = ["backups"] as const

export function backupDownloadUrl(id: number): string {
  return `/api/backups/archives/${id}/download`
}

export function useBackupKey() {
  return useQuery({ queryKey: [...root, "key"], queryFn: () => api.request<BackupKeyStatus>("/api/backups/key") })
}

export function useBackupPlan() {
  return useQuery({ queryKey: [...root, "plan"], queryFn: () => api.request<BackupPlanResponse>("/api/backups/plan") })
}

/** `watching` polls while a job is open, so its result appears without a reload. */
export function useBackupArchives(watching: boolean) {
  return useQuery({
    queryKey: [...root, "archives"],
    queryFn: async () => (await api.request<{ archives: BackupArchive[] }>("/api/backups/archives")).archives,
    refetchInterval: (query) => (watching || query.state.data?.some((a) => a.status === "running") ? 3000 : false),
  })
}

function useBackupMutation<V, R>(fn: (v: V) => Promise<R>) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSettled: () => client.invalidateQueries({ queryKey: root }),
  })
}

export function useSetBackupPassphrase() {
  return useBackupMutation((body: { passphrase: string; confirm: string }) =>
    api.request<BackupKeyStatus>("/api/backups/key", { method: "PUT", body: JSON.stringify(body) }),
  )
}

export function useCheckBackupPassphrase() {
  return useBackupMutation((passphrase: string) =>
    api.request<{ ok: boolean }>("/api/backups/key/check", { method: "POST", body: JSON.stringify({ passphrase }) }),
  )
}

export function useSaveBackupPlan() {
  return useBackupMutation((plan: BackupPlanInput) =>
    api.request<BackupPlanResponse>("/api/backups/plan", { method: "PUT", body: JSON.stringify(plan) }),
  )
}

export function useRunBackup() {
  return useBackupMutation(async () => (await api.request<{ job: JobStart }>("/api/backups/run", { method: "POST" })).job)
}

export function useVerifyBackup() {
  return useBackupMutation(
    async (id: number) =>
      (await api.request<{ job: JobStart }>(`/api/backups/archives/${id}/verify`, { method: "POST" })).job,
  )
}

export function useDeleteBackup() {
  return useBackupMutation((id: number) =>
    api.request<{ ok: boolean }>(`/api/backups/archives/${id}`, { method: "DELETE" }),
  )
}
