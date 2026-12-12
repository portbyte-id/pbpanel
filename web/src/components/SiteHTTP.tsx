import { useId, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { ApplyError, ApplyWarnings } from "@/components/ApplyError"
import { Icon } from "@/components/ingot/icons"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Textarea } from "@/components/ui/textarea"
import {
  ALIAS_LABEL,
  type AliasRedirect,
  type CheckResult,
  type FrameOption,
  type HeaderConfig,
  type HeadersSaved,
  type Redirect,
  REDIRECT_CODES,
  REDIRECT_KINDS,
  type RedirectsImported,
  type RedirectsSaved,
  fetchRedirectsCSV,
  joinOrigins,
  newCustomHeader,
  newRedirect,
  normalizeHeaders,
  siteHTTP,
  splitOrigins,
} from "@/lib/sitehttp"

/** What the last save or import reports: its message and the warnings it raised. */
type Notice = { message: string; warnings: string[] }

const redirectsKey = (domain: string) => ["sites", domain, "redirects"] as const
const headersKey = (domain: string) => ["sites", domain, "headers"] as const

function useRedirects(domain: string) {
  return useQuery({ queryKey: redirectsKey(domain), queryFn: () => siteHTTP.redirects(domain) })
}

function useHeaders(domain: string) {
  return useQuery({ queryKey: headersKey(domain), queryFn: () => siteHTTP.headers(domain) })
}

/** Saves the rule list. The list refetches after a save, so the editor resets to it. */
function useSaveRedirects(domain: string, onSaved: (n: Notice) => void) {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Redirects saved" },
    mutationFn: (rules: Redirect[]) => siteHTTP.saveRedirects(domain, rules),
    onSuccess: (res: RedirectsSaved) => {
      onSaved({ message: "Redirects saved and nginx reloaded.", warnings: res.warnings })
      return client.invalidateQueries({ queryKey: redirectsKey(domain) })
    },
  })
}

function useImportRedirects(domain: string, onSaved: (n: Notice) => void) {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Redirects imported" },
    mutationFn: (input: { csv: string; mode: "replace" | "append" }) =>
      siteHTTP.importRedirects(domain, input.csv, input.mode),
    onSuccess: (res: RedirectsImported) => {
      onSaved({
        message: `Imported ${res.imported} rule${res.imported === 1 ? "" : "s"}; the site now has ${res.total}.`,
        warnings: res.warnings,
      })
      return client.invalidateQueries({ queryKey: redirectsKey(domain) })
    },
  })
}

function useSaveHeaders(domain: string, onSaved: (n: Notice) => void) {
  const client = useQueryClient()
  return useMutation({
    meta: { success: "Headers saved" },
    mutationFn: (cfg: HeaderConfig) => siteHTTP.saveHeaders(domain, cfg),
    onSuccess: (res: HeadersSaved) => {
      onSaved({ message: "Headers saved and nginx reloaded.", warnings: res.warnings })
      return client.invalidateQueries({ queryKey: headersKey(domain) })
    },
  })
}

/** The redirect rules of a site, the check tool, and the way to move rules in and out as CSV. */
export function SiteRedirects({ domain }: { domain: string }) {
  const q = useRedirects(domain)
  const [notice, setNotice] = useState<Notice | null>(null)

  if (q.isPending) return <SkeletonRows label="Loading redirects…" />
  if (q.error) {
    return (
      <p role="alert" className="text-destructive text-sm">
        The redirects could not be loaded.
      </p>
    )
  }

  return (
    <div className="flex flex-col gap-6">
      <section aria-labelledby={`${domain}-redirects-heading`} className="flex flex-col gap-4">
        <div>
          <h3 id={`${domain}-redirects-heading`} className="text-sm font-semibold">
            Redirects
          </h3>
          <p className="text-muted-foreground text-xs">
            Rules run top to bottom; the first one that matches answers the request. Saving rewrites the
            site's redirect block and checks it with nginx before it goes live.
          </p>
        </div>
        <RedirectEditor
          key={JSON.stringify(q.data.redirects)}
          domain={domain}
          saved={q.data.redirects}
          onSaved={setNotice}
        />
        <NoticeLine notice={notice} />
      </section>
      <SiteCheck domain={domain} />
    </div>
  )
}

/** The editor for one saved rule list. It is remounted when the saved list changes. */
function RedirectEditor({
  domain,
  saved,
  onSaved,
}: {
  domain: string
  saved: Redirect[]
  onSaved: (n: Notice) => void
}) {
  const id = useId()
  const [rows, setRows] = useState<Redirect[]>(saved)
  const [mode, setMode] = useState<"replace" | "append">("replace")
  const save = useSaveRedirects(domain, onSaved)
  const imp = useImportRedirects(domain, onSaved)
  const [exportError, setExportError] = useState<string | null>(null)
  const dirty = JSON.stringify(rows) !== JSON.stringify(saved)

  const update = (i: number, patch: Partial<Redirect>) =>
    setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)))

  const move = (i: number, d: -1 | 1) => {
    const j = i + d
    if (j < 0 || j >= rows.length) return
    const next = [...rows]
    ;[next[i], next[j]] = [next[j], next[i]]
    setRows(next)
  }

  const exportCSV = async () => {
    setExportError(null)
    try {
      const text = await fetchRedirectsCSV(domain)
      downloadText(`${domain}-redirects.csv`, text, "text/csv")
    } catch (e) {
      setExportError(e instanceof Error ? e.message : "The export failed.")
    }
  }

  const importFile = async (file: File | undefined) => {
    if (!file) return
    imp.mutate({ csv: await file.text(), mode })
  }

  return (
    <div className="flex flex-col gap-4">
      {rows.length === 0 && <p className="text-muted-foreground text-sm">No redirect rules yet.</p>}

      <ol className="flex flex-col gap-3" aria-label="Redirect rules">
        {rows.map((r, i) => (
          <li key={i} className="border-fu-line flex flex-col gap-2 rounded-fu-sm border p-3">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-[10rem_minmax(0,1fr)_minmax(0,1fr)_6rem]">
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-kind-${i}`} className="text-xs">
                  Match
                </Label>
                <Select
                  id={`${id}-kind-${i}`}
                  value={r.kind}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { kind: e.target.value as Redirect["kind"] })}
                >
                  {REDIRECT_KINDS.map((k) => (
                    <option key={k.value} value={k.value}>
                      {k.label}
                    </option>
                  ))}
                </Select>
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-from-${i}`} className="text-xs">
                  From
                </Label>
                <Input
                  id={`${id}-from-${i}`}
                  value={r.source}
                  placeholder={r.kind === "regex" ? "^/old/(.*)$" : "/old-page"}
                  spellCheck={false}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { source: e.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-to-${i}`} className="text-xs">
                  To
                </Label>
                <Input
                  id={`${id}-to-${i}`}
                  value={r.target}
                  placeholder={r.kind === "regex" ? "/new/$1" : "/new-page"}
                  spellCheck={false}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { target: e.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-code-${i}`} className="text-xs">
                  Code
                </Label>
                <Select
                  id={`${id}-code-${i}`}
                  value={String(r.code)}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { code: Number(e.target.value) })}
                >
                  {REDIRECT_CODES.map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </Select>
              </div>
            </div>
            <div className="flex flex-wrap items-end gap-2">
              <div className="flex min-w-0 flex-1 flex-col gap-1">
                <Label htmlFor={`${id}-note-${i}`} className="text-xs">
                  Note
                </Label>
                <Input
                  id={`${id}-note-${i}`}
                  value={r.note}
                  maxLength={200}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { note: e.target.value })}
                />
              </div>
              <label className="flex items-center gap-2 pb-2 text-xs">
                <input
                  type="checkbox"
                  checked={r.keep_query}
                  disabled={save.isPending}
                  onChange={(e) => update(i, { keep_query: e.target.checked })}
                />
                Keep the query string
              </label>
              <div className="flex gap-1">
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={`Move rule ${i + 1} up`}
                  disabled={i === 0 || save.isPending}
                  onClick={() => move(i, -1)}
                >
                  <Icon name="arrow-up" size={16} />
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={`Move rule ${i + 1} down`}
                  disabled={i === rows.length - 1 || save.isPending}
                  onClick={() => move(i, 1)}
                >
                  <span className="inline-flex rotate-180">
                    <Icon name="arrow-up" size={16} />
                  </span>
                </Button>
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={`Remove rule ${i + 1}`}
                  disabled={save.isPending}
                  onClick={() => setRows(rows.filter((_, j) => j !== i))}
                >
                  <Icon name="trash" size={16} />
                </Button>
              </div>
            </div>
          </li>
        ))}
      </ol>

      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" disabled={save.isPending} onClick={() => setRows([...rows, newRedirect()])}>
          <Icon name="plus" size={16} />
          Add rule
        </Button>
        <Button disabled={!dirty || save.isPending} onClick={() => save.mutate(rows)}>
          {save.isPending ? "Saving…" : "Save and reload"}
        </Button>
        <Button variant="outline" disabled={!dirty} onClick={() => setRows(saved)}>
          Discard
        </Button>
      </div>
      <ApplyError error={save.error} fallback="The redirects could not be saved." />

      <section aria-labelledby={`${id}-csv`} className="border-fu-line flex flex-col gap-3 border-t pt-4">
        <h4 id={`${id}-csv`} className="text-xs font-semibold">
          CSV import and export
        </h4>
        <p className="text-muted-foreground text-xs">
          Columns: source, target, code, kind (exact, prefix or regex), keep_query, note. A header row is
          optional. Import replaces every rule, or adds rules after the ones there. A bad row names its line.
        </p>
        <div className="flex flex-wrap items-end gap-2">
          <div className="flex flex-col gap-1">
            <Label htmlFor={`${id}-mode`} className="text-xs">
              Import mode
            </Label>
            <Select
              id={`${id}-mode`}
              value={mode}
              disabled={imp.isPending}
              onChange={(e) => setMode(e.target.value as "replace" | "append")}
            >
              <option value="replace">Replace the rules</option>
              <option value="append">Add after the rules</option>
            </Select>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor={`${id}-file`} className="text-xs">
              CSV file
            </Label>
            <Input
              id={`${id}-file`}
              type="file"
              accept=".csv,text/csv"
              disabled={imp.isPending}
              onChange={(e) => {
                const f = e.target.files?.[0]
                e.target.value = ""
                void importFile(f)
              }}
            />
          </div>
          <Button variant="outline" onClick={exportCSV}>
            <Icon name="download" size={16} />
            Export CSV
          </Button>
        </div>
        {exportError && (
          <p role="alert" className="text-destructive text-xs">
            {exportError}
          </p>
        )}
        <ApplyError error={imp.error} fallback="The file could not be imported." />
      </section>
    </div>
  )
}

const STOP_LABEL: Record<Exclude<CheckResult["stopped"], "">, string> = {
  loop: "The redirects loop.",
  limit: "Stopped after the maximum number of redirects.",
  other_host: "The chain leaves this site, so it was not followed.",
  unreachable: "nginx did not answer.",
}

/** Asks the server to follow a path through the site as a visitor would, and shows each hop. */
function SiteCheck({ domain }: { domain: string }) {
  const id = useId()
  const [path, setPath] = useState("/")
  const [viaHTTPS, setViaHTTPS] = useState(true)
  const check = useMutation({
    mutationFn: () => siteHTTP.check(domain, path, viaHTTPS),
  })
  const res: CheckResult | undefined = check.data

  return (
    <section aria-labelledby={`${id}-heading`} className="flex flex-col gap-3">
      <div>
        <h3 id={`${id}-heading`} className="text-sm font-semibold">
          Check a path
        </h3>
        <p className="text-muted-foreground text-xs">
          Requests the path on this server, following redirects up to ten hops. It never leaves this site.
        </p>
      </div>
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          check.mutate()
        }}
      >
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <Label htmlFor={`${id}-path`} className="text-xs">
            Path
          </Label>
          <Input id={`${id}-path`} value={path} spellCheck={false} onChange={(e) => setPath(e.target.value)} />
        </div>
        <label className="flex items-center gap-2 pb-2 text-xs">
          <input type="checkbox" checked={viaHTTPS} onChange={(e) => setViaHTTPS(e.target.checked)} />
          Over HTTPS
        </label>
        <Button type="submit" variant="outline" disabled={check.isPending || path === ""}>
          {check.isPending ? "Checking…" : "Check"}
        </Button>
      </form>
      <ApplyError error={check.error} fallback="The path could not be checked." />

      {res && (
        <div className="flex flex-col gap-3 text-sm">
          <ol className="flex flex-col gap-1 font-mono text-xs" aria-label="Redirect chain">
            {res.chain.map((hop, i) => (
              <li key={`${hop.url}-${i}`} className="break-all">
                {hop.status} {hop.url}
                {hop.location ? ` → ${hop.location}` : ""}
                {hop.not_followed ? " (not followed: leaves this site)" : ""}
              </li>
            ))}
          </ol>
          {res.stopped !== "" && (
            <p role="status" className="text-muted-foreground text-xs">
              {STOP_LABEL[res.stopped]}
              {res.detail ? ` ${res.detail}` : ""}
            </p>
          )}
          {(res.headers ?? []).length > 0 && (
            <ul className="flex flex-col gap-0.5 font-mono text-xs" aria-label="Response headers of the last hop">
              {(res.headers ?? []).map((h) => (
                <li key={h.name} className="break-all">
                  {h.name}: {h.value}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  )
}

/** The response headers of a site, plus the inheritance scan of its own locations. */
export function SiteHeaders({ domain }: { domain: string }) {
  const q = useHeaders(domain)
  const [notice, setNotice] = useState<Notice | null>(null)

  if (q.isPending) return <SkeletonRows label="Loading headers…" />
  if (q.error) {
    return (
      <p role="alert" className="text-destructive text-sm">
        The headers could not be loaded.
      </p>
    )
  }

  const headers = normalizeHeaders(q.data.headers)
  const inheritance = q.data.inheritance ?? []

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="text-sm font-semibold">Response headers</h3>
        <p className="text-muted-foreground text-xs">
          Headers the site sends with every response. A location of the site file that sets its own
          headers stops inheriting them in nginx; the warnings below name those locations.
        </p>
      </div>
      {inheritance.length > 0 && (
        <Callout tone="warning">
          <p className="mb-1 text-sm font-medium">Some locations set their own headers</p>
          <ul className="text-muted-foreground flex flex-col gap-1 text-xs">
            {inheritance.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        </Callout>
      )}
      <HeaderEditor
        key={JSON.stringify(headers)}
        domain={domain}
        saved={headers}
        onSaved={setNotice}
      />
      <NoticeLine notice={notice} />
    </div>
  )
}

/** The editor for one saved header set. It is remounted when the saved set changes. */
function HeaderEditor({
  domain,
  saved,
  onSaved,
}: {
  domain: string
  saved: HeaderConfig
  onSaved: (n: Notice) => void
}) {
  const id = useId()
  const [cfg, setCfg] = useState<HeaderConfig>(saved)
  const [originsText, setOriginsText] = useState(joinOrigins(saved.cors.origins))
  const save = useSaveHeaders(domain, onSaved)

  const payload: HeaderConfig = { ...cfg, cors: { ...cfg.cors, origins: splitOrigins(originsText) } }
  const dirty = JSON.stringify(payload) !== JSON.stringify(saved)
  const set = (next: Partial<HeaderConfig>) => setCfg({ ...cfg, ...next })
  const setCustom = (i: number, patch: Partial<HeaderConfig["custom"][number]>) =>
    set({ custom: cfg.custom.map((x, j) => (j === i ? { ...x, ...patch } : x)) })

  return (
    <form
      className="flex flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate(payload)
      }}
    >
      <fieldset className="flex flex-col gap-3">
        <legend className="text-sm font-medium">Name handling</legend>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-alias`}>Other names of this site</Label>
          <Select
            id={`${id}-alias`}
            value={cfg.alias_redirect}
            disabled={save.isPending}
            onChange={(e) => set({ alias_redirect: e.target.value as AliasRedirect })}
          >
            {(Object.keys(ALIAS_LABEL) as AliasRedirect[]).map((a) => (
              <option key={a} value={a}>
                {ALIAS_LABEL[a]}
              </option>
            ))}
          </Select>
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="text-sm font-medium">Security headers</legend>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            checked={cfg.security.enabled}
            disabled={save.isPending}
            onChange={(e) => set({ security: { ...cfg.security, enabled: e.target.checked } })}
          />
          Send the security preset (no sniffing, referrer policy, permissions policy)
        </label>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-frame`}>Framing</Label>
          <Select
            id={`${id}-frame`}
            value={cfg.security.frame}
            disabled={save.isPending || !cfg.security.enabled}
            onChange={(e) => set({ security: { ...cfg.security, frame: e.target.value as FrameOption } })}
          >
            <option value="">Allow framing</option>
            <option value="DENY">Never frame the site</option>
            <option value="SAMEORIGIN">Frame only from this site</option>
          </Select>
        </div>
        <label className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            className="mt-1"
            checked={cfg.security.hsts}
            disabled={save.isPending || !cfg.security.enabled}
            onChange={(e) => set({ security: { ...cfg.security, hsts: e.target.checked } })}
          />
          <span>
            Strict-Transport-Security for one year
            <span className="text-muted-foreground block text-xs">
              Needs a certificate on the site. Browsers then refuse plain HTTP for it.
            </span>
          </span>
        </label>
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="text-sm font-medium">Content Security Policy</legend>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-csp`}>Policy</Label>
          <Textarea
            id={`${id}-csp`}
            value={cfg.csp.policy}
            rows={3}
            spellCheck={false}
            disabled={save.isPending}
            placeholder="default-src 'self'"
            onChange={(e) => set({ csp: { ...cfg.csp, policy: e.target.value } })}
          />
        </div>
        <label className="flex items-center gap-2 text-xs">
          <input
            type="checkbox"
            checked={cfg.csp.report_only}
            disabled={save.isPending}
            onChange={(e) => set({ csp: { ...cfg.csp, report_only: e.target.checked } })}
          />
          Report only: violations are logged, nothing is blocked
        </label>
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="text-sm font-medium">Cross-origin requests (CORS)</legend>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-origins`}>Allowed origins, one per line</Label>
          <Textarea
            id={`${id}-origins`}
            value={originsText}
            rows={3}
            spellCheck={false}
            disabled={save.isPending}
            placeholder="https://app.example.com"
            onChange={(e) => setOriginsText(e.target.value)}
          />
        </div>
        <label className="flex items-center gap-2 text-xs">
          <input
            type="checkbox"
            checked={cfg.cors.credentials}
            disabled={save.isPending}
            onChange={(e) => set({ cors: { ...cfg.cors, credentials: e.target.checked } })}
          />
          Allow cookies and credentials (not with *)
        </label>
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="text-sm font-medium">Custom headers</legend>
        {cfg.custom.length === 0 && <p className="text-muted-foreground text-xs">No custom headers.</p>}
        {cfg.custom.map((h, i) => (
          <div
            key={i}
            className="border-fu-line grid grid-cols-1 items-end gap-2 rounded-fu-sm border p-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)_minmax(0,1fr)_auto]"
          >
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-hn-${i}`} className="text-xs">
                Name
              </Label>
              <Input
                id={`${id}-hn-${i}`}
                value={h.name}
                spellCheck={false}
                disabled={save.isPending}
                onChange={(e) => setCustom(i, { name: e.target.value })}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-hv-${i}`} className="text-xs">
                Value
              </Label>
              <Input
                id={`${id}-hv-${i}`}
                value={h.value}
                spellCheck={false}
                disabled={save.isPending}
                onChange={(e) => setCustom(i, { value: e.target.value })}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-hp-${i}`} className="text-xs">
                Only for paths starting with
              </Label>
              <Input
                id={`${id}-hp-${i}`}
                value={h.path}
                placeholder="all paths"
                spellCheck={false}
                disabled={save.isPending}
                onChange={(e) => setCustom(i, { path: e.target.value })}
              />
            </div>
            <Button
              variant="ghost"
              size="icon"
              aria-label={`Remove header ${i + 1}`}
              disabled={save.isPending}
              onClick={() => set({ custom: cfg.custom.filter((_, j) => j !== i) })}
            >
              <Icon name="trash" size={16} />
            </Button>
          </div>
        ))}
        <div>
          <Button
            variant="outline"
            disabled={save.isPending}
            onClick={() => set({ custom: [...cfg.custom, newCustomHeader()] })}
          >
            <Icon name="plus" size={16} />
            Add header
          </Button>
        </div>
      </fieldset>

      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" disabled={!dirty || save.isPending}>
          {save.isPending ? "Saving…" : "Save and reload"}
        </Button>
        <Button
          type="button"
          variant="outline"
          disabled={!dirty}
          onClick={() => {
            setCfg(saved)
            setOriginsText(joinOrigins(saved.cors.origins))
          }}
        >
          Discard
        </Button>
      </div>
      <ApplyError error={save.error} fallback="The headers could not be saved." />
    </form>
  )
}

function NoticeLine({ notice }: { notice: Notice | null }) {
  if (!notice) return null
  return (
    <div role="status" className="flex flex-col gap-1 text-sm">
      <p>{notice.message}</p>
      <ApplyWarnings warnings={notice.warnings} />
    </div>
  )
}

/** Saves text as a file the browser downloads. */
function downloadText(name: string, text: string, type: string) {
  const url = URL.createObjectURL(new Blob([text], { type }))
  const a = document.createElement("a")
  a.href = url
  a.download = name
  a.click()
  URL.revokeObjectURL(url)
}
