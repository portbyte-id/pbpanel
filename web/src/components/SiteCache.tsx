import { useId, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { ApplyError, ApplyWarnings } from "@/components/ApplyError"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Textarea } from "@/components/ui/textarea"
import {
  CACHE_PRESETS,
  type CacheConfig,
  type CachePreset,
  type CacheSaved,
  type PurgeScope,
  formatBytes,
  joinLines,
  siteCache,
  splitLines,
} from "@/lib/sitecache"

const cacheKey = (domain: string) => ["sites", domain, "cache"] as const

function hitRatio(hits: number, misses: number) {
  const total = hits + misses
  return total ? `${Math.round((hits / total) * 100)}% of ${total} requests` : "no cacheable requests yet"
}

/** The site's cache: preset, limits, bypass lists, the size on disk, and purge. */
export function SiteCache({ domain }: { domain: string }) {
  const q = useQuery({ queryKey: cacheKey(domain), queryFn: () => siteCache.get(domain) })
  if (q.isPending) return <SkeletonRows label="Loading the cache…" />
  if (q.error) {
    return (
      <p role="alert" className="text-destructive text-sm">
        The cache settings could not be loaded.
      </p>
    )
  }
  return (
    <div className="flex flex-col gap-6">
      <div>
        <h3 className="text-sm font-semibold">Page cache</h3>
        <p className="text-muted-foreground text-xs">
          Keeps responses on the server so repeat visits skip the application. A response that sets a
          cookie is never cached, and a request that carries a bypass cookie or path always reaches the
          application.
        </p>
      </div>
      <p className="text-muted-foreground text-xs">
        Size on disk: {formatBytes(q.data.size_bytes)}. Hit ratio, last hour: {hitRatio(q.data.hits, q.data.misses)}
      </p>
      <CacheEditor key={JSON.stringify(q.data.cache)} domain={domain} saved={q.data.cache} />
      <PurgePanel domain={domain} />
    </div>
  )
}

function CacheEditor({ domain, saved }: { domain: string; saved: CacheConfig }) {
  const id = useId()
  const client = useQueryClient()
  const [preset, setPreset] = useState<CachePreset>(saved.preset)
  const [ttl, setTTL] = useState(String(saved.ttl_seconds))
  const [maxSize, setMaxSize] = useState(String(saved.max_size_mb))
  const [staticTTL, setStaticTTL] = useState(String(saved.static_ttl_seconds))
  const [xCache, setXCache] = useState(saved.x_cache_header)
  const [paths, setPaths] = useState(joinLines(saved.bypass_paths))
  const [cookies, setCookies] = useState(joinLines(saved.bypass_cookies))
  const [notice, setNotice] = useState<CacheSaved | null>(null)

  const save = useMutation({
    meta: { success: "Cache settings saved" },
    mutationFn: (cfg: CacheConfig) => siteCache.save(domain, cfg),
    onSuccess: (res: CacheSaved) => {
      setNotice(res)
      return client.invalidateQueries({ queryKey: cacheKey(domain) })
    },
  })

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    save.mutate({
      preset,
      ttl_seconds: Number(ttl) || 0,
      // Zero asks the panel for its default; the server fills in the size and zone.
      max_size_mb: Number(maxSize) || 0,
      zone_mb: saved.zone_mb,
      static_ttl_seconds: Number(staticTTL) || 0,
      x_cache_header: xCache,
      bypass_paths: splitLines(paths),
      bypass_cookies: splitLines(cookies),
    })
  }

  const hint = CACHE_PRESETS.find((p) => p.value === preset)?.hint

  return (
    <form className="flex flex-col gap-4" onSubmit={submit}>
      <div className="flex flex-col gap-1">
        <Label htmlFor={`${id}-preset`}>Preset</Label>
        <Select
          id={`${id}-preset`}
          value={preset}
          disabled={save.isPending}
          onChange={(e) => setPreset(e.target.value as CachePreset)}
        >
          {CACHE_PRESETS.map((p) => (
            <option key={p.value} value={p.value}>
              {p.label}
            </option>
          ))}
        </Select>
        {hint && <p className="text-muted-foreground text-xs">{hint}</p>}
      </div>

      <div className="grid gap-4 sm:grid-cols-3">
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-ttl`}>Lifetime, seconds</Label>
          <Input
            id={`${id}-ttl`}
            inputMode="numeric"
            value={ttl}
            disabled={save.isPending}
            onChange={(e) => setTTL(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">Microcache allows 1 to 10 seconds.</p>
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-max`}>Largest size, MB</Label>
          <Input
            id={`${id}-max`}
            inputMode="numeric"
            value={maxSize}
            disabled={save.isPending}
            onChange={(e) => setMaxSize(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-static`}>Static files, seconds</Label>
          <Input
            id={`${id}-static`}
            inputMode="numeric"
            value={staticTTL}
            disabled={save.isPending}
            onChange={(e) => setStaticTTL(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">Images, CSS, JavaScript and fonts. 0 leaves them alone.</p>
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-2">
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-paths`}>Never cache these paths</Label>
          <Textarea
            id={`${id}-paths`}
            rows={4}
            spellCheck={false}
            placeholder="/account"
            value={paths}
            disabled={save.isPending}
            onChange={(e) => setPaths(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">One path prefix per line.</p>
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-cookies`}>Bypass when a cookie starts with</Label>
          <Textarea
            id={`${id}-cookies`}
            rows={4}
            spellCheck={false}
            placeholder="session_"
            value={cookies}
            disabled={save.isPending}
            onChange={(e) => setCookies(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">One cookie name prefix per line.</p>
        </div>
      </div>

      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={xCache}
          disabled={save.isPending}
          onChange={(e) => setXCache(e.target.checked)}
        />
        Send an X-Cache header with each response
      </label>

      {save.error && <ApplyError error={save.error} fallback="The cache settings could not be saved." />}
      <div>
        <Button type="submit" disabled={save.isPending}>
          Save cache settings
        </Button>
      </div>
      {notice && (
        <div role="status" className="flex flex-col gap-1 text-sm">
          <p>Cache settings saved and nginx reloaded.</p>
          <ApplyWarnings warnings={notice.warnings} />
        </div>
      )}
    </form>
  )
}

/** Purges the whole site, one URL, or a prefix. A purge runs as a job. */
function PurgePanel({ domain }: { domain: string }) {
  const id = useId()
  const [scope, setScope] = useState<PurgeScope>("site")
  const [value, setValue] = useState("")
  const [started, setStarted] = useState(false)

  const purge = useMutation({
    meta: { success: "Purge started" },
    mutationFn: () => siteCache.purge(domain, scope, value),
    onSuccess: () => setStarted(true),
  })

  return (
    <div className="flex flex-col gap-3">
      <h4 className="text-sm font-semibold">Purge</h4>
      <div className="grid gap-3 sm:grid-cols-[1fr_2fr_auto] sm:items-end">
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-scope`}>What to purge</Label>
          <Select
            id={`${id}-scope`}
            value={scope}
            disabled={purge.isPending}
            onChange={(e) => {
              setScope(e.target.value as PurgeScope)
              setStarted(false)
            }}
          >
            <option value="site">The whole site</option>
            <option value="url">One URL</option>
            <option value="prefix">Every URL under a path</option>
          </Select>
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor={`${id}-value`}>Path</Label>
          <Input
            id={`${id}-value`}
            value={value}
            disabled={purge.isPending || scope === "site"}
            placeholder="/blog/"
            spellCheck={false}
            onChange={(e) => setValue(e.target.value)}
          />
        </div>
        <Button
          type="button"
          variant="outline"
          disabled={purge.isPending || (scope !== "site" && !value.startsWith("/"))}
          onClick={() => {
            setStarted(false)
            purge.mutate()
          }}
        >
          Purge
        </Button>
      </div>
      {purge.error && <ApplyError error={purge.error} fallback="The purge could not be started." />}
      {started && (
        <Callout tone="info">
          <p className="text-sm">The purge has started as a job. Its progress is in the jobs list.</p>
        </Callout>
      )}
    </div>
  )
}
