import { api } from "@/lib/api"

/** How a redirect rule matches the request path. */
export type RedirectKind = "exact" | "prefix" | "regex"

/** One redirect rule of a site, as the API sends and takes it. */
export interface Redirect {
  kind: RedirectKind
  source: string
  target: string
  code: number
  keep_query: boolean
  note: string
}

export const REDIRECT_KINDS: { value: RedirectKind; label: string }[] = [
  { value: "exact", label: "Exact path" },
  { value: "prefix", label: "Path and everything under it" },
  { value: "regex", label: "Regex with $1 captures" },
]

export const REDIRECT_CODES = [301, 302, 307, 308] as const

export type AliasRedirect = "off" | "to_primary" | "www_to_apex" | "apex_to_www"

export const ALIAS_LABEL: Record<AliasRedirect, string> = {
  off: "Serve every name as it is",
  to_primary: "Send every other name to the primary name",
  www_to_apex: "Send www to the bare name",
  apex_to_www: "Send the bare name to www",
}

export type FrameOption = "" | "DENY" | "SAMEORIGIN"

/** The response headers a site sends, as the API sends and takes them. */
export interface HeaderConfig {
  alias_redirect: AliasRedirect
  security: { enabled: boolean; hsts: boolean; frame: FrameOption }
  csp: { policy: string; report_only: boolean }
  cors: { origins: string[]; credentials: boolean }
  custom: { name: string; value: string; path: string }[]
}

/**
 * The header set with its lists always present. The API sends an empty list as an
 * array, but a site with no saved headers has none to send, so guard the reads.
 */
export function normalizeHeaders(h: HeaderConfig): HeaderConfig {
  return { ...h, custom: h.custom ?? [], cors: { ...h.cors, origins: h.cors?.origins ?? [] } }
}

export interface CheckHop {
  url: string
  status: number
  location?: string
  not_followed?: boolean
}

export interface CheckResult {
  chain: CheckHop[]
  headers: { name: string; value: string }[]
  stopped: "" | "loop" | "limit" | "other_host" | "unreachable"
  detail?: string
}

export interface RedirectsResponse {
  redirects: Redirect[]
}

export interface RedirectsSaved extends RedirectsResponse {
  warnings: string[]
}

export interface RedirectsImported extends RedirectsSaved {
  imported: number
  total: number
}

export interface HeadersResponse {
  headers: HeaderConfig
  inheritance: string[]
}

export interface HeadersSaved extends HeadersResponse {
  warnings: string[]
}

const base = (domain: string) => `/api/sites/${encodeURIComponent(domain)}`

/** The redirect, header and check endpoints of one site. */
export const siteHTTP = {
  redirects: (domain: string) => api.request<RedirectsResponse>(`${base(domain)}/redirects`),
  saveRedirects: (domain: string, redirects: Redirect[]) =>
    api.request<RedirectsSaved>(`${base(domain)}/redirects`, {
      method: "PUT",
      body: JSON.stringify({ redirects }),
    }),
  importRedirects: (domain: string, csv: string, mode: "replace" | "append") =>
    api.request<RedirectsImported>(`${base(domain)}/redirects/import?mode=${mode}`, {
      method: "POST",
      body: csv,
      headers: { "Content-Type": "text/csv" },
    }),
  headers: (domain: string) => api.request<HeadersResponse>(`${base(domain)}/headers`),
  saveHeaders: (domain: string, cfg: HeaderConfig) =>
    api.request<HeadersSaved>(`${base(domain)}/headers`, { method: "PUT", body: JSON.stringify(cfg) }),
  check: (domain: string, path: string, viaHTTPS: boolean) =>
    api.request<CheckResult>(`${base(domain)}/http-check`, {
      method: "POST",
      body: JSON.stringify({ path, via_https: viaHTTPS }),
    }),
}

/** Fetches the CSV export as text. The caller saves it as a file. */
export async function fetchRedirectsCSV(domain: string): Promise<string> {
  const res = await fetch(`${base(domain)}/redirects/export`, { credentials: "same-origin" })
  if (!res.ok) throw new Error(`the export failed with HTTP ${res.status}`)
  return res.text()
}

/** A new, empty rule row, the way the editor starts one. */
export function newRedirect(): Redirect {
  return { kind: "exact", source: "", target: "", code: 301, keep_query: true, note: "" }
}

/** A new custom header row. */
export function newCustomHeader(): HeaderConfig["custom"][number] {
  return { name: "", value: "", path: "" }
}

/** Origins from the textarea: one per line, blanks dropped. */
export function splitOrigins(text: string): string[] {
  return text
    .split("\n")
    .map((o) => o.trim())
    .filter((o) => o !== "")
}

/** The textarea text for a list of origins. */
export function joinOrigins(origins: string[]): string {
  return origins.join("\n")
}
