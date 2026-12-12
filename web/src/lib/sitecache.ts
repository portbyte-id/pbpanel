import { api } from "@/lib/api"

/** The cache policies an operator picks, as the API names them. */
export type CachePreset = "off" | "microcache" | "standard" | "wordpress"

export const CACHE_PRESETS: { value: CachePreset; label: string; hint: string }[] = [
  { value: "off", label: "Off", hint: "Every request reaches the application." },
  {
    value: "microcache",
    label: "Microcache",
    hint: "Keeps a page for a few seconds, whatever the application says. For busy pages that look the same to everyone.",
  },
  {
    value: "standard",
    label: "Standard",
    hint: "Honours the application's Cache-Control and Expires, with a fallback lifetime.",
  },
  {
    value: "wordpress",
    label: "WordPress",
    hint: "Standard, plus logged-in users, carts, checkout and the admin are never cached.",
  },
]

/** A site's page-cache settings, as the API sends and takes them. */
export interface CacheConfig {
  preset: CachePreset
  ttl_seconds: number
  max_size_mb: number
  zone_mb: number
  bypass_paths: string[]
  bypass_cookies: string[]
  static_ttl_seconds: number
  x_cache_header: boolean
}

export interface CacheResponse {
  cache: CacheConfig
  size_bytes: number
  /** Page cache answers over the last hour. */
  hits: number
  misses: number
}

export interface CacheSaved {
  cache: CacheConfig
  warnings: string[]
}

/** The purge scopes: the whole site, one URL, or every URL under a prefix. */
export type PurgeScope = "site" | "url" | "prefix"

/** A purge runs as a job; the response carries the job it started. */
export interface PurgeStarted {
  job: unknown
}

const base = (domain: string) => `/api/sites/${encodeURIComponent(domain)}`

/** The page-cache endpoints of one site. */
export const siteCache = {
  get: (domain: string) => api.request<CacheResponse>(`${base(domain)}/cache`),
  save: (domain: string, cfg: CacheConfig) =>
    api.request<CacheSaved>(`${base(domain)}/cache`, { method: "PUT", body: JSON.stringify(cfg) }),
  purge: (domain: string, scope: PurgeScope, value: string) =>
    api.request<PurgeStarted>(`${base(domain)}/cache/purge`, {
      method: "POST",
      body: JSON.stringify({ scope, value }),
    }),
  purgeAll: () => api.request<PurgeStarted>("/api/cache/purge-all", { method: "POST" }),
}

/** A textarea's lines: one entry per line, blanks dropped. */
export function splitLines(text: string): string[] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "")
}

/** The textarea text for a list of entries. */
export function joinLines(items: string[]): string {
  return items.join("\n")
}

/** A size in bytes as a short figure for the form. */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ["KB", "MB", "GB", "TB"]
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`
}
