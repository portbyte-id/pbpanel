import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { api } from "@/lib/api"

/**
 * Per-site isolation (docs/design/site-isolation-plan.md): a PHP site runs as its
 * own system user, so another site's PHP cannot read or change its files. The
 * routes are /api/sites/{domain}/isolation; isolating and removing move files, so
 * they run as jobs and the page follows the job's output.
 */

export interface IsolationCheck {
  name: string
  ok: boolean
  detail: string
}

export interface SiteIsolation {
  domain: string
  isolated: boolean
  /** "" when the site has no isolation; "isolating", "isolated" or "reverting" otherwise. */
  state: string
  user?: string
  uid?: number
  hardened: boolean
  checks: IsolationCheck[]
}

/** The state view. `available` is false on a host where isolation is not configured. */
export interface SiteIsolationView extends SiteIsolation {
  available: boolean
}

/** One PHP site's isolation, for the list chip and the banner. */
export interface IsolationSummary {
  domain: string
  isolated: boolean
  state: string
}

export type IsolationAction = "isolate" | "remove"

export const isolationKeys = {
  summary: ["isolation", "summary"] as const,
  site: (domain: string) => ["isolation", "site", domain] as const,
}

function isolationPath(domain: string): string {
  return `/api/sites/${encodeURIComponent(domain)}/isolation`
}

export const isolationApi = {
  summary: () => api.request<IsolationSummary[]>("/api/sites/isolation"),
  site: (domain: string) => api.request<SiteIsolationView>(isolationPath(domain)),
  /** Starts the isolate or remove job and returns its id. */
  start: async (domain: string, action: IsolationAction): Promise<string> => {
    const res = await api.request<{ job_id: string }>(isolationPath(domain), {
      method: "POST",
      body: JSON.stringify({ action }),
    })
    return res.job_id
  },
  setHardened: (domain: string, hardened: boolean) =>
    api.request<SiteIsolationView>(isolationPath(domain), {
      method: "PUT",
      body: JSON.stringify({ hardened }),
    }),
  /** Starts the job that gives the site's tree back to its user, and returns its id. */
  fixOwnership: async (domain: string): Promise<string> => {
    const res = await api.request<{ job_id: string }>(`${isolationPath(domain)}/fix-ownership`, {
      method: "POST",
    })
    return res.job_id
  },
}

export function useIsolationSummary() {
  return useQuery({ queryKey: isolationKeys.summary, queryFn: () => isolationApi.summary() })
}

export function useSiteIsolation(domain: string) {
  return useQuery({ queryKey: isolationKeys.site(domain), queryFn: () => isolationApi.site(domain) })
}

/** Called when an isolation job's output closes, whatever its outcome. */
export function useRefreshIsolation(domain: string) {
  const client = useQueryClient()
  return () => {
    void client.invalidateQueries({ queryKey: isolationKeys.site(domain) })
    void client.invalidateQueries({ queryKey: isolationKeys.summary })
    void client.invalidateQueries({ queryKey: ["sites"] })
  }
}

export function useStartIsolation(domain: string) {
  return useMutation({ mutationFn: (action: IsolationAction) => isolationApi.start(domain, action) })
}

export function useSetHardened(domain: string) {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Hardened preset updated" },
    mutationFn: (hardened: boolean) => isolationApi.setHardened(domain, hardened),
    onSuccess: (view) => {
      client.setQueryData(isolationKeys.site(domain), view)
    },
  })
}

export function useFixOwnership(domain: string) {
  return useMutation({ mutationFn: () => isolationApi.fixOwnership(domain) })
}
